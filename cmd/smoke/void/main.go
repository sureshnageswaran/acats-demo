// File: acats-demo/cmd/smoke/void/main.go
//
// Smoke test for activities.VoidTIF.
//
// VoidTIF is the saga's first compensation activity. It logs a void
// notification (production: emits NSCC void message) and returns. It
// does NOT write to XTDB — the PENDING → VOIDED transition is recorded
// by WriteTransferState, which has its own smoke.
//
// Because VoidTIF has no observable side effect against XTDB, this
// smoke is thinner than validate/screen/settle: empty-string guard
// plus happy-path no-error. We still wire up XTDB so SetXTDB doesn't
// panic if the activity were to evolve, and so the harness is
// copy-paste consistent with the others.
//
// Three checks:
//
//   1. Empty transferID → activity returns an error.
//   2. 8847 happy path  → activity returns nil.
//   3. 8848 happy path  → activity returns nil.
//
// Targeting: connects to xtdb.DefaultDSN by default. Override with the
// XTDB_DSN env var to point at the smoke instance:
//
//     XTDB_DSN='postgres://xtdb@localhost:5433/xtdb?default_query_exec_mode=simple_protocol' \
//       go run ./cmd/smoke/void

package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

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
	env.RegisterActivity(activities.VoidTIF)

	step("1. empty transferID → error", func() error {
		return testEmptyTransferID(env)
	})
	step("2. 8847 happy path — activity returns nil", func() error {
		return testHappyPath(env, transfer8847)
	})
	step("3. 8848 happy path — activity returns nil", func() error {
		return testHappyPath(env, transfer8848)
	})

	fmt.Println("\n✓ all void smoke tests passed")
}

func step(name string, fn func() error) {
	fmt.Printf("\n── %s ───────────────────────────────────────────\n", name)
	if err := fn(); err != nil {
		log.Fatalf("FAILED %s: %v", name, err)
	}
}

func testEmptyTransferID(env *testsuite.TestActivityEnvironment) error {
	_, err := env.ExecuteActivity(activities.VoidTIF, "")
	if err == nil {
		return fmt.Errorf("expected error for empty transferID, got nil")
	}
	fmt.Printf("  VoidTIF(\"\") → %v\n", err)
	return nil
}

func testHappyPath(env *testsuite.TestActivityEnvironment, transferID string) error {
	if _, err := env.ExecuteActivity(activities.VoidTIF, transferID); err != nil {
		return fmt.Errorf("expected nil error for %s, got: %w", transferID, err)
	}
	fmt.Printf("  VoidTIF(%s) → nil\n", transferID)
	return nil
}