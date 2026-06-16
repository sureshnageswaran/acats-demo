// File: acats-demo/activities/xtdb_writes.go

package activities

import (
	"context"
	"fmt"

	"go.temporal.io/sdk/activity"
)

// WriteTransferState records a state transition initiated by the
// workflow itself rather than by a happy-path activity. Used by saga
// compensations (PENDING → VOIDED, etc.) and, in Step 3, by the
// amendment activity for the 8847 bitemporal story.
//
// Signature mirrors the writeStateTransition helper directly. The
// workflow passes "workflow-compensation" as causedBy when called from
// the saga; future amendment work would pass "workflow-amendment" or
// similar. This is the value the Control Plane's saga ladder reads to
// distinguish workflow-driven transitions from activity-driven ones.
func WriteTransferState(
		ctx context.Context,
	 	transferID string,
		prior string,
		next string,
		causedBy string,
		) error {
	
	logger := activity.GetLogger(ctx)
	logger.Info("Writing transfer state to xtdb", "transferID", transferID)

	// Validation logic
	if transferID == "" {
		return fmt.Errorf("transferID cannot be empty")
	}
	if prior == "" || next == "" {
		return fmt.Errorf("Prior and Next states are both required. Got prior= %q, next= %q", prior, next)
	}

	// Successful submission
	logger.Info("Writing transfer state transition",
	 "transferID", transferID,
	 "prior", prior,
	 "next", next,
	 "causedBy", causedBy,
	)
	
	if err := writeStateTransition( ctx, transferID, prior, next, causedBy); err != nil {
		return fmt.Errorf("failed to write transfer state transition to xtdb: %w", err)
	}

	return nil
}

// WriteAgentDecision records an LLM-driven decision (Rule 144
// classification, partial-delivery routing, etc.) in XTDB. Stubbed in
// v1 — the optional Rule 144 segment is the first place this would
// land. Kept here so the worker can register it now and the Control
// Plane reading code can be written against a stable signature, even
// though the body is empty.
//
// Once implemented, this will write to a decisions / agent_decision
// table with the model metadata (DecisionID, ModelID, PromptVersion,
// tokens, latency) carried in models.AgentDecision. The shape is
// already pinned in models/types.go.
func WriteAgentDecision(ctx context.Context, transferID string) error {
	logger := activity.GetLogger(ctx)
	logger.Info("Writing agent decision to xtdb", "transferID", transferID)

	// Validation logic
	if transferID == "" {
		return fmt.Errorf("transferID cannot be empty")
	}
	// Simulate successful submission
	logger.Info("WriteAgentDecision called (stubbed — implements in Rule 144 segment)", "transferID", transferID)
	return nil
}
