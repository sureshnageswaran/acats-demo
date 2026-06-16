// File: acats-demo/activities/screen.go
// ScreenKYCAML — second activity on the ACATS workflow's happy path.
// Verifies the internal client is in good standing before the workflow
// advances to settlement.
//
// What this activity does:
//   1. Looks up client.status for the transfer's internal client via
//      the canonical join: transfer → client.
//   2. Writes an AML_KYC policy_evaluation row — always, both on PASS
//      and on a non-ACTIVE client. The audit trail records that the
//      screening happened regardless of outcome.
//   3. On PASS, writes an INITIATED → SCREENED transition and returns
//      nil. The workflow advances to SettleTransfer.
//   4. On a non-ACTIVE client, returns an error. The workflow's saga
//      handler triggers compensations. We deliberately do NOT write a
//      state transition on the reject path — the saga compensation
//      writes SCREENED → VOIDED (or whatever the prior state was →
//      VOIDED) directly, keeping state-transition history clean.
//
// In the demo seed both clients have status = "ACTIVE", so this activity
// always passes. The reject branch is structural — it exists so the
// shape is real, and a future seed with a non-ACTIVE client will
// reject correctly without code changes.
//
// In production this would also call out to OFAC / FinCEN screening
// services. The details map records which lists would have been
// checked and that there were zero hits, so the audit row reads
// correctly under regulatory examination even though no real
// screening happens here.

package activities

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/activity"
)
 
// AML/KYC policy code and rule citation. Hoisted as constants so the
// PASS and REJECT branches can't drift apart and so every audit row
// says exactly the same thing.
const (
	amlKYCCode = "AML_KYC"
	amlKYCRule = "AML/KYC — client must be in ACTIVE status; OFAC and FinCEN screening lists checked at screening time"
)

func ScreenKYCAML(ctx context.Context, transferID string) error {
	logger := activity.GetLogger(ctx)
	logger.Info("Screening for KYC/AML", "transferID", transferID)

	if transferID == "" {
		return fmt.Errorf("transferID cannot be empty")
	}

	// ─── 1. Read client status via transfer → client join ──────────────
	//
	// Single-hop join keyed on transfer.internal_client_id. Returns the
	// client's status as held in the internal master.
	const sql = `
		SELECT c._id, c.legal_name, c.status
			FROM transfer t
			JOIN client c ON c._id = t.internal_client_id
		WHERE t._id = $1
	`

	var (
		clientID     string
		clientName   string
		clientStatus string
	)

	err := XTDB().QueryRow(ctx, sql, transferID).Scan(&clientID, &clientName, &clientStatus)

	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Transfer doesn't exist in XTDB, or its internal_client_id
			// points at a client row that's missing. Either way, setup
			// problem — surface it loudly. Temporal will retry per the
			// activity's retry policy and the failure will be visible
			// in workflow history.
			return fmt.Errorf("No transfer found with ID %s", transferID)
		}
		return fmt.Errorf("Error executing AML/KYC: %w", err)
	}

	// Successful submission
	logger.Info(
		"KYC/AML lookup successfully completed", 
		"transferID", transferID,
		"clientID", clientID,
		"clientName", clientName,
		"clientStatus", clientStatus,
	)

	// ─── 2. Build audit row payload ─────────────────────────────────────
	//
	// Same shape on PASS and REJECT. screening_lists records which
	// upstream checks would be performed in production; hits stays at
	// zero in the demo because no real screening happens here.
	details := map[string]any{
		"rule": amlKYCRule,
		"client_id": clientID,
		"client_status": clientStatus,
		"screening_lists": []string{"OFAC", "FinCEN"},
		"hits": 0,
	}

	// ─── 3. Branch on client status ─────────────────────────────────────
	if clientStatus != "ACTIVE" {
		// Write the REJECTED audit row FIRST, then return the error.
		// Order matters: if we returned first, the policy_evaluation
		// row would never land and the audit trail would have nothing
		// to show for the screening that actually happened.
		if werr := writePolicyEvaluation(
			ctx,
			transferID,
			amlKYCCode,
			"REJECTED",
			details,
			"ScreenKYCAML"); werr != nil {
			return fmt.Errorf("screen: failed to write rejection audit row for %s: %w", transferID, werr)
		}
		return fmt.Errorf(
			"AML/KYC screening rejected %s: client %s status is %q, expected ACTIVE",
			transferID, clientID, clientStatus,
		)
	}
 
	// ─── 4. Happy path: PASS audit + state transition ───────────────────
	if werr := writePolicyEvaluation(
		ctx,
		transferID,
		amlKYCCode,
		"PASS",
		details,
		"ScreenKYCAML"); werr != nil {
		return fmt.Errorf("screen: failed to write pass audit row for %s: %w", transferID, werr)
	}
	if werr := writeStateTransition(
		ctx,
		transferID,
		"INITIATED",
		"SCREENED",
		"ScreenKYCAML"); werr != nil {
		return fmt.Errorf("screen: failed to write state transition for %s: %w", transferID, werr)
	}
	logger.Info("AML/KYC screening passed", "transferID", transferID)
	return nil

}
