// File: acats-demo/cmd/frontdesk/main.go
//
// Front desk UI for the ACATS demo.
//
// Stands in for the middle/back-office workstation that picks up TIFs
// handed over by the financial advisor at the front office. Two pending
// transfers sit in the inbox; clicking one expands the row to show the
// parsed contents of the form — receiving/delivering accounts, transfer
// type, and the full securities list. The original PDF is one click away.
//
// Submit posts to api/submit, which kicks off the Temporal workflow and
// returns immediately. The page does not block on workflow completion;
// once submitted, its job is done — operators move to the Control Plane
// to watch the workflow execute.
//
// All asset lists below are kept in sync with xtdb/seed.sql.
package main

import (
	"context"
	"crypto/tls"
	"embed"
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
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

// Temporal connection settings and HTTP listen address. Defaults target the
// demo's Temporal Cloud namespace and local ports; override any of them via
// environment variables (see .env.example).
var (
	TemporalAddress = getenv("TEMPORAL_ADDRESS", "us-east-2.aws.api.temporal.io:7233")
	Namespace       = getenv("TEMPORAL_NAMESPACE", "acats-replay.a38vg")
	APIKeyPath      = getenv("TEMPORAL_API_KEY_FILE", "temporalapi.key")

	ListenAddr = getenv("FRONTDESK_ADDR", ":8090")
)

// getenv returns the value of the environment variable named by key, or
// fallback if it is unset or empty.
func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// asset is a single line in the securities list shown on the parsed TIF panel.
type asset struct {
	CUSIP       string
	Ticker      string
	Issuer      string
	AssetClass  string
	Restriction string // "NONE" or "RULE_144"
	Shares      int
}

// transfer represents a TIF sitting in the back-office inbox. The static
// slice below stands in for what would, in production, be a query against
// the firm's document management system or a workflow inbox.
//
// All field values mirror xtdb/seed.sql so that the parsed view shown in
// the UI matches what the workflow will read at runtime.
type transfer struct {
	ID           string
	TicketNumber string
	ReceivedAt   string
	FailAt       string

	// Client-facing portfolio details (Grid Dynamics side).
	ClientName       string
	ClientType       string // "Trust" / "Individual"
	PortfolioName    string
	ReceivingAccount string

	// Counterparty details (delivering firm side, as printed on the TIF).
	DeliveringFirmName string
	DeliveringAccount  string
	DeliveringName     string // name as it appears on the delivering firm's records
	DeliveringTaxID    string

	TransferType    string // "Full" / "Partial"
	NotionalDisplay string

	Assets []asset
}

// inbox is the queue of pending TIFs. In a real back office these would
// arrive over messaging or a document workflow; here they're hardcoded
// to mirror the seed.
var inbox = []transfer{
	{
		ID:           "ACATS-TRF-8847",
		TicketNumber: "ACT53-574",
		ReceivedAt:   "Apr 27, 2026 · 09:14 ET",
		FailAt:       "",

		ClientName:       "Margaret Chen",
		ClientType:       "Trust",
		PortfolioName:    "Chen Family Trust — Growth",
		ReceivingAccount: "ACCT-RCV-8943",

		DeliveringFirmName: "Charles Schwab & Co., Inc.",
		DeliveringAccount:  "ACCT-DLV-4471",
		DeliveringName:     "Margaret Chen",
		DeliveringTaxID:    "334-63-4521",

		TransferType:    "Full",
		NotionalDisplay: "$2.4M",

		// 14 unrestricted equities + 3 Rule 144. Order: equities first
		// (alphabetical by ticker), Rule 144 grouped at the bottom.
		// Share counts hand-tuned to look like a real HNW book, not an
		// even allocation.
		Assets: []asset{
			{"037833100", "AAPL", "Apple Inc.", "Equity", "NONE", 320},
			{"023135106", "AMZN", "Amazon.com Inc.", "Equity", "NONE", 120},
			{"060505104", "BAC", "Bank of America Corp.", "Equity", "NONE", 540},
			{"17275R102", "CSCO", "Cisco Systems Inc.", "Equity", "NONE", 380},
			{"166764100", "CVX", "Chevron Corporation", "Equity", "NONE", 180},
			{"02079K305", "GOOGL", "Alphabet Inc.", "Equity", "NONE", 140},
			{"438516106", "HON", "Honeywell International", "Equity", "NONE", 95},
			{"478160104", "JNJ", "Johnson & Johnson", "Equity", "NONE", 250},
			{"46625H100", "JPM", "JPMorgan Chase & Co.", "Equity", "NONE", 145},
			{"30303M102", "META", "Meta Platforms Inc.", "Equity", "NONE", 95},
			{"594918104", "MSFT", "Microsoft Corporation", "Equity", "NONE", 280},
			{"67066G104", "NVDA", "NVIDIA Corporation", "Equity", "NONE", 180},
			{"88160R101", "TSLA", "Tesla Inc.", "Equity", "NONE", 60},
			{"931142103", "WMT", "Walmart Inc.", "Equity", "NONE", 320},
			{"R144000A1", "PRVT1", "Privatus Holdings Inc.", "Equity", "RULE_144", 5000},
			{"R144000B2", "PRVT2", "Meridian Capital Pre-IPO", "Equity", "RULE_144", 10000},
			{"R144000C3", "PRVT3", "Cascade Ventures LLC", "Equity", "RULE_144", 7500},
		},
	},
	{
		ID:           "ACATS-TRF-8848",
		TicketNumber: "ACT53-575",
		ReceivedAt:   "Apr 28, 2026 · 10:42 ET",
		FailAt:       "",

		ClientName:       "David Peterson",
		ClientType:       "Individual",
		PortfolioName:    "Peterson Rollover",
		ReceivingAccount: "ACCT-RCV-8944",

		DeliveringFirmName: "Fidelity Brokerage Services LLC",
		DeliveringAccount:  "ACCT-DLV-7782",
		// Note: name on the delivering firm's records intentionally
		// differs from internal client master ("Peterson" vs "Pedersohn").
		// This is the FINRA 11870 mismatch that drives the saga unwind.
		// The UI renders this cleanly — the validation activity is what
		// discovers the mismatch at runtime.
		DeliveringName:  "David Pedersohn",
		DeliveringTaxID: "412-88-7193",

		TransferType:    "Full",
		NotionalDisplay: "$890K",

		// 8 positions — 7 equities + Ares Capital BDC. Concentration
		// pattern reads like an older 401(k) rollover: fewer names,
		// larger blocks per position.
		Assets: []asset{
			{"037833100", "AAPL", "Apple Inc.", "Equity", "NONE", 480},
			{"04010L103", "ARCC", "Ares Capital Corporation", "Equity", "NONE", 850},
			{"084670702", "BRK.B", "Berkshire Hathaway Inc. Class B", "Equity", "NONE", 90},
			{"437076102", "HD", "Home Depot Inc.", "Equity", "NONE", 75},
			{"46625H100", "JPM", "JPMorgan Chase & Co.", "Equity", "NONE", 220},
			{"594918104", "MSFT", "Microsoft Corporation", "Equity", "NONE", 360},
			{"67066G104", "NVDA", "NVIDIA Corporation", "Equity", "NONE", 110},
			{"92826C839", "V", "Visa Inc.", "Equity", "NONE", 165},
		},
	},
}

//go:embed templates/*.html
//go:embed static/*
var assets embed.FS

var (
	tmpl           *template.Template
	temporalClient client.Client
)

func main() {
	apiKey, err := readAPIKey(APIKeyPath)
	if err != nil {
		log.Fatalln("front desk: failed to read API key:", err)
	}

	c, err := client.Dial(client.Options{
		HostPort:    TemporalAddress,
		Namespace:   Namespace,
		Credentials: client.NewAPIKeyStaticCredentials(apiKey),
		ConnectionOptions: client.ConnectionOptions{
			TLS: &tls.Config{},
		},
	})
	if err != nil {
		log.Fatalln("front desk: failed to dial Temporal:", err)
	}
	defer c.Close()
	temporalClient = c

	// Custom function for thousands-separated share counts in the table.
	funcs := template.FuncMap{
		"comma": commaInt,
	}
	tmpl, err = template.New("").Funcs(funcs).ParseFS(assets, "templates/*.html")
	if err != nil {
		log.Fatalln("front desk: failed to parse templates:", err)
	}

	staticFS, err := fs.Sub(assets, "static")
	if err != nil {
		log.Fatalln("front desk: failed to mount static fs:", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", handleInbox)
	mux.HandleFunc("/api/submit", handleSubmit)
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.FS(staticFS))))

	log.Printf("front desk: listening on %s", ListenAddr)
	log.Fatal(http.ListenAndServe(ListenAddr, mux))
}

func readAPIKey(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// commaInt formats an integer with thousands separators (e.g., 10000 -> "10,000").
func commaInt(n int) string {
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	first := len(s) % 3
	if first > 0 {
		b.WriteString(s[:first])
		if len(s) > first {
			b.WriteByte(',')
		}
	}
	for i := first; i < len(s); i += 3 {
		b.WriteString(s[i : i+3])
		if i+3 < len(s) {
			b.WriteByte(',')
		}
	}
	return b.String()
}

// handleInbox renders the queue of pending TIFs.
func handleInbox(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	data := struct {
		Transfers []transfer
	}{Transfers: inbox}
	if err := tmpl.ExecuteTemplate(w, "inbox.html", data); err != nil {
		log.Printf("front desk: render error: %v", err)
		http.Error(w, "render error", http.StatusInternalServerError)
	}
}

// handleSubmit kicks off the Temporal workflow for the selected transfer
// and returns the ticket number plus workflow ID. It does not wait for
// the workflow to complete.
func handleSubmit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req struct {
		TransferID string `json:"transfer_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	t, ok := lookup(req.TransferID)
	if !ok {
		http.Error(w, "unknown transfer", http.StatusNotFound)
		return
	}

	input := models.TransferInput{
		TransferID: t.ID,
		FailAt:     t.FailAt, // empty for both — the 8848 unwind is data-driven, not switch-driven
	}
	workflowID := fmt.Sprintf("acats-transfer-%s-%d", t.ID, time.Now().Unix())

	we, err := temporalClient.ExecuteWorkflow(
		context.Background(),
		client.StartWorkflowOptions{
			ID:        workflowID,
			TaskQueue: TaskQueue,
		},
		WorkflowType,
		input,
	)
	if err != nil {
		log.Printf("front desk: failed to start workflow for %s: %v", t.ID, err)
		http.Error(w, "failed to start workflow", http.StatusInternalServerError)
		return
	}

	log.Printf("front desk: started workflow id=%s run=%s ticket=%s",
		we.GetID(), we.GetRunID(), t.TicketNumber)

	resp := struct {
		TicketNumber string `json:"ticket_number"`
		WorkflowID   string `json:"workflow_id"`
		RunID        string `json:"run_id"`
	}{
		TicketNumber: t.TicketNumber,
		WorkflowID:   we.GetID(),
		RunID:        we.GetRunID(),
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func lookup(id string) (transfer, bool) {
	for _, t := range inbox {
		if t.ID == id {
			return t, true
		}
	}
	return transfer{}, false
}
