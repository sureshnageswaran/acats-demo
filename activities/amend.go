// File: acats-demo/activities/amend.go
//
// AmendSettlement — fourth (and final) activity on the ACATS workflow's
// happy path. Records a backdated correction to the SETTLEMENT
// policy_evaluation row, producing the textbook bitemporal example
// the Control Plane's 8847 hero panel renders:
//
//   FOR SYSTEM_TIME AS OF <settled_at>  →  original audit row
//   FOR VALID_TIME  AS OF <settled_at>  →  corrected audit row
//
// What this activity does:
//
//   1. Reads the most recent SETTLED transition's _system_from from
//      transfer_state_transition. This is the wall-clock moment the
//      transfer settled, and the valid-time we want to backdate the
//      correction to.
//
//   2. Reads the existing SETTLEMENT policy_evaluation row for this
//      transfer — both to capture its _id (so the amendment writes a
//      new VERSION of the SAME row in XTDB rather than creating a new
//      logical row) and to carry forward its details (so the corrected
//      version is a strict superset, not a partial overwrite).
//
//   3. Builds a corrected details payload that adds cost_basis_total —
//      a field that, in production, is often unknown at the moment of
//      settlement and reconciled in the hours/days afterward as the
//      delivering firm's tax lots normalize.
//
//   4. Inserts a new version of the SETTLEMENT policy_evaluation row
//      with the SAME _id, the corrected details, and an explicit
//      _valid_from set to settled_at. _system_from defaults to "now"
//      because we don't pass it.
//
// XTDB write semantics produce two distinct lenses on the same _id:
//
//   - SYSTEM_TIME AS OF settled_at:
//       Only the original v1 is visible — v2's _system_from is "now",
//       which is later than settled_at, so v2 doesn't exist from that
//       lens. The query returns the row with details as written by
//       SettleTransfer.
//
//   - VALID_TIME AS OF settled_at:
//       Both v1 and v2's valid range covers settled_at, but v2's
//       _system_from is later, so v2 wins as the "current" view of the
//       past. The query returns the corrected row with cost_basis_total
//       included.
//
// No state transition is written — amendments don't change workflow
// state. The transfer remains SETTLED.
//
// Failure mode:
//
//   This activity returns errors normally; Temporal's default retry
//   policy will retry transient XTDB issues. The workflow does NOT
//   compensate on amend failure — settlement happened, the transfer
//   IS settled, the audit record reflects that. Amendment failure is
//   a degraded outcome (audit row not amended) rather than a saga
//   trigger. The workflow logs and continues.
//
// Why "amend cost basis" specifically:
//
//   Cost basis at the moment of settlement is often a placeholder —
//   the delivering firm's records are normalized post-trade and the
//   final basis lands hours later. Amending the audit record to
//   reflect the resolved value is exactly the kind of post-settlement
//   reconciliation regulators expect to see in a bitemporal audit
//   trail. The fact pattern is real; the specific dollar values are
//   demo-stable and tuned against the notional figures shown on each
//   front desk TIF.

package activities
 
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
 
	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/activity"
)

// Per-transfer demo cost basis values. Hand-tuned against the notional
// figures printed on the front desk TIFs ($2.4M for 8847, $890K for
// 8848). These are deliberately specific decimals — round numbers
// would read as fake on stage; real reconciled cost basis lands at the
// cent level.
//
// Stable across runs by design: re-running the workflow against the
// demo instance produces the same amended row content, so rehearsal
// and the live run look identical to the audience.
var amendmentCostBasis = map[string]float64{
	"ACATS-TRF-8847": 2_387_654.32, // notional shown on TIF: $2.4M
	"ACATS-TRF-8848":   889_432.17, // notional shown on TIF: $890K
}
 
func AmendSettlement(ctx context.Context, transferID string) error {
	logger := activity.GetLogger(ctx)
	logger.Info("Amending settlement audit row", "transferID", transferID)
 
	if transferID == "" {
		return fmt.Errorf("transferID cannot be empty")
	}
 
	// ─── 1. Read settled_at — the wall-clock moment we backdate to ──────
	//
	// Most recent SETTLED transition by _system_from. The amendment
	// uses this timestamp as its _valid_from, which produces the
	// bitemporal contrast the Control Plane's 8847 hero panel reads.
	const settledSQL = `
		SELECT _system_from
		  FROM transfer_state_transition
		 WHERE transfer_id = $1 AND new_state = 'SETTLED'
		 ORDER BY _system_from DESC
		 LIMIT 1
	`
	var settledAt time.Time
	if err := XTDB().QueryRow(ctx, settledSQL, transferID).Scan(&settledAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("amend: no SETTLED transition for %s — settle must run before amend", transferID)
		}
		return fmt.Errorf("amend: read SETTLED transition for %s: %w", transferID, err)
	}
	logger.Info("amend: settled_at located",
		"transferID", transferID,
		"settledAt", settledAt.Format(time.RFC3339Nano),
	)
 
	// ─── 2. Read existing SETTLEMENT policy_evaluation row ──────────────
	//
	// We need the row's _id (so the amendment writes a new VERSION of
	// the same logical row in XTDB rather than creating a new row) and
	// its details payload (so the corrected version is a strict
	// superset, not a partial overwrite). Filter by policy_code so the
	// query is robust against AML_KYC and FINRA_11870 rows for the same
	// transfer sitting in the same table.
	const existingSQL = `
		SELECT _id, details
		  FROM policy_evaluation
		 WHERE transfer_id = $1 AND policy_code = 'SETTLEMENT'
		 ORDER BY _system_from DESC
		 LIMIT 1
	`
	var existingID, existingDetailsJSON string
	if err := XTDB().QueryRow(ctx, existingSQL, transferID).Scan(&existingID, &existingDetailsJSON); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("amend: no SETTLEMENT policy_evaluation for %s — settle must run before amend", transferID)
		}
		return fmt.Errorf("amend: read SETTLEMENT policy_evaluation for %s: %w", transferID, err)
	}
 
	var existingDetails map[string]any
	if err := json.Unmarshal([]byte(existingDetailsJSON), &existingDetails); err != nil {
		return fmt.Errorf("amend: unmarshal existing details for %s: %w", transferID, err)
	}
	logger.Info("amend: existing settlement row located",
		"transferID", transferID,
		"rowID", existingID,
	)
 
	// ─── 3. Build corrected details — strict superset of original ───────
	//
	// Carry every field forward, then add cost_basis_total and
	// amendment_reason. The Control Plane's 8847 hero diff renders
	// this side-by-side: original has rule / position_count /
	// settlement_method; corrected has all three plus the two new
	// fields. Visually loud, audit-pure.
	corrected := make(map[string]any, len(existingDetails)+2)
	for k, v := range existingDetails {
		corrected[k] = v
	}
	cb, ok := amendmentCostBasis[transferID]
	if !ok {
		// Fallback for any future transfer not wired into the cost
		// basis map. Surface a clearly synthetic value so a missing
		// entry doesn't silently fall back to zero on stage.
		cb = 1_000_000.00
	}
	corrected["cost_basis_total"] = cb
	corrected["amendment_reason"] = "post-trade cost basis reconciliation"
 
	// ─── 4. Write the amendment ─────────────────────────────────────────
	//
	// Same _id as the original row. _valid_from set to settledAt;
	// _system_from defaults to "now" because we don't pass it. XTDB
	// then has two versions of the same _id with overlapping valid
	// ranges and distinct system ranges — the textbook bitemporal
	// amendment.
	correctedJSON, err := json.Marshal(corrected)
	if err != nil {
		return fmt.Errorf("amend: marshal corrected details for %s: %w", transferID, err)
	}
	row := map[string]any{
		"_id":          existingID,
		"transfer_id":  transferID,
		"policy_code":  "SETTLEMENT",
		"outcome":      "PASS",
		"details":      string(correctedJSON),
		"evaluated_by": "AmendSettlement",
		"_valid_from":  settledAt,
	}
	if err := XTDB().Insert(ctx, "policy_evaluation", row); err != nil {
		return fmt.Errorf("amend: write corrected SETTLEMENT row for %s: %w", transferID, err)
	}
 
	logger.Info("Settlement amended",
		"transferID", transferID,
		"rowID", existingID,
		"validFrom", settledAt.Format(time.RFC3339Nano),
		"costBasisTotal", cb,
	)
	return nil
}