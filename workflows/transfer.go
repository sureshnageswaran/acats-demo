// File: acats-demo/workflows/transfer.go
//
// ACATSTransferWorkflow — the saga that drives the demo.
//
// Happy path: Validate → Screen → Settle → Amend. Each activity blocks
// on .Get(ctx, nil) so the workflow advances strictly on success and
// the next activity sees committed XTDB state from the previous one.
//
// Failure path: any of Validate / Screen / Settle returning an error
// triggers saga compensation. Compensation runs in a disconnected
// context so the activities still execute after the parent context
// has errored, then VoidTIF (NSCC void notification) is followed by
// WriteTransferState (priorState → VOIDED). Two 800ms sleeps separate
// the steps; they exist so the audience can read the unwind on stage
// and are flagged for production removal.
//
// Amend is a special case in the chain. It runs after Settle on the
// happy path, but failure here does NOT trigger compensation —
// settlement happened, the transfer IS settled, and unwinding it
// because the audit record didn't get its post-trade cost basis
// correction would be wrong. Amendment failure is logged loudly and
// the workflow returns SETTLED / Compensated=false. Temporal's
// default retry policy still gives transient XTDB issues several
// retries before they ever surface as a final failure.
//
// On successful compensation the workflow returns nil error with
// Compensated=true. The workflow itself succeeded — it ran the saga
// to completion. Temporal shows it as "Completed"; the audit trail
// in XTDB tells the failure story (REJECTED policy_evaluation row
// plus the VOIDED state transition). On compensation failure (XTDB
// unreachable, etc.) the workflow returns the error and FinalState
// = COMPENSATION_FAILED so the audit row reflects reality.
//
// State tracking: priorState records the last successful state so
// the compensation knows what to write the VOIDED transition from.
// For v1 the only failure point is validate, so priorState on the
// unwind path is always PENDING. Tracking it explicitly rather than
// hardcoding keeps the workflow honest and means future reject
// branches in screen/settle slot in without rewriting compensation.

package workflows

import (
	"time"

	"go.temporal.io/sdk/workflow"

	"acats-demo/activities"
	"acats-demo/models"
)

// activityTimeout is the StartToClose timeout for all activities in this workflow.
// Applied uniformly to all activities to account for headroom for cold-start jitter
// on the worker and any pgx reconnect.
const activityTimeout = 40 * time.Second

// Deliberate delay between saga compensation step. Sleep for Demo visibility only.
const compensationPause = 800 * time.Millisecond

func ACATSTransferWorkflow(ctx workflow.Context, input models.TransferInput) (models.TransferResult, error) {
	logger := workflow.GetLogger(ctx)
	logger.Info("ACATSTransferWorkflow started", "transferID", input.TransferID)

	ao := workflow.ActivityOptions{
		StartToCloseTimeout: activityTimeout,
	}
	ctx = workflow.WithActivityOptions(ctx, ao)

	// Tracks the last successful state so the compensation
	// handler can write the correct (priorState → VOIDED) transition. 
	// Updated immediately after each activity returns nil
	// Never updated on failure
	priorState := models.StatePending

	// ─── Happy path: Validate → Screen → Settle → Amend ────────────────────


	if err := workflow.ExecuteActivity(ctx, activities.ValidateAndSubmitTIF, input.TransferID).Get(ctx, nil); err != nil {
		logger.Info("Validate failed; running saga compensation",
			"transferID", input.TransferID, "err", err)
		// ─── Advisory triage ───────────────────────────────────────
		//
		// Run the agent BEFORE the saga unwind so the audience sees
		// the recommendation appear during the compensation pause.
		// Triage failure is logged and swallowed — the agent is
		// advisory, the saga must proceed regardless.
		if terr := workflow.ExecuteActivity(ctx,
			activities.TriageRejection,
			input.TransferID,
			"FINRA_11870_MISMATCH",
		).Get(ctx, nil); terr != nil {
			logger.Warn("triage activity failed (continuing to compensation)",
				"transferID", input.TransferID, "err", terr)
		}
		return runCompensation(ctx, input.TransferID, priorState)		
	}
	priorState = models.StateInitiated
	if err := workflow.ExecuteActivity(ctx, activities.ScreenKYCAML, input.TransferID).Get(ctx, nil); err != nil {
		logger.Info("Screen failed; running saga compensation",
			"transferID", input.TransferID, "err", err)
		return runCompensation(ctx, input.TransferID, priorState)
	}
	priorState = models.StateScreened

	if err := workflow.ExecuteActivity(ctx, activities.SettleTransfer, input.TransferID).Get(ctx, nil); err != nil {
		logger.Info("Settle failed; running saga compensation",
			"transferID", input.TransferID, "err", err)
		return runCompensation(ctx, input.TransferID, priorState)
	}
	priorState = models.StateSettled
	// ─── Amend — backdated audit-row correction, no compensation ────────
	//
	// Failure here is logged and swallowed. Settlement happened; the
	// transfer remains SETTLED whether or not the amendment landed.
	// The amendment is a post-settlement reconciliation step (audit
	// row gets cost_basis_total backdated to settlement time), not a
	// gate on the workflow's success.
	if err := workflow.ExecuteActivity(ctx, activities.AmendSettlement, input.TransferID).Get(ctx, nil); err != nil {
		logger.Error("AmendSettlement failed; transfer remains SETTLED, audit row not amended",
			"transferID", input.TransferID, "err", err)
	}

	logger.Info("ACATSTransferWorkflow completed", "transferID", input.TransferID)

	return models.TransferResult{
		TransferID:  input.TransferID,
		FinalState:  models.StateSettled,
		Compensated: false,
	}, nil
}

// runCompensation runs the saga unwind: VoidTIF (NSCC void notification)
// followed by WriteTransferState (priorState → VOIDED).
//
// Uses workflow.NewDisconnectedContext so the compensation activities
// still execute after the parent context has errored. The activity
// options (40s StartToCloseTimeout) carry over from the parent.
func runCompensation(ctx workflow.Context, transferID string, priorState string) (models.TransferResult, error) {

	logger := workflow.GetLogger(ctx)

	cctx, cancel := workflow.NewDisconnectedContext(ctx)
	defer cancel()

	//SLEEP for demo visibility only; remove in prod
	if err := workflow.Sleep(cctx, compensationPause); err != nil {
		logger.Warn("compensation: sleep before VoidTIF interrupted", "err", err)
	}

	if err := workflow.ExecuteActivity (cctx, activities.VoidTIF, transferID).Get(cctx, nil); err != nil {
		logger.Error("compensation: VoidTIF failed", "transferID", transferID, "err", err)
		return models.TransferResult{
			TransferID:  transferID,
			FinalState:  models.StateCompensationFailed,
			Compensated: true,
		}, err
	}

	// SLEEP for demo visibility only; remove in prod
	if err := workflow.Sleep(cctx, compensationPause); err != nil {
		logger.Warn("compensation: sleep before WriteTransferState interrupted", "err", err)
	}

	if err := workflow.ExecuteActivity(cctx, activities.WriteTransferState,
		transferID, priorState, models.StateVoided, "workflow-compensation",
	).Get(cctx, nil); err != nil {
		logger.Error("compensation: WriteTransferState failed", "transferID", transferID, "err", err)
		return models.TransferResult{
			TransferID:  transferID,
			FinalState:  models.StateCompensationFailed,
			Compensated: true,
		}, err
	}

	logger.Info("ACATSTransferWorkflow compensated",
		"transferID", transferID, "priorState", priorState, "finalState", models.StateVoided)
	return models.TransferResult{
		TransferID:  transferID,
		FinalState:  models.StateVoided,
		Compensated: true,
	}, nil

}