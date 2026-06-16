// File: acats-demo/activities/classify_restricted.go

package activities

import (
	"context"
	"fmt"

	"go.temporal.io/sdk/activity"
)

func ClassifyRestrictedAsset(ctx context.Context, transferID string, cusip string) error {
	logger := activity.GetLogger(ctx)
	logger.Info("Classifying restricted asset vide Rule 144 for Transfer#",
		"transferID", transferID,
		"cusip", cusip)

	// Simulate validation logic
	if transferID == "" {
		return fmt.Errorf("transferID cannot be empty")
	}
	if cusip == "" {
		return fmt.Errorf("cusip cannot be empty")
	}
	// Simulate successful submission
	logger.Info("Classified restricted asset and submitted successfully", "cusip", cusip)
	return nil
}
