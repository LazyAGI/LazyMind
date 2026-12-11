package chat

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"

	"strings"
	"testing"

	"github.com/gorilla/mux"

	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/store"
)

func TestAgentProfileConversationLifecycle(t *testing.T) {
	db := newConversationTestDB(t).DB
	store.Init(db, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	const profile = "topic_explainer"
	settings := map[string]any{"chat_executor": "codex", "enable_workflow": true, "enable_subagent": true}
	ensure := func(id string, raw map[string]any) (*orm.Conversation, error) {
		c, _, err := ensureConversationWithWorkspace(t.Context(), db, id, "Question", nil, nil, "u1", "User", false, "", settings, nil, raw)
		return c, err
	}

	_, err := ensure("specialized", map[string]any{"agent_profile": "knowledge_explainer"})
	if err != nil {
		t.Fatal(err)
	}
	reloaded, err := ensure("specialized", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	var ext map[string]any
	if err := json.Unmarshal(reloaded.Ext, &ext); err != nil || ext["agent_profile"] != profile {
		t.Fatalf("saved Ext = %s, error = %v", reloaded.Ext, err)
	}
	if reloaded.ChatExecutor != "lazymind" || reloaded.EnableWorkflow == nil || *reloaded.EnableWorkflow ||
		reloaded.EnableSubagent == nil || *reloaded.EnableSubagent {
		t.Fatalf("unexpected saved execution policy: %+v", reloaded)
	}
	// Existing conversations may still store the profile under its original name.
	if err := db.Model(reloaded).Update("ext", json.RawMessage(`{"agent_profile":"knowledge_explainer"}`)).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := ensure("specialized", map[string]any{"agent_profile": profile}); err != nil {
		t.Fatalf("resume existing conversation with the current profile: %v", err)
	}

	for _, tt := range []struct {
		id     string
		value  any
		status int
	}{
		{"specialized", "", http.StatusConflict},
		{"specialized", "unknown", http.StatusBadRequest},
		{"new-invalid", nil, http.StatusBadRequest},
	} {
		_, err := ensure(tt.id, map[string]any{"agent_profile": tt.value})
		var appErr *common.AppError
		if !errors.As(err, &appErr) || appErr.HTTPStatus != tt.status {
			t.Fatalf("ensure %s with %v returned %v, expected HTTP %d", tt.id, tt.value, err, tt.status)
		}
	}
	if _, err := ensure("ordinary", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := ensure("ordinary", map[string]any{"agent_profile": profile}); err == nil {
		t.Fatal("ordinary conversation accepted a profile switch")
	}

	for path, handler := range map[string]http.HandlerFunc{
		"/api/core/conversations/specialized":        GetConversation,
		"/api/core/conversations/specialized:detail": GetConversationDetail,
		"/api/core/conversations":                    ListConversations,
	} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("X-User-Id", "u1")
		r = mux.SetURLVars(r, map[string]string{"name": "specialized"})

		w := httptest.NewRecorder()
		handler(w, r)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"agent_profile":"topic_explainer"`) {
			t.Errorf("%s returned status %d, body %s", path, w.Code, w.Body.String())
		}
	}
}

func TestAgentProfileForwardedWithHistoryAndFiles(t *testing.T) {
	req := buildLazyChatRequest(map[string]any{
		"agent_profile": "topic_explainer",
		"query":         "Continue",
		"history":       []map[string]any{{"role": "user", "content": "Original question"}},
		"files":         map[string][]string{"1": {"/uploads/reference.pdf"}},
	})
	encoded, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		Conversation map[string]any `json:"conversation"`
	}
	if err := json.Unmarshal(encoded, &body); err != nil || body.Conversation["agent_profile"] != "topic_explainer" {
		t.Fatalf("missing nested profile: %s, error = %v", encoded, err)
	}
	if len(req.Message.History) != 1 || req.Message.History[0].Content != "Original question" || len(req.Message.Files["1"]) != 1 {
		t.Fatalf("history and files not preserved: %+v", req.Message)
	}
}

func TestAgentProfileChatAndContextUseSavedPolicy(t *testing.T) {
	db := newSidechatTestDB(t)
	seedAvailableChatModel(t, db, "u1", "provider", "group", "model", "OpenAI", "Group", "gpt-5", "llm", true, "test-key")
	seedSelectedChatModel(t, db, "u1", "model", false)
	uploadRoot := t.TempDir()
	t.Setenv("LAZYMIND_UPLOAD_ROOT", uploadRoot)
	owned := filepath.Join(uploadRoot, "tmp", "users", "u1", "files", "owned", "source.txt")
	foreign := filepath.Join(uploadRoot, "tmp", "users", "u2", "files", "foreign", "private.txt")
	sidechatTestUploadedFile(t, db, "owned", "u1", "", owned)
	sidechatTestUploadedFile(t, db, "foreign", "u2", "", foreign)
	t.Setenv("LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN", "core-test-internal")
	requests := make(chan LazyChatRequest, 8)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case contextUsagePath, contextPromptPath, streamChatPath:
			if r.Header.Get("X-LazyMind-Internal-Token") != "core-test-internal" {
				t.Error("specialized request missing Core internal authentication")
				w.WriteHeader(http.StatusForbidden)
				return
			}
			var req LazyChatRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			requests <- req
			switch r.URL.Path {
			case contextUsagePath:
				_ = json.NewEncoder(w).Encode(ContextUsageResponse{EstimatedTokens: 13})
			case contextPromptPath:
				_ = json.NewEncoder(w).Encode(ContextPromptResponse{PromptMarkdown: "profile prompt"})
			case streamChatPath:
				w.Header().Set("Content-Type", "application/x-ndjson")
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "msg": "success", "data": map[string]any{"text": "answer"}})
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "msg": "success", "data": map[string]any{"runtime_event": completedRunEvent(req.Conversation.RunID, false)}})
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	t.Setenv("LAZYMIND_CHAT_SERVICE_URL", upstream.URL)

	send := func(handler http.HandlerFunc, path string, fields map[string]any) *httptest.ResponseRecorder {
		t.Helper()
		fields["conversation_id"] = "profile-chat"
		if fields["input"] == nil {
			fields["input"] = []map[string]any{{"input_type": "text", "text": "Explain eigenvectors"}}
		}
		fields["enable_workflow"] = true
		fields["enable_subagent"] = true
		fields["mentions"] = []map[string]any{
			{"type": "skill", "resource_id": "unavailable-skill"},
			{"type": "tool", "resource_id": "unavailable-tool"},
			{"type": "workflow", "resource_id": "unavailable-workflow"},
		}
		body, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		r := sidechatRequest(http.MethodPost, path, "u1", string(body), nil)
		w := httptest.NewRecorder()
		handler(w, r)
		return w
	}
	assertForwarded := func(w *httptest.ResponseRecorder, wantHistory bool) {
		t.Helper()
		if w.Code != http.StatusOK {
			t.Fatalf("HTTP %d: %s", w.Code, w.Body.String())
		}
		select {
		case req := <-requests:
			if req.Conversation.AgentProfile != "topic_explainer" || req.Conversation.UserID != "u1" ||
				req.Conversation.ConversationID != "profile-chat" {
				t.Fatalf("incorrect upstream profile or identity: %+v", req.Conversation)
			}
			if req.Workflow.EnableWorkflow == nil || *req.Workflow.EnableWorkflow ||
				req.Agent.EnableSubagent == nil || *req.Agent.EnableSubagent {
				t.Fatalf("workflow or subagent was enabled: %+v %+v", req.Workflow, req.Agent)
			}
			if len(req.Agent.AvailableSkills) != 0 || len(req.Agent.LoadedSkills) != 0 ||
				len(req.ExplicitResources.SkillNames) != 0 || len(req.ExplicitResources.WorkflowRefs) != 0 ||
				strings.Contains(req.Message.Query, "unavailable-") {
				t.Fatalf("generic resource context reached the specialized agent: %+v", req)
			}
			if wantHistory && len(req.Message.History) == 0 {
				t.Fatal("previous turn omitted from follow-up")
			}
			if len(req.Message.Files["1"]) != 1 || req.Message.Files["1"][0] != owned {
				t.Fatalf("owned attachment missing from upstream files: %+v", req.Message.Files)
			}
		default:
			t.Fatal("request was not sent upstream")
		}
	}

	chatPath := "/api/core/conversations:chat"
	assertForwarded(send(ChatConversations, chatPath, map[string]any{
		"agent_profile": "topic_explainer", "action": "next",
		"input": []map[string]any{
			{"input_type": "text", "text": "Explain eigenvectors"},
			{"input_type": "file", "uri": owned},
		},
		"initial_conversation_settings": map[string]any{"chat_executor": "codex"},
		"conversation":                  map[string]any{"display_name": "Eigenvectors"},
	}), false)
	assertForwarded(send(ChatConversations, chatPath, map[string]any{"action": "next"}), true)
	assertForwarded(send(ChatConversations, chatPath, map[string]any{"action": "CHAT_ACTION_REGENERATION"}), true)
	for path, handler := range map[string]http.HandlerFunc{
		"/api/core/conversations:estimateContextUsage": EstimateContextUsage,
		"/api/core/conversations:exportContextPrompt":  ExportContextPrompt,
	} {
		assertForwarded(send(handler, path, map[string]any{}), true)
		if w := send(handler, path, map[string]any{"agent_profile": ""}); w.Code != http.StatusConflict {
			t.Errorf("%s accepted profile switch: %d %s", path, w.Code, w.Body.String())
		}
	}
	if w := send(ChatConversations, chatPath, map[string]any{"files": []string{foreign}}); w.Code != http.StatusForbidden {
		t.Fatalf("foreign attachment response: %d %s", w.Code, w.Body.String())
	}
	if len(requests) != 0 {
		t.Fatal("rejected request reached the algorithm")
	}
}
