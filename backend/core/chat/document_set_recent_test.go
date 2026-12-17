package chat

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/doc"
	"lazymind/core/store"
)

func TestRecentDocumentSets(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	root := t.TempDir()
	t.Setenv("LAZYMIND_UPLOAD_ROOT", root)
	db := newChatExecutionTestDB(t).DB
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.AutoMigrate(&orm.Document{}, &orm.Dataset{}, &orm.ACLModel{}, &orm.UserGroupModel{}, &orm.VisibilityModel{}))
	store.Init(db, nil, newRunDecisionTestStore(t))
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") == "Bearer revoked" {
			w.Write([]byte(`{"sub":"alice","permissions":["qa.read"]}`))
			return
		}
		w.Write([]byte(`{"data":{"sub":"alice","permissions":["document.read"]}}`))
	}))
	defer auth.Close()
	t.Setenv("LAZYMIND_AUTH_SERVICE_URL", auth.URL)
	file := func(id string) doc.ReaderSource {
		seedConversationSearchConfigDataset(t, db, id, "alice")
		name := id + ".txt"
		path := filepath.Join(root, name)
		must(os.WriteFile(path, []byte("hello"), 0600))
		meta, _ := json.Marshal(map[string]string{"stored_path": path, "original_filename": name})
		must(db.Create(&orm.Document{ID: name, DatasetID: id, DisplayName: name, Ext: meta}).Error)
		s, err := doc.InspectReaderSource(t.Context(), db, doc.DatasetCatalogCaller{UserID: "alice"}, id, name)
		must(err)
		return s
	}
	a, b := file("a"), file("b")
	now := time.Date(2026, 12, 15, 10, 45, 13, 123456000, time.FixedZone("CST", 8*3600))
	seed := func(id, user string, at time.Time, scope documentSet, question string) {
		c := orm.Conversation{ID: id, ChatExecutor: ChatExecutorLazyMind, BaseModel: orm.BaseModel{CreateUserID: user, CreatedAt: at, UpdatedAt: at}}
		scope.bind(&c)
		if strings.Contains(string(c.SourceContext), "dataset_name") {
			t.Fatal("dataset name persisted")
		}
		must(db.Create(&c).Error)
		if id == "mismatch" {
			scope = documentSet{b}
		}
		for i, query := range []string{question, "secret followup"} {
			must(db.Create(&orm.ChatHistory{ID: string(rune('a'+i)) + id, ConversationID: id, Seq: i + 1, RawContent: query, Result: "secret answer", Ext: buildChatHistoryExt(map[string]any{"document_context": scope.context()}, query)}).Error)
		}
	}
	seed("z", "alice", now, documentSet{b, a}, "  对比\n两份   材料 ")
	seed("y", "alice", now, documentSet{a, b}, strings.Repeat("问", 161))
	seed("zz", "alice", now.Add(-time.Minute), documentSet{a}, "single")
	seed("mismatch", "alice", now.Add(time.Hour), documentSet{a}, "secret mismatch")
	seed("other", "alice", now.Add(time.Minute), documentSet{b}, "secret other")
	seed("guest", "bob", now.Add(time.Minute), documentSet{a}, "secret guest")
	stale := b
	stale.SHA256 = strings.Repeat("1", 64)
	seed("stale", "alice", now.Add(time.Minute), documentSet{stale, a}, "secret stale")
	must(db.Model(&orm.Dataset{}).Where("id=?", "b").Update("display_name", "new name").Error)
	must(db.Model(&orm.Document{}).Where("id=?", "b.txt").Update("display_name", "renamed.txt").Error)
	loads := 0
	must(db.Callback().Query().After("gorm:query").Register("count_originals", func(tx *gorm.DB) {
		if tx.Statement.Table == "documents" {
			loads++
		}
	}))
	type response struct {
		Rows []recentDocumentChat `json:"conversations"`
		Next string               `json:"next_page_token"`
	}
	call := func(q, token string, status int) response {
		t.Helper()
		rr := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/api/core/conversations?view=document_set_recent&"+q, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("X-User-Id", "alice")
		ListConversations(rr, r)
		if rr.Code != status || strings.Contains(rr.Body.String(), "secret") || strings.Contains(rr.Body.String(), root) {
			t.Fatalf("unexpected %d: %s", rr.Code, rr.Body.String())
		}
		var res response
		if status == 200 {
			must(json.Unmarshal(rr.Body.Bytes(), &res))
			if res.Rows == nil || rr.Header().Get("Cache-Control") != "private, no-store" {
				t.Fatal(rr.Body.String())
			}
		}
		return res
	}
	page := call("dataset_id=a", "ok", 200)
	if loads != 2 || len(page.Rows) != 3 || page.Rows[0].ID != "z" || page.Rows[0].Summary != "对比 两份 材料" || !page.Rows[0].Updated.Equal(now) || len([]rune(page.Rows[1].Summary)) != 160 || page.Next != "" {
		t.Fatalf("page=%+v loads=%d", page, loads)
	}
	first := page.Rows[0].Context.Documents[0]
	if first.Library != "new name" || first.Name != "renamed.txt" || first.DatasetID != "b" || first.SHA256 != b.SHA256 {
		t.Fatalf("%+v", first)
	}
	cursor := ""
	for _, id := range []string{"z", "y", "zz"} {
		page = call("dataset_id=a&page_size=1&page_token="+cursor, "ok", 200)
		if len(page.Rows) != 1 || page.Rows[0].ID != id || (page.Next == "") != (id == "zz") {
			t.Fatalf("expected %s: %+v", id, page)
		}
		cursor = page.Next
		if cursor != "" {
			call("dataset_id=b&page_token="+cursor, "ok", 400)
		}
	}
	call("dataset_id=a&page_token=bad", "ok", 400)
	call("dataset_id=a", "revoked", 403)
	onlySingle := func() {
		t.Helper()
		p := call("dataset_id=a", "ok", 200)
		if len(p.Rows) != 1 || p.Rows[0].ID != "zz" {
			t.Fatalf("leaked: %+v", p)
		}
	}
	must(os.WriteFile(filepath.Join(root, "b.txt"), []byte("other"), 0600))
	onlySingle()
	must(os.WriteFile(filepath.Join(root, "b.txt"), []byte("hello"), 0600))
	// Revoke between the initial read and serialization.
	revoked := false
	must(db.Callback().Query().After("gorm:query").Register("revoke_before_reply", func(tx *gorm.DB) {
		if tx.Statement.Table == "chat_histories" && !revoked {
			revoked = true
			must(db.Model(&orm.Dataset{}).Where("id=?", "b").Update("create_user_id", "bob").Error)
		}
	}))
	onlySingle()
	if !revoked {
		t.Fatal("revoke fault injection did not run")
	}
	onlySingle()
	call("dataset_id=b", "ok", 403)
	// Many invalid groups must not block older usable history. Neither
	// the 128-candidate nor 24-unique-original cutoff may skip the next row.
	staleA := a
	staleA.SHA256 = strings.Repeat("2", 64)
	for i := 0; i < recentCandidates; i++ {
		seed(fmt.Sprintf("old-%03d", i), "alice", now.Add(2*time.Hour), documentSet{staleA}, "secret")
	}
	for i := 0; i < recentOriginals; i++ {
		missing := a
		missing.DocumentID = fmt.Sprintf("gone-%02d", i)
		seed(missing.DocumentID, "alice", now.Add(3*time.Hour), documentSet{missing}, "secret")
	}
	cursor = ""
	for i := 0; i < 2; i++ {
		page = call("dataset_id=a&page_token="+cursor, "ok", 200)
		if len(page.Rows) != 0 || page.Next == "" || cursor == page.Next {
			t.Fatalf("bad empty page %d: %+v", i, page)
		}
		cursor = page.Next
	}
	page = call("dataset_id=a&page_token="+cursor, "ok", 200)
	if len(page.Rows) != 1 || page.Rows[0].ID != "zz" || page.Next != "" {
		t.Fatalf("failed to resume %+v", page)
	}
	must(os.Remove(filepath.Join(root, "a.txt")))
	if len(call("dataset_id=a&page_token="+cursor, "ok", 200).Rows) != 0 {
		t.Fatal("missing original visible")
	}
}
