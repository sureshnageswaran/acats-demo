// File: acats-demo/activities/triage.go
//
// TriageRejection — advisory agent activity that runs AFTER a
// deterministic rule has rejected a transfer, BEFORE the saga
// compensation fires. Captures a recommended next-action for ops
// (escalate, client outreach, fraud review, final reject) and the
// rationale, then persists the decision as an agent_decision row in
// XTDB so it lands in the audit trail next to the rule outcomes.
//
// Why this activity exists, in one sentence:
//
//   The deterministic rule says WHETHER the transfer complied with
//   regulation. The agent says WHAT HAPPENS NEXT, with reasoning a
//   human would use. Different jobs.
//
// What this activity does:
//
//   1. Reads the validate-time context for this transfer from the
//      canonical FINRA 11870 join (our name, their name, tax ID match).
//      Same SQL the validate activity ran — we re-read rather than
//      pass via workflow input so the activity is self-contained and
//      Temporal event history doesn't carry redundant payloads.
//
//   2. POSTs that context to the LLM stub at /v1/triage. The stub
//      returns a structured decision: Action, Rationale, Evidence,
//      EscalationTarget, Confidence, plus model usage metadata.
//
//   3. Writes an agent_decision row to XTDB capturing the full
//      decision. The Control Plane reads this and renders the
//      "agent recommendation" panel in the 8848 view.
//
// Failure mode — important:
//
//   This activity is ADVISORY. Triage failure does NOT gate the saga.
//   If the LLM stub is down, slow, or returns garbage:
//     - We log loudly
//     - We do NOT return an error
//     - The workflow continues to compensation as if triage never ran
//
//   Returning an error would block the saga unwind on an advisory
//   step, which inverts the architectural intent. The deterministic
//   rule ALREADY decided the regulatory outcome. The agent is
//   layered on top to recommend the next operational step. If the
//   agent is unavailable, the worst case is that ops doesn't get a
//   recommendation and falls back to its existing process.
//
// HTTP timeout is bounded tightly (5s) so a hung stub doesn't pin
// a Temporal activity slot waiting for the StartToCloseTimeout to
// fire.

package activities

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"go.temporal.io/sdk/activity"
)

// LLMStubAddr is the base URL for the LLM stub. Configurable so the
// worker can be pointed at a real model endpoint or a different host.
// Falls back to the local default.
func llmStubURL() string {
	if v := os.Getenv("LLMSTUB_URL"); v != "" {
		return v
	}
	return "http://localhost:8092"
}

// TriageRequest mirrors cmd/llmstub.TriageRequest exactly. Duplicated
// here rather than imported because cmd/llmstub is a separate main
// binary and we don't want activities to depend on it.
type triageRequest struct {
	TransferID    string `json:"transfer_id"`
	PolicyCode    string `json:"policy_code"`
	OurName       string `json:"our_name"`
	TheirName     string `json:"their_name"`
	TaxIDMatch    bool   `json:"tax_id_match"`
	PromptVersion string `json:"prompt_version"`
}

// triageResponse mirrors cmd/llmstub.TriageResponse.
type triageResponse struct {
	DecisionID       string   `json:"decision_id"`
	Action           string   `json:"action"`
	Rationale        string   `json:"rationale"`
	Evidence         []string `json:"evidence"`
	EscalationTarget string   `json:"escalation_target"`
	Confidence       float64  `json:"confidence"`
	PolicyCited      string   `json:"policy_cited"`
	Usage            struct {
		ModelID   string `json:"model_id"`
		TokensIn  int    `json:"tokens_in"`
		TokensOut int    `json:"tokens_out"`
		LatencyMS int    `json:"latency_ms"`
	} `json:"usage"`
}

func TriageRejection(ctx context.Context, transferID string, policyCode string) error {
	logger := activity.GetLogger(ctx)
	logger.Info("Triaging rejection", "transferID", transferID, "policyCode", policyCode)

	if transferID == "" {
		return fmt.Errorf("transferID cannot be empty")
	}
	if policyCode == "" {
		return fmt.Errorf("policyCode cannot be empty")
	}

	// ─── 1. Re-read the rejection context ──────────────────────────────
	//
	// The same canonical FINRA 11870 join validate uses. We need our
	// internal name, the delivering firm's external name, and the
	// tax-ID-match boolean to feed the agent. Reading from XTDB rather
	// than carrying the values through workflow input keeps the
	// Temporal event history slim and the activity self-contained.
	const sql = `
		SELECT
			c.legal_name     AS our_name,
			ei.external_name AS delivering_firm_name,
			(c.tax_id = ei.external_tax_id) AS tax_id_match
		FROM transfer t
		JOIN client c             ON c._id = t.internal_client_id
		JOIN external_identity ei ON ei.internal_client_id = t.internal_client_id
		                         AND ei.external_firm_id   = t.delivering_firm_id
		WHERE t._id = $1
	`
	var (
		ourName    string
		theirName  string
		taxIDMatch bool
	)
	err := XTDB().QueryRow(ctx, sql, transferID).Scan(&ourName, &theirName, &taxIDMatch)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			logger.Warn("triage: no transfer context found, skipping triage",
				"transferID", transferID)
			return nil
		}
		// Treat as advisory: log and continue. The saga should not be
		// blocked because we couldn't read context for an advisory step.
		logger.Error("triage: failed to read rejection context (continuing without triage)",
			"transferID", transferID, "err", err)
		return nil
	}

	// ─── 2. Call the agent ─────────────────────────────────────────────
	body := triageRequest{
		TransferID:    transferID,
		PolicyCode:    policyCode,
		OurName:       ourName,
		TheirName:     theirName,
		TaxIDMatch:    taxIDMatch,
		PromptVersion: "rejection-triage-v1.0",
	}
	bodyJSON, err := json.Marshal(body)
	if err != nil {
		logger.Error("triage: marshal request (continuing without triage)",
			"transferID", transferID, "err", err)
		return nil
	}

	httpCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(
		httpCtx, http.MethodPost,
		llmStubURL()+"/v1/triage",
		bytes.NewReader(bodyJSON),
	)
	if err != nil {
		logger.Error("triage: build request (continuing without triage)",
			"transferID", transferID, "err", err)
		return nil
	}
	req.Header.Set("Content-Type", "application/json")

	httpStarted := time.Now()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		logger.Error("triage: stub call failed (continuing without triage)",
			"transferID", transferID, "err", err)
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		logger.Error("triage: stub returned non-200 (continuing without triage)",
			"transferID", transferID, "status", resp.StatusCode)
		return nil
	}

	var decision triageResponse
	if err := json.NewDecoder(resp.Body).Decode(&decision); err != nil {
		logger.Error("triage: decode response (continuing without triage)",
			"transferID", transferID, "err", err)
		return nil
	}
	logger.Info("triage: agent decision received",
		"transferID", transferID,
		"action", decision.Action,
		"confidence", decision.Confidence,
		"latencyMS", decision.Usage.LatencyMS,
		"wallClockMS", time.Since(httpStarted).Milliseconds(),
	)

	// ─── 3. Persist the decision ───────────────────────────────────────
	//
	// The agent_decision table materializes on first INSERT. The row
	// captures the full decision including the model metadata so the
	// audit trail records WHICH model produced the recommendation,
	// WHEN, and WITH WHAT prompt version — the Control Plane surfaces
	// this in the agent panel.
	id := fmt.Sprintf("ADC-%s-%s",
		transferID,
		time.Now().Format("20060102T150405.000Z0700"))

	// Pack model metadata into the row alongside the decision content.
	// XTDB is schemaless so we just throw structured fields in.
	row := map[string]any{
		"_id":               id,
		"transfer_id":       transferID,
		"decision_type":     "REJECTION_TRIAGE",
		"triggering_policy": policyCode,
		"action":            decision.Action,
		"escalation_target": decision.EscalationTarget,
		"rationale":         decision.Rationale,
		"evidence":          decision.Evidence,
		"confidence":        decision.Confidence,
		"policy_cited":      decision.PolicyCited,
		"model_id":          decision.Usage.ModelID,
		"prompt_version":    body.PromptVersion,
		"tokens_in":         decision.Usage.TokensIn,
		"tokens_out":        decision.Usage.TokensOut,
		"latency_ms":        decision.Usage.LatencyMS,
		"decision_id":       decision.DecisionID,
	}
	if err := XTDB().Insert(ctx, "agent_decision", row); err != nil {
		// Even the write is advisory — log loudly but don't fail the saga.
		logger.Error("triage: write agent_decision row failed (continuing without triage)",
			"transferID", transferID, "err", err)
		return nil
	}
	logger.Info("Agent decision persisted",
		"transferID", transferID,
		"rowID", id,
		"action", decision.Action,
	)
	return nil
}