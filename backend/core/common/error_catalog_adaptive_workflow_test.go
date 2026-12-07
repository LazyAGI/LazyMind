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
	} {
		t.Run(tc.source, func(t *testing.T) {
			got := ResolveAppError(tc.source, tc.status)
			if got.Code != tc.code || got.HTTPStatus != tc.status || got.Message != tc.message || got.Detail != tc.detail {
				t.Fatalf("resolved error = %#v, want code %d, status %d, message %q, detail %#v", got, tc.code, tc.status, tc.message, tc.detail)
			}
		})
	}
}
