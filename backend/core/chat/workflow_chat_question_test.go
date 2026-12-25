package chat

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"lazymind/core/common/orm"
	"lazymind/core/state"
	"lazymind/core/store"
	"lazymind/core/workflow/displaystate"
)

// Persist the actual Chat stream and answer, then read the panel as a reload would.
func TestWorkflowMaterialQuestionReload(t *testing.T) {
	db := newSkillPolicyTestDB(t)
	t.Chdir(t.TempDir())
	stateStore, err := state.NewSQLiteStore(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	store.Init(db.DB, nil, stateStore)
	t.Cleanup(func() { store.Init(nil, nil, nil); _ = stateStore.Close() })
	const id = "material-question"
	sidechatTestConversation(t, db.DB, id, "owner", id)
	choices := []string{"使用现有材料", "补充说明", "__ask_user_other__"}
	question := map[string]any{"id": "q1", "text": "是否补充素材？", "type": "single", "choices": choices, "required": false, "allow_other": true, "choice_policy": "seed"}
	card := map[string]any{"ask_id": id, "questions": []any{question}}
	frames := make(chan string, 1)
	frames <- algorithmFrame(t, map[string]any{"ask_pending": card})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/chat/stream" {
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}, "tool_groups": []any{}, "data": map[string]any{"items": []any{}}})
			return
		}
		var req LazyChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		select {
		case frame := <-frames:
			fmt.Fprintln(w, frame)
		default:
		}
		fmt.Fprintln(w, runFinishedFrame(t, req.Conversation.RunID))
	}))
	defer server.Close()
	for _, name := range []string{"LAZYMIND_CHAT_SERVICE_URL", "LAZYMIND_AUTH_SERVICE_URL", "LAZYMIND_SCAN_CONTROL_PLANE_URL"} {
		t.Setenv(name, server.URL)
	}
	post := func(body map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		body["conversation_id"] = id
		body["stream"] = true
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := sidechatRequest(http.MethodPost, "/api/core/conversations:chat", "owner", string(raw), nil)
		req.Header.Set("Origin", "http://localhost:8090")
		w := httptest.NewRecorder()
		ChatConversations(w, req)
		return w
	}
	initial := post(map[string]any{"query": "生成幻灯片"})
	var history orm.ChatHistory
	if err := db.Where("conversation_id = ?", id).Order("seq DESC").First(&history).Error; err != nil || history.RunStatus != "completed" {
		t.Fatalf("initial chat: %v %s", err, initial.Body.String())
	}
	session := orm.WorkflowSession{ID: id, ConversationID: id, CreateUserID: "owner", WorkflowID: "ppt-workflow", Status: "active", ControllerHost: "lazymind", TriggerHistoryID: history.ID, CurrentStepID: "collect", StateVersion: 9}
	if err := db.Create(&session).Error; err != nil {
		t.Fatal(err)
	}
	if view, err := displaystate.Read(db.DB, session); err != nil || view.Status != "waiting_input" || view.InputRequest != nil || view.ChatHistoryID != history.ID {
		t.Fatalf("reloaded question: %+v %v", view, err)
	}
	answer := map[string]any{"id": "q1", "type": "single", "text": question["text"], "choices": choices, "custom_choices": choices, "answer": map[string]any{"type": "single", "value": choices[0]}}
	body := map[string]any{"query": "是否补充素材？: 使用现有材料", "workflow_context": map[string]any{"session_id": id}, "ask_answers_structured": map[string]any{"ask_id": id, "questions": []any{answer}}}
	response := post(body)
	var reloaded orm.ChatHistory
	if err := db.First(&reloaded, "id = ?", history.ID).Error; err != nil {
		t.Fatal(err)
	}
	var ext map[string]any
	if json.Unmarshal(reloaded.Ext, &ext) != nil || ext["ask_answered"] != true {
		t.Fatalf("not consumed: %s %s", reloaded.Ext, response.Body.String())
	}
	if view, err := displaystate.Read(db.DB, session); err != nil || view.Status == "waiting_input" {
		t.Fatalf("answered question still pending: %+v %v", view, err)
	}
	if replay := post(body); replay.Code != http.StatusBadRequest {
		t.Fatalf("replayed answer admitted: %d", replay.Code)
	}
}
