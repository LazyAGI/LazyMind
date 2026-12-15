package facade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"lazymind/core/common/orm"
)

func TestRunLogDiagnosticsUsesPersistedMetadataAndSafeFailureSummary(t *testing.T) {
	h, db := testHandler(t)
	if err := db.AutoMigrate(&orm.WorkflowSession{}, &orm.WorkflowSessionStep{}, &orm.ChatHistory{}, &orm.WorkflowRevision{}); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Add(-time.Minute)
	for _, row := range []any{
		&orm.WorkflowSession{ID: "run", CreateUserID: "owner", Status: "failed", CreatedAt: start, UpdatedAt: start,
			WorkflowID: "ppt-workflow", WorkflowRevisionID: "pinned-revision", WorkflowRevisionNo: 3,
			WorkflowMode: "dynamic", ApprovalMode: "auto", WorkflowRemoteRoot: "PRIVATE_PATH",
			ConversationID: "conversation", TriggerHistoryID: "trigger"},
		&orm.ChatHistory{ID: "trigger", ConversationID: "conversation",
			Ext:       json.RawMessage(`{"model_route":{"model_id":"recorded-model","provider_id":"recorded-provider","api_key":"PRIVATE_KEY"}}`),
			TimeMixin: orm.TimeMixin{CreateTime: start, UpdateTime: start}},
		&orm.WorkflowRevision{ID: "pinned-revision", CompiledGraph: json.RawMessage(`{"runtime":{"execution":{"model_executor":"external-agent"}},"nodes":{"background":{"capabilities":["image_generator"],"prompt":"PRIVATE_PROMPT"}}}`)},
		&orm.WorkflowSessionStep{ID: "attempt", SessionID: "run", StepID: "background", Status: "failed",
			TerminalCode: "CAPABILITY_UNAVAILABLE", CreatedAt: start, UpdatedAt: start,
			ResultJSON: `{"summary":"PRIVATE_PROVIDER_STACK"}`},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	w := httptest.NewRecorder()
	req := request(http.MethodGet, "/workflow-sessions/run/log-export", "owner", nil)
	h.SessionAccess(http.HandlerFunc(h.RunLogs)).ServeHTTP(w, mux.SetURLVars(req, map[string]string{"session_id": "run"}))
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, `"workflow_revision_id":"pinned-revision"`) ||
		!strings.Contains(body, `"trigger_chat_model":{"model_id":"recorded-model","provider_id":"recorded-provider"}`) ||
		!strings.Contains(body, `"capabilities_by_step":{"background":["image_generator"]}`) ||
		!strings.Contains(body, "native_executor_version") ||
		!strings.Contains(body, "The executor could not access a capability required by this step.") ||
		strings.Contains(body, "PRIVATE_") {
		t.Fatalf("unexpected export %d: %s", w.Code, body)
	}
}
