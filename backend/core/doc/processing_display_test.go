package doc

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
)

func TestStaleProcessingDisplayUsesExactReceiptsWithoutWrites(t *testing.T) {
	for _, mode := range []string{"local", "cloud"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("TEST_DB_DRIVER", "sqlite")
			t.Setenv("LAZYMIND_RUNTIME_MODE", mode)
			t.Setenv("LAZYMIND_RAG_ENABLED", "true")
			db := newDocumentTestDB(t)
			now := time.Now().UTC().Add(-14 * 24 * time.Hour)
			seedDocumentServiceDatasetWithKBAndAlgo(t, db, "ds", "kb", "general_algo", "owner", now)
			if err := db.Model(&orm.Dataset{}).Where("id=?", "ds").Updates(map[string]any{"processing_level": "parsed", "processing_revision": 1}).Error; err != nil {
				t.Fatal(err)
			}
			var rows []mergedDocRow
			for _, id := range []string{"ok", "error", "missing", "cleared", "lost", "deleted"} {
				doc := orm.Document{ID: id, DatasetID: "ds", DisplayName: id + ".pdf", DocumentType: "PDF", LazyllmDocID: "lazy-" + id}
				state := newDocumentProcessingState("ds", id, now)
				state.ParseStatus = "running"
				level := "parsed"
				if id == "cleared" || id == "lost" {
					level = "indexed"
					state.EmbeddingVersion = embeddingVersionReembedManual
					if id == "cleared" {
						state.ChunkStatus = "succeeded"
					}
				}
				task := orm.Task{ID: "task-" + id, DatasetID: "ds", DocID: id, TaskType: string(TaskTypeParse), LazyllmTaskID: "receipt-" + id, Ext: mustJSON(taskExt{TaskState: "RUNNING", ProcessingRevision: 1, ProcessingLevel: level}), BaseModel: orm.BaseModel{CreatedAt: now, UpdatedAt: now}}
				remote := readonlyorm.LazyLLMDocServiceTaskRow{TaskID: task.LazyllmTaskID, DocID: doc.LazyllmDocID, KbID: "kb", Status: "SUCCESS", CreatedAt: now, UpdatedAt: now}
				if id == "error" {
					msg := "PDF extraction failed"
					remote.Status = "FAILED"
					remote.ErrorMsg = &msg
				}
				if id == "missing" {
					remote.KbID = "not-kb"
				}
				late := readonlyorm.LazyLLMDocServiceTaskRow{TaskID: "old-" + id, DocID: doc.LazyllmDocID, KbID: "kb", Status: "WAITING", CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(time.Hour)}
				for _, v := range []any{&doc, &state, &task, &remote, &late} {
					if err := db.Create(v).Error; err != nil {
						t.Fatal(err)
					}
				}
				if id == "deleted" {
					if err := db.Model(&doc).Update("deleted_at", time.Now()).Error; err != nil {
						t.Fatal(err)
					}
					continue
				}
				rows = append(rows, mergedDocRow{DocID: id, DocumentStage: "WAITING", Type: "PDF"})
			}
			rows[1].DocumentStage = "SUCCESS"
			if err := db.Where("document_id = ?", "error").Delete(&orm.DocumentProcessingState{}).Error; err != nil {
				t.Fatal(err)
			}
			queries, writes := 0, 0
			if err := db.Callback().Query().After("gorm:query").Register("test:display", func(*gorm.DB) { queries++ }); err != nil {
				t.Fatal(err)
			}
			defer db.Callback().Query().Remove("test:display")
			if err := db.Callback().Update().After("gorm:update").Register("test:display", func(*gorm.DB) { writes++ }); err != nil {
				t.Fatal(err)
			}
			defer db.Callback().Update().Remove("test:display")
			if err := applyDocumentProcessingStages(t.Context(), "ds", rows); err != nil {
				t.Fatal(err)
			}
			want := []string{"SUCCESS", "FAILED", "UNKNOWN", "SUCCESS", "DOCUMENT_REPARSE_REQUIRED"}
			for i, row := range rows {
				if row.DocumentStage != want[i] {
					t.Errorf("document %s displayed %s, want %s", row.DocID, row.DocumentStage, want[i])
				}
			}
			if rows[1].ProcessingError == nil || rows[1].ProcessingError.Stage != "parse" {
				t.Error("missing parser diagnostic")
			}
			if queries > 6 {
				t.Errorf("%d per-page queries", queries)
			}
			queries = 0
			req := httptest.NewRequest(http.MethodGet, "/datasets/ds/text-index", nil)
			req.Header.Set("X-User-Id", "owner")
			req = mux.SetURLVars(req, map[string]string{"dataset": "ds"})
			w := httptest.NewRecorder()
			GetTextIndex(w, req)
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			if writes != 0 {
				t.Errorf("GET published %d historical updates", writes)
			}
			var inv struct {
				Documents []struct {
					ID    string
					Parse string `json:"parse_status"`
					Index string `json:"index_status"`
				}
			}
			decodeRecorderJSON(t, w, &inv)
			if len(inv.Documents) != 5 {
				t.Fatalf("unexpected count %d", len(inv.Documents))
			}
			for _, d := range inv.Documents {
				if d.ID == "deleted" || d.Parse == "running" || d.ID == "cleared" && (d.Index != "pending" || d.Parse != "succeeded") {
					t.Errorf("wrong index projection %+v", d)
				}
			}
		})
	}
}

func TestProcessingDisplayOutageDoesNotRelaxWriteGuards(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	db := newDocumentTestDB(t)
	now := time.Now().UTC()
	seedDocumentServiceDatasetWithKBAndAlgo(t, db, "ds", "kb", "general_algo", "owner", now)
	doc := orm.Document{ID: "doc", DatasetID: "ds", LazyllmDocID: "lazy"}
	state := newDocumentProcessingState("ds", "doc", now)
	state.ParseStatus, state.ChunkStatus, state.IndexStatus = "succeeded", "succeeded", "queued"
	state.ParseArtifactRef, state.IndexArtifactRef = "local-file", "core-task:accepted"
	task := orm.Task{ID: "accepted", DatasetID: "ds", DocID: "doc", LazyllmTaskID: "receipt", Ext: mustJSON(taskExt{TaskState: "RUNNING", IndexRequested: true, ProcessingLevel: "indexed", ProcessingRevision: 1})}
	for _, v := range []any{&doc, &state, &task} {
		if err := db.Create(v).Error; err != nil {
			t.Fatal(err)
		}
	}
	// No parser tables on this independent SQLite connection.
	unavailable := orm.OpenTestDB(t)
	snapshot, err := loadDisplaySnapshot(t.Context(), db.DB, unavailable.DB, "ds", []string{"doc"})
	if err != nil {
		t.Fatal(err)
	}
	got, raw := snapshot.display(doc)
	if raw != "UNKNOWN" || got.ParseStatus != "succeeded" || got.IndexStatus != "unknown" {
		t.Fatalf("unavailable parser projected %+v %s", got, raw)
	}
	if _, err = loadProcessingSnapshot(t.Context(), db.DB, unavailable.DB, "ds", "doc"); err == nil {
		t.Fatal("strict observation swallowed lookup failure")
	}
	if _, err = loadDisplaySnapshot(t.Context(), db.DB, db.DB, "missing"); err == nil {
		t.Fatal("missing library treated as a parser outage")
	}
}

func TestIndexPublicationBatchesReceiptsAcrossPageBoundary(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	t.Setenv("LAZYMIND_RAG_ENABLED", "true")
	db := newDocumentTestDB(t)
	now := time.Now().UTC()
	seedDocumentServiceDatasetWithKBAndAlgo(t, db, "ds", "kb", "general_algo", "owner", now)
	var docs []orm.Document
	var tasks []orm.Task
	var states []orm.DocumentProcessingState
	var receipts []readonlyorm.LazyLLMDocServiceTaskRow
	for i := 0; i < 501; i++ {
		id := fmt.Sprint(i)
		docs = append(docs, orm.Document{ID: id, DatasetID: "ds", LazyllmDocID: "lazy-" + id})
		tasks = append(tasks, orm.Task{ID: id, DatasetID: "ds", DocID: id, LazyllmTaskID: "receipt-" + id, Ext: mustJSON(taskExt{IndexRequested: true, ProcessingLevel: "indexed", ProcessingRevision: 1})})
		state := newDocumentProcessingState("ds", id, now)
		state.IndexArtifactRef, state.IndexStatus = "core-task:"+id, "queued"
		states = append(states, state)
		status := "WAITING"
		if i == 0 || i == 500 {
			status = "SUCCESS"
		}
		receipts = append(receipts, readonlyorm.LazyLLMDocServiceTaskRow{TaskID: "receipt-" + id, DocID: "lazy-" + id, KbID: "kb", Status: status})
	}
	for _, rows := range []any{&docs, &tasks, &states, &receipts} {
		if err := db.CreateInBatches(rows, 25).Error; err != nil {
			t.Fatal(err)
		}
	}
	queries := 0
	if err := db.Callback().Query().After("gorm:query").Register("test:bounded", func(*gorm.DB) { queries++ }); err != nil {
		t.Fatal(err)
	}
	defer db.Callback().Query().Remove("test:bounded")
	writes := 0
	if err := db.Callback().Update().After("gorm:update").Register("test:bounded", func(*gorm.DB) { writes++ }); err != nil {
		t.Fatal(err)
	}
	defer db.Callback().Update().Remove("test:bounded")
	syncSubmittedIndexes(httptest.NewRequest(http.MethodGet, "/", nil), "ds")
	if writes != 2 {
		t.Fatalf("only terminal accepted indexes should publish, got %d", writes)
	}
	if queries > 7 {
		t.Fatalf("501 receipts caused %d queries", queries)
	}
	var completed int64
	if err := db.Model(&orm.DocumentProcessingState{}).Where("index_status=?", "succeeded").Count(&completed).Error; err != nil || completed != 2 {
		t.Fatalf("completed %d, %v", completed, err)
	}
}

func TestSubmittedIndexDoesNotFollowReboundDocument(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	t.Setenv("LAZYMIND_RAG_ENABLED", "true")
	db := newDocumentTestDB(t)
	now := time.Now().UTC()
	seedDocumentServiceDatasetWithKBAndAlgo(t, db, "ds", "kb", "general_algo", "owner", now)
	doc := orm.Document{ID: "doc", DatasetID: "ds", LazyllmDocID: "original"}
	state := newDocumentProcessingState("ds", "doc", now)
	state.IndexArtifactRef, state.IndexStatus = "core-task:accepted", "queued"
	task := orm.Task{ID: "accepted", DatasetID: "ds", DocID: "doc", LazyllmTaskID: "receipt", Ext: mustJSON(taskExt{IndexRequested: true, ProcessingLevel: "indexed", ProcessingRevision: 1})}
	remote := readonlyorm.LazyLLMDocServiceTaskRow{TaskID: "receipt", KbID: "kb", DocID: "original", Status: "SUCCESS"}
	for _, row := range []any{&doc, &state, &task, &remote} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	changed := false
	if err := db.Callback().Query().After("gorm:query").Register("test:replaced", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]readonlyorm.LazyLLMDocServiceTaskRow); ok && !changed {
			changed = true
			if err := db.Model(&doc).Update("lazyllm_doc_id", "replacement").Error; err != nil {
				t.Fatal(err)
			}
		}
	}); err != nil {
		t.Fatal(err)
	}
	defer db.Callback().Query().Remove("test:replaced")
	syncSubmittedIndexes(httptest.NewRequest(http.MethodGet, "/", nil), "ds")
	if err := db.First(&state).Error; err != nil || !changed || state.IndexStatus != "queued" {
		t.Fatalf("receipt crossed a document rebind: %+v %v", state, err)
	}
}
