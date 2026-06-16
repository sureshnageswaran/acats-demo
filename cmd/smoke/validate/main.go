// File: acats-demo/cmd/smoke/validate/main.go
//
// Smoke test for activities.ValidateAndSubmitTIF.
//
// Exercises the activity directly against a real XTDB instance, without
// running a Temporal worker.
//
// Activity context note: the Temporal SDK's activity.GetLogger(ctx)
// panics when called outside a real activity context — it does not fall
// back to a default logger. We can't just call the activity function
// with context.Background(). Instead we use testsuite.NewTestActivity-
// Environment(), which is Temporal's official harness for running
// activities in isolation. It provides the activity-context plumbing
// the SDK expects (logger, heartbeat, etc.) without requiring a real
// worker, workflow, or Temporal Cloud connection.
//
// Six checks:
//
//  1. 8847 happy path  — call ValidateAndSubmitTIF, expect nil error.
//  2. 8847 audit row   — most recent policy_evaluation for 8847 has
//     policy_code=FINRA_11870 and outcome=PASS.
//  3. 8847 transition  — most recent transfer_state_transition for
//     8847 has prior=PENDING and new=INITIATED.
//  4. 8848 unwind path — call ValidateAndSubmitTIF, expect a non-nil
//     error mentioning the FINRA 11870 mismatch.
//  5. 8848 audit row   — most recent policy_evaluation for 8848 has
//     policy_code=FINRA_11870 and outcome=REJECTED.
//  6. 8848 no transition — no transfer_state_transition rows exist
//     for 8848 at all (validation rejected; the
//     saga compensation in the workflow writes
//     VOIDED — but this smoke runs the activity
//     in isolation, so no rows should appear).
//
// Re-runnable: each run appends new audit rows. Checks 2/3/5 read the
// most recent row by _system_from, so accumulation across runs is fine.
// Check 6 is fragile against the demo instance because any prior
// workflow run will have left a VOIDED row — which is exactly why we
// run smokes against a dedicated XTDB instance.
//
// Targeting:
//
//	By default this connects to xtdb.DefaultDSN (the demo instance on
//	:5432). Override with the XTDB_DSN env var to point at the smoke
//	instance:
//
//	  XTDB_DSN='postgres://xtdb@localhost:5433/xtdb?default_query_exec_mode=simple_protocol' \
//	    go run ./cmd/smoke/validate
//
// Prerequisite: xtdb/seed.sql has been applied to the target instance
// so transfer / client / external_identity rows exist.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/testsuite"

	"acats-demo/activities"
	"acats-demo/xtdb"
)

const (
	transferOK       = "ACATS-TRF-8847"
	transferMismatch = "ACATS-TRF-8848"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Allow override of the connection target so this smoke can run
	// against a dedicated XTDB container without polluting the demo
	// instance. Empty env var falls back to the demo default.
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

	// Install the XTDB client where the activities package can find it.
	// In production the worker does this at startup; here we do it
	// before any activity runs.
	activities.SetXTDB(c)

	// Build a Temporal test-activity environment. RegisterActivity must
	// happen before ExecuteActivity. We register once at startup; the
	// env is reused across all activity calls in this smoke.
	ts := &testsuite.WorkflowTestSuite{}
	env := ts.NewTestActivityEnvironment()
	env.RegisterActivity(activities.ValidateAndSubmitTIF)

	step("1. 8847 happy path — activity returns nil", func() error {
		return testHappyPath(env)
	})
	step("2. 8847 audit row — FINRA_11870 / PASS", func() error {
		return testAuditRow(ctx, c, transferOK, "PASS")
	})
	step("3. 8847 transition — PENDING → INITIATED", func() error {
		return testStateTransition(ctx, c, transferOK, "PENDING", "INITIATED")
	})
	step("4. 8848 unwind path — activity returns mismatch error", func() error {
		return testMismatchPath(env)
	})
	step("5. 8848 audit row — FINRA_11870 / REJECTED", func() error {
		return testAuditRow(ctx, c, transferMismatch, "REJECTED")
	})
	step("6. 8848 no state transition written by activity", func() error {
		return testNoStateTransition(ctx, c, transferMismatch)
	})

	fmt.Println("\n✓ all validate smoke tests passed")
}

func step(name string, fn func() error) {
	fmt.Printf("\n── %s ───────────────────────────────────────────\n", name)
	if err := fn(); err != nil {
		log.Fatalf("FAILED %s: %v", name, err)
	}
}

// ─── 1. Happy path ────────────────────────────────────────────────────────

// testHappyPath runs the activity through the testsuite environment.
// ExecuteActivity returns (encoded_value, error); we ignore the encoded
// value since ValidateAndSubmitTIF returns only an error.
func testHappyPath(env *testsuite.TestActivityEnvironment) error {
	if _, err := env.ExecuteActivity(activities.ValidateAndSubmitTIF, transferOK); err != nil {
		return fmt.Errorf("expected nil error, got: %w", err)
	}
	fmt.Printf("  ValidateAndSubmitTIF(%s) → nil\n", transferOK)
	return nil
}

// ─── 2 & 5. Audit row check ───────────────────────────────────────────────

// testAuditRow reads the most recent policy_evaluation row for
// transferID (by _system_from) and confirms its policy_code and outcome.
//
// Reading the latest row makes the test idempotent across re-runs: each
// run appends a fresh audit row, the test checks the freshest one.
func testAuditRow(ctx context.Context, c *xtdb.Client, transferID, expectedOutcome string) error {
	const sql = `
		SELECT policy_code, outcome, evaluated_by
		  FROM policy_evaluation
		 WHERE transfer_id = $1
		 ORDER BY _system_from DESC
		 LIMIT 1`

	var policyCode, outcome, evaluatedBy string
	err := c.QueryRow(ctx, sql, transferID).Scan(&policyCode, &outcome, &evaluatedBy)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("no policy_evaluation row found for %s", transferID)
		}
		return fmt.Errorf("read policy_evaluation: %w", err)
	}
	fmt.Printf("  latest: transfer=%s policy=%s outcome=%s evaluated_by=%s\n",
		transferID, policyCode, outcome, evaluatedBy)

	if policyCode != "FINRA_11870" {
		return fmt.Errorf("policy_code = %q, want FINRA_11870", policyCode)
	}
	if outcome != expectedOutcome {
		return fmt.Errorf("outcome = %q, want %q", outcome, expectedOutcome)
	}
	if evaluatedBy != "ValidateAndSubmitTIF" {
		return fmt.Errorf("evaluated_by = %q, want ValidateAndSubmitTIF", evaluatedBy)
	}
	return nil
}

// ─── 3. State transition check (happy path) ───────────────────────────────

func testStateTransition(ctx context.Context, c *xtdb.Client, transferID, wantPrior, wantNew string) error {
	const sql = `
		SELECT prior_state, new_state, caused_by
		  FROM transfer_state_transition
		 WHERE transfer_id = $1
		 ORDER BY _system_from DESC
		 LIMIT 1`

	var prior, next, causedBy string
	err := c.QueryRow(ctx, sql, transferID).Scan(&prior, &next, &causedBy)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("no transfer_state_transition row found for %s", transferID)
		}
		return fmt.Errorf("read transfer_state_transition: %w", err)
	}
	fmt.Printf("  latest: transfer=%s %s → %s caused_by=%s\n",
		transferID, prior, next, causedBy)

	if prior != wantPrior || next != wantNew {
		return fmt.Errorf("transition = %s→%s, want %s→%s", prior, next, wantPrior, wantNew)
	}
	if causedBy != "ValidateAndSubmitTIF" {
		return fmt.Errorf("caused_by = %q, want ValidateAndSubmitTIF", causedBy)
	}
	return nil
}

// ─── 4. Mismatch path ─────────────────────────────────────────────────────

// testMismatchPath expects the activity to return a non-nil error whose
// message includes the FINRA 11870 phrase. The testsuite wraps activity
// errors in *temporal.ActivityError, but the wrapped Error() output
// includes the original message string, so substring match still works.
func testMismatchPath(env *testsuite.TestActivityEnvironment) error {
	_, err := env.ExecuteActivity(activities.ValidateAndSubmitTIF, transferMismatch)
	if err == nil {
		return fmt.Errorf("expected error for %s, got nil", transferMismatch)
	}
	if !strings.Contains(err.Error(), "FINRA 11870 name mismatch") {
		return fmt.Errorf("error message %q does not contain expected mismatch phrase", err.Error())
	}
	fmt.Printf("  ValidateAndSubmitTIF(%s) → %v\n", transferMismatch, err)
	return nil
}

// ─── 6. No state transition for 8848 ──────────────────────────────────────

// On the reject path, ValidateAndSubmitTIF must NOT write a state
// transition — the saga compensation (in the workflow, not here) writes
// PENDING → VOIDED. Running this smoke against a fresh smoke-instance
// XTDB therefore should find zero state-transition rows for 8848.
//
// If the table doesn't exist yet (no successful run has materialized
// it), the query will fail — we treat that as zero rows, which is what
// we wanted to assert anyway.
func testNoStateTransition(ctx context.Context, c *xtdb.Client, transferID string) error {
	const sql = `
		SELECT COUNT(*)
		  FROM transfer_state_transition
		 WHERE transfer_id = $1`

	var count int
	if err := c.QueryRow(ctx, sql, transferID).Scan(&count); err != nil {
		fmt.Printf("  transfer_state_transition table not materialized yet — treating as zero rows\n")
		return nil
	}
	fmt.Printf("  transfer_state_transition rows for %s: %d\n", transferID, count)
	if count != 0 {
		return fmt.Errorf("expected 0 state-transition rows for %s (workflow saga writes VOIDED, not the activity); found %d", transferID, count)
	}
	return nil
}
