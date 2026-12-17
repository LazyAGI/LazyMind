package chat

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
	"lazymind/core/doc"
	"lazymind/core/store"
)

// BenchmarkDocumentSet exercises the same HTTP handlers as the desktop picker,
// list and history restore. Run explicitly with LAZYMIND_BENCH_PDF_DIR pointing
// to six or more public PDFs. Only temporary copies are modified.
func BenchmarkDocumentSet(t *testing.B) {
	dir := os.Getenv("LAZYMIND_BENCH_PDF_DIR")
	if dir == "" {
		t.Skip("set LAZYMIND_BENCH_PDF_DIR to an isolated public sample directory")
	}
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	t.Setenv("LAZYMIND_RAG_ENABLED", "0")
	t.Setenv("LAZYMIND_READONLY_SCHEMA", "")
	root := t.TempDir()
	t.Setenv("LAZYMIND_UPLOAD_ROOT", root)
	db := orm.MigrateAllModelsForTest(t).DB
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.AutoMigrate(&readonlyorm.LazyLLMDocRow{}, &readonlyorm.LazyLLMDocServiceTaskRow{}, &readonlyorm.LazyLLMDocParseStateRow{}))
	store.Init(db, db, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	auth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"data":{"sub":"u1","permissions":["document.read"]}}`))
	}))
	defer auth.Close()
	t.Setenv("LAZYMIND_AUTH_SERVICE_URL", auth.URL)
	must(db.Create(&orm.Dataset{ID: "bench", KbID: "bench", BaseModel: orm.BaseModel{CreateUserID: "u1"}}).Error)
	samples, err := filepath.Glob(filepath.Join(dir, "*.pdf"))
	must(err)
	if len(samples) < 6 {
		t.Fatal("no public samples")
	}
	samples = samples[:6]
	var rows []orm.Document
	var scope documentSet
	var size int64
	for i := 0; i < 10000; i++ {
		key := fmt.Sprintf("doc-%05d", i)
		name := fmt.Sprintf("Research %05d final proceedings 2026.pdf", i)
		path := filepath.Join(root, key+".pdf")
		if i < 12 {
			sample := samples[i%6]
			info, err := os.Lstat(sample)
			must(err)
			if !info.Mode().IsRegular() || info.Size() > 100<<20 {
				t.Fatal("benchmark expects regular PDF files up to 100 MiB")
			}
			data, err := os.ReadFile(sample)
			must(err)
			size += int64(len(data))
			must(os.WriteFile(path, data, 0600))
			scope = append(scope, doc.ReaderSource{DatasetID: "bench", DocumentID: key})
		}
		ext, _ := json.Marshal(map[string]any{"stored_path": path, "original_filename": name, "relative_path": "Collection/" + name, "tags": []string{"2026", "label"}, "padding": strings.Repeat("x", 512)})
		rows = append(rows, orm.Document{ID: key, DatasetID: "bench", DocumentType: "PDF", DisplayName: name, Ext: ext})
	}
	must(db.CreateInBatches(rows, 50).Error)
	call := func(t *testing.B, fn http.HandlerFunc, body, path string) []byte {
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, "/api/core"+path, strings.NewReader(body))
		req = mux.SetURLVars(req, map[string]string{"dataset": "bench", "name": "c-0", "conversation_id": "c-0"})
		req.Header.Set("X-User-Id", "u1")
		req.Header.Set("Authorization", "Bearer test")
		rr := httptest.NewRecorder()
		fn(rr, req)
		if rr.Code != 200 {
			t.Fatalf("%d %s", rr.Code, rr.Body.String())
		}
		return rr.Body.Bytes()
	}
	for _, test := range []struct {
		keyword       string
		offset, total int
	}{{"", 0, 10000}, {"", 9900, 10000}, {"Research", 0, 10000}, {"09999", 0, 1}, {"missing", 0, 0}} {
		body := fmt.Sprintf(`{"keyword":"%s","page_size":24,"page_token":"%d"}`, test.keyword, test.offset)
		t.Run(fmt.Sprintf("documents/keyword=%s/offset=%d", test.keyword, test.offset), func(t *testing.B) {
			var raw []byte
			for t.Loop() {
				raw = call(t, doc.SearchDocuments, body, "/datasets/bench/documents:search")
			}
			var r doc.ListDocumentsResponse
			if err := json.Unmarshal(raw, &r); err != nil {
				t.Fatal(err)
			}
			if int(r.TotalSize) != test.total || len(r.Documents) != min(24, test.total-test.offset) {
				t.Fatalf("total=%d data=%s", r.TotalSize, string(raw)[:min(380, len(raw))])
			}
			t.ReportMetric(float64(len(raw)), "response-B")
		})
	}
	t.Logf("12 PDFs total %.2f MiB", float64(size)/(1<<20))
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Authorization", "Bearer test")
	verified, e := resolveDocumentSet(req, db, "u1", scope)
	if e != nil {
		t.Fatal(e)
	}
	ext := buildChatHistoryExt(map[string]any{"document_context": verified.context()}, "compare")
	var cs []orm.Conversation
	var hs []orm.ChatHistory
	for i := 0; i < 300; i++ {
		now := time.Now().UTC().Add(-time.Duration(i) * time.Minute)
		c := orm.Conversation{ID: fmt.Sprintf("c-%d", i), BaseModel: orm.BaseModel{CreateUserID: "u1", CreatedAt: now, UpdatedAt: now}, ChatExecutor: ChatExecutorLazyMind}
		verified.bind(&c)
		cs = append(cs, c)
		n := 5
		if i == 0 {
			n = 251
		}
		for j := 0; j < n; j++ {
			hs = append(hs, orm.ChatHistory{ID: fmt.Sprintf("h-%d-%d", i, j), ConversationID: c.ID, Seq: j + 1, RawContent: "compare", Result: strings.Repeat("evidence ", 100), Ext: ext, RunStatus: "completed"})
		}
	}
	must(db.CreateInBatches(cs, 15).Error)
	must(db.CreateInBatches(hs, 20).Error)
	for _, n := range []int{1, 6, 12} {
		raw, _ := json.Marshal(scope[:n])
		path := "/conversations?view=document_set_history&page_size=30&document_set=" + url.QueryEscape(string(raw))
		t.Run(fmt.Sprintf("history list %d", n), func(t *testing.B) {
			var b []byte
			for t.Loop() {
				b = call(t, ListConversations, "", path)
			}
			if strings.Contains(string(b), "c-0") != (n == 12) {
				t.Fatalf("unexpected history scope %s", b)
			}
			t.ReportMetric(float64(len(b)), "response-B")
		})
	}
	t.Run("recent-12-300", func(t *testing.B) {
		var b []byte
		for i := 0; i < t.N; i++ {
			b = call(t, ListConversations, "", "/conversations?view=document_set_recent&dataset_id=bench")
		}
		var resp struct {
			Chats []recentDocumentChat `json:"conversations"`
		}
		if json.Unmarshal(b, &resp) != nil || len(resp.Chats) != 10 || resp.Chats[0].Summary != "compare" {
			t.Fatal("missing recent chats")
		}
		t.ReportMetric(float64(len(b)), "response-B")
	})
	t.Run("detail", func(t *testing.B) {
		for t.Loop() {
			call(t, GetConversationDetail, "", "/conversations/c-0:detail")
		}
	})
	t.Run("restore-251-turns", func(t *testing.B) {
		var total int
		for t.Loop() {
			total = len(call(t, GetConversationDetail, "", "/conversations/c-0:detail"))
			token := ""
			count := 0
			for j := 0; j < 4; j++ {
				raw := call(t, GetConversationHistory, "", "/conversations/c-0:history?page_size=100&page_token="+url.QueryEscape(token))
				var r struct {
					History []any  `json:"history"`
					Next    string `json:"next_page_token"`
				}
				if err := json.Unmarshal(raw, &r); err != nil {
					t.Fatal(err)
				}
				count += len(r.History)
				total += len(raw)
				token = r.Next
				if token == "" {
					break
				}
			}
			if count != 251 {
				t.Fatal("wrong history count", count)
			}
		}
		t.ReportMetric(float64(total), "response-B")
	})
	for i := 0; i < 12; i++ {
		must(os.Truncate(filepath.Join(root, fmt.Sprintf("doc-%05d.pdf", i)), 100<<20))
	}
	t.Run("12x100MiB sparse warm hashing", func(t *testing.B) {
		t.SetBytes(1200 << 20)
		for t.Loop() {
			_, e := resolveDocumentSet(req, db, "u1", scope)
			if e != nil {
				t.Fatal(e)
			}
		}
	})

	text := strings.Repeat("科研材料", (8<<20)/12)
	for j := 0; j < 12; j++ {
		path := filepath.Join(root, fmt.Sprintf("source-%d.txt", j))
		must(os.WriteFile(path, []byte(text), 0600))
		meta, _ := json.Marshal(map[string]string{"stored_path": path, "original_filename": "source.txt"})
		must(db.Model(&orm.Document{}).Where("id=?", scope[j].DocumentID).Updates(map[string]any{"ext": meta, "display_name": "data.txt", "document_type": "TXT"}).Error)
	}
	t.Run("12x8MiB utf8 text live inspect", func(t *testing.B) {
		t.SetBytes(int64(12 * len(text)))
		for t.Loop() {
			_, e := resolveDocumentSet(req, db, "u1", scope)
			if e != nil {
				t.Fatal(e)
			}
		}
	})
}
