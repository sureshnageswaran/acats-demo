// File: acats-demo/cmd/smoke/triage/main.go
//
// Smoke test for activities.TriageRejection.
//
// Self-staging: spins up an in-process llmstub on a random port,
// points the activity at it via LLMSTUB_URL, runs the activity
// against the demo XTDB instance (or smoke instance via XTDB_DSN),
// then asserts the agent_decision row landed.
//
// Three checks:
//
//   1. Empty transferID → activity returns an error.
//   2. Empty policyCode → activity returns an error.
//   3. 8848 happy path → activity returns nil; agent_decision row
//      lands with action=ESCALATE_TO_OPS (because Peterson/Pedersohn
//      have matching tax IDs).
//
// Targeting:
//
//   By default this connects to xtdb.DefaultDSN. Override with the
//   XTDB_DSN env var to point at the smoke instance.

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/testsuite"

	"acats-demo/activities"
	"acats-demo/xtdb"
)

const (
	transfer8848 = "ACATS-TRF-8848"
)

// Inline minimal triage stub server. Returns the same canned response
// the real llmstub does for FINRA_11870_MISMATCH with tax_id_match=true,
// without depending on cmd/llmstub being on $PATH.
func startStub() *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/triage", func(w http.ResponseWriter, r *http.Request) {
		// Match the simulated inference latency loosely so the smoke
		// runs fast.
		time.Sleep(50 * time.Millisecond)
		resp := map[string]any{
			"decision_id":       "DEC-SMOKE-TEST",
			"action":            "ESCALATE_TO_OPS",
			"escalation_target": "ops_l2_identity_review",
			"rationale":         "Phonetic variant detected (smoke stub).",
			"evidence": []string{
				"Smoke test stub response",
				"Tax ID match suggests phonetic variant",
			},
			"confidence":   0.87,
			"policy_cited": "rejection-triage-v1.0",
			"usage": map[string]any{
				"model_id":   "claude-sonnet-4-stub",
				"tokens_in":  1024,
				"tokens_out": 256,
				"latency_ms": 50,
			},
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})

	// Use httptest's random-port server so we don't collide with a
	// real llmstub running on :8092 during the smoke.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatalf("smoke: failed to bind stub port: %v", err)
	}
	srv := &httptest.Server{
		Listener: listener,
		Config:   &http.Server{Handler: mux},
	}
	srv.Start()
	return srv
}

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

	stub := startStub()
	defer stub.Close()
	os.Setenv("LLMSTUB_URL", stub.URL)
	log.Println("triage stub at:", stub.URL)

	ts := &testsuite.WorkflowTestSuite{}
	env := ts.NewTestActivityEnvironment()
	env.RegisterActivity(activities.TriageRejection)

	step("1. empty transferID → error", func() error {
		return testGuard(env, "", "FINRA_11870_MISMATCH")
	})
	step("2. empty policyCode → error", func() error {
		return testGuard(env, transfer8848, "")
	})
	step("3. 8848 happy path — activity returns nil", func() error {
		return testHappyPath(env, transfer8848)
	})
	step("4. 8848 row read — agent_decision row landed", func() error {
		return testRowRead(ctx, c, transfer8848)
	})

	fmt.Println("\n✓ all triage smoke tests passed")
}

func step(name string, fn func() error) {
	fmt.Printf("\n── %s ───────────────────────────────────────────\n", name)
	if err := fn(); err != nil {
		log.Fatalf("FAILED %s: %v", name, err)
	}
}

func testGuard(env *testsuite.TestActivityEnvironment, transferID, policyCode string) error {
	_, err := env.ExecuteActivity(activities.TriageRejection, transferID, policyCode)
	if err == nil {
		return fmt.Errorf("expected error for transferID=%q policyCode=%q, got nil",
			transferID, policyCode)
	}
	fmt.Printf("  TriageRejection(%q, %q) → %v\n", transferID, policyCode, err)
	return nil
}

func testHappyPath(env *testsuite.TestActivityEnvironment, transferID string) error {
	if _, err := env.ExecuteActivity(activities.TriageRejection,
		transferID, "FINRA_11870_MISMATCH"); err != nil {
		return fmt.Errorf("expected nil error for %s, got: %w", transferID, err)
	}
	fmt.Printf("  TriageRejection(%s, FINRA_11870_MISMATCH) → nil\n", transferID)
	return nil
}

func testRowRead(ctx context.Context, c *xtdb.Client, transferID string) error {
	const sql = `
		SELECT action, escalation_target, confidence, model_id
		  FROM agent_decision
		 WHERE transfer_id = $1
		 ORDER BY _system_from DESC
		 LIMIT 1`

	var (
		action       string
		escTarget    string
		confidenceS  string
		modelID      string
	)
	err := c.QueryRow(ctx, sql, transferID).Scan(&action, &escTarget, &confidenceS, &modelID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("no agent_decision row found for %s", transferID)
		}
		return fmt.Errorf("read agent_decision: %w", err)
	}
	confidence, err := strconv.ParseFloat(confidenceS, 64)
	if err != nil {
		return fmt.Errorf("parse confidence %q: %w", confidenceS, err)
	}
	fmt.Printf("  latest: transfer=%s action=%s target=%s confidence=%.2f model=%s\n",
		transferID, action, escTarget, confidence, modelID)

	if action != "ESCALATE_TO_OPS" {
		return fmt.Errorf("action = %q, want ESCALATE_TO_OPS", action)
	}
	if escTarget != "ops_l2_identity_review" {
		return fmt.Errorf("escalation_target = %q, want ops_l2_identity_review", escTarget)
	}
	if modelID != "claude-sonnet-4-stub" {
		return fmt.Errorf("model_id = %q, want claude-sonnet-4-stub", modelID)
	}
	return nil
}