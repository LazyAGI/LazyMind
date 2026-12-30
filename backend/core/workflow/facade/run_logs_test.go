package facade

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/controlstore"
)

func TestRunLogsExportFiltersOwnerCutoffAndPayloads(t *testing.T) {
	h, db := testHandler(t)
	if err := db.AutoMigrate(&orm.WorkflowSession{}, &orm.WorkflowSessionStep{}, &orm.SubAgentTask{}, &orm.SubAgentStep{}, &orm.ChatHistory{}); err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Add(-time.Minute).Truncate(time.Millisecond)
	cutoff := start.Add(3 * time.Second)
	for _, row := range []any{
		&orm.WorkflowSession{ID: "run", ConversationID: "conversation", TriggerHistoryID: "trigger", CreateUserID: "owner", Status: "completed", CreatedAt: start, UpdatedAt: cutoff.Add(time.Second)},
		&orm.ChatHistory{ID: "trigger", ConversationID: "conversation", RawContent: "Bound prompt", Result: "<think><tool_call>PRIVATE_TOOL</tool_call>PRIVATE_REASONING</think>Visible answer",
			TimeMixin: orm.TimeMixin{CreateTime: start, UpdateTime: start.Add(time.Second)}},
		&orm.ChatHistory{ID: "unrelated", Seq: 1, ConversationID: "conversation", RawContent: "PRIVATE_UNRELATED",
			TimeMixin: orm.TimeMixin{CreateTime: start, UpdateTime: start}},
		&orm.WorkflowSessionStep{ID: "attempt", SessionID: "run", StepID: "search", Attempt: 1, TaskID: "task",
			Status: "succeeded", CreatedAt: start, UpdatedAt: cutoff.Add(time.Second)},
		&orm.SubAgentTask{ID: "task", CreateUserID: "owner", CreatedAt: start, StartedAt: &start,
			InputSlots: json.RawMessage(`[]`), OutputSlots: json.RawMessage(`[]`)},
		&orm.SubAgentStep{ID: "call", TaskID: "task", Role: "assistant", CreatedAt: start.Add(time.Second),
			Content: json.RawMessage(`{"tool_calls":[{"id":"c1","function":{"name":"search","arguments":"PRIVATE_ARGUMENT"}}],"text":"PRIVATE_MESSAGE"}`)},
		&orm.SubAgentStep{ID: "failure", TaskID: "task", Role: "tool", Seq: 1, CreatedAt: start.Add(2 * time.Second),
			Content: json.RawMessage(`{"tool_results":[{"tool_call_id":"c1","result":{"isError":true,"error":{"message":"Search timed out","stack":"at search.go:42\nX-Auth-Token: PRIVATE_CREDENTIAL\nclient_secret: -----BEGIN PRIVATE KEY-----\nPRIVATE_MULTILINE_CREDENTIAL\n-----END PRIVATE KEY-----"},"content":"PRIVATE_RESULT"}}]}`)},
		&orm.SubAgentStep{ID: "wrapped", TaskID: "task", Role: "tool", Seq: 3, CreatedAt: start.Add(2 * time.Second),
			Content: json.RawMessage(`{"tool_results":[{"name":"ppt_run_stage","result":"{\"ok\":false,\"value\":\"renderer exited with code 17\"}"}]}`)},
		&orm.SubAgentStep{ID: "late", TaskID: "task", Role: "assistant", Seq: 2, CreatedAt: cutoff.Add(time.Second),
			Content: json.RawMessage(`{"tool_calls":[{"id":"c2","name":"LATE_TOOL"}]}`)},
		&orm.WorkflowEvent{SessionID: "run", OwnerUserID: "owner", EventType: "control.changed", CreatedAt: start.Add(time.Second),
			PayloadJSON: json.RawMessage(`{"kind":"resume","message":"PRIVATE_EVENT"}`)},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	handler := h.SessionAccess(http.HandlerFunc(h.RunLogs))
	read := func(owner, query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := request(http.MethodGet, "/workflow-sessions/run/log-export?cutoff_ms="+strconv.FormatInt(cutoff.UnixMilli(), 10)+query, owner, nil)
		handler.ServeHTTP(w, mux.SetURLVars(req, map[string]string{"session_id": "run"}))
		return w
	}
	if w := read("another-owner", "&include_conversation=true"); w.Code != http.StatusForbidden {
		t.Fatalf("another owner got %d", w.Code)
	}
	w := read("owner", "")
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, "control.changed.resume") ||
		!strings.Contains(body, `"tool":"search"`) || !strings.Contains(body, `"error_code":"TOOL_ERROR"`) ||
		!strings.Contains(body, `"duration_ms":1000`) || !strings.Contains(body, `"conversation_id":"conversation"`) ||
		!strings.Contains(body, `"correlation_version":1`) ||
		!strings.Contains(body, `"attempt_id":"attempt","task_id":"task"`) || strings.Contains(body, "PRIVATE_") ||
		!strings.Contains(body, `"error_detail":"renderer exited with code 17"`) ||
		!strings.Contains(body, `"error_detail":"Search timed out"`) || !strings.Contains(body, "at search.go:42") ||
		strings.Contains(body, "Bound prompt") || strings.Contains(body, "Visible answer") ||
		strings.Contains(body, "LATE_TOOL") || strings.Contains(body, `"status":"succeeded"`) {
		t.Fatalf("unexpected export %d: %s", w.Code, body)
	}
	body = read("owner", "&include_conversation=true").Body.String()
	if !strings.Contains(body, "Bound prompt") || !strings.Contains(body, "Visible answer") || strings.Contains(body, "PRIVATE_") {
		t.Fatalf("unexpected scoped conversation data: %s", body)
	}
}

func TestRunLogFieldsReportTruncation(t *testing.T) {
	var row runLog
	raw, err := json.Marshal(map[string]string{"error_message": strings.Repeat("字", 700), "stack": strings.Repeat("s", 8192)})
	if err != nil {
		t.Fatal(err)
	}
	row.readFailure(raw)
	if len(row.TruncatedFields) != 1 || row.TruncatedFields[0] != "error_detail" || !strings.HasSuffix(row.ErrorDetail, "…") {
		t.Fatalf("unexpected truncation fields: %v", row.TruncatedFields)
	}
	if got := visibleLogAnswer("Visible before <think><tool_call>hidden</tool_call>still hidden"); got != "Visible before " {
		t.Fatalf("unclosed reasoning escaped the visible answer filter: %q", got)
	}
}

func TestHostLogGrantIsScopedToRunOwnerAndBinding(t *testing.T) {
	now := time.Unix(1800000000, 0)
	binding := controlstore.Binding{Provider: "codex", ConnectorID: "connector", DriverSession: "driver", CredentialHash: "private-hash"}
	grant := issueHostLogGrant("run", "owner", binding, now, now, false)
	if cutoff, ok := verifyHostLogGrant(grant, "run", "owner", binding, now); !ok || cutoff != now.UnixMilli() {
		t.Fatalf("valid grant rejected, cutoff %d", cutoff)
	}
	index := strings.LastIndexByte(grant, '.')
	if _, ok := verifyHostLogGrant(grant[:index]+".conversation"+grant[index:], "run", "owner", binding, now); ok {
		t.Fatal("accepted unsigned conversation scope")
	}
	if _, ok := verifyHostLogGrant(issueHostLogGrant("run", "owner", binding, now, now, true), "run", "owner", binding, now); !ok {
		t.Fatal("rejected signed conversation scope")
	}
	if _, ok := verifyHostLogGrant(grant, "another-run", "owner", binding, now); ok {
		t.Fatal("accepted grant from another run")
	}
	if _, ok := verifyHostLogGrant(grant, "run", "another-owner", binding, now); ok {
		t.Fatal("accepted grant from another owner")
	}
	if _, ok := verifyHostLogGrant(grant, "run", "owner", binding, now.Add(hostLogGrantLifetime)); ok {
		t.Fatal("accepted expired grant")
	}
	binding.DriverSession = "new-driver"
	if _, ok := verifyHostLogGrant(grant, "run", "owner", binding, now); ok {
		t.Fatal("accepted grant after a binding change")
	}
}
