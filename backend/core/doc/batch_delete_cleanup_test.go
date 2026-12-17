package doc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lazymind/core/asyncjob"
	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
)

func TestBatchDeleteQueueFailureKeepsIndex(t *testing.T) {
	f := newCopyFixture(t)
	f.onDelete = func(*http.Request) (*http.Response, error) {
		t.Fatal("contacted Worker before commit")
		return nil, nil
	}
	if err := f.db.Exec("CREATE TRIGGER block BEFORE INSERT ON async_jobs BEGIN SELECT RAISE(ABORT, 'queue unavailable'); END").Error; err != nil {
		t.Fatal(err)
	}
	batchDeleteFixtureFolder(t, http.StatusInternalServerError)
	for model, want := range map[any]int64{&orm.Document{}: 2, &orm.UploadedFile{}: 1, &orm.Task{}: 1} {
		var n int64
		if err := f.db.Model(model).Where("deleted_at IS NULL").Count(&n).Error; err != nil || n != want {
			t.Fatalf("live rows %T: %d %v", model, n, err)
		}
	}
	var n int64
	if err := f.db.Model(&orm.RejectedDocumentPublication{}).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("rejection escaped rollback: %d %v", n, err)
	}
	assertBatchOriginal(t, f.path)
}

func (f *copyFixture) queuedDelete(t *testing.T) asyncjob.Job {
	t.Helper()
	f.onDelete = func(*http.Request) (*http.Response, error) {
		t.Fatal("handler submitted remote delete")
		return nil, nil
	}
	batchDeleteFixtureFolder(t, http.StatusOK)
	batchDeleteFixtureFolder(t, http.StatusOK)
	var jobs []orm.AsyncJob
	if err := f.db.Where("job_type=?", batchCleanupJob).Find(&jobs).Error; err != nil || len(jobs) != 1 {
		t.Fatalf("jobs %d %v", len(jobs), err)
	}
	var n int64
	if err := f.db.Model(&orm.RejectedDocumentPublication{}).Where("dataset_id=? AND external_doc_id=?", "dataset-1", "worker-source").Count(&n).Error; err != nil || n != 1 {
		t.Fatalf("missing fence %d %v", n, err)
	}
	assertBatchOriginal(t, f.path)
	return asyncjob.Job{ID: jobs[0].ID, ResourceID: jobs[0].ResourceID, PayloadJSON: jobs[0].PayloadJSON}
}

func TestBatchDeleteRetryConfirmsMatchingReceiptBeforeFileCleanup(t *testing.T) {
	f := newCopyFixture(t)
	job := f.queuedDelete(t)
	var key string
	f.onDelete = func(r *http.Request) (*http.Response, error) {
		var req externalDeleteDocsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.KbID != "kb-dataset-1" || len(req.DocIDs) != 1 || req.DocIDs[0] != "worker-source" || req.IdempotencyKey == "" {
			t.Fatalf("%+v %v", req, err)
		}
		if key == "" {
			key = req.IdempotencyKey
			return nil, errors.New("acknowledgment lost")
		}
		if key != req.IdempotencyKey {
			t.Fatal("new external request on retry")
		}
		return testJSONResponse(200, `{"code":200,"data":{"items":[{"doc_id":"worker-source","task_id":"removal","status":"DELETING","accepted":true}]}}`), nil
	}
	if res, err := runBatchCleanup(t.Context(), job, nil); err == nil || res.Permanent {
		t.Fatalf("should retry %v %v", res, err)
	}
	if res, err := runBatchCleanup(t.Context(), job, nil); err == nil || !res.DeferAttempt {
		t.Fatalf("should await receipt %v %v", res, err)
	}
	assertBatchOriginal(t, f.path)
	worker := readonlyorm.LazyLLMDocServiceTaskRow{TaskID: "removal", DocID: "worker-source", KbID: "kb-dataset-1", TaskType: "DOC_DELETE", Status: "DELETED"}
	if err := f.db.Create(&worker).Error; err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := runBatchCleanup(t.Context(), job, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(f.path); !os.IsNotExist(err) {
			t.Fatalf("exclusive upload remains: %v", err)
		}
	}
}

func TestBatchDeleteUnsafeCleanupRetainsFile(t *testing.T) {
	for _, cause := range []string{"cancel", "restored", "changed-kb", "bad-code", "empty", "rejected", "wrong-id", "wrong-kb", "wrong-task", "failed", "shared"} {
		t.Run(cause, func(t *testing.T) {
			f := newCopyFixture(t)
			job := f.queuedDelete(t)
			ctx := t.Context()
			worker := readonlyorm.LazyLLMDocServiceTaskRow{TaskID: "removal", DocID: "worker-source", KbID: "kb-dataset-1", TaskType: "DOC_DELETE", Status: "DELETED"}
			var err error
			switch cause {
			case "cancel":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			case "restored":
				err = f.db.Exec("UPDATE documents SET deleted_at=NULL WHERE id='doc-1'").Error
			case "changed-kb":
				err = f.db.Exec("UPDATE datasets SET kb_id='new' WHERE id='dataset-1'").Error
			case "shared":
				var source orm.Document
				if err = f.db.Where("id='doc-1'").Take(&source).Error; err == nil {
					source.ID, source.DatasetID, source.DeletedAt = "copy", "dataset-2", nil
					err = f.db.Create(&source).Error
				}
			case "wrong-kb":
				worker.KbID = "another"
			case "wrong-task":
				worker.TaskType = "DOC_TRANSFER"
			case "failed":
				worker.Status = "FAILED"
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := f.db.Create(&worker).Error; err != nil {
				t.Fatal(err)
			}
			f.onDelete = func(*http.Request) (*http.Response, error) {
				switch cause {
				case "cancel", "restored", "changed-kb":
					t.Fatal("unexpected remote request")
				case "bad-code":
					return testJSONResponse(200, `{"code":500,"data":{"items":[{"doc_id":"worker-source","status":"DELETED","accepted":true}]}}`), nil
				case "empty":
					return testJSONResponse(200, `{"code":200,"data":{"items":[]}}`), nil
				case "rejected":
					return testJSONResponse(200, `{"code":200,"data":{"items":[{"doc_id":"worker-source","status":"DELETED","accepted":false}]}}`), nil
				case "wrong-id":
					return testJSONResponse(200, `{"code":200,"data":{"items":[{"doc_id":"other","status":"DELETED","accepted":true}]}}`), nil
				}
				return testJSONResponse(200, `{"code":200,"data":{"items":[{"doc_id":"worker-source","status":"DELETING","task_id":"removal","accepted":true}]}}`), nil
			}
			if _, err := runBatchCleanup(ctx, job, nil); (err == nil) != (cause == "shared") {
				t.Fatalf("cleanup result: %v", err)
			}
			assertBatchOriginal(t, f.path)
		})
	}
}

func TestBatchDeleteActualRunnerMultipleBatches(t *testing.T) {
	f := newCopyFixture(t)
	var children []orm.Document
	for i := 0; i < 250; i++ {
		children = append(children, orm.Document{ID: fmt.Sprintf("d-%d", i), DatasetID: "dataset-1", PID: "folder-1", DocumentType: "PDF", LazyllmDocID: fmt.Sprintf("remote-%d", i)})
	}
	if err := f.db.CreateInBatches(children, 50).Error; err != nil {
		t.Fatal(err)
	}
	batchDeleteFixtureFolder(t, http.StatusOK)
	assertBatchOriginal(t, f.path)
	var jobs []orm.AsyncJob
	if err := f.db.Where("job_type=?", batchCleanupJob).Find(&jobs).Error; err != nil || len(jobs) != 2 {
		t.Fatalf("jobs %d %v", len(jobs), err)
	}
	if jobs[0].IdempotencyKey == jobs[1].IdempotencyKey {
		t.Fatal("batches share a key")
	}
	seen := map[string]bool{}
	f.onDelete = func(r *http.Request) (*http.Response, error) {
		var req externalDeleteDocsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return nil, err
		}
		var items []map[string]any
		for _, id := range req.DocIDs {
			if seen[id] {
				return nil, errors.New("document submitted twice")
			}
			seen[id] = true
			items = append(items, map[string]any{"doc_id": id, "status": "DELETED", "accepted": true})
		}
		return testJSONResponse(200, string(mustJSON(map[string]any{"code": 200, "data": map[string]any{"items": items}}))), nil
	}
	func() {
		ctx, cancel := context.WithCancel(t.Context())
		runner := asyncjob.Start(ctx, f.db.DB, asyncjob.Options{JobTypes: []string{batchCleanupJob}, Concurrency: 1, PollInterval: 10 * time.Millisecond, LockTTL: time.Minute})
		defer func() { cancel(); <-runner.Done() }()
		deadline := time.Now().Add(6 * time.Second)
		for _, job := range jobs {
			for {
				row, err := asyncjob.Get(t.Context(), f.db.DB, job.ID)
				if err != nil {
					t.Fatal(err)
				}
				if row.Status == "succeeded" {
					break
				}
				if row.Status == "failed" || time.Now().After(deadline) {
					t.Fatalf("runner %s %s", row.Status, row.ErrorMessage)
				}
				time.Sleep(15 * time.Millisecond)
			}
		}
	}()
	if len(seen) != 251 {
		t.Fatalf("only %d documents", len(seen))
	}
	if _, err := os.Stat(f.path); !os.IsNotExist(err) {
		t.Fatalf("exclusive upload remains: %v", err)
	}
}

func TestBatchDeleteWaitsForActualWorkerUnlink(t *testing.T) {
	for _, status := range []string{"DELETED", "CANCELED", "DELETING"} {
		t.Run(status, func(t *testing.T) {
			f := newCopyFixture(t)
			job := f.queuedDelete(t)
			rel := readonlyorm.LazyLLMKBDocRow{DocID: "worker-source", KbID: "kb-dataset-1"}
			metadata := readonlyorm.LazyLLMDocRow{DocID: rel.DocID, Path: f.path}
			task := readonlyorm.LazyLLMDocServiceTaskRow{DocID: rel.DocID, KbID: rel.KbID, TaskID: "unbind", Status: "DELETED", TaskType: "DOC_DELETE"}
			for _, row := range []any{&rel, &metadata, &task} {
				if err := f.db.Create(row).Error; err != nil {
					t.Fatal(err)
				}
			}
			f.onDelete = func(*http.Request) (*http.Response, error) {
				return testJSONResponse(200, fmt.Sprintf(`{"code":200,"data":{"items":[{"doc_id":"worker-source","task_id":"unbind","status":"%s","accepted":true}]}}`, status)), nil
			}
			if res, err := runBatchCleanup(t.Context(), job, nil); err == nil || !res.DeferAttempt {
				t.Fatalf("live association treated as deleted: %+v %v", res, err)
			}
			assertBatchOriginal(t, f.path)
			if err := f.db.Delete(&rel).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := runBatchCleanup(t.Context(), job, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(f.path); !os.IsNotExist(err) {
				t.Fatalf("unlinked metadata must not pin file: %v", err)
			}
		})
	}
}

func TestBatchDeletePreservesWorkerReferences(t *testing.T) {
	for _, cause := range []string{"same-doc", "another-doc", "unindexed", "lookup-failed"} {
		t.Run(cause, func(t *testing.T) {
			f := newCopyFixture(t)
			rel := readonlyorm.LazyLLMKBDocRow{DocID: "another-doc", KbID: "other-kb"}
			if cause == "same-doc" {
				rel.DocID = "worker-source"
			}
			metadata := readonlyorm.LazyLLMDocRow{DocID: rel.DocID, Path: "/worker/other-mount/" + filepath.Base(filepath.Dir(f.path)) + "/artifacts/body.txt"}
			if cause == "same-doc" {
				metadata.Path = "/other/file"
			}
			for _, row := range []any{&rel, &metadata} {
				if err := f.db.Create(row).Error; err != nil {
					t.Fatal(err)
				}
			}
			if cause == "unindexed" {
				if err := f.db.Exec("UPDATE documents SET lazyllm_doc_id=''").Error; err != nil {
					t.Fatal(err)
				}
				batchDeleteFixtureFolder(t, http.StatusOK)
			} else {
				job := f.queuedDelete(t)
				if cause == "lookup-failed" {
					if err := f.db.Migrator().DropTable(&readonlyorm.LazyLLMDocRow{}); err != nil {
						t.Fatal(err)
					}
				}
				f.onDelete = func(*http.Request) (*http.Response, error) {
					return testJSONResponse(200, `{"code":200,"data":{"items":[{"doc_id":"worker-source","status":"DELETED","accepted":true}]}}`), nil
				}
				if _, err := runBatchCleanup(t.Context(), job, nil); (err != nil) != (cause == "lookup-failed") {
					t.Fatalf("cleanup: %v", err)
				}
			}
			assertBatchOriginal(t, f.path)
		})
	}
}
