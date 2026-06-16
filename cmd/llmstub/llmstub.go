// File: acats-demo/cmd/llmstub/llmstub.go
//
// Stub LLM service for the ACATS demo.
//
// Stands in for a real model endpoint (Anthropic, internal hosted, etc.)
// during stage demos. The contract is deliberately shaped to look like a
// real inference API: POST a JSON request with a prompt and metadata,
// get back a JSON response with structured output, token counts, and
// latency. The activity that calls this service does not know or care
// that the body is canned — swapping this stub for a real model call is
// a config change, not a code change.
//
// What this proves on stage:
//   - The activity makes a real HTTP call across a real network boundary.
//   - Temporal's retry / timeout semantics around an external service
//     call are genuine. If this process is down when the activity fires,
//     Temporal retries per its policy.
//   - The integration point — the JSON contract — is the same shape that
//     would carry a real model response in production.
//
// What it does not pretend to be:
//   - An actual language model. Behavior is a switch on a key field
//     (CUSIP for /v1/classify, policy_code for /v1/triage). If asked,
//     the answer is "deterministic stub today; the activity contract
//     is the integration point."
//
// Endpoints:
//
//   POST /v1/classify
//      Rule 144 / restricted-asset classification. Switch on CUSIP.
//      (Used by the optional Rule 144 segment; not part of the
//      8847/8848 demo flows.)
//
//   POST /v1/triage
//      Rejection triage. Switch on policy_code. Returns the
//      recommended next-action for an ops analyst, with rationale.
//      Used by the 8848 saga's validate-fail branch — agent advises,
//      saga still compensates. The agent's job is the human-judgment
//      gap: is a name mismatch a phonetic variant, an identity issue,
//      or a data-quality problem in onboarding? That decision lands
//      in XTDB next to the rule outcomes, with the rationale captured.
//
//   GET /healthz
//      Liveness probe.
//
// Run from project root:
//
//   go run ./cmd/llmstub
//
// Listens on :8092 by default. Override with LLMSTUB_ADDR.
package main

import (
	"encoding/json"
	"log"
	"math/rand"
	"net/http"
	"os"
	"sync"
	"time"
)

const (
	defaultAddr = ":8092"
	modelID     = "claude-sonnet-4-stub"

	// Simulated inference window. Tuned to feel like a real model call
	// without dragging the demo. The jitter is deliberate — varying
	// run-to-run latency reads as "alive" in a way a fixed sleep doesn't.
	minLatencyMS = 1400
	maxLatencyMS = 1800
)

// ─── Wire types: classify ───────────────────────────────────────────────

type ClassificationRequest struct {
	TransferID    string `json:"transfer_id"`
	CUSIP         string `json:"cusip"`
	Ticker        string `json:"ticker"`
	Issuer        string `json:"issuer"`
	Restriction   string `json:"restriction"`
	PromptVersion string `json:"prompt_version"`
}

type ClassificationResponse struct {
	DecisionID  string   `json:"decision_id"`
	Action      string   `json:"action"`
	Rationale   string   `json:"rationale"`
	Evidence    []string `json:"evidence"`
	PolicyCited string   `json:"policy_cited"`
	Confidence  float64  `json:"confidence"`
	Usage       Usage    `json:"usage"`
}

// ─── Wire types: triage ────────────────────────────────────────────────

// TriageRequest is what the triage activity POSTs to /v1/triage when a
// deterministic rule has rejected a transfer.
//
// The agent's job here is NOT to second-guess the rule — FINRA 11870
// has fired, the transfer IS rejected. The agent decides what HAPPENS
// NEXT: escalate to which ops queue, recommend client outreach,
// recommend internal data-quality review, etc. That's the human
// judgment substitute the rule can't provide.
type TriageRequest struct {
	TransferID    string `json:"transfer_id"`
	PolicyCode    string `json:"policy_code"`     // e.g. "FINRA_11870_MISMATCH"
	OurName       string `json:"our_name"`        // our internal record
	TheirName     string `json:"their_name"`      // delivering firm record
	TaxIDMatch    bool   `json:"tax_id_match"`    // do the SSNs agree?
	PromptVersion string `json:"prompt_version"`  // e.g. "rejection-triage-v1.0"
}

// TriageResponse is the structured recommendation returned to the
// activity. Action is a recommended NEXT STEP for ops, not a
// regulatory determination.
type TriageResponse struct {
	DecisionID       string   `json:"decision_id"`
	Action           string   `json:"action"`             // ESCALATE_TO_OPS | CLIENT_OUTREACH | DATA_QUALITY_REVIEW | REJECT_FINAL
	Rationale        string   `json:"rationale"`
	Evidence         []string `json:"evidence"`
	EscalationTarget string   `json:"escalation_target"`  // e.g. "ops_l2_identity_review"
	Confidence       float64  `json:"confidence"`
	PolicyCited      string   `json:"policy_cited"`
	Usage            Usage    `json:"usage"`
}

type Usage struct {
	ModelID   string `json:"model_id"`
	TokensIn  int    `json:"tokens_in"`
	TokensOut int    `json:"tokens_out"`
	LatencyMS int    `json:"latency_ms"`
}

// ─── Server ─────────────────────────────────────────────────────────────

type failOnceState struct {
	mu    sync.Mutex
	fired map[string]bool
}

func newFailOnceState() *failOnceState {
	return &failOnceState{fired: make(map[string]bool)}
}

func (f *failOnceState) shouldFail(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fired[key] {
		return false
	}
	f.fired[key] = true
	return true
}

func main() {
	addr := os.Getenv("LLMSTUB_ADDR")
	if addr == "" {
		addr = defaultAddr
	}

	failState := newFailOnceState()

	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", handleHealthz)
	mux.HandleFunc("/v1/classify", handleClassify(failState))
	mux.HandleFunc("/v1/triage", handleTriage(failState))

	log.Printf("llmstub: listening on %s (model=%s)", addr, modelID)
	log.Fatal(http.ListenAndServe(addr, mux))
}

// ─── Handlers ───────────────────────────────────────────────────────────

func handleHealthz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":  "ok",
		"model":   modelID,
		"version": "stub-2",
	})
}

func handleClassify(failState *failOnceState) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		var req ClassificationRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid request body: "+err.Error(), http.StatusBadRequest)
			return
		}
		if req.CUSIP == "" {
			http.Error(w, "cusip is required", http.StatusBadRequest)
			return
		}

		if r.URL.Query().Get("fail_once") == "true" && failState.shouldFail("classify:"+req.CUSIP) {
			log.Printf("llmstub: returning one-shot 503 for cusip=%s (fail_once)", req.CUSIP)
			http.Error(w, "transient upstream error (simulated)", http.StatusServiceUnavailable)
			return
		}

		started := time.Now()
		latency := time.Duration(minLatencyMS+rand.Intn(maxLatencyMS-minLatencyMS)) * time.Millisecond
		time.Sleep(latency)

		resp := classify(req)
		resp.Usage.LatencyMS = int(time.Since(started).Milliseconds())

		log.Printf("llmstub: classified transfer=%s cusip=%s → %s (%dms)",
			req.TransferID, req.CUSIP, resp.Action, resp.Usage.LatencyMS)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(resp)
	}
}

func handleTriage(failState *failOnceState) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		var req TriageRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid request body: "+err.Error(), http.StatusBadRequest)
			return
		}
		if req.TransferID == "" {
			http.Error(w, "transfer_id is required", http.StatusBadRequest)
			return
		}
		if req.PolicyCode == "" {
			http.Error(w, "policy_code is required", http.StatusBadRequest)
			return
		}

		if r.URL.Query().Get("fail_once") == "true" && failState.shouldFail("triage:"+req.TransferID) {
			log.Printf("llmstub: returning one-shot 503 for transfer=%s (fail_once)", req.TransferID)
			http.Error(w, "transient upstream error (simulated)", http.StatusServiceUnavailable)
			return
		}

		started := time.Now()
		latency := time.Duration(minLatencyMS+rand.Intn(maxLatencyMS-minLatencyMS)) * time.Millisecond
		time.Sleep(latency)

		resp := triage(req)
		resp.Usage.LatencyMS = int(time.Since(started).Milliseconds())

		log.Printf("llmstub: triaged transfer=%s policy=%s → %s (%dms)",
			req.TransferID, req.PolicyCode, resp.Action, resp.Usage.LatencyMS)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(resp)
	}
}

// ─── Canned classifications: classify (unchanged) ───────────────────────

func classify(req ClassificationRequest) ClassificationResponse {
	switch req.CUSIP {
	case "R144000A1":
		return ClassificationResponse{
			DecisionID:  newDecisionID(),
			Action:      "SEGREGATE",
			PolicyCited: "rule-144-v2.0",
			Confidence:  0.92,
			Rationale: "Position is marked Rule 144 on the incoming TIF. " +
				"Delivering firm attestation places acquisition at 2024-02-15, " +
				"satisfying the one-year holding period. Client's affiliate " +
				"status terminated 2025-09-30, currently non-affiliate. " +
				"Position may transfer in-kind; restriction notation should " +
				"persist for future resale review unless legend removal is " +
				"completed.",
			Evidence: []string{
				"Acquisition date: 2024-02-15 (private placement)",
				"Holding period: satisfied (>12 months as of transfer date)",
				"Affiliate status: non-affiliate since 2025-09-30",
				"Delivering firm attestation: position transferable in-kind",
			},
			Usage: Usage{ModelID: modelID, TokensIn: 847, TokensOut: 312},
		}
	case "R144000B2":
		return ClassificationResponse{
			DecisionID:  newDecisionID(),
			Action:      "ESCALATE",
			PolicyCited: "rule-144-v2.0",
			Confidence:  0.88,
			Rationale: "Position is marked Rule 144. Delivering firm " +
				"attestation places acquisition at 2025-08-22; one-year " +
				"holding period is not yet satisfied as of transfer date. " +
				"Position cannot transfer for resale until 2026-08-22. " +
				"Escalating to compliance for in-kind segregation review.",
			Evidence: []string{
				"Acquisition date: 2025-08-22 (private placement)",
				"Holding period: NOT satisfied (<12 months as of transfer date)",
				"Affiliate status: non-affiliate (verified)",
				"Earliest eligible resale date: 2026-08-22",
			},
			Usage: Usage{ModelID: modelID, TokensIn: 812, TokensOut: 287},
		}
	case "R144000C3":
		return ClassificationResponse{
			DecisionID:  newDecisionID(),
			Action:      "BLOCK",
			PolicyCited: "rule-144-v2.0",
			Confidence:  0.94,
			Rationale: "Position is marked Rule 144. Holding period is " +
				"satisfied (acquisition 2023-11-10), but delivering firm " +
				"attestation confirms client is a current affiliate of the " +
				"issuer. Volume, manner-of-sale, current public information, " +
				"and Form 144 filing constraints all apply. Blocking pending " +
				"counsel review and Form 144 confirmation.",
			Evidence: []string{
				"Acquisition date: 2023-11-10 (private placement)",
				"Holding period: satisfied",
				"Affiliate status: CURRENT affiliate (board member)",
				"Form 144 filing: not on record; required prior to resale",
			},
			Usage: Usage{ModelID: modelID, TokensIn: 891, TokensOut: 341},
		}
	default:
		if req.Restriction == "RULE_144" {
			return ClassificationResponse{
				DecisionID:  newDecisionID(),
				Action:      "SEGREGATE",
				PolicyCited: "rule-144-v2.0",
				Confidence:  0.75,
				Rationale: "Position is marked Rule 144 but no specific " +
					"counterparty attestation is on record. Segregating " +
					"pending delivering firm response.",
				Evidence: []string{
					"Restriction code: RULE_144 (from incoming TIF)",
					"Acquisition date: unknown",
					"Holding period: unverified",
					"Affiliate status: unverified",
				},
				Usage: Usage{ModelID: modelID, TokensIn: 640, TokensOut: 198},
			}
		}
		return ClassificationResponse{
			DecisionID:  newDecisionID(),
			Action:      "PROCEED",
			PolicyCited: "rule-144-v2.0",
			Confidence:  0.99,
			Rationale: "No restriction flags present on incoming TIF. " +
				"Position may proceed through standard settlement.",
			Evidence: []string{
				"Restriction code: NONE",
				"No Rule 144 review required",
			},
			Usage: Usage{ModelID: modelID, TokensIn: 412, TokensOut: 96},
		}
	}
}

// ─── Canned triage decisions ────────────────────────────────────────────

// triage is the "model" for rejection triage. Switches on policy_code,
// then on contextual signals (tax_id_match in particular) to choose
// the recommended next action.
//
// The rationale is written in the voice an experienced ops analyst
// would use — naming the regulatory hook, the operational risk, and
// the recommended path. That phrasing is what will land in the
// Control Plane's agent-decision panel and what regulators will see
// in the audit trail.
func triage(req TriageRequest) TriageResponse {
	switch req.PolicyCode {
	case "FINRA_11870_MISMATCH":
		// The headline 8848 case. Same SSN, slightly different name.
		// Phonetic-variant pattern (Peterson/Pedersohn) — almost
		// certainly a transcription difference at one of the two firms,
		// not an identity event. Recommend ops L2 review and client
		// outreach to confirm legal name on file.
		if req.TaxIDMatch {
			return TriageResponse{
				DecisionID:       newDecisionID(),
				Action:           "ESCALATE_TO_OPS",
				EscalationTarget: "ops_l2_identity_review",
				PolicyCited:      "rejection-triage-v1.0",
				Confidence:       0.87,
				Rationale: "FINRA 11870 name mismatch with tax ID match suggests a " +
					"phonetic spelling variant or transcription error at " +
					"onboarding rather than an identity discrepancy. The names " +
					"are similar in pronunciation and the tax IDs are identical. " +
					"Recommended action: route to L2 identity review for ops " +
					"analyst to contact client, confirm legal name on government " +
					"ID, correct internal record if appropriate, and resubmit. " +
					"Do not auto-correct — name discrepancies are a Reg S-ID " +
					"flag and require a documented human review.",
				Evidence: []string{
					"Internal record: \"" + req.OurName + "\"",
					"Delivering firm record: \"" + req.TheirName + "\"",
					"Tax ID match: TRUE (same SSN on both sides)",
					"Pattern: phonetic variant or transcription error (not identity event)",
					"Reg S-ID: name corrections require documented human review",
				},
				Usage: Usage{ModelID: modelID, TokensIn: 1124, TokensOut: 387},
			}
		}
		// Names disagree AND tax IDs disagree — different person.
		// Recommend hard reject and fraud review. Not the demo path
		// today, but the activity ought to handle the alternative.
		return TriageResponse{
			DecisionID:       newDecisionID(),
			Action:           "REJECT_FINAL",
			EscalationTarget: "fraud_review",
			PolicyCited:      "rejection-triage-v1.0",
			Confidence:       0.94,
			Rationale: "FINRA 11870 name mismatch with tax ID also mismatched " +
				"indicates this is not the same person on both sides. " +
				"This is not a data-quality issue — the delivering firm " +
				"appears to be holding an account belonging to a different " +
				"individual. Recommended action: final reject, route to " +
				"fraud review, do not contact client until fraud team " +
				"clears.",
			Evidence: []string{
				"Internal record: \"" + req.OurName + "\"",
				"Delivering firm record: \"" + req.TheirName + "\"",
				"Tax ID match: FALSE (different SSNs)",
				"Pattern: distinct individual, not data-quality issue",
				"Risk surface: account takeover or impersonation",
			},
			Usage: Usage{ModelID: modelID, TokensIn: 1098, TokensOut: 412},
		}
	default:
		// Fallback for any future policy code we haven't tuned a
		// response for. Send to generic ops review.
		return TriageResponse{
			DecisionID:       newDecisionID(),
			Action:           "ESCALATE_TO_OPS",
			EscalationTarget: "ops_l1_review",
			PolicyCited:      "rejection-triage-v1.0",
			Confidence:       0.65,
			Rationale: "Rejection triage: policy " + req.PolicyCode + " was " +
				"violated. No specific triage path is configured for this " +
				"policy code. Routing to L1 ops review for analyst " +
				"determination of next steps.",
			Evidence: []string{
				"Policy code: " + req.PolicyCode,
				"No specialized triage configured",
				"Default routing: L1 ops review",
			},
			Usage: Usage{ModelID: modelID, TokensIn: 740, TokensOut: 198},
		}
	}
}

func newDecisionID() string {
	return "DEC-" + time.Now().UTC().Format("20060102T150405.000")
}