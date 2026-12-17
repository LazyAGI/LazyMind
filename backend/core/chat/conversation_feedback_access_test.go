package chat

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/store"
)

func TestFeedBackChatHistoryRequiresLiveOwnedConversation(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	db := orm.MigrateTestDB(t, &orm.Conversation{}, &orm.ChatHistory{}).DB
	store.Init(db, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC().Truncate(time.Second)
	for _, id := range []string{"owned", "other", "deleted", "restricted", "transfer", "rebound", "converted", "trashed"} {
		c := orm.Conversation{ID: id, BaseModel: orm.BaseModel{CreateUserID: "alice"}}
		switch id {
		case "other":
			c.CreateUserID = "bob"
		case "deleted":
			c.DeletedAt = &now
		case "restricted":
			documentSet{{DatasetID: "lib", DocumentID: "pdf", SHA256: strings.Repeat("1", 64)}}.bind(&c)
		}
		must(db.Create(&c).Error)
		must(db.Create(&orm.ChatHistory{ID: "h-" + id, ConversationID: id, Seq: 1, FeedBack: 1, Reason: "existing", ExpectedAnswer: "expected", Ext: json.RawMessage(`{"meta":"private"}`), TimeMixin: orm.TimeMixin{CreateTime: now, UpdateTime: now}}).Error)
	}
	// Simulate changes between the initial lookup and the regeneration checkpoint.
	var inject func()
	must(db.Callback().Query().After("gorm:query").Register("feedback:permission-change", func(tx *gorm.DB) {
		if tx.Statement.Table == "chat_histories" && inject != nil {
			change := inject
			inject = nil
			change()
		}
	}))
	send := func(id, user string, status int, change func()) {
		t.Helper()
		inject = change
		body, _ := json.Marshal(map[string]any{"history_id": "h-" + id, "type": "UNLIKE", "reason": "replacement", "expected_answer": "new"})
		r := httptest.NewRequest(http.MethodPost, "/conversations:feedBackChatHistory", strings.NewReader(string(body)))
		r.Header.Set("X-User-Id", user)
		w := httptest.NewRecorder()
		FeedBackChatHistory(w, r)
		if inject != nil || w.Code != status || strings.Contains(w.Body.String(), "private") {
			t.Fatalf("%s: unexpected %d %s", id, w.Code, w.Body.String())
		}
		if id == "missing" {
			return
		}
		var h orm.ChatHistory
		must(db.Where("id=?", "h-"+id).Take(&h).Error)
		if status == http.StatusOK {
			if h.FeedBack != 2 || h.Reason != "replacement" || h.ExpectedAnswer != "new" {
				t.Fatalf("owned feedback missing: %+v", h)
			}
		} else if h.FeedBack != 1 || h.Reason != "existing" || h.ExpectedAnswer != "expected" || string(h.Ext) != `{"meta":"private"}` || !h.UpdateTime.Equal(now) {
			t.Fatalf("denied write changed %s: %+v", id, h)
		}
	}
	send("owned", "", 401, nil)
	for _, id := range []string{"other", "deleted", "restricted", "missing"} {
		send(id, "alice", 404, nil)
	}
	send("transfer", "alice", 404, func() {
		must(db.Model(&orm.Conversation{}).Where("id=?", "transfer").Update("create_user_id", "bob").Error)
	})
	send("converted", "alice", 404, func() {
		must(db.Model(&orm.Conversation{}).Where("id=?", "converted").Update("source_type", documentSetSource).Error)
	})
	send("trashed", "alice", 404, func() { must(db.Model(&orm.Conversation{}).Where("id=?", "trashed").Update("deleted_at", now).Error) })
	send("rebound", "alice", 404, func() {
		must(db.Model(&orm.ChatHistory{}).Where("id=?", "h-rebound").Update("conversation_id", "other").Error)
	})
	send("owned", "alice", 200, nil)
}
