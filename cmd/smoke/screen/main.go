// File: acats-demo/cmd/smoke/screen/main.go
//
// Smoke test for activities.ScreenKYCAML.
//
// Exercises the activity directly against a real XTDB instance, without
// running a Temporal worker. Same harness pattern as the validate smoke:
// testsuite.NewTestActivityEnvironment() provides the activity-context
// plumbing the SDK requires (logger, heartbeat, etc.) without needing a
// real worker, workflow, or Temporal Cloud connection.
//
// In the demo seed, both clients (CLI-000142 Margaret Chen and
// CLI-000143 David Peterson) have status = "ACTIVE", so ScreenKYCAML
// passes on both 8847 and 8848. Note that in the actual workflow,
// screen never runs on 8848 because validate rejects it first — but as
// a unit of code, screen is correct on both, and asserting that both
// pass confirms the activity isn't accidentally short-circuiting on
// something transfer-specific.
//
// The reject path (client.status != "ACTIVE") is not exercised here
// because the seed has no such client. Adding a non-ACTIVE client to
// xtdb/seed.sql would let us cover that branch — for now the activity's
// reject branch is structural, not tested.
//
// Five checks:
//
//   1. 8847 happy path  — call ScreenKYCAML, expect nil error.
//   2. 8847 audit row   — most recent AML_KYC policy_evaluation for
//                         8847 has outcome=PASS.
//   3. 8847 transition  — most recent ScreenKYCAML state transition
//                         for 8847 is INITIATED → SCREENED.
//   4. 8848 happy path  — call ScreenKYCAML, expect nil error
//                         (Peterson is also ACTIVE in the seed).
//   5. 8848 audit row   — most recent AML_KYC policy_evaluation for
//                         8848 has outcome=PASS.
//
// Robustness note: the audit-row and transition queries filter not just
// by transfer_id but by policy_code (or caused_by) so they're robust to
// other activities having written rows for the same transfer in any
// order. Validate's smoke filters on transfer_id only, which works
// because each smoke writes its row immediately before reading; this
// smoke tightens that contract a little.
//
// Targeting:
//
//   By default this connects to xtdb.DefaultDSN (the demo instance on
//   :5432). Override with the XTDB_DSN env var to point at the smoke
//   instance:
//
//     XTDB_DSN='postgres://xtdb@localhost:5433/xtdb?default_query_exec_mode=simple_protocol' \
//       go run ./cmd/smoke/screen
//
// Prerequisite: xtdb/seed.sql has been applied to the target instance
// so transfer / client rows exist.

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
	env.RegisterActivity(activities.ScreenKYCAML)

	step("1. 8847 happy path — activity returns nil", func() error {
		return testHappyPath(env, transfer8847)
	})
	step("2. 8847 audit row — AML_KYC / PASS", func() error {
		return testAuditRow(ctx, c, transfer8847)
	})
	step("3. 8847 transition — INITIATED → SCREENED", func() error {
		return testStateTransition(ctx, c, transfer8847)
	})
	step("4. 8848 happy path — activity returns nil (Peterson is ACTIVE)", func() error {
		return testHappyPath(env, transfer8848)
	})
	step("5. 8848 audit row — AML_KYC / PASS", func() error {
		return testAuditRow(ctx, c, transfer8848)
	})

	fmt.Println("\n✓ all screen smoke tests passed")
}

func step(name string, fn func() error) {
	fmt.Printf("\n── %s ───────────────────────────────────────────\n", name)
	if err := fn(); err != nil {
		log.Fatalf("FAILED %s: %v", name, err)
	}
}

// ─── 1 & 4. Happy path ────────────────────────────────────────────────────

// testHappyPath runs the activity through the testsuite environment.
// ExecuteActivity returns (encoded_value, error); we ignore the encoded
// value since ScreenKYCAML returns only an error.
func testHappyPath(env *testsuite.TestActivityEnvironment, transferID string) error {
	if _, err := env.ExecuteActivity(activities.ScreenKYCAML, transferID); err != nil {
		return fmt.Errorf("expected nil error for %s, got: %w", transferID, err)
	}
	fmt.Printf("  ScreenKYCAML(%s) → nil\n", transferID)
	return nil
}

// ─── 2 & 5. Audit row check ───────────────────────────────────────────────

// testAuditRow reads the most recent AML_KYC policy_evaluation row for
// transferID (by _system_from) and confirms its outcome is PASS.
//
// Filtering on policy_code makes this query robust to other activities
// (validate, settle) having written rows for the same transfer in any
// order — we always find the most recent row from THIS activity.
func testAuditRow(ctx context.Context, c *xtdb.Client, transferID string) error {
	const sql = `
		SELECT policy_code, outcome, evaluated_by
		  FROM policy_evaluation
		 WHERE transfer_id = $1
		   AND policy_code = $2
		 ORDER BY _system_from DESC
		 LIMIT 1`

	var policyCode, outcome, evaluatedBy string
	err := c.QueryRow(ctx, sql, transferID, "AML_KYC").Scan(&policyCode, &outcome, &evaluatedBy)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("no AML_KYC policy_evaluation row found for %s", transferID)
		}
		return fmt.Errorf("read policy_evaluation: %w", err)
	}
	fmt.Printf("  latest: transfer=%s policy=%s outcome=%s evaluated_by=%s\n",
		transferID, policyCode, outcome, evaluatedBy)

	if policyCode != "AML_KYC" {
		return fmt.Errorf("policy_code = %q, want AML_KYC", policyCode)
	}
	if outcome != "PASS" {
		return fmt.Errorf("outcome = %q, want PASS", outcome)
	}
	if evaluatedBy != "ScreenKYCAML" {
		return fmt.Errorf("evaluated_by = %q, want ScreenKYCAML", evaluatedBy)
	}
	return nil
}

// ─── 3. State transition check ────────────────────────────────────────────

// testStateTransition reads the most recent ScreenKYCAML-caused state
// transition for transferID and confirms it's INITIATED → SCREENED.
//
// Filtering on caused_by makes this independent of validate's
// PENDING → INITIATED transitions appearing in the same table.
func testStateTransition(ctx context.Context, c *xtdb.Client, transferID string) error {
	const sql = `
		SELECT prior_state, new_state, caused_by
		  FROM transfer_state_transition
		 WHERE transfer_id = $1
		   AND caused_by = $2
		 ORDER BY _system_from DESC
		 LIMIT 1`

	var prior, next, causedBy string
	err := c.QueryRow(ctx, sql, transferID, "ScreenKYCAML").Scan(&prior, &next, &causedBy)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("no ScreenKYCAML state-transition row found for %s", transferID)
		}
		return fmt.Errorf("read transfer_state_transition: %w", err)
	}
	fmt.Printf("  latest: transfer=%s %s → %s caused_by=%s\n",
		transferID, prior, next, causedBy)

	if prior != "INITIATED" || next != "SCREENED" {
		return fmt.Errorf("transition = %s→%s, want INITIATED→SCREENED", prior, next)
	}
	return nil
}