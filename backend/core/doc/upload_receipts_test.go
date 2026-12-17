package doc

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
)

func uploadReceiptFixture(t *testing.T, level, name string) (*orm.DB, readonlyorm.LazyLLMDocServiceTaskRow) {
	t.Helper()
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	t.Setenv("LAZYMIND_RAG_ENABLED", "true")
	db := newDocumentTestDB(t)
	migrateTaskSubmissionSettings(t, db)
	seedSelectedEmbeddingForDocTest(t, db, "owner")
	now := time.Now().UTC()
	seedDocumentServiceDatasetWithKBAndAlgo(t, db, "library", "kb", "general_algo", "owner", now)
	if err := db.Model(&orm.Dataset{}).Where("id='library'").Update("processing_level", level).Error; err != nil {
		t.Fatal(err)
	}
	source := orm.Document{ID: "doc", DatasetID: "library", DisplayName: name, Ext: mustJSON(documentExt{OriginalFilename: name, StoredPath: "/fixtures/" + name})}
	state := newDocumentProcessingState(source.DatasetID, source.ID, now)
	task := orm.Task{ID: "task", DatasetID: source.DatasetID, DocID: source.ID, TaskType: string(TaskTypeParseUploaded), DisplayName: name, Ext: mustJSON(taskExt{TaskState: "UPLOADED"})}
	for _, row := range []any{&source, &state, &task} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	installDocumentServiceTransport(t, func(r *http.Request) (int, string) {
		if r.URL.Path != "/v1/docs/add" {
			return 404, "{}"
		}
		var req addRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ProcessingLevel != level || req.KbID != "kb" {
			t.Fatalf("wrong worker request: %s %s %v", req.ProcessingLevel, req.KbID, err)
		}
		return 200, `{"code":200,"data":{"items":[{"doc_id":"worker-doc","task_id":"worker-task","core_task_id":"task","core_document_id":"doc","accepted":true}]}}`
	})
	if res := startTasksForDiagnosticTest(t, "task"); res.StartedCount != 1 {
		t.Fatalf("not submitted: %+v", res)
	}
	return db, readonlyorm.LazyLLMDocServiceTaskRow{DocID: "worker-doc", TaskID: "worker-task", KbID: "kb", TaskType: "DOC_ADD", Status: "SUCCESS"}
}

func checkUploadReceipt(t *testing.T, db *orm.DB, taskState, parse, chunk, index string) {
	t.Helper()
	var state orm.DocumentProcessingState
	var task orm.Task
	var ext taskExt
	if err := db.Where("document_id='doc'").Take(&state).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("id='task'").Take(&task).Error; err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(task.Ext, &ext); err != nil {
		t.Fatal(err)
	}
	if ext.TaskState != taskState || state.ParseStatus != parse || state.ChunkStatus != chunk || state.IndexStatus != index {
		t.Fatalf("task=%s parse=%s chunk=%s index=%s want %s %s %s %s", ext.TaskState, state.ParseStatus, state.ChunkStatus, state.IndexStatus, taskState, parse, chunk, index)
	}
}

func TestUploadReceiptTerminal(t *testing.T) {
	for _, tc := range []struct{ mode, level, status, reason, task, parse, chunk, index string }{
		{"cloud", "indexed", "SUCCESS", "", "SUCCEEDED", "succeeded", "succeeded", "succeeded"},
		{"local", "indexed", "SUCCESS", "", "SUCCEEDED", "succeeded", "succeeded", "succeeded"},
		{"cloud", "parsed", "SUCCESS", "", "SUCCEEDED", "succeeded", "pending", "pending"},
		{"cloud", "chunked", "SUCCESS", "", "SUCCEEDED", "succeeded", "succeeded", "pending"},
		{"cloud", "indexed", "FAILED", "parse failed", "FAILED", "failed", "pending", "pending"},
		{"cloud", "indexed", "FAILED", "[_DocumentStore] Failed to upsert segments for group block", "FAILED", "succeeded", "pending", "failed"},
		{"cloud", "indexed", "CANCELED", "", "CANCELED", "pending", "pending", "pending"},
	} {
		t.Run(tc.mode+"-"+tc.level+"-"+tc.status, func(t *testing.T) {
			t.Setenv("LAZYMIND_RUNTIME_MODE", tc.mode)
			db, worker := uploadReceiptFixture(t, tc.level, "paper.md")
			worker.Status = tc.status
			if tc.reason != "" {
				worker.ErrorMsg = &tc.reason
			}
			if err := db.Create(&worker).Error; err != nil {
				t.Fatal(err)
			}
			checkUploadReceipt(t, db, "RUNNING", "queued", "pending", "pending")
			syncSubmittedIndexes(httptest.NewRequest("GET", "/", nil), "library")
			syncProcessingTaskStates(httptest.NewRequest("GET", "/", nil), "library")
			checkUploadReceipt(t, db, "RUNNING", "queued", "pending", "pending")
			if err := db.Model(&orm.Dataset{}).Where("id='library'").Update("processing_level", "stored").Error; err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				if _, err := publishUploadReceipts(t.Context(), db.DB, db.DB, ""); err != nil {
					t.Fatal(err)
				}
				checkUploadReceipt(t, db, tc.task, tc.parse, tc.chunk, tc.index)
			}
			caps := capabilitiesWithRetainedArtifacts(t.Context(), db.DB, orm.Dataset{ID: "library", ProcessingLevel: "stored"})
			if caps.Retrieve != (tc.index == "succeeded") || caps.Search != (tc.chunk == "succeeded") {
				t.Fatalf("retained capabilities %+v", caps)
			}
		})
	}
}

func TestUploadReceiptRejectsStaleOrUnbound(t *testing.T) {
	for _, scenario := range []string{"historical", "missing", "wrong-task", "wrong-doc", "wrong-kb", "media", "duplicate", "working", "retry", "rebound", "generation", "cleared", "deleted", "revision", "rollback"} {
		t.Run(scenario, func(t *testing.T) {
			name := "file.md"
			if scenario == "media" {
				name = "sound.mp3"
			}
			db, worker := uploadReceiptFixture(t, "indexed", name)
			stage := "queued"
			var err error
			switch scenario {
			case "historical":
				err = db.Model(&orm.Task{}).Where("id='task'").Update("ext", mustJSON(taskExt{ProcessingLevel: "indexed", ProcessingRevision: 1, TaskState: "RUNNING"})).Error
			case "wrong-doc":
				worker.DocID = "rebound"
			case "wrong-task":
				worker.TaskType = "DOC_TRANSFER"
			case "wrong-kb":
				worker.KbID = "another"
			case "media":
				stage = "pending"
			case "working":
				worker.Status = "WORKING"
			case "duplicate":
				dupe := worker
				err = db.Create(&dupe).Error
			case "retry":
				err = db.Create(&orm.Task{ID: "new", DatasetID: "library", DocID: "doc", TaskType: string(TaskTypeReparse), LazyllmTaskID: "new-job", BaseModel: orm.BaseModel{CreatedAt: time.Now().Add(time.Second)}}).Error
			case "rebound":
				err = db.Model(&orm.Document{}).Where("id='doc'").Update("lazyllm_doc_id", "new").Error
			case "generation":
				if err = db.AutoMigrate(&orm.EmbeddingIndexState{}); err == nil {
					err = db.Create(&orm.EmbeddingIndexState{Scope: "global", Generation: 23}).Error
				}
			case "cleared":
				err = db.Model(&orm.DocumentProcessingState{}).Where("document_id='doc'").Update("embedding_version", embeddingVersionReembedManual).Error
			case "deleted":
				err = db.Model(&orm.Document{}).Where("id='doc'").Update("deleted_at", time.Now()).Error
			case "revision":
				err = db.Model(&orm.Dataset{}).Where("id='library'").Update("processing_revision", 2).Error
			case "rollback":
				err = db.Exec("CREATE TRIGGER block_write BEFORE UPDATE ON tasks BEGIN SELECT RAISE(ABORT,'intentional abort'); END").Error
			}
			if err != nil {
				t.Fatal(err)
			}
			if scenario != "missing" {
				if err = db.Create(&worker).Error; err != nil {
					t.Fatal(err)
				}
			}
			_, err = publishUploadReceipts(t.Context(), db.DB, db.DB, "")
			if scenario == "rollback" {
				if err == nil || !strings.Contains(err.Error(), "intentional abort") {
					t.Fatalf("wanted abort: %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			checkUploadReceipt(t, db, "RUNNING", stage, "pending", "pending")
		})
	}
}

func TestUploadReceiptStartReplayAndConcurrentBinding(t *testing.T) {
	db, worker := uploadReceiptFixture(t, "indexed", "research.md")
	if err := db.Create(&worker).Error; err != nil {
		t.Fatal(err)
	}
	var previous orm.Task
	if err := db.Where("id='task'").Take(&previous).Error; err != nil {
		t.Fatal(err)
	}
	var previousExt taskExt
	if err := json.Unmarshal(previous.Ext, &previousExt); err != nil {
		t.Fatal(err)
	}
	if res := startTasksForDiagnosticTest(t, "task"); res.StartedCount != 1 {
		t.Fatal(res)
	}
	checkUploadReceipt(t, db, "RUNNING", "queued", "pending", "pending")
	if _, err := publishUploadReceipts(t.Context(), db.DB, db.DB, ""); err != nil {
		t.Fatal(err)
	}
	if res := startTasksForDiagnosticTest(t, "task"); res.StartedCount != 1 {
		t.Fatal(res)
	}
	checkUploadReceipt(t, db, "SUCCEEDED", "succeeded", "succeeded", "succeeded")
	// A duplicate submission can already be in flight when the first finishes.
	var source orm.Document
	if err := db.Where("id='doc'").Take(&source).Error; err != nil {
		t.Fatal(err)
	}
	previousExt.UploadReceipt = &uploadReceiptBinding{KB: "kb"}
	previous.Ext = mustJSON(previousExt)
	if err := bindExternalAddResults("library", previous, source, documentExt{StoredPath: "/fixtures/research.md"}, []addResultItem{{CoreTaskID: "task", TaskID: worker.TaskID, DocID: worker.DocID}}); err != nil {
		t.Fatal(err)
	}
	checkUploadReceipt(t, db, "SUCCEEDED", "succeeded", "succeeded", "succeeded")
}

func TestUploadReceiptIncompletePageDoesNotBlockLaterTasks(t *testing.T) {
	db, worker := uploadReceiptFixture(t, "indexed", "research.md")
	if err := db.Create(&worker).Error; err != nil {
		t.Fatal(err)
	}
	var target orm.Task
	if err := db.Where("id='task'").Take(&target).Error; err != nil {
		t.Fatal(err)
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(target.Ext, &payload); err != nil {
		t.Fatal(err)
	}
	payload["extra"] = json.RawMessage("9007199254740993")
	if err := db.Model(&orm.Task{}).Where("id='task'").Update("ext", mustJSON(payload)).Error; err != nil {
		t.Fatal(err)
	}
	rows := make([]orm.Task, uploadReceiptBatch)
	for i := range rows {
		rows[i] = target
		rows[i].ID = fmt.Sprintf("earlier%03d", i)
		rows[i].LazyllmTaskID = rows[i].ID
		rows[i].CreatedAt = target.CreatedAt.Add(-time.Minute)
	}
	if err := db.CreateInBatches(&rows, 40).Error; err != nil {
		t.Fatal(err)
	}
	next, err := publishUploadReceipts(t.Context(), db.DB, db.DB, "")
	if err != nil || next != rows[len(rows)-1].ID {
		t.Fatalf("first page %q, %v", next, err)
	}
	checkUploadReceipt(t, db, "RUNNING", "queued", "pending", "pending")
	next, err = publishUploadReceipts(t.Context(), db.DB, db.DB, next)
	if err != nil || next != "" {
		t.Fatalf("second page %q, %v", next, err)
	}
	checkUploadReceipt(t, db, "SUCCEEDED", "succeeded", "succeeded", "succeeded")
	if err := db.Where("id='task'").Take(&target).Error; err != nil || !strings.Contains(string(target.Ext), "9007199254740993") {
		t.Fatalf("extension lost %s, %v", target.Ext, err)
	}
}
