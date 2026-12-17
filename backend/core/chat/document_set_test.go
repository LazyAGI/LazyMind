package chat

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"lazymind/core/common/orm"
	"lazymind/core/store"
)

func TestDocumentSetSession(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	root := t.TempDir()
	t.Setenv("LAZYMIND_UPLOAD_ROOT", root)
	db := newChatExecutionTestDB(t).DB
	if err := db.AutoMigrate(&orm.Document{}, &orm.Dataset{}, &orm.ACLModel{}, &orm.UserGroupModel{}, &orm.VisibilityModel{}); err != nil {
		t.Fatal(err)
	}
	store.Init(db, nil, newRunDecisionTestStore(t))
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	seedAvailableChatModel(t, db, "u1", "provider-default", "group-default", "default", "OpenAI", "Models", "global-chat", "llm", true, "fixture-key")
	seedAvailableChatModel(t, db, "u1", "provider-reader", "group-reader", "reader", "OpenAI", "Models", "selected-chat", "llm", true, "fixture-key")
	seedSelectedChatModel(t, db, "u1", "default", false)
	seedConversationSearchConfigDataset(t, db, "a", "u1")
	seedConversationSearchConfigDataset(t, db, "b", "u1")
	seedConversationWithSearchConfig(t, db, "old", "u1", json.RawMessage("{}"))
	for i, name := range []string{"p.pdf", "q.md", "r.txt"} {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte([]string{"%PDF-1.4\n", "hello", "plain"}[i]), 0600); err != nil {
			t.Fatal(err)
		}
		meta, _ := json.Marshal(map[string]string{"stored_path": path, "original_filename": name})
		if err := db.Create(&orm.Document{ID: name[:1], DatasetID: []string{"a", "b", "b"}[i], DisplayName: name[:1], Ext: meta}).Error; err != nil {
			t.Fatal(err)
		}
	}
	upstream := make(chan map[string]any, 10)
	base := startChatToolsTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/authservice/auth/validate":
			if r.Header.Get("Authorization") == "Bearer revoked" {
				w.Write([]byte(`{"sub":"u1","permissions":["qa.read"]}`))
				return
			}
			w.Write([]byte(`{"data":{"sub":"u1","permissions":["document.read"]}}`))
		case "/api/chat/stream":
			var req map[string]any
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
				return
			}
			upstream <- req
			runID, _ := req["conversation"].(map[string]any)["run_id"].(string)
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.Write([]byte("{\"code\":200,\"data\":{\"text\":\"approved-answer\",\"sources\":[]}}\n"))
			json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"runtime_event": completedRunEvent(runID, true)}})
		default:
			w.Write([]byte(`{"items":[],"total":0}`))
		}
	}))
	t.Setenv("LAZYMIND_CHAT_SERVICE_URL", base)
	t.Setenv("LAZYMIND_AUTH_SERVICE_URL", base)
	t.Setenv("LAZYMIND_SCAN_CONTROL_PLANE_URL", base)
	const ids = `[{"dataset_id":"a","document_id":"p","file_name":"fake.md"},{"dataset_id":"b","document_id":"q"},{"dataset_id":"b","document_id":"r"}]`
	const set = `{"conversation_id":"new","query":"Compare","stream":true,"surface":"knowledge_document_preview","document_context":{"paper_assistant":true,"document_set":` + ids + `}}`
	token := "Bearer allowed"
	check := func(fn http.HandlerFunc, body, path string, status int) string {
		t.Helper()
		method := "POST"
		if body == "" {
			method = "GET"
		}
		req := httptest.NewRequest(method, "/api/core/conversations"+path, strings.NewReader(body))
		req = mux.SetURLVars(req, map[string]string{"name": "new", "conversation_id": "new"})
		req.Header.Set("X-User-Id", "u1")
		req.Header.Set("Authorization", token)
		rr := httptest.NewRecorder()
		fn(rr, req)
		if rr.Code != status {
			t.Fatalf("%s: want %d got %d %s", path, status, rr.Code, rr.Body.String())
		}
		return rr.Body.String()
	}
	chat := func(body string, status int) {
		t.Helper()
		response := check(ChatConversations, body, ":chat", status)
		if status != 200 {
			if len(upstream) != 0 {
				t.Fatal("unauthorized request reached model")
			}
			return
		}
		if !strings.Contains(response, "approved-answer") || len(upstream) != 1 {
			t.Fatalf("no answer: %s", response)
		}
		req := <-upstream
		encoded, _ := json.Marshal(req)
		if strings.Contains(string(encoded), `"skip_sensitive_filter":true`) || !strings.Contains(string(encoded), "selected-chat") || !strings.Contains(string(encoded), `"file_name":"p.pdf"`) || strings.Contains(string(encoded), "fake.md") || !strings.Contains(string(encoded), `"source_sha256"`) || !strings.Contains(string(encoded), `"use_memory":false`) || strings.Contains(string(encoded), root) || strings.Contains(string(encoded), `"enable_workflow":true`) || strings.Contains(string(encoded), `"mcp_config":[{`) {
			t.Fatalf("scope: %s", encoded)
		}
	}
	chat(strings.Replace(set, `"new"`, `"old"`, 1), 409)
	first := strings.Replace(set, `"stream":true`, `"stream":true,"initial_model_selection":{"mode":"fixed","source":"own","model_id":"reader"},"skip_sensitive_filter":true`, 1)
	chat(first, 200)
	var c orm.Conversation
	if err := db.Take(&c, "id=?", "new").Error; err != nil || c.ChatModelID == nil || *c.ChatModelID != "reader" || c.SourceType != documentSetSource || !c.IsEphemeral || c.EphemeralExpiresAt != nil || c.ChatExecutor != ChatExecutorLazyMind {
		t.Fatalf("session %+v: %v", c, err)
	}
	chat(strings.Replace(set, "Compare", "Follow-up", 1), 200)
	chat(strings.Replace(set, `"Compare"`, `"Follow-up","action":"CHAT_ACTION_REGENERATION"`, 1), 200)
	binding, err := resolveInitialChatModelBinding(t.Context(), db, "u1", nil)
	if err != nil || binding == nil || binding.ModelID == nil || *binding.ModelID != "default" {
		t.Fatalf("default changed: %+v %v", binding, err)
	}
	var count int64
	if err := db.Model(&orm.ChatHistory{}).Where("conversation_id=?", "new").Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("history %d %v", count, err)
	}
	detail := check(GetConversationDetail, "", "/new:detail", 200)
	if !strings.Contains(detail, `"document_set"`) || !strings.Contains(detail, "p.pdf") {
		t.Fatalf("scope missing %s", detail)
	}
	const list = "?view=document_set_history&document_set="
	if !strings.Contains(check(ListConversations, "", list+url.QueryEscape(ids), 200), "approved-answer") {
		t.Fatal("history missing")
	}
	if !strings.Contains(check(GetConversationHistory, "", "/new:history", 200), "approved-answer") {
		t.Fatal("no history")
	}
	if strings.Contains(check(ListConversations, "", list+url.QueryEscape(`[{"dataset_id":"a","document_id":"p"}]`), 200), "approved-answer") {
		t.Fatal("other scope returned")
	}
	chat(`{"conversation_id":"new","query":"escape"}`, 409)
	chat(strings.Replace(set, ids, `[{"dataset_id":"a","document_id":"p"}]`, 1), 409)
	chat(strings.Replace(set, `"query":`, `"filters":{},"query":`, 1), 400)
	chat(strings.Replace(set, `"query":`, `"workflow_control":{},"query":`, 1), 400)
	chat(strings.Replace(set, `"query":`, `"input":[{"uri":"fake"}],"query":`, 1), 400)
	check(PromoteConversation, "{}", "/new:promote", 409)
	check(CreateConversationFollowUp, `{"text":"bypass"}`, "/new/follow-ups", 404)
	check(ListConversationFollowUps, "", "/new/follow-ups", 404)
	check(SteerConversationFollowUp, "{}", "/new/follow-ups/x:steer", 404)
	check(ExportContextPrompt, `{"conversation_id":"new"}`, ":exportContextPrompt", 409)
	token = "Bearer revoked"
	chat(set, 403)
	check(GetConversationHistory, "", "/new:history", 403)
	check(ResumeChat, `{"conversation_id":"new"}`, ":resumeChat", 403)
	token = "Bearer allowed"
	if err := os.WriteFile(filepath.Join(root, "q.md"), []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	chat(set, 409)
	check(GetConversationDetail, "", "/new:detail", 409)
	if strings.Contains(check(ListConversations, "", list+url.QueryEscape(ids), 200), "approved-answer") {
		t.Fatal("stale answer after replacement")
	}
	if err := db.Model(&orm.Dataset{}).Where("id=?", "b").Update("create_user_id", "another").Error; err != nil {
		t.Fatal(err)
	}
	chat(set, 403)
	check(GetConversationHistory, "", "/new:history", 403)
}

func TestDocumentSetRejectInvalidScope(t *testing.T) {
	for _, s := range []string{`[]`, `null`, `[{}]`, `[{"dataset_id":"a","document_id":".."}]`, `[{"dataset_id":"a","document_id":"d","path":"x"}]`, `[{"dataset_id":"a","document_id":"d"},{"dataset_id":"a","document_id":"d"}]`} {
		if _, err := decodeDocumentSet([]byte(s)); err == nil {
			t.Fatal(s)
		}
	}
}
