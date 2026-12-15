package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"lazymind/core/store"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"lazymind/core/common/orm"
)

func TestLibrarySelectionCheckpoint(t *testing.T) {
	db, c, _, _ := forkFixture(t, 1)
	if err := db.Model(&c).UpdateColumn("search_config", json.RawMessage(`{"dataset_ids":["old"],"top_k":9,"tags":["tag"]}`)).Error; err != nil {
		t.Fatal(err)
	}
	claim := func(seq int, config string) {
		id := fmt.Sprint(seq)
		target := chatPersistTarget{Seq: seq, LibrarySelection: explicitLibrarySelection(nil, json.RawMessage(config), c)}
		if err := registerForkableHistoryRun(context.Background(), db, c.ID, "new-"+id, "run-"+id, "question", target, json.RawMessage(`{}`)); err != nil {
			t.Fatal(err)
		}
	}
	claim(2, `{"dataset_list":[{"id":"infra"}],"top_k":3}`)
	claim(3, `{"confidence":0.5}`)
	sc := loadConversationSearchConfigForTest(t, db, c.ID)
	if fmt.Sprint(datasetIDsFromSearchConfig(sc)) != "[infra]" || sc["top_k"] != float64(9) || fmt.Sprint(sc["tags"]) != "[tag]" || sc["dataset_ids"] != nil {
		t.Fatal(sc)
	}
	claim(4, `{"dataset_list":[]}`)
	claim(2, `{"dataset_list":[{"id":"old"}]}`)
	sc = loadConversationSearchConfigForTest(t, db, c.ID)
	if list, ok := sc["dataset_list"].([]any); !ok || len(list) != 0 {
		t.Fatal(sc)
	}
}

func TestLibrarySelectionTemporaryOverrides(t *testing.T) {
	for _, raw := range []string{`{"input":[{"input_type":"file"}]}`, `{"workflow_context":{}}`, `{"document_context":{}}`, `{"filters":{"kb_id":["other"]}}`} {
		var req map[string]any
		if err := json.Unmarshal([]byte(raw), &req); err != nil {
			t.Fatal(err)
		}
		if explicitLibrarySelection(req, json.RawMessage(`{"dataset_list":[]}`), orm.Conversation{}) != nil {
			t.Fatal(raw)
		}
	}
}

func TestRestoreLegacyLibrarySelection(t *testing.T) {
	db := newConversationSearchConfigTestDB(t)
	seedConversationSearchConfigDataset(t, db, "infra", "owner")
	seedConversationWithSearchConfig(t, db, "chat", "owner", json.RawMessage(`{"dataset_list":[{"id":"old"}]}`))
	var c orm.Conversation
	if err := db.Where("id = ?", "chat").Take(&c).Error; err != nil {
		t.Fatal(err)
	}
	c.ChatTimes = 2
	for i, id := range []string{"old", "infra"} {
		h := orm.ChatHistory{ID: id, ConversationID: c.ID, Seq: i + 1, RunStatus: "completed", TimeMixin: orm.TimeMixin{CreateTime: c.UpdatedAt, UpdateTime: c.UpdatedAt}, Ext: json.RawMessage(fmt.Sprintf(`{"input":[{"input_type":"text"}],"conversation_config_snapshot":{"version":1,"completeness":"complete","filters":{"kb_id":[%q]}}}`, id))}
		if err := db.Create(&h).Error; err != nil {
			t.Fatal(err)
		}
	}
	read := func(conv orm.Conversation, expected string) {
		sc := loadConversationSearchConfigForTest(t, db, c.ID)
		restoreLegacyLibrarySelection(context.Background(), db, conv, sc)
		if fmt.Sprint(datasetIDsFromSearchConfig(sc)) != expected {
			t.Fatal(sc, expected)
		}
	}
	read(c, "[infra]")
	patched := c
	patched.UpdatedAt = c.UpdatedAt.Add(time.Second)
	read(patched, "[old]")
	clear := map[string]any{"dataset_list": []any{}}
	restoreLegacyLibrarySelection(context.Background(), db, c, clear)
	if len(datasetIDsFromSearchConfig(clear)) != 0 {
		t.Fatal(clear)
	}
	if err := db.Model(&orm.ChatHistory{}).Where("id = ?", "infra").UpdateColumn("ext", json.RawMessage(`{"mentions":[{}],"input":[{"input_type":"text"}],"conversation_config_snapshot":{"version":1,"completeness":"complete","filters":{"kb_id":["infra"]}}}`)).Error; err != nil {
		t.Fatal(err)
	}
	read(c, "[old]")
}

func TestLibrarySelectionOrdinaryChat(t *testing.T) {
	db, c, _, _ := forkFixture(t, 1)
	if err := db.Model(&c).UpdateColumn("enable_plugin", false).Error; err != nil {
		t.Fatal(err)
	}
	captured := make(chan string, 4)
	store.Init(db, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	for _, id := range []string{"old", "infra"} {
		seedConversationSearchConfigDataset(t, db, id, "u1")
	}
	if err := db.Model(&c).UpdateColumn("search_config", json.RawMessage(`{"dataset_list":[{"id":"old"}]}`)).Error; err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/scan/sources" {
			_, _ = w.Write([]byte(`{"items":[],"total":0}`))
			return
		}
		var request LazyChatRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		var ids []string
		if request.Retrieval.Filters != nil {
			ids = request.Retrieval.Filters.DatasetIDs
		}
		captured <- fmt.Sprint(ids)
		encoder := json.NewEncoder(w)
		_ = encoder.Encode(map[string]any{"code": 200, "data": map[string]any{"text": "answer"}})
		_ = encoder.Encode(map[string]any{"code": 200, "data": map[string]any{"runtime_event": runFinishedEvent(request.Conversation.RunID, RunTerminal{Status: "completed", Reason: "normal"})}})
	}))
	defer server.Close()
	t.Setenv("LAZYMIND_CHAT_SERVICE_URL", server.URL)
	t.Setenv("LAZYMIND_SCAN_CONTROL_PLANE_URL", server.URL)
	for _, step := range []struct{ list, want string }{{`[{"id":"infra"}]`, "[infra]"}, {"[]", "[]"}} {
		body := fmt.Sprintf(`{"conversation_id":%q,"input":[{"input_type":"text","text":"continue"}],"conversation":{"search_config":{"dataset_list":%s,"database_ids":[]}},"stream":true}`, c.ID, step.list)
		rec := httptest.NewRecorder()
		Chat(rec, sidechatRequest(http.MethodPost, "/api/core/chat", "u1", body, nil))
		sc := loadConversationSearchConfigForTest(t, db, c.ID)
		if rec.Code != 200 || fmt.Sprint(datasetIDsFromSearchConfig(sc)) != step.want {
			t.Fatalf("selection=%v status=%d response=%s", sc, rec.Code, rec.Body.String())
		}
		select {
		case got := <-captured:
			if got != step.want {
				t.Fatalf("actual filters %s, want %s", got, step.want)
			}
		default:
			t.Fatalf("no upstream request: %s", rec.Body.String())
		}
	}
}

func TestLibrarySelectionRevokeProtectsStoredContext(t *testing.T) {
	db, c, _, _ := forkFixture(t, 1)
	store.Init(db, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	seedConversationSearchConfigDataset(t, db, "live", "u1")
	seedConversationSearchConfigDataset(t, db, "revoked", "foreign")
	config := json.RawMessage(`{"dataset_list":[{"id":"live"},{"id":"missing"}],"dataset_ids":["revoked"]}`)
	if err := db.Model(&c).UpdateColumn("search_config", config).Error; err != nil {
		t.Fatal(err)
	}
	read := func(unavailable bool) {
		t.Helper()
		rec := httptest.NewRecorder()
		GetConversationDetail(rec, sidechatRequest(http.MethodGet, "/", "u1", "", map[string]string{"name": c.ID}))
		var resp struct {
			Conversation struct {
				Blocked      bool           `json:"library_scope_unavailable"`
				SearchConfig map[string]any `json:"search_config"`
			} `json:"conversation"`
		}
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &resp) != nil || resp.Conversation.Blocked != unavailable || fmt.Sprint(conversationSearchConfigDatasetIDs(resp.Conversation.SearchConfig)) != "[live]" {
			t.Fatalf("detail status %d: %s", rec.Code, rec.Body.String())
		}
	}
	read(true)
	for _, fields := range []string{`{}`, `{"dataset_list":[]}`, `{"dataset_list":[{"id":"live"}]}`} {
		var sc map[string]any
		if err := json.Unmarshal([]byte(fields), &sc); err != nil {
			t.Fatal(err)
		}
		if err := authorizeConversationSearchConfig(t.Context(), db, "u1", c.ID, sc); err != errKnowledgeBaseNotReadable {
			t.Fatalf("stored history must remain protected %v", err)
		}
	}
	if got := loadConversationSearchConfigForTest(t, db, c.ID); fmt.Sprint(conversationSearchConfigDatasetIDs(got)) != "[revoked live missing]" {
		t.Fatal(got)
	}
	if err := db.Model(&c).UpdateColumn("search_config", json.RawMessage(`{"dataset_list":[{"id":"live"}]}`)).Error; err != nil {
		t.Fatal(err)
	}
	read(false)
	if err := authorizeConversationSearchConfig(t.Context(), db, "u1", c.ID, map[string]any{"dataset_ids": []string{"revoked"}}); err != errKnowledgeBaseNotReadable {
		t.Fatal(err)
	}
}
