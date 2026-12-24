package common

import (
	"net/http"
	"testing"
)

func TestAdaptiveWorkflowErrorsResolveWithoutLosingContext(t *testing.T) {
	for _, tc := range []struct {
		source  string
		status  int
		code    int
		message string
		detail  any
	}{
		{"initial workflow version is read-only", http.StatusConflict, 2006014, "Initial workflow version is read-only", nil},
		{"workflow changed; reload before saving or publishing", http.StatusConflict, 2006095, "Workflow changed; reload before saving or publishing", nil},
		{"产物文件在评估期间发生变化，本次评估不可用于调整工作流", http.StatusConflict, 2006013, "Artifact files changed during assessment; reassess before adjusting the workflow", nil},
		{"workflow optimizer returned HTTP 503", http.StatusBadGateway, 2006084, "The workflow optimizer returned an HTTP error", "workflow optimizer returned HTTP 503"},
		{"publication validation failed: missing result", http.StatusBadRequest, 2006101, "Publication validation failed", "missing result"},
		{"cannot publish skip of approval step review", http.StatusBadRequest, 2006074, "Cannot publish a workflow that skips an approval step", "cannot publish skip of approval step review"},
		{"cannot publish skip of draft with conditional or multiple successors; edit its reusable routing first", http.StatusBadRequest, 2006077, "The skipped step has conditional or multiple successors; edit its reusable routing first", "cannot publish skip of draft with conditional or multiple successors; edit its reusable routing first"},
		{"cannot publish skip of draft: required output is unavailable", http.StatusBadRequest, 2006076, "The skip cannot be converted into a reusable workflow", "required output is unavailable"},
		{"input repair omitted a future reader: compose", http.StatusBadRequest, 2006232, "Input repair omitted a future reader", "compose"},
		{"repair references a stale or unrelated artifact", http.StatusConflict, 2006205, "The repair references a stale or unrelated artifact; inspect the current revision", nil},
		{"过程修复额度已用完，保留预算用于最终交付修复", http.StatusConflict, 2006236, "Process repair allowance is exhausted; the remaining budget is reserved for final delivery repair", nil},
		{"动态评估证据准备或模型调用超时，评估未完成", http.StatusGatewayTimeout, 2006221, "Workflow assessment timed out while preparing evidence or calling the model", nil},
		{"save adjustment revision for session session-1: database unavailable", http.StatusInternalServerError, 2006217, "Failed to save the workflow adjustment revision", "database unavailable"},
		{"reuse material outline revision revision-1 in session session-1: record not found", http.StatusConflict, 2006241, "The referenced workflow material revision is unavailable", "record not found"},
		{"retain outputs: step compose artifact revision-1 is not its current published output", http.StatusConflict, 2006238, "Failed to retain workflow outputs", "step compose artifact revision-1 is not its current published output"},
	} {
		t.Run(tc.source, func(t *testing.T) {
			base, _ := splitErrorMessage(tc.source)
			entry, ok := lookupErrorCatalog(base)
			if !ok || entry.HTTPStatus != tc.status {
				t.Fatalf("catalog entry = %#v, want HTTP status %d", entry, tc.status)
			}
			got := ResolveAppError(tc.source, tc.status)
			if got.Code != tc.code || got.HTTPStatus != tc.status || got.Message != tc.message || got.Detail != tc.detail {
				t.Fatalf("resolved error = %#v, want code %d, status %d, message %q, detail %#v", got, tc.code, tc.status, tc.message, tc.detail)
			}
		})
	}
}
