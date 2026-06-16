// File: acats-demo/cmd/controlplane/main.go
//
// Control Plane for the ACATS demo.
//
// Two demo arcs:
//
//   - 8847 hero: bitemporal diff. Same SQL, two lenses, two answers.
//   - 8848 hero: identity diff (Peterson vs Pedersohn) + saga ladder
//                + agent triage panel.
//
// Right-rail feed reads policy_evaluation + transfer_state_transition
// rows from XTDB. Temporal history is intentionally NOT integrated.

package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"acats-demo/xtdb"
)

const (
	feedLimit = 50
)

// ListenAddr is the HTTP listen address; override with CONTROLPLANE_ADDR.
var ListenAddr = getenv("CONTROLPLANE_ADDR", ":8091")

// getenv returns the value of the environment variable named by key, or
// fallback if it is unset or empty.
func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

//go:embed templates/*.html
//go:embed static/*
var assets embed.FS

var (
	xtdbClient *xtdb.Client
	tmpl       *template.Template
)

func main() {
	ctx := context.Background()

	dsn := os.Getenv("XTDB_DSN")
	if dsn == "" {
		dsn = xtdb.DefaultDSN
	}
	c, err := xtdb.Connect(ctx, dsn)
	if err != nil {
		log.Fatalf("control plane: connect XTDB at %s: %v", dsn, err)
	}
	defer c.Close()
	xtdbClient = c
	log.Println("control plane: XTDB connected:", dsn)

	tmpl, err = template.ParseFS(assets, "templates/*.html")
	if err != nil {
		log.Fatalln("control plane: parse templates:", err)
	}

	staticFS, err := fs.Sub(assets, "static")
	if err != nil {
		log.Fatalln("control plane: mount static fs:", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", handlePage)
	mux.HandleFunc("/api/feed", handleFeed)
	mux.HandleFunc("/api/transfer/", handleTransferRoute)
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.FS(staticFS))))

	log.Printf("control plane: listening on %s", ListenAddr)
	log.Fatal(http.ListenAndServe(ListenAddr, mux))
}

// ─── Page handler ───────────────────────────────────────────────────────

func handlePage(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	transferID := r.URL.Query().Get("transfer")

	data := struct {
		TransferID string
		Mode       string
	}{
		TransferID: transferID,
	}
	switch transferID {
	case "ACATS-TRF-8847":
		data.Mode = "8847"
	case "ACATS-TRF-8848":
		data.Mode = "8848"
	default:
		data.Mode = "none"
	}

	if err := tmpl.ExecuteTemplate(w, "page.html", data); err != nil {
		log.Printf("control plane: render error: %v", err)
		http.Error(w, "render error", http.StatusInternalServerError)
	}
}

// ─── /api/transfer/{id}/{action} dispatcher ─────────────────────────────

func handleTransferRoute(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/transfer/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		http.NotFound(w, r)
		return
	}
	transferID := parts[0]
	action := parts[1]

	switch action {
	case "state":
		handleState(w, r, transferID)
	case "bitemporal":
		handleBitemporal(w, r, transferID)
	default:
		http.NotFound(w, r)
	}
}

// ─── /api/transfer/{id}/state ───────────────────────────────────────────

type stateResponse struct {
	TransferID        string             `json:"transfer_id"`
	CurrentState      string             `json:"current_state"`
	Compensated       bool               `json:"compensated"`
	PolicyEvaluations []policyEvalEvent  `json:"policy_evaluations"`
	Transitions       []transitionEvent  `json:"transitions"`
	AgentDecision     *agentDecisionView `json:"agent_decision,omitempty"`
}

type policyEvalEvent struct {
	Time        time.Time `json:"time"`
	PolicyCode  string    `json:"policy_code"`
	Outcome     string    `json:"outcome"`
	EvaluatedBy string    `json:"evaluated_by"`
}

type transitionEvent struct {
	Time       time.Time `json:"time"`
	PriorState string    `json:"prior_state"`
	NewState   string    `json:"new_state"`
	CausedBy   string    `json:"caused_by"`
}

type agentDecisionView struct {
	Time             time.Time `json:"time"`
	Action           string    `json:"action"`
	EscalationTarget string    `json:"escalation_target"`
	Rationale        string    `json:"rationale"`
	Evidence         []string  `json:"evidence"`
	Confidence       float64   `json:"confidence"`
	ModelID          string    `json:"model_id"`
	PromptVersion    string    `json:"prompt_version"`
	LatencyMS        int       `json:"latency_ms"`
	TokensIn         int       `json:"tokens_in"`
	TokensOut        int       `json:"tokens_out"`
}

func handleState(w http.ResponseWriter, r *http.Request, transferID string) {
	ctx := r.Context()

	const peSQL = `
		SELECT _system_from, policy_code, outcome, evaluated_by
		  FROM policy_evaluation
		 WHERE transfer_id = $1
		 ORDER BY _system_from DESC
		 LIMIT 20`
	const tsSQL = `
		SELECT _system_from, prior_state, new_state, caused_by
		  FROM transfer_state_transition
		 WHERE transfer_id = $1
		 ORDER BY _system_from DESC
		 LIMIT 20`

	resp := stateResponse{
		TransferID:        transferID,
		CurrentState:      "PENDING",
		PolicyEvaluations: []policyEvalEvent{},
		Transitions:       []transitionEvent{},
	}

	if rows, err := xtdbClient.Query(ctx, peSQL, transferID); err == nil {
		for rows.Next() {
			var ev policyEvalEvent
			if err := rows.Scan(&ev.Time, &ev.PolicyCode, &ev.Outcome, &ev.EvaluatedBy); err == nil {
				resp.PolicyEvaluations = append(resp.PolicyEvaluations, ev)
			}
		}
		rows.Close()
	}
	reversePolicyEvals(resp.PolicyEvaluations)

	if rows, err := xtdbClient.Query(ctx, tsSQL, transferID); err == nil {
		for rows.Next() {
			var ev transitionEvent
			if err := rows.Scan(&ev.Time, &ev.PriorState, &ev.NewState, &ev.CausedBy); err == nil {
				resp.Transitions = append(resp.Transitions, ev)
			}
		}
		rows.Close()
	}
	reverseTransitions(resp.Transitions)

	if n := len(resp.Transitions); n > 0 {
		resp.CurrentState = resp.Transitions[n-1].NewState
		resp.Compensated = resp.CurrentState == "VOIDED"
	}

	// Latest agent decision (advisory triage). Optional — table may
	// not be materialized yet on a fresh XTDB. Failure is silent.
	resp.AgentDecision = readAgentDecision(ctx, transferID)

	writeJSON(w, resp)
}

func readAgentDecision(ctx context.Context, transferID string) *agentDecisionView {
	const sql = `
		SELECT _system_from, action, escalation_target, rationale,
		       evidence, confidence, model_id, prompt_version,
		       latency_ms, tokens_in, tokens_out
		  FROM agent_decision
		 WHERE transfer_id = $1
		 ORDER BY _system_from DESC
		 LIMIT 1`
	row := xtdbClient.QueryRow(ctx, sql, transferID)

	// XTDB under simple protocol returns numeric columns as text.
	// Scan into strings, then parse. Same workaround the smoke uses.
	var (
		v           agentDecisionView
		confidenceS string
		latencyMSS  string
		tokensInS   string
		tokensOutS  string
	)
	err := row.Scan(
		&v.Time,
		&v.Action,
		&v.EscalationTarget,
		&v.Rationale,
		&v.Evidence,
		&confidenceS,
		&v.ModelID,
		&v.PromptVersion,
		&latencyMSS,
		&tokensInS,
		&tokensOutS,
	)
	if err != nil {
		// Table not materialized, no rows yet, schema drift — all
		// silent. The agent panel just doesn't render.
		return nil
	}
	if f, perr := strconv.ParseFloat(confidenceS, 64); perr == nil {
		v.Confidence = f
	}
	if n, perr := strconv.Atoi(latencyMSS); perr == nil {
		v.LatencyMS = n
	}
	if n, perr := strconv.Atoi(tokensInS); perr == nil {
		v.TokensIn = n
	}
	if n, perr := strconv.Atoi(tokensOutS); perr == nil {
		v.TokensOut = n
	}
	return &v
}

func reversePolicyEvals(s []policyEvalEvent) {
	for i, j := 0, len(s)-1; i < j; i, j = i+1, j-1 {
		s[i], s[j] = s[j], s[i]
	}
}
func reverseTransitions(s []transitionEvent) {
	for i, j := 0, len(s)-1; i < j; i, j = i+1, j-1 {
		s[i], s[j] = s[j], s[i]
	}
}

// ─── /api/transfer/{id}/bitemporal ──────────────────────────────────────

type bitemporalResponse struct {
	TransferID     string          `json:"transfer_id"`
	SettledAt      *time.Time      `json:"settled_at,omitempty"`
	SystemTimeView *settlementView `json:"system_time_view"`
	ValidTimeView  *settlementView `json:"valid_time_view"`
}

type settlementView struct {
	Details map[string]any `json:"details"`
}

func handleBitemporal(w http.ResponseWriter, r *http.Request, transferID string) {
	ctx := r.Context()

	resp := bitemporalResponse{TransferID: transferID}

	const settledSQL = `
		SELECT _system_from
		  FROM transfer_state_transition
		 WHERE transfer_id = $1 AND new_state = 'SETTLED'
		 ORDER BY _system_from DESC
		 LIMIT 1`
	var settledAt time.Time
	if err := xtdbClient.QueryRow(ctx, settledSQL, transferID).Scan(&settledAt); err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			log.Printf("control plane: bitemporal read settled_at: %v", err)
		}
		writeJSON(w, resp)
		return
	}
	resp.SettledAt = &settledAt

	const detailsSQL = `
		SELECT details
		  FROM policy_evaluation %s
		 WHERE transfer_id = $1 AND policy_code = 'SETTLEMENT'
		 ORDER BY _system_from DESC
		 LIMIT 1`

	resp.SystemTimeView = readSettlementView(ctx, xtdbClient.QueryAsOfSystemTime, detailsSQL, settledAt, transferID)
	resp.ValidTimeView = readSettlementView(ctx, xtdbClient.QueryAsOfValidTime, detailsSQL, settledAt, transferID)

	writeJSON(w, resp)
}

func readSettlementView(
	ctx context.Context,
	queryFn func(context.Context, string, time.Time, ...any) (pgx.Rows, error),
	sql string,
	at time.Time,
	transferID string,
) *settlementView {
	rows, err := queryFn(ctx, sql, at, transferID)
	if err != nil {
		log.Printf("control plane: bitemporal lens query: %v", err)
		return nil
	}
	defer rows.Close()
	if !rows.Next() {
		return nil
	}
	var detailsJSON string
	if err := rows.Scan(&detailsJSON); err != nil {
		log.Printf("control plane: bitemporal lens scan: %v", err)
		return nil
	}
	var details map[string]any
	if err := json.Unmarshal([]byte(detailsJSON), &details); err != nil {
		log.Printf("control plane: bitemporal lens unmarshal: %v", err)
		return nil
	}
	return &settlementView{Details: details}
}

// ─── /api/feed ──────────────────────────────────────────────────────────

type feedResponse struct {
	Items  []feedItem `json:"items"`
	Cursor *time.Time `json:"cursor,omitempty"`
}

type feedItem struct {
	SystemTime time.Time `json:"system_time"`
	TransferID string    `json:"transfer_id"`
	Source     string    `json:"source"`
	Label      string    `json:"label"`
	Detail     string    `json:"detail"`
	Outcome    string    `json:"outcome,omitempty"`
}

func handleFeed(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()

	transferID := r.URL.Query().Get("transfer")
	since := time.Time{}
	if s := r.URL.Query().Get("since"); s != "" {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			since = t
		}
	}

	peItems := readFeedPolicyEvals(ctx, transferID, since)
	tsItems := readFeedTransitions(ctx, transferID, since)
	adItems := readFeedAgentDecisions(ctx, transferID, since)
	all := append(peItems, tsItems...)
	all = append(all, adItems...)

	sortDesc(all)
	if len(all) > feedLimit {
		all = all[:feedLimit]
	}

	resp := feedResponse{Items: all}
	if len(all) > 0 {
		max := all[0].SystemTime
		for _, it := range all {
			if it.SystemTime.After(max) {
				max = it.SystemTime
			}
		}
		resp.Cursor = &max
	}

	writeJSON(w, resp)
}

func readFeedPolicyEvals(ctx context.Context, transferID string, since time.Time) []feedItem {
	var (
		rows pgx.Rows
		err  error
	)
	if transferID != "" {
		rows, err = xtdbClient.Query(ctx, `
			SELECT _system_from, transfer_id, policy_code, outcome, evaluated_by
			  FROM policy_evaluation
			 WHERE transfer_id = $1
			 ORDER BY _system_from DESC
			 LIMIT 50`, transferID)
	} else {
		rows, err = xtdbClient.Query(ctx, `
			SELECT _system_from, transfer_id, policy_code, outcome, evaluated_by
			  FROM policy_evaluation
			 ORDER BY _system_from DESC
			 LIMIT 50`)
	}
	if err != nil {
		return nil
	}
	defer rows.Close()

	var out []feedItem
	for rows.Next() {
		var t time.Time
		var tid, code, outcome, evaluatedBy string
		if err := rows.Scan(&t, &tid, &code, &outcome, &evaluatedBy); err != nil {
			continue
		}
		if !since.IsZero() && !t.After(since) {
			continue
		}
		out = append(out, feedItem{
			SystemTime: t,
			TransferID: tid,
			Source:     "policy_evaluation",
			Label:      code,
			Detail:     fmt.Sprintf("%s · %s", outcome, evaluatedBy),
			Outcome:    outcome,
		})
	}
	return out
}

func readFeedTransitions(ctx context.Context, transferID string, since time.Time) []feedItem {
	var (
		rows pgx.Rows
		err  error
	)
	if transferID != "" {
		rows, err = xtdbClient.Query(ctx, `
			SELECT _system_from, transfer_id, prior_state, new_state, caused_by
			  FROM transfer_state_transition
			 WHERE transfer_id = $1
			 ORDER BY _system_from DESC
			 LIMIT 50`, transferID)
	} else {
		rows, err = xtdbClient.Query(ctx, `
			SELECT _system_from, transfer_id, prior_state, new_state, caused_by
			  FROM transfer_state_transition
			 ORDER BY _system_from DESC
			 LIMIT 50`)
	}
	if err != nil {
		return nil
	}
	defer rows.Close()

	var out []feedItem
	for rows.Next() {
		var t time.Time
		var tid, prior, next, causedBy string
		if err := rows.Scan(&t, &tid, &prior, &next, &causedBy); err != nil {
			continue
		}
		if !since.IsZero() && !t.After(since) {
			continue
		}
		out = append(out, feedItem{
			SystemTime: t,
			TransferID: tid,
			Source:     "state_transition",
			Label:      fmt.Sprintf("%s → %s", prior, next),
			Detail:     causedBy,
		})
	}
	return out
}

// readFeedAgentDecisions surfaces agent decisions in the live feed so
// the audience sees the agent fire alongside the rule outcomes. Same
// silent-on-error pattern: agent_decision may not be materialized yet.
func readFeedAgentDecisions(ctx context.Context, transferID string, since time.Time) []feedItem {
	var (
		rows pgx.Rows
		err  error
	)
	if transferID != "" {
		rows, err = xtdbClient.Query(ctx, `
			SELECT _system_from, transfer_id, action, escalation_target, model_id
			  FROM agent_decision
			 WHERE transfer_id = $1
			 ORDER BY _system_from DESC
			 LIMIT 20`, transferID)
	} else {
		rows, err = xtdbClient.Query(ctx, `
			SELECT _system_from, transfer_id, action, escalation_target, model_id
			  FROM agent_decision
			 ORDER BY _system_from DESC
			 LIMIT 20`)
	}
	if err != nil {
		return nil
	}
	defer rows.Close()

	var out []feedItem
	for rows.Next() {
		var t time.Time
		var tid, action, escTarget, modelID string
		if err := rows.Scan(&t, &tid, &action, &escTarget, &modelID); err != nil {
			continue
		}
		if !since.IsZero() && !t.After(since) {
			continue
		}
		out = append(out, feedItem{
			SystemTime: t,
			TransferID: tid,
			Source:     "agent_decision",
			Label:      action,
			Detail:     fmt.Sprintf("%s · %s", escTarget, modelID),
		})
	}
	return out
}

func sortDesc(items []feedItem) {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j-1].SystemTime.Before(items[j].SystemTime); j-- {
			items[j-1], items[j] = items[j], items[j-1]
		}
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("control plane: write json: %v", err)
	}
}
