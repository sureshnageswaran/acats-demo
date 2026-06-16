// File: acats-demo/models/types.go
package models

import "time"

// ==== Workflow I/O ====

type TransferInput struct {
	TransferID string // e.g. ACATS-TRF-8847 - matches seed data
	FailAt     string // Deprecated: kept for backwards compat with the
	                  // front desk and starter call sites. The unwind is
	                  // now data-driven via the Pedersohn/Peterson name
	                  // mismatch in external_identity for 8848. The
	                  // workflow no longer branches on this field.
}

type TransferResult struct {
	TransferID  string
	FinalState  string // "SETTLED" or "COMPENSATED"
	DecisionID  string // empty if not agent decision was made
	Compensated bool   // true if saga ran
}

// ==== Agent Decision ====
type AgentDecision struct {
	DecisionID       string
	TransferID       string
	DecisionType     string // e.g. "PARTIAL_DELIVERY_CLASSIFICATION"
	Action           string // SEGREGATE | RESUBMIT | ESCALATE | BLOCK | PROCEED
	Rationale        string
	PolicyCited      string // e.g. "rule-144-v2.0"
	Confidence       float64
	RestrictedCUSIPs []string
	ModelMetadata    ModelMeta
}

type ModelMeta struct {
	ModelID       string
	PromptVersion string
	TokensIn      int
	TokensOut     int
	LatencyMS     int
}

// === XTDB write payloads ===
type StateTransition struct {
	TransferID string
	NewState   string
	PriorState string
	WorkflowID string
	RunID      string
	CausedBy   string     // activity name or "workflow-internal"
	ValidFrom  *time.Time // nil = default to now (XTDB system time)
	// non-nil = explicit valid-time for bitemporal correction
}

// === State machine ===
const (
	StatePending                     = "PENDING"
	StateInitiated                   = "INITIATED"
	StateScreened                    = "SCREENED"
	StateAwaitingDelivery            = "AWAITING_DELIVERY"
	StatePartialDeliveryReconcilable = "PARTIAL_DELIVERY_RECONCILABLE"
	StateSettled                     = "SETTLED"
	StateVoided                      = "VOIDED"
	StateCompensationFailed          = "COMPENSATION_FAILED"
)

// === Agent actions ===
const (
	ActionSegregate = "SEGREGATE"
	ActionResubmit  = "RESUBMIT"
	ActionEscalate  = "ESCALATE"
	ActionBlock     = "BLOCK"
	ActionProceed   = "PROCEED"
)

// === Failure injection ===
const (
	FailAtScreenKYC = "screen_kyc"
	// future: FailAtSettlement = "settlement", etc.
)
