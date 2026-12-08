package controlpolicy

import "testing"

func TestAdmissionSeparatesReviewExecutionAndLifecycle(t *testing.T) {
	for _, tt := range []struct {
		name  string
		facts Facts
		state string
		begin bool
	}{
		{"automatic", Facts{Status: "active"}, "continue", true},
		{"native executor", Facts{Status: "active", ActiveAttempts: 1, NativeAttempts: 1}, "awaiting_executor", false},
		{"native review drain", Facts{Status: "active", PendingReviews: 1, ActiveAttempts: 1, NativeAttempts: 1}, "draining", false},
		{"human", Facts{Status: "waiting", PendingReviews: 1}, "awaiting_user", false},
		{"parallel drain", Facts{Status: "active", PendingReviews: 2, ActiveAttempts: 1}, "draining", false},
		{"last step review", Facts{Status: "completed", PendingReviews: 1}, "awaiting_user", false},
		{"stopped", Facts{Status: "stopped", PendingReviews: 1}, "stopped", false},
		{"unbound", Facts{Status: "active", BindingRequired: true}, "binding_required", false},
		{"bound", Facts{Status: "active", BindingRequired: true, Bound: true}, "continue", true},
		{"failed", Facts{Status: "failed"}, "failed", false},
		{"failed retry available", Facts{Status: "failed", AutomaticRetryAvailable: true}, "continue", true},
		{"failed retry draining", Facts{Status: "failed", AutomaticRetryAvailable: true, ActiveAttempts: 1}, "failed", false},
		{"failed retry review", Facts{Status: "failed", AutomaticRetryAvailable: true, PendingReviews: 1}, "awaiting_user", false},
		{"failed retry unbound", Facts{Status: "failed", AutomaticRetryAvailable: true, BindingRequired: true}, "binding_required", false},
		{"stopped retry", Facts{Status: "stopped", AutomaticRetryAvailable: true}, "stopped", false},
		{"independent assessment", Facts{Status: "active", AssessmentPending: true}, "awaiting_assessment", false},
		{"final assessment", Facts{Status: "completed", AssessmentPending: true}, "awaiting_assessment", false},
		{"stopped during assessment", Facts{Status: "stopped", AssessmentPending: true}, "stopped", false},
		{"review before assessment", Facts{Status: "completed", PendingReviews: 1, AssessmentPending: true}, "awaiting_user", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			state, admission := Decide(tt.facts)
			if state != tt.state || admission.CanBegin != tt.begin {
				t.Fatalf("got %s %+v", state, admission)
			}
		})
	}
}

func TestUnknownDeliveryCannotBeBlindlyRetried(t *testing.T) {
	if CanSettleDelivery("unknown", "pending") || CanSettleDelivery("accepted", "superseded") {
		t.Fatal("an ambiguous or accepted action must not be resent as a fresh action")
	}
	if !CanSettleDelivery("unknown", "accepted") || !CanSettleDelivery("dispatching", "unknown") {
		t.Fatal("delivery reconciliation is missing")
	}
}
