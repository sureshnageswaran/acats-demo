// File: acats-demo/cmd/starter/starter.go
package main

import (
	"context"
	"crypto/tls"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"go.temporal.io/sdk/client"

	"acats-demo/models"
)

const (
	TaskQueue    = "acats-task-queue"
	WorkflowType = "ACATSTransferWorkflow"
)

// Temporal connection settings. Defaults target the demo's Temporal Cloud
// namespace; override any of them via environment variables (see .env.example).
var (
	TemporalAddress = getenv("TEMPORAL_ADDRESS", "us-east-2.aws.api.temporal.io:7233")
	Namespace       = getenv("TEMPORAL_NAMESPACE", "acats-replay.a38vg")
	APIKeyPath      = getenv("TEMPORAL_API_KEY_FILE", "temporalapi.key")
)

// getenv returns the value of the environment variable named by key, or
// fallback if it is unset or empty.
func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func main() {
	keyBytes, err := os.ReadFile(APIKeyPath)
	if err != nil {
		log.Fatalln("Failed to read API key file:", err)
	}
	apiKey := strings.TrimSpace(string(keyBytes))

	c, err := client.Dial(client.Options{
		HostPort:    TemporalAddress,
		Namespace:   Namespace,
		Credentials: client.NewAPIKeyStaticCredentials(apiKey),
		ConnectionOptions: client.ConnectionOptions{
			TLS: &tls.Config{},
		},
	})
	if err != nil {
		log.Fatalln("Failed to create Temporal client:", err)
	}
	defer c.Close()

	transferID := "ACATS-TRF-8847"
	if len(os.Args) > 1 {
		transferID = os.Args[1]
	}

	input := models.TransferInput{
		TransferID: transferID,
		FailAt:     "",
	}

	workflowID := fmt.Sprintf("acats-transfer-%s-%d", input.TransferID, time.Now().Unix())

	we, err := c.ExecuteWorkflow(context.Background(), client.StartWorkflowOptions{
		ID:        workflowID,
		TaskQueue: TaskQueue,
	}, WorkflowType, input)
	if err != nil {
		log.Fatalln("Failed to start workflow:", err)
	}

	log.Println("Started workflow")
	log.Println("  WorkflowID:", we.GetID())
	log.Println("  RunID:    ", we.GetRunID())

	var result models.TransferResult
	if err := we.Get(context.Background(), &result); err != nil {
		log.Fatalln("Workflow failed:", err)
	}

	log.Println("Workflow completed")
	log.Println("  TransferID: ", result.TransferID)
	log.Println("  FinalState: ", result.FinalState)
	log.Println("  Compensated:", result.Compensated)
}
