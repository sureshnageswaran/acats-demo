// File: acats-demo/activities/void.go
//
// VoidTIF — saga compensation activity.
//
// Runs as the first compensation when any activity in the happy-path
// chain (Validate → Screen → Settle) returns an error. Its job is to
// notify the outside world that the transfer is being voided.
//
// In production this would emit a void message to NSCC over the ACATS
// messaging fabric — a real network side effect, which is exactly why
// this is an activity rather than inline workflow code (workflows must
// be deterministic; network calls aren't). For the demo, the body is
// log-only: the production-shaped wrapper is what matters, not the
// payload.
//
// VoidTIF deliberately does NOT write to XTDB. The PENDING → VOIDED
// state transition is recorded by WriteTransferState, which runs as
// the second compensation. Keeping the two concerns split mirrors how
// production would split them: one activity talks to the outside world,
// the other records what happened in our system of record.

package activities

import (
	"context"
	"fmt"

	"go.temporal.io/sdk/activity"
)

func VoidTIF(ctx context.Context, transferID string) error {
	logger := activity.GetLogger(ctx)
	logger.Info("Voiding TIF", "transferID", transferID)

	// validation logic
	if transferID == "" {
		return fmt.Errorf("transferID cannot be empty")
	}
	// Production: emit NSCC void message over ACATS messaging.
	// Demo: log only. The activity wrapper is the production-shaped
	// piece — the payload here is simulated.
	logger.Info("Voided TIF (NSCC void notification): simulated here.", "transferID", transferID)
	
	return nil
}
