// File: acats-demo/cmd/smoke/amend/main.go
//
// Smoke test for activities.AmendSettlement.
//
// Exercises the activity directly against a real XTDB instance. Same
// harness pattern as validate/screen/settle: testsuite.NewTestActivity-
// Environment() provides the activity-context plumbing the SDK requires
// without needing a real worker, workflow, or Temporal Cloud connection.
//
// Self-staging: this smoke runs SettleTransfer first to ensure the
// SETTLEMENT policy_evaluation row and SETTLED state transition exist
// before AmendSettlement runs. Settle's prerequisites (the seeded
// transfer/client rows) are met as long as xtdb/seed.sql has been
// applied. We register both activities on the test environment so
// either can be invoked through ExecuteActivity.
//
// What this smoke proves:
//
//   - AmendSettlement returns nil on both 8847 and 8848 when settle
//     output is in place.
//   - The textbook bitemporal contrast on 8847:
//       FOR SYSTEM_TIME AS OF settled_at  →  original details
//       FOR VALID_TIME  AS OF settled_at  →  corrected details
//   - The default read (no AS OF clauses) returns the corrected
//     version, which is what the Control Plane sees at runtime.
//   - AmendSettlement does NOT write a transfer_state_transition row
//     — amendments don't change workflow state.
//
// Re-runnable: re-running appends new SETTLEMENT rows (settle's _id is
// timestamp-based so each run is a fresh logical row) AND new amendment
// versions of those rows. The "most recent SETTLEMENT" reads naturally
// pick the freshest pair. Storage grows monotonically, which is fine
// for the smoke instance.
//
// Six checks:
//
//   1. 8847 setup        — SettleTransfer succeeds.
//   2. 8847 happy path   — AmendSettlement returns nil.
//   3. 8847 system-time  — SYSTEM_TIME AS OF settled_at returns the
//                          ORIGINAL details (cost_basis_total absent).
//   4. 8847 valid-time   — VALID_TIME AS OF settled_at returns the
//                          CORRECTED details (cost_basis_total present
//                          and matches the per-transfer demo value).
//   5. 8847 no state row — AmendSettlement did NOT write a transfer_
//                          state_transition row.
//   6. 8848 round-trip   — settle + amend succeed; valid-time-as-of
//                          returns the corrected details for 8848.
//
// Targeting: connects to xtdb.DefaultDSN by default. Override with
// XTDB_DSN to point at the smoke instance:
//
//     XTDB_DSN='postgres://xtdb@localhost:5433/xtdb?default_query_exec_mode=simple_protocol' \
//       go run ./cmd/smoke/amend
//
// Prerequisite: xtdb/seed.sql applied so transfer/client rows exist.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/testsuite"

	"acats-demo/activities"
	"acats-demo/xtdb"
)

const (
	transfer8847 = "ACATS-TRF-8847"
	transfer8848 = "ACATS-TRF-8848"

	// Per-transfer expected cost basis values. Must match the
	// amendmentCostBasis map in activities/amend.go. Duplicated here
	// rather than imported so the smoke fails loudly if the demo
	// values ever drift between the activity and what we assert.
	expectedCostBasis8847 = 2_387_654.32
	expectedCostBasis8848 = 889_432.17
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	dsn := os.Getenv("XTDB_DSN")
	if dsn == "" {
		dsn = xtdb.DefaultDSN
	}

	c, err := xtdb.Connect(ctx, dsn)
	if err != nil {
		log.Fatalln("connect failed:", err)
	}
	defer c.Close()
	log.Println("connected to:", dsn)

	activities.SetXTDB(c)

	ts := &testsuite.WorkflowTestSuite{}
	env := ts.NewTestActivityEnvironment()
	env.RegisterActivity(activities.SettleTransfer)
	env.RegisterActivity(activities.AmendSettlement)

	step("1. 8847 setup — SettleTransfer succeeds", func() error {
		return testSettle(env, transfer8847)
	})
	step("2. 8847 happy path — AmendSettlement returns nil", func() error {
		return testAmend(env, transfer8847)
	})
	step("3. 8847 SYSTEM_TIME AS OF settled_at — original details", func() error {
		return testSystemTimeAsOf(ctx, c, transfer8847)
	})
	step("4. 8847 VALID_TIME AS OF settled_at — corrected details", func() error {
		return testValidTimeAsOf(ctx, c, transfer8847, expectedCostBasis8847)
	})
	step("5. 8847 no AmendSettlement state transition row written", func() error {
		return testNoAmendStateTransition(ctx, c, transfer8847)
	})
	step("6. 8848 round-trip — settle + amend, corrected details visible", func() error {
		if err := testSettle(env, transfer8848); err != nil {
			return err
		}
		if err := testAmend(env, transfer8848); err != nil {
			return err
		}
		return testValidTimeAsOf(ctx, c, transfer8848, expectedCostBasis8848)
	})

	fmt.Println("\n✓ all amend smoke tests passed")
}

func step(name string, fn func() error) {
	fmt.Printf("\n── %s ───────────────────────────────────────────\n", name)
	if err := fn(); err != nil {
		log.Fatalf("FAILED %s: %v", name, err)
	}
}

// ─── 1 & 6 (settle stage). Settle pre-step ────────────────────────────────

func testSettle(env *testsuite.TestActivityEnvironment, transferID string) error {
	if _, err := env.ExecuteActivity(activities.SettleTransfer, transferID); err != nil {
		return fmt.Errorf("SettleTransfer(%s) failed: %w", transferID, err)
	}
	fmt.Printf("  SettleTransfer(%s) → nil\n", transferID)
	return nil
}

// ─── 2 & 6 (amend stage). Amend happy path ────────────────────────────────

func testAmend(env *testsuite.TestActivityEnvironment, transferID string) error {
	if _, err := env.ExecuteActivity(activities.AmendSettlement, transferID); err != nil {
		return fmt.Errorf("AmendSettlement(%s) failed: %w", transferID, err)
	}
	fmt.Printf("  AmendSettlement(%s) → nil\n", transferID)
	return nil
}

// ─── 3. FOR SYSTEM_TIME AS OF settled_at — original details ───────────────
//
// At system_time = settled_at, the amendment row v2 doesn't exist yet
// (its _system_from is "now", which is later than settled_at). Only v1
// is visible, and v1's details are what SettleTransfer wrote — no
// cost_basis_total, no amendment_reason.

func testSystemTimeAsOf(ctx context.Context, c *xtdb.Client, transferID string) error {
	settledAt, err := readSettledAt(ctx, c, transferID)
	if err != nil {
		return err
	}
	fmt.Printf("  settled_at = %s\n", settledAt.Format(time.RFC3339Nano))

	const sql = `
		SELECT details
		  FROM policy_evaluation %s
		 WHERE transfer_id = $1 AND policy_code = 'SETTLEMENT'
		 ORDER BY _system_from DESC
		 LIMIT 1`

	rows, err := c.QueryAsOfSystemTime(ctx, sql, settledAt, transferID)
	if err != nil {
		return fmt.Errorf("query system-time-as-of: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return fmt.Errorf("query system-time-as-of: %w", err)
		}
		return fmt.Errorf("no SETTLEMENT row visible at SYSTEM_TIME AS OF %s for %s",
			settledAt.Format(time.RFC3339Nano), transferID)
	}
	var detailsJSON string
	if err := rows.Scan(&detailsJSON); err != nil {
		return fmt.Errorf("scan details: %w", err)
	}

	var details map[string]any
	if err := json.Unmarshal([]byte(detailsJSON), &details); err != nil {
		return fmt.Errorf("unmarshal details: %w", err)
	}
	fmt.Printf("  details   = %v\n", details)

	if _, present := details["cost_basis_total"]; present {
		return fmt.Errorf("expected ORIGINAL details at SYSTEM_TIME AS OF settled_at, but cost_basis_total is present (got: %v)", details)
	}
	if _, present := details["amendment_reason"]; present {
		return fmt.Errorf("expected ORIGINAL details, but amendment_reason is present (got: %v)", details)
	}
	if _, present := details["position_count"]; !present {
		return fmt.Errorf("expected ORIGINAL details to include position_count (got: %v)", details)
	}
	fmt.Println("  ✓ original details — cost_basis_total absent")
	return nil
}

// ─── 4 & 6. FOR VALID_TIME AS OF settled_at — corrected details ───────────
//
// At valid_time = settled_at (read at default system_time = now), both
// v1 and v2 cover settled_at in their valid ranges. v2's _system_from
// is later than v1's, so v2 wins the "current view of the past" tie-
// break. The query returns the corrected details — cost_basis_total
// present, amendment_reason present.
//
// Cost basis comparison uses a small epsilon for safety even though
// the demo values are exact decimals — JSON round-tripping through
// float64 has been known to produce sub-cent drift on some platforms.

func testValidTimeAsOf(ctx context.Context, c *xtdb.Client, transferID string, expectedCB float64) error {
	settledAt, err := readSettledAt(ctx, c, transferID)
	if err != nil {
		return err
	}
	fmt.Printf("  settled_at = %s\n", settledAt.Format(time.RFC3339Nano))

	const sql = `
		SELECT details
		  FROM policy_evaluation %s
		 WHERE transfer_id = $1 AND policy_code = 'SETTLEMENT'
		 ORDER BY _system_from DESC
		 LIMIT 1`

	rows, err := c.QueryAsOfValidTime(ctx, sql, settledAt, transferID)
	if err != nil {
		return fmt.Errorf("query valid-time-as-of: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return fmt.Errorf("query valid-time-as-of: %w", err)
		}
		return fmt.Errorf("no SETTLEMENT row visible at VALID_TIME AS OF %s for %s",
			settledAt.Format(time.RFC3339Nano), transferID)
	}
	var detailsJSON string
	if err := rows.Scan(&detailsJSON); err != nil {
		return fmt.Errorf("scan details: %w", err)
	}

	var details map[string]any
	if err := json.Unmarshal([]byte(detailsJSON), &details); err != nil {
		return fmt.Errorf("unmarshal details: %w", err)
	}
	fmt.Printf("  details   = %v\n", details)

	cbAny, present := details["cost_basis_total"]
	if !present {
		return fmt.Errorf("expected CORRECTED details at VALID_TIME AS OF settled_at, but cost_basis_total is absent (got: %v)", details)
	}
	cb, ok := cbAny.(float64)
	if !ok {
		return fmt.Errorf("cost_basis_total is not a number: %T %v", cbAny, cbAny)
	}
	if math.Abs(cb-expectedCB) > 0.01 {
		return fmt.Errorf("cost_basis_total = %v, want %v", cb, expectedCB)
	}
	if _, present := details["amendment_reason"]; !present {
		return fmt.Errorf("expected CORRECTED details to include amendment_reason (got: %v)", details)
	}
	if _, present := details["position_count"]; !present {
		return fmt.Errorf("expected CORRECTED details to carry forward position_count (got: %v)", details)
	}
	fmt.Printf("  ✓ corrected details — cost_basis_total = %v\n", cb)
	return nil
}

// ─── 5. AmendSettlement writes no state transition ───────────────────────
//
// Amendments don't change workflow state — the transfer remains
// SETTLED. Counting transfer_state_transition rows where
// caused_by='AmendSettlement' must always return zero. If this ever
// fires, AmendSettlement has gained a side effect it shouldn't have.

func testNoAmendStateTransition(ctx context.Context, c *xtdb.Client, transferID string) error {
	const sql = `
		SELECT COUNT(*)
		  FROM transfer_state_transition
		 WHERE transfer_id = $1 AND caused_by = $2`
	var count int
	if err := c.QueryRow(ctx, sql, transferID, "AmendSettlement").Scan(&count); err != nil {
		return fmt.Errorf("count amend state transitions: %w", err)
	}
	fmt.Printf("  caused_by='AmendSettlement' row count for %s: %d\n", transferID, count)
	if count != 0 {
		return fmt.Errorf("expected 0 state transitions caused by AmendSettlement, got %d", count)
	}
	return nil
}

// ─── helper: locate settled_at via the SETTLED transition ────────────────

func readSettledAt(ctx context.Context, c *xtdb.Client, transferID string) (time.Time, error) {
	const sql = `
		SELECT _system_from
		  FROM transfer_state_transition
		 WHERE transfer_id = $1 AND new_state = 'SETTLED'
		 ORDER BY _system_from DESC
		 LIMIT 1`
	var settledAt time.Time
	if err := c.QueryRow(ctx, sql, transferID).Scan(&settledAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return time.Time{}, fmt.Errorf("no SETTLED transition for %s — settle must run first", transferID)
		}
		return time.Time{}, fmt.Errorf("read SETTLED transition: %w", err)
	}
	return settledAt, nil
}