// File: acats-demo/activities/settle.go
//
// SettleTransfer — third activity on the ACATS workflow's happy path.
// Records that settlement completed for the transfer.
//
// What this activity does:
//   1. Reads the transfer's asset_list from XTDB so the audit row
//      records the actual position count, not a placeholder. This is a
//      single-row, single-column read kept here despite the original
//      build sequence calling settle "no read in v1" because a fictional
//      position_count would undermine the "real, not theatrical"
//      principle we've held to in validate and screen.
//
//   2. Writes a SETTLEMENT policy_evaluation row with PASS, recording
//      position_count and settlement_method. In production this is
//      where per-CUSIP settlement records would land and where the
//      Rule 144 fork would hook in (calling the LLM stub for restricted
//      positions); for v1 a single summary row is enough.
//
//   3. Writes a SCREENED → SETTLED transition.
//
// There is no reject branch in v1. Once a workflow reaches settlement
// it has already cleared validate (FINRA 11870 name match) and screen
// (AML/KYC client status), so settle always passes. In a future
// iteration this is where a settlement-side check would live (NSCC
// delivery confirmation, position reconciliation, Rule 144 segregation),
// and this activity would gain the same audit-then-error shape that
// validate and screen already have.

package activities

import (
	"context"
	"fmt"
	"errors"

	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/activity"
)

// Settlement policy code and rule citation. Hoisted as constants from
// the start (rather than inlined as string literals in two call sites)
// so future PASS and REJECT branches can't drift apart and so every
// audit row says exactly the same thing.
const (
	settlementCode = "SETTLEMENT"
	settlementRule = "SETTLEMENT : Positions delivered in-kind via NSCC; per-position reconciliation and Rule 144 review hook in here in production."
)

func SettleTransfer(ctx context.Context, transferID string) error {
	logger := activity.GetLogger(ctx)
	logger.Info("Attempting to settle transfer", "transferID", transferID)

	// Validation logic
	if transferID == "" {
		return fmt.Errorf("transferID cannot be empty")
	}


	// ─── 1. Read asset_list to drive the audit row's position_count ─────
	//
	// One column, one row. Cheap. Makes the audit row reflect actual
	// transfer contents instead of a hard-coded placeholder.
	const sql = `SELECT asset_list FROM transfer WHERE _id = $1`

	var assets []string
	err := XTDB().QueryRow(ctx, sql, transferID).Scan(&assets)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("no transfer found with ID %s", transferID)
		}
		return fmt.Errorf("error querying asset_list for transfer %s: %w", transferID, err)
	}
	logger.Info("Settlement read asset_list", 
		"transferID", transferID,
		"positionCount", len(assets),
	)

	// ─── 2. Audit row payload ───────────────────────────────────────────
	//
	// settlement_method is stamped "in-kind" because the demo TIFs are
	// generated as in-kind transfers (per scripts/generate_tifs.py).
	// In production this would be derived from the per-asset liquidate /
	// in-kind selections on the TIF and would vary per asset; here a
	// single summary value is enough.

	details := map[string] any{
		"rule": settlementRule,
		"position_count": len(assets),
		"settlement_method": "in-kind",
	}

	// ─── 3. Happy path: PASS audit + state transition ───────────────────
	if werr := writePolicyEvaluation(
		ctx,
		transferID,
		settlementCode,
		"PASS",
		details,
		"SettleTransfer"); werr != nil {
			return fmt.Errorf("settle: failed to write pass audit row for %s: %w", transferID, werr)
		}
	
	if werr := writeStateTransition(
		ctx,
		transferID,
		"SCREENED",
		"SETTLED",		
		"SettleTransfer"); werr != nil {
		return fmt.Errorf("settle: failed to write state transition for %s: %w", transferID, werr)
	}
	
	logger.Info("Transfer settled successfully", "transferID", transferID)
	return nil
}
