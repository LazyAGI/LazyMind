package chat

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"lazymind/core/common/orm"
	"lazymind/core/store"
)

func TestDocumentSetGeneralConversationIsolation(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	db := orm.MigrateTestDB(t, &orm.Conversation{}, &orm.ChatHistory{}).DB
	store.Init(db, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	for _, id := range []string{"private", "ordinary", "other-owner"} {
		c := orm.Conversation{ID: id, BaseModel: orm.BaseModel{CreateUserID: "alice"}}
		if id == "private" {
			documentSet{{DatasetID: "library", DocumentID: "source", SHA256: strings.Repeat("1", 64)}}.bind(&c)
		}
		if id == "other-owner" {
			c.CreateUserID = "bob"
		}
		if err := db.Create(&c).Error; err != nil {
			t.Fatal(err)
		}
		h := orm.ChatHistory{ConversationID: id, ID: "h-" + id, Seq: 1, RunStatus: "completed", Result: id + " answer\n```editable\nknown\n```"}
		if err := db.Create(&h).Error; err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest("POST", "/", nil)
	ctx := req.Context()
	for _, ids := range [][]string{nil, {"private"}, {"ordinary", "private", "other-owner"}} {
		conv, byID, err := loadConversationsForExport(req, "alice", ExportConversationsRequest{ConversationIDs: ids}, time.Time{}, time.Time{})
		want := 1
		if len(ids) == 1 {
			want = 0
		}
		if err != nil || len(conv) != want || len(byID) != want || want == 1 && (conv[0].ID != "ordinary" || len(byID["ordinary"]) != 1) {
			t.Fatalf("export %v: %v %v %v", ids, conv, byID, err)
		}
	}
	if out, err := mentionedConversationContext(ctx, db, "alice", "active", []string{"ordinary", "private"}); err == nil || out != "" {
		t.Fatalf("mixed mention exposed %q", out)
	}
	if out, err := mentionedConversationContext(ctx, db, "alice", "active", []string{"ordinary"}); err != nil || !strings.Contains(out, "ordinary answer") {
		t.Fatalf("ordinary mention %q %v", out, err)
	}
	prior := []orm.ChatHistory{{Ext: json.RawMessage(`{"mentions":[{"type":"conversation","resource_id":"private"}]}`)}}
	if out := buildMentionResourceContext(ctx, db, "alice", prior, map[string]any{"mentions": []chatMention{{Type: "conversation", ResourceID: "ordinary"}}}); strings.Contains(out, "private") || !strings.Contains(out, "ordinary") {
		t.Fatal(out)
	}
	for _, id := range []string{"private", "ordinary"} {
		data, _ := json.Marshal(map[string]string{"conversation_id": id, "history_id": "h-" + id, "base_content": "known", "content": "edited"})
		request := httptest.NewRequest("PATCH", "/", strings.NewReader(string(data)))
		request.Header.Set("X-User-Id", "alice")
		rec := httptest.NewRecorder()
		PatchEditableBlock(rec, request)
		var h orm.ChatHistory
		if err := db.Where("id=?", "h-"+id).Take(&h).Error; err != nil {
			t.Fatal(err)
		}
		if id == "private" && (rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "answer") || strings.Contains(h.Result, "edited")) || id == "ordinary" && (rec.Code != 200 || !strings.Contains(h.Result, "edited")) {
			t.Fatalf("%s: %d %s %s", id, rec.Code, rec.Body.String(), h.Result)
		}
	}
}
