// File: acats-demo/cmd/worker/worker.go
//
// Worker process for the ACATS demo.
//
// Connects to Temporal Cloud via namespace-scoped API key, dials the
// local XTDB instance over Postgres-wire, and registers the workflow
// plus all activities. Holds the XTDB client for the lifetime of the
// process — activities reach it via the package-level handle installed
// by activities.SetXTDB.
//
// XTDB_DSN env var override matches the smoke convention so dev runs
// can point at a separate XTDB instance (e.g. the smoke container on
// :5433) without polluting the demo database. Empty / unset falls back
// to xtdb.DefaultDSN, which is the demo instance on :5432.
package main

import (
	"context"
	"crypto/tls"
	"log"
	"os"
	"strings"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"

	"acats-demo/activities"
	"acats-demo/workflows"
	"acats-demo/xtdb"

	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

const (
	TaskQueue = "acats-task-queue"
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
	// ─── XTDB connection ────────────────────────────────────────────────
	//
	// Connect first so we fail fast if XTDB is unreachable, before
	// dialing Temporal Cloud. Allow XTDB_DSN override to match the
	// smoke convention; empty falls back to the demo default on :5432.
	ctx := context.Background()
	dsn := os.Getenv("XTDB_DSN")
	if dsn == "" {
		dsn = xtdb.DefaultDSN
	}

	xtdbClient, err := xtdb.Connect(ctx, dsn)
	if err != nil {
		log.Fatalf("Failed to connect to XTDB at %s: %v", dsn, err)
	}
	defer xtdbClient.Close()
	log.Println("XTDB connected:", dsn)

	// Install the client where activities can reach it. Must happen
	// before w.Run() — the activities package panics on first call to
	// XTDB() if SetXTDB hasn't been called.
	activities.SetXTDB(xtdbClient)

	// ─── Temporal Cloud connection ──────────────────────────────────────
	// Read API key from file
	keyBytes, err := os.ReadFile(APIKeyPath)
	if err != nil {
		log.Fatalf("Failed to read API key: %v", err)
	}
	apiKey := strings.TrimSpace(string(keyBytes))
	// log.Println("API key loaded successfully", "JWT Key:", apiKey)

	c, err := client.Dial(client.Options{
		HostPort:    TemporalAddress,
		Namespace:   Namespace,
		Credentials: client.NewAPIKeyStaticCredentials(apiKey),
		ConnectionOptions: client.ConnectionOptions{
			TLS: &tls.Config{},
			DialOptions: []grpc.DialOption{
				grpc.WithUnaryInterceptor(headerInterceptor()),
				grpc.WithStreamInterceptor(streamHeaderInterceptor()),
			},
		},
	})
	if err != nil {
		log.Fatalln("Failed to create Temporal client:", err)
	}
	defer c.Close()

	// ─── Worker registration ────────────────────────────────────────────

	w := worker.New(c, TaskQueue, worker.Options{})
	w.RegisterWorkflow(workflows.ACATSTransferWorkflow)

	// Happy-path activities (Validate → Screen → Settle → Amend)
	w.RegisterActivity(activities.ValidateAndSubmitTIF)
	w.RegisterActivity(activities.ScreenKYCAML)
	w.RegisterActivity(activities.SettleTransfer)
	w.RegisterActivity(activities.AmendSettlement)

	// Saga compensation activities.
	w.RegisterActivity(activities.VoidTIF)
	w.RegisterActivity(activities.WriteTransferState)

	// Advisory agent activity. Runs on the validate-fail branch
	// before compensation. Failure-tolerant; advisory; persists an
	// agent_decision row to XTDB which the Control Plane reads.
	w.RegisterActivity(activities.TriageRejection)

	// Stubs — registered now so the worker doesn't need a redeploy when
	// the Rule 144 segment lands. Bodies are no-ops today.
	w.RegisterActivity(activities.WriteAgentDecision)
	w.RegisterActivity(activities.ClassifyDeliveryResponse)
	w.RegisterActivity(activities.ClassifyRestrictedAsset)

	log.Println("Worker connected to", Namespace)
	log.Println("Polling task queue:", TaskQueue)

	if err := w.Run(worker.InterruptCh()); err != nil {
		log.Fatalln("Worker exited with error:", err)
	}
}

func headerInterceptor() grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any,
		cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		ctx = metadata.AppendToOutgoingContext(ctx, "temporal-namespace", Namespace)
		return invoker(ctx, method, req, reply, cc, opts...)
	}
}

func streamHeaderInterceptor() grpc.StreamClientInterceptor {
	return func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn,
		method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		ctx = metadata.AppendToOutgoingContext(ctx, "temporal-namespace", Namespace)
		return streamer(ctx, desc, cc, method, opts...)
	}
}
