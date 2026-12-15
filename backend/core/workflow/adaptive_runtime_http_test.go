package workflow

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAdaptiveOptimizerDistinguishesInvalidOutputFromServiceFailure(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"invalid_output", 422, `{"detail":{"code":"WORKFLOW_OPTIMIZER_INVALID_OUTPUT","message":"PRIVATE_MODEL_TEXT"}}`, "模型返回的调整方案格式不符合要求，本次方案未应用"},
		{"evaluation_timeout", 504, `{"detail":{"code":"WORKFLOW_OPTIMIZER_TIMEOUT"}}`, "动态评估证据准备或模型调用超时，评估未完成"},
		{"unreadable_evidence", 422, `{"detail":{"code":"WORKFLOW_OPTIMIZER_EVIDENCE_UNAVAILABLE"}}`, "产物内容无法完整读取或未配置可用视觉模型，本次未判定通过或采用调整"},
		{"invalid_request", 422, `{"detail":[{"msg":"invalid request"}]}`, "workflow optimizer returned HTTP 422"},
		{"unavailable", 503, `PRIVATE_PROVIDER_DIAGNOSTIC`, "workflow optimizer returned HTTP 503"},
		{"model_quota", 503, `{"detail":{"code":"WORKFLOW_OPTIMIZER_MODEL_FAILED","failure":{"code":"balance_exhausted","provider_message":"PRIVATE"}}}`, "动态评估模型额度不足，评估未完成；恢复额度后可继续"},
		{"model_auth", 503, `{"detail":{"code":"WORKFLOW_OPTIMIZER_MODEL_FAILED","failure":{"code":"authentication_failed"}}}`, "动态评估模型鉴权或权限异常，请检查模型配置后继续"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != http.MethodPost || r.URL.Path != "/api/workflow/optimize" {
					t.Errorf("unexpected optimizer request: %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer server.Close()
			t.Setenv("LAZYMIND_CHAT_SERVICE_URL", server.URL)
			proposal, err := evaluateAdaptive(t.Context(), adaptiveEvaluation{SessionID: "session"})
			if err == nil || err.Error() != tc.want || len(proposal.Operations) != 0 {
				t.Fatalf("unexpected error or usable amendment: err=%v proposal=%+v", err, proposal)
			}
			if calls != 1 {
				t.Fatalf("invalid output triggered unbudgeted calls: %d", calls)
			}
		})
	}
}

func TestAdaptiveOptimizerPropagatesRemainingBudget(t *testing.T) {
	for _, budget := range []time.Duration{adaptiveEvaluationTimeout, 40 * time.Second, time.Second} {
		t.Run(budget.String(), func(t *testing.T) {
			calls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				var request adaptiveEvaluation
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
				}
				if request.TimeoutSeconds > budget.Seconds()-5 || request.TimeoutSeconds < budget.Seconds()-6 {
					t.Errorf("remaining budget not propagated: %v", request.TimeoutSeconds)
				}
				_, _ = w.Write([]byte(`{"comparison":{"preferred":"tie","reason":"same"}}`))
			}))
			defer server.Close()
			t.Setenv("LAZYMIND_CHAT_SERVICE_URL", server.URL)
			ctx, cancel := context.WithTimeout(t.Context(), budget)
			defer cancel()
			_, err := evaluateAdaptive(ctx, adaptiveEvaluation{Comparison: &adaptiveComparisonInput{}})
			if budget <= 5*time.Second {
				if calls != 0 || err == nil {
					t.Fatalf("expired budget dispatched: calls=%d, err=%v", calls, err)
				}
			} else if err != nil || calls != 1 {
				t.Fatalf("evaluation failed: calls=%d, err=%v", calls, err)
			}
		})
	}
}

func TestAdaptiveComparisonRequestOmitsAbsentOptionalLists(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		// FastAPI accepts an omitted optional list, but rejects JSON null with HTTP 422.
		for _, key := range []string{"references", "requirements", "criteria", "history"} {
			if value, ok := body[key]; ok && string(value) == "null" {
				t.Errorf("%s must not be null", key)
				w.WriteHeader(422)
				return
			}
		}
		if string(body["comparison"]) == "null" || body["comparison"] == nil {
			t.Error("missing comparison payload")
		}
		if strings.Contains(string(body["intent"]), "English") || !strings.Contains(string(body["intent"]), "Chinese") {
			t.Errorf("acceptance must use active requirements only: %s", body["intent"])
		}
		for _, key := range []string{"session_id", "step_id", "result", "intent", "workflow_yaml", "state_yaml", "artifacts"} {
			if _, ok := body[key]; !ok {
				t.Errorf("missing required field %s", key)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"comparison":{"preferred":"tie","reason":"same output"}}`))
	}))
	defer server.Close()
	t.Setenv("LAZYMIND_CHAT_SERVICE_URL", server.URL)
	proposal, err := evaluateAdaptive(t.Context(), adaptiveEvaluation{SessionID: "session",
		Intent:     `{"version":2,"constraints":["Chinese"],"superseded":["English"]}`,
		Comparison: &adaptiveComparisonInput{A: json.RawMessage(`[]`), B: json.RawMessage(`[]`)}})
	if err != nil || proposal.Comparison == nil {
		t.Fatalf("comparison request rejected: %v", err)
	}
}
