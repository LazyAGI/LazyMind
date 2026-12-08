// Package controlpolicy owns workflow admission independently of hosts and storage.
package controlpolicy

const Protocol = "workflow.control.v1"

// MaxAutomaticStepAttempts includes the initial execution; explicit user retries
// use a separate control path and do not consume this budget.
const MaxAutomaticStepAttempts = 3

type Facts struct {
	Status                  string
	Dismissed               bool
	PendingReviews          int64
	PendingInput            bool
	ActiveAttempts          int64
	NativeAttempts          int64
	BindingRequired         bool
	Bound                   bool
	AutomaticRetryAvailable bool
	AssessmentPending       bool
}

type Admission struct {
	CanBegin bool   `json:"can_begin"`
	Reason   string `json:"reason,omitempty"`
}

func Decide(f Facts) (continuation string, admission Admission) {
	if f.Dismissed || f.Status == "stopped" {
		return "stopped", Admission{Reason: "session_stopped"}
	}
	if f.BindingRequired && !f.Bound {
		return "binding_required", Admission{Reason: "binding_required"}
	}
	if f.PendingInput {
		if f.ActiveAttempts > 0 {
			return "draining", Admission{Reason: "input_required"}
		}
		return "awaiting_user", Admission{Reason: "input_required"}
	}
	if f.PendingReviews > 0 {
		if f.ActiveAttempts > 0 {
			return "draining", Admission{Reason: "review_pending"}
		}
		return "awaiting_user", Admission{Reason: "review_pending"}
	}
	if f.AssessmentPending {
		return "awaiting_assessment", Admission{Reason: "adaptive_assessment_pending"}
	}
	if f.Status == "completed" {
		return "completed", Admission{Reason: "session_completed"}
	}
	if f.Status == "failed" {
		if f.AutomaticRetryAvailable && f.ActiveAttempts == 0 {
			return "continue", Admission{CanBegin: true}
		}
		return "failed", Admission{Reason: "recovery_required"}
	}
	if f.NativeAttempts > 0 {
		return "awaiting_executor", Admission{Reason: "native_execution_active"}
	}
	return "continue", Admission{CanBegin: true}
}

// Delivery transitions never turn an ambiguous send into an automatic retry.
func CanSettleDelivery(from, to string) bool {
	if from == to {
		return true
	}
	switch from {
	case "pending":
		return to == "dispatching" || to == "superseded"
	case "dispatching":
		return to == "accepted" || to == "failed" || to == "unknown"
	case "unknown":
		return to == "accepted"
	default:
		return false
	}
}
