// File: acats-demo/cmd/smoke/write_transfer_state/main.go
//
// Smoke test for activities.WriteTransferState.
//
// WriteTransferState is the workflow-side wrapper that lets the saga
// compensation (and, in Step 3, the amendment activity) write XTDB
// state transitions through Temporal. The body delegates to the
// writeStateTransition helper that validate/screen/settle already use
// directly.
//
// This smoke pre-tests the exact call site the workflow saga will make:
// transfer=8848, PENDING → VOIDED, causedBy="workflow-compensation".
// When the workflow conversion lands in step 2, this row shape is
// already proven.
//
// We do NOT use 8847 here. 8847 is reserved for happy-path workflow
// runs that walk through PENDING → INITIATED → SCREENED → SETTLED;
// writing a stray VOIDED row against 8847 would pollute that flow's
// state-transition history. 8848 is already the unwind transfer in
// the demo — its terminal state IS VOIDED — so a smoke that writes
// VOIDED against it is consistent with how the workflow will treat it.
//
// Five checks:
//
//   1. Empty transferID → error.
//   2. Empty prior      → error.
//   3. Empty causedBy   → error.
//   4. 8848 happy path  → nil error, row lands in XTDB.
//   5. 8848 row read    → most recent workflow-compensation row for
//                         8848 is PENDING → VOIDED, causedBy matches.
//
// Targeting: connects to xtdb.DefaultDSN by default. Override with the
// XTDB_DSN env var to point at the smoke instance:
//
//     XTDB_DSN='postgres://xtdb@localhost:5433/xtdb?default_query_exec_mode=simple_protocol' \
//       go run ./cmd/smoke/write_transfer_state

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
	transfer8848 = "ACATS-TRF-8848"
	causedBy     = "workflow-compensation"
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
	env.RegisterActivity(activities.WriteTransferState)

	step("1. empty transferID → error", func() error {
		return testGuard(env, "", "PENDING", "VOIDED", causedBy)
	})
	step("2. empty prior → error", func() error {
		return testGuard(env, transfer8848, "", "VOIDED", causedBy)
	})
	step("3. empty causedBy → error", func() error {
		return testGuard(env, transfer8848, "PENDING", "VOIDED", "")
	})
	step("4. 8848 happy path — write PENDING → VOIDED", func() error {
		return testHappyPath(env)
	})
	step("5. 8848 row read — most recent workflow-compensation row", func() error {
		return testRowRead(ctx, c)
	})

	fmt.Println("\n✓ all write_transfer_state smoke tests passed")
}

func step(name string, fn func() error) {
	fmt.Printf("\n── %s ───────────────────────────────────────────\n", name)
	if err := fn(); err != nil {
		log.Fatalf("FAILED %s: %v", name, err)
	}
}

// testGuard expects the activity to reject the input with an error.
// Used for all three empty-string guard checks.
func testGuard(env *testsuite.TestActivityEnvironment, transferID, prior, next, cb string) error {
	_, err := env.ExecuteActivity(activities.WriteTransferState, transferID, prior, next, cb)
	if err == nil {
		return fmt.Errorf("expected error for transferID=%q prior=%q next=%q causedBy=%q, got nil",
			transferID, prior, next, cb)
	}
	fmt.Printf("  WriteTransferState(%q, %q, %q, %q) → %v\n", transferID, prior, next, cb, err)
	return nil
}

func testHappyPath(env *testsuite.TestActivityEnvironment) error {
	_, err := env.ExecuteActivity(activities.WriteTransferState, transfer8848, "PENDING", "VOIDED", causedBy)
	if err != nil {
		return fmt.Errorf("expected nil error, got: %w", err)
	}
	fmt.Printf("  WriteTransferState(%s, PENDING, VOIDED, %s) → nil\n", transfer8848, causedBy)
	return nil
}

// testRowRead confirms the row landed in XTDB with the right shape.
// Filters by both transfer_id and caused_by so this query is robust to
// any prior validate/screen/settle rows for the same transfer.
func testRowRead(ctx context.Context, c *xtdb.Client) error {
	const sql = `
		SELECT prior_state, new_state, caused_by
		  FROM transfer_state_transition
		 WHERE transfer_id = $1
		   AND caused_by = $2
		 ORDER BY _system_from DESC
		 LIMIT 1`

	var prior, next, cb string
	err := c.QueryRow(ctx, sql, transfer8848, causedBy).Scan(&prior, &next, &cb)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("no workflow-compensation row found for %s", transfer8848)
		}
		return fmt.Errorf("read transfer_state_transition: %w", err)
	}
	fmt.Printf("  latest: transfer=%s %s → %s caused_by=%s\n",
		transfer8848, prior, next, cb)

	if prior != "PENDING" || next != "VOIDED" {
		return fmt.Errorf("transition = %s→%s, want PENDING→VOIDED", prior, next)
	}
	if cb != causedBy {
		return fmt.Errorf("caused_by = %q, want %q", cb, causedBy)
	}
	return nil
}