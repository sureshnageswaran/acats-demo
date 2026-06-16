// File: acats-demo/activities/activities.go
//
// Package-level state and shared helpers for the activities package.
//
// XTDB client lifecycle: the worker calls SetXTDB once at startup with a
// connected *xtdb.Client. All activities reach XTDB via the package-level
// global. This is deliberately simple — there is exactly one worker
// process and one XTDB endpoint, so threading the client through
// constructors or context buys nothing for the demo.
//
// State transitions and policy evaluations are written by the activities
// themselves as the last thing they do on the success path. The two
// helpers below are not Temporal activities — they are plain Go
// functions called from inside activity bodies.

package activities

import (
	"context"
	"fmt"
	"time"
	"encoding/json"

	"acats-demo/xtdb"
)

// xtdbClient is the package-level XTDB handle, set once by the worker at
// startup via SetXTDB. Activities read it directly. nil until SetXTDB is
// called, so activities must run after worker initialization (which is
// the only way Temporal will ever call them anyway).
var xtdbClient *xtdb.Client

// SetXTDB installs the worker's XTDB client for use by all activities.
// Call this once at worker startup before w.Run(). Idempotent — calling
// it again replaces the previous handle.
func SetXTDB(c *xtdb.Client) {
	xtdbClient = c
}

// XTDB returns the package-level XTDB client. Panics if SetXTDB has not
// been called — that's a programmer error at worker startup, not a
// runtime condition worth handling. The worker registers activities and
// installs the client in main(); if an activity ever runs before the
// install, we want the loudest possible failure.
func XTDB() *xtdb.Client {
	if xtdbClient == nil {
		panic("XTDB client not set: call SetXTDB once at worker startup before running the worker")
	}
	return xtdbClient
}

// ─── State transition helper ────────────────────────────────────────────

// writeStateTransition records a transfer state change to XTDB. Called
// by activities as the last step on the success path.
//
// Each transition is its own row in the transfer_state_transition table
// (materialized on first INSERT). The transfer's current state is the
// most recent transition by system_time. Keeping transitions as
// append-only rows rather than mutating the transfer row directly gives
// us a natural state history queryable bitemporally, which is what the
// Control Plane's saga ladder reads.
//
// causedBy is the activity name (e.g. "ValidateAndSubmitTIF") or
// "workflow-internal" for transitions written by the workflow itself
// (compensations, amendments).
func writeStateTransition(
	ctx context.Context,
	transferID string,
	prior string,
	next string,
	causedBy string) error {
	id := fmt.Sprintf("TST-%s-%s", transferID, time.Now().Format("20060102T150405.000Z0700"))
	row := map[string]any{
		"_id":         id,
		"transfer_id": transferID,
		"prior_state": prior,
		"new_state":   next,
		"caused_by":   causedBy,
	}
	if err := XTDB().Insert(ctx, "transfer_state_transition", row); err != nil {
		return fmt.Errorf("failed to write state transition: %w", err)
	}
	return nil
}

// ─── Policy evaluation helper ───────────────────────────────────────────

// writePolicyEvaluation records the outcome of a regulatory policy
// check (FINRA 11870, Reg S-ID, AML/KYC, Rule 144, etc.). Called by
// activities on every evaluation — both PASS and FAIL outcomes are
// recorded, so the policy_evaluation table tells the full audit story
// of which rules fired against which transfers and what they decided.
//
// outcome is one of "PASS", "FIRED", "REJECTED" — kept as a string
// rather than a typed enum because XTDB columns are dynamically typed
// and string comparisons are what queries against this table will use.
func writePolicyEvaluation(
	ctx context.Context,
	transferID string,
	policyCode string,
	outcome string,
	details map[string]any,
	evaluatedBy string,
) error {
	id := fmt.Sprintf("PEV-%s-%s", transferID, time.Now().Format("20060102T150405.000Z0700"))

	// Marshal details to JSON before write. pgx has no encode plan
	// for an arbitrary Go map — there's no native Postgres type it
	// maps to. Storing as a JSON-encoded text column is the
	// portable fix; readers (Control Plane) unmarshal on the way out.
	detailsJSON, err := json.Marshal(details)
	if err != nil {
		return fmt.Errorf("Failed to marshal policy evaluation details: %w", err)
	}

	row := map[string]any{
		"_id":          id,
		"transfer_id":  transferID,
		"policy_code":  policyCode,
		"outcome":      outcome,
		"details":      string(detailsJSON),
		"evaluated_by": evaluatedBy,
	}

	if err := XTDB().Insert(ctx, "policy_evaluation", row); err != nil {
		return fmt.Errorf("failed to write policy evaluation:  %s/%s: %w", policyCode, outcome, err)
	}
	return nil
}
