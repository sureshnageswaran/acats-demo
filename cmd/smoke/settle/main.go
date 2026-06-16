// File: acats-demo/cmd/smoke/settle/main.go
//
// Smoke test for activities.SettleTransfer.
//
// Exercises the activity directly against a real XTDB instance. Same
// harness pattern as the validate and screen smokes:
// testsuite.NewTestActivityEnvironment() provides the activity-context
// plumbing the SDK requires without needing a real worker, workflow, or
// Temporal Cloud connection.
//
// SettleTransfer has no reject branch in v1 — once a workflow reaches
// settlement it has already cleared validate and screen, so settle
// always passes. We exercise both 8847 and 8848 to confirm the activity
// isn't accidentally transfer-specific. In the actual workflow, settle
// never runs on 8848 because validate rejects it first — but as a unit
// of code, settle should be correct on both.
//
// Five checks:
//
//   1. 8847 happy path  — call SettleTransfer, expect nil error.
//   2. 8847 audit row   — most recent SETTLEMENT policy_evaluation for
//                         8847 has outcome=PASS.
//   3. 8847 transition  — most recent SettleTransfer state transition
//                         for 8847 is SCREENED → SETTLED.
//   4. 8848 happy path  — call SettleTransfer, expect nil error.
//   5. 8848 audit row   — most recent SETTLEMENT policy_evaluation for
//                         8848 has outcome=PASS.
//
// Audit-row and transition queries filter by policy_code and caused_by
// respectively, not just transfer_id, so the queries are robust to
// validate / screen rows from earlier runs sitting in the same tables.
//
// Targeting: connects to xtdb.DefaultDSN by default. Override with the
// XTDB_DSN env var to point at the smoke instance:
//
//     XTDB_DSN='postgres://xtdb@localhost:5433/xtdb?default_query_exec_mode=simple_protocol' \
//       go run ./cmd/smoke/settle
//
// Prerequisite: xtdb/seed.sql applied so transfer rows exist — settle
// reads transfer.asset_list to compute position_count.

package main

import (
	"context"
	"errors"
	"fmt"
	"log"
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
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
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

	step("1. 8847 happy path — activity returns nil", func() error {
		return testHappyPath(env, transfer8847)
	})
	step("2. 8847 audit row — SETTLEMENT / PASS", func() error {
		return testAuditRow(ctx, c, transfer8847)
	})
	step("3. 8847 transition — SCREENED → SETTLED", func() error {
		return testStateTransition(ctx, c, transfer8847)
	})
	step("4. 8848 happy path — activity returns nil", func() error {
		return testHappyPath(env, transfer8848)
	})
	step("5. 8848 audit row — SETTLEMENT / PASS", func() error {
		return testAuditRow(ctx, c, transfer8848)
	})

	fmt.Println("\n✓ all settle smoke tests passed")
}

func step(name string, fn func() error) {
	fmt.Printf("\n── %s ───────────────────────────────────────────\n", name)
	if err := fn(); err != nil {
		log.Fatalf("FAILED %s: %v", name, err)
	}
}

// ─── 1 & 4. Happy path ────────────────────────────────────────────────────

func testHappyPath(env *testsuite.TestActivityEnvironment, transferID string) error {
	if _, err := env.ExecuteActivity(activities.SettleTransfer, transferID); err != nil {
		return fmt.Errorf("expected nil error for %s, got: %w", transferID, err)
	}
	fmt.Printf("  SettleTransfer(%s) → nil\n", transferID)
	return nil
}

// ─── 2 & 5. Audit row check ───────────────────────────────────────────────

func testAuditRow(ctx context.Context, c *xtdb.Client, transferID string) error {
	const sql = `
		SELECT policy_code, outcome, evaluated_by
		  FROM policy_evaluation
		 WHERE transfer_id = $1
		   AND policy_code = $2
		 ORDER BY _system_from DESC
		 LIMIT 1`

	var policyCode, outcome, evaluatedBy string
	err := c.QueryRow(ctx, sql, transferID, "SETTLEMENT").Scan(&policyCode, &outcome, &evaluatedBy)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("no SETTLEMENT policy_evaluation row found for %s", transferID)
		}
		return fmt.Errorf("read policy_evaluation: %w", err)
	}
	fmt.Printf("  latest: transfer=%s policy=%s outcome=%s evaluated_by=%s\n",
		transferID, policyCode, outcome, evaluatedBy)

	if policyCode != "SETTLEMENT" {
		return fmt.Errorf("policy_code = %q, want SETTLEMENT", policyCode)
	}
	if outcome != "PASS" {
		return fmt.Errorf("outcome = %q, want PASS", outcome)
	}
	if evaluatedBy != "SettleTransfer" {
		return fmt.Errorf("evaluated_by = %q, want SettleTransfer", evaluatedBy)
	}
	return nil
}

// ─── 3. State transition check ────────────────────────────────────────────

func testStateTransition(ctx context.Context, c *xtdb.Client, transferID string) error {
	const sql = `
		SELECT prior_state, new_state, caused_by
		  FROM transfer_state_transition
		 WHERE transfer_id = $1
		   AND caused_by = $2
		 ORDER BY _system_from DESC
		 LIMIT 1`

	var prior, next, causedBy string
	err := c.QueryRow(ctx, sql, transferID, "SettleTransfer").Scan(&prior, &next, &causedBy)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("no SettleTransfer state-transition row found for %s", transferID)
		}
		return fmt.Errorf("read transfer_state_transition: %w", err)
	}
	fmt.Printf("  latest: transfer=%s %s → %s caused_by=%s\n",
		transferID, prior, next, causedBy)

	if prior != "SCREENED" || next != "SETTLED" {
		return fmt.Errorf("transition = %s→%s, want SCREENED→SETTLED", prior, next)
	}
	return nil
}