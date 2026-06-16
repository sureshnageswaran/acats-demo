// File: acats-demo/activities/validate.go
//
// ValidateAndSubmitTIF — first activity on the ACATS workflow's happy
// path, and the gate that catches the FINRA 11870 name mismatch driving
// the 8848 saga unwind.
//
// What this activity does:
//   1. Runs the canonical name-match join against XTDB:
//        transfer ⋈ client ⋈ external_identity
//      keyed on the transfer's internal_client_id and delivering_firm_id.
//      The join projects our internal legal_name, the delivering firm's
//      external_name, and a CASE-WHEN that flags MISMATCH vs OK.
//
//   2. Writes a policy_evaluation row for the FINRA 11870 check —
//      always, both on PASS and on REJECTED. This is the audit row the
//      Control Plane reads to render the Peterson/Pedersohn diff in the
//      8848 hero. It MUST land before any error return, otherwise the
//      saga unwind story has no row to point at.
//
//   3. On OK, writes a PENDING → INITIATED transition and returns nil.
//      The workflow advances to ScreenKYCAML.
//
//   4. On MISMATCH, returns an error. We deliberately do NOT write a
//      state transition on the reject path — the saga compensation
//      writes PENDING → VOIDED directly, keeping state-transition
//      history clean (no spurious INITIATED row that gets immediately
//      compensated).
//
// The activity intentionally takes only transferID as input — the
// transfer row already exists in XTDB in PENDING (placed there by
// seed.sql, representing NSCC's morning handoff), and everything
// validation needs is reachable from t._id via foreign keys. Keeping
// payloads out of Temporal event history also keeps the Control Plane
// feed readable on stage.

package activities

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
)

// FINRA 11870 Rule is the citation string written into every
// policy evaluation row produced by this activity. Pinned
// in code so audit trail says exactly same thing each run.

const (
	finra11870Code = "FINRA_11870"
	finra11870Rule = "FINRA 11870 : Exact name match required between delivering firm records and receiving firm records"
)

func ValidateAndSubmitTIF(ctx context.Context, transferID string) error {
	logger := activity.GetLogger(ctx)
	logger.Info("Validating and submitting TIF", "transferID", transferID)

	// Simulate validation logic
	if transferID == "" {
		return fmt.Errorf("transferID cannot be empty")
	}

	// ─── 1. Canonical FINRA 11870 join ──────────────────────────────────
	//
	// Walks transfer → client → external_identity. The external_identity
	// row is the one matching BOTH the transfer's internal_client_id AND
	// its delivering_firm_id — i.e. "how does the delivering firm know
	// this client?" That's where Fidelity's "David Pedersohn" lives for
	// 8848, and where Schwab's "Margaret Chen" lives for 8847.
	//
	// tax_id_match is captured separately so the audit row can record
	// that we're talking about the same person (same SSN) even when the
	// names disagree. Useful context for the Control Plane's diff panel
	// and for anyone reviewing the audit trail later.

	const sql = `
		SELECT
			C.legal_name     AS our_name,
			ei.external_name AS delivering_firm_name,
			(c.tax_id = ei.external_tax_id) AS tax_id_match,
			CASE WHEN  c.legal_name = ei.external_name THEN 'OK' ELSE 'MISMATCH' END AS validation
		FROM transfer t
		JOIN client c             ON c._id = t.internal_client_id
		JOIN external_identity ei ON ei.internal_client_id = t.internal_client_id
		                         AND ei.external_firm_id   = t.delivering_firm_id
		WHERE t._id = $1
	`
	var (
		ourName            string
		deliveringFirmName string
		taxIDMatch         bool
		validation         string
	)

	err := XTDB().QueryRow(ctx, sql, transferID).Scan(
		&ourName,
		&deliveringFirmName,
		&taxIDMatch,
		&validation,
	)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Transfer doesn't exist in XTDB, or external_identity is
			// missing for the delivering firm. Either way it's a setup
			// error — the seed should have produced a row. Surface it
			// loudly; Temporal will retry per the activity's retry
			// policy and the failure will be visible in workflow history.
			return fmt.Errorf("no transfer found with ID %s", transferID)
		}
		return fmt.Errorf("error executing validation query: %w", err)
	}

	logger.Info("FINRA 11870 JOIN completed",
		"transferID", transferID,
		"ourName", ourName,
		"deliveringFirmName", deliveringFirmName,
		"taxIDMatch", taxIDMatch,
		"validation", validation,
	)

	// ─── 2. Audit row — written for both outcomes ───────────────────────
	//
	// Build the details map once. Both branches use the same shape so
	// the Control Plane's diff renderer doesn't have to special-case
	// PASS vs REJECTED — it reads the same fields off either row.

	details := map[string]any{
		"rule":                 finra11870Rule,
		"our_name":             ourName,
		"delivering_firm_name": deliveringFirmName,
		"tax_id_match":         taxIDMatch,
	}

	if validation == "MISMATCH" {
		// Write the REJECTED audit row FIRST, then return the error.
		// Order matters: if we returned first, the policy_evaluation
		// row would never land and the demo's hero panel would have
		// nothing to render.
		if werr := writePolicyEvaluation(
			ctx,
			transferID,
			"FINRA_11870",
			"REJECTED",
			details,
			"ValidateAndSubmitTIF"); werr != nil {
			return fmt.Errorf("validate: failed to write rejection audit row for %s: %w", transferID, werr)
		}
		
		return temporal.NewNonRetryableApplicationError(
    		fmt.Sprintf(
       		"FINRA 11870 name mismatch on %s: our records show %q, delivering firm has %q",
        	transferID, ourName, deliveringFirmName,
    	),
    	"FINRA_11870_MISMATCH",
    	nil,
		)		
	}
	// ─── 3. Happy path: PASS audit + state transition ───────────────────
	if werr := writePolicyEvaluation(
		ctx,
		transferID,
		"FINRA_11870",
		"PASS",
		details,
		"ValidateAndSubmitTIF"); werr != nil {
		return fmt.Errorf("validate: failed to write pass audit row for %s: %w", transferID, werr)
	}
	if werr := writeStateTransition(
		ctx,
		transferID,
		"PENDING",
		"INITIATED",
		"ValidateAndSubmitTIF"); werr != nil {
		return fmt.Errorf("validate: failed to write state transition for %s: %w", transferID, werr)
	}
	logger.Info("TIF validated and submitted successfully", "transferID", transferID)
	return nil

}
