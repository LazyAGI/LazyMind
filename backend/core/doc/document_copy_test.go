package doc

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"lazymind/core/acl"
	"lazymind/core/asyncjob"
	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
)

type copyFixture struct {
	db         *orm.DB
	path       string
	request    *http.Request
	sends      int
	targetID   string
	receipt    string
	onTransfer func()
	onDelete   func(*http.Request) (*http.Response, error)
}

func newCopyFixture(t *testing.T) *copyFixture {
	t.Helper()
	db, path, _ := batchOriginalFixture(t)
	seedDocumentListDataset(t, db, "dataset-2", "user-1")
	if err := db.AutoMigrate(&orm.ACLModel{}, &orm.ACLGroupModel{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE documents SET lazyllm_doc_id = 'worker-source' WHERE id='doc-1'").Error; err != nil {
		t.Fatal(err)
	}
	t.Setenv("LAZYMIND_AUTH_SERVICE_URL", "http://auth.test")
	t.Setenv("LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN", "test")
	t.Setenv("LAZYMIND_DOCUMENT_SERVICE_URL", "http://worker.test")
	f := &copyFixture{db: db, path: path, request: httptest.NewRequest("POST", "/datasets/dataset-1/tasks:start", nil), receipt: "SUCCESS"}
	f.request.Header.Set("X-User-Id", "user-1")
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/authservice/user/user-1/identity/internal":
			return testJSONResponse(200, `{"sub":"user-1","tenant_id":"default","permissions":["document.write"]}`), nil
		case "/v1/docs/delete":
			if f.onDelete != nil {
				return f.onDelete(r)
			}
			return testJSONResponse(200, `{"code":200,"data":{"items":[]}}`), nil
		case "/v1/docs/transfer":
			f.sends++
			var req transferRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				return nil, err
			}
			if len(req.Items) != 1 || req.IdempotencyKey == "" {
				return nil, errors.New("invalid transfer request")
			}
			item := req.Items[0]
			f.targetID = item.TargetDocID
			if f.onTransfer != nil {
				f.onTransfer()
			}
			if f.receipt == "timeout" {
				return nil, context.DeadlineExceeded
			}
			if f.receipt == "mismatch" {
				item.TargetDocID = "another"
			}
			response := map[string]any{"doc_id": item.DocID, "target_doc_id": item.TargetDocID, "source_kb_id": item.SourceKbID, "target_kb_id": item.TargetKbID, "mode": "copy", "task_id": "worker-copy", "status": f.receipt, "accepted": f.receipt != "refused"}
			return testJSONResponse(200, string(mustJSON(map[string]any{"code": 200, "data": map[string]any{"items": []any{response}}}))), nil
		default:
			return testJSONResponse(404, "{}"), nil
		}
	})
	return f
}

func (f *copyFixture) create(source, parent string) (orm.Task, error) {
	return createTaskFromExistingDocument(f.request, "dataset-1", "user-1", "Alice", CreateTaskItem{Task: TaskPayload{DocumentID: source, TargetDatasetID: "dataset-2", TargetPID: parent}}, string(TaskTypeCopy))
}

func (f *copyFixture) start(t *testing.T, source string) (orm.Task, asyncjob.Job) {
	t.Helper()
	task, err := f.create(source, "")
	if err != nil {
		t.Fatal(err)
	}
	result, err := startCopyTasksInternal(f.request, task.DatasetID, []string{task.ID})
	if err != nil || len(result) != 1 || result[0].SubmitStatus != "ACCEPTED" {
		t.Fatalf("start %+v %v", result, err)
	}
	var row orm.AsyncJob
	if err = f.db.Where("job_type=?", documentCopyJob).Take(&row).Error; err != nil {
		t.Fatal(err)
	}
	return task, asyncjob.Job{ID: row.ID, CreateUserID: row.CreateUserID, PayloadJSON: row.PayloadJSON, AttemptCount: row.MaxAttempts, MaxAttempts: row.MaxAttempts}
}

func (f *copyFixture) check(t *testing.T, task orm.Task, want string, visible int64) {
	t.Helper()
	if err := f.db.Where("id=?", task.ID).Take(&task).Error; err != nil {
		t.Fatal(err)
	}
	got := buildTaskResponse(f.request, task)
	if got.TaskState != want {
		t.Fatalf("task state %q expected %q, %s", got.TaskState, want, got.ErrMsg)
	}
	var count int64
	if err := f.db.Model(&orm.Document{}).Where("dataset_id='dataset-2' AND deleted_at IS NULL").Count(&count).Error; err != nil || count != visible {
		t.Fatalf("target count=%d, want %d err=%v", count, visible, err)
	}
}

func TestDocumentCopyTargetScope(t *testing.T) {
	for _, cause := range []string{"missing", "deleted", "foreign", "read-only", "unknown-parent", "not-folder", "unparsed", "revoked-before-start"} {
		t.Run(cause, func(t *testing.T) {
			f := newCopyFixture(t)
			var parent string
			var err error
			switch cause {
			case "missing":
				err = f.db.Exec("DELETE FROM datasets WHERE id='dataset-2'").Error
			case "deleted":
				err = f.db.Exec("UPDATE datasets SET deleted_at=CURRENT_TIMESTAMP WHERE id='dataset-2'").Error
			case "foreign":
				err = f.db.Exec("UPDATE datasets SET tenant_id='other' WHERE id='dataset-2'").Error
			case "read-only":
				err = f.db.Exec("UPDATE datasets SET create_user_id='other' WHERE id='dataset-2'").Error
				aclIndependenceGrant(t, f.db, "dataset-2", "user-1", acl.PermissionDatasetRead)
			case "unknown-parent":
				parent = "missing"
			case "not-folder":
				parent = "f"
				err = f.db.Create(&orm.Document{ID: parent, DatasetID: "dataset-2", DocumentType: "PDF", DisplayName: "paper.pdf"}).Error
			case "unparsed":
				err = f.db.Exec("UPDATE documents SET lazyllm_doc_id='' WHERE id='doc-1'").Error
			}
			if err != nil {
				t.Fatal(err)
			}
			task, err := f.create("doc-1", parent)
			if cause == "unparsed" || cause == "revoked-before-start" {
				if err != nil {
					t.Fatal(err)
				}
				if cause == "revoked-before-start" {
					if err := f.db.Exec("UPDATE datasets SET tenant_id='other' WHERE id='dataset-2'").Error; err != nil {
						t.Fatal(err)
					}
				}
				res, err := startCopyTasksInternal(f.request, task.DatasetID, []string{task.ID})
				if err != nil || len(res) != 1 || res[0].Status != "FAILED" {
					t.Fatalf("expected rejection: %+v %v", res, err)
				}
			} else if err == nil {
				t.Fatal("created unauthorized task")
			}
			var n int64
			if err := f.db.Model(&orm.AsyncJob{}).Count(&n).Error; err != nil || n != 0 || f.sends != 0 {
				t.Fatalf("task executed %d %d %v", n, f.sends, err)
			}
		})
	}
}

func TestDocumentCopyPendingThenTerminal(t *testing.T) {
	for _, terminal := range []string{"SUCCESS", "FAILED", "wrong-target"} {
		t.Run(terminal, func(t *testing.T) {
			f := newCopyFixture(t)
			f.receipt = "WAITING"
			task, job := f.start(t, "doc-1")
			if err := f.db.Create(&readonlyorm.LazyLLMDocServiceTaskRow{TaskID: "old", DocID: "worker-source", KbID: "kb-dataset-1", Status: "SUCCESS"}).Error; err != nil {
				t.Fatal(err)
			}
			f.check(t, task, "WORKING", 0)
			res, err := runDocumentCopy(t.Context(), job, nil)
			if !res.DeferAttempt || err == nil {
				t.Fatalf("no deferral: %+v %v", res, err)
			}
			f.check(t, task, "WORKING", 0)
			worker := readonlyorm.LazyLLMDocServiceTaskRow{TaskID: "worker-copy", DocID: f.targetID, KbID: "kb-dataset-2", Status: terminal}
			if terminal == "wrong-target" {
				worker.DocID = "another"
				worker.Status = "SUCCESS"
			}
			if err := f.db.Create(&worker).Error; err != nil {
				t.Fatal(err)
			}
			_, err = runDocumentCopy(t.Context(), job, nil)
			if terminal == "SUCCESS" {
				if err != nil {
					t.Fatal(err)
				}
				f.check(t, task, "SUCCESS", 1)
				if _, err = runDocumentCopy(t.Context(), job, nil); err != nil {
					t.Fatal(err)
				}
				f.check(t, task, "SUCCESS", 1)
				batchDeleteFixtureFolder(t, http.StatusOK)
				assertBatchOriginal(t, f.path)
			} else {
				if err == nil {
					t.Fatal("expected worker failure")
				}
				f.check(t, task, "FAILED", 0)
			}
			if f.sends != 1 {
				t.Fatalf("dispatched %d times", f.sends)
			}
		})
	}
}

func TestDocumentCopyDoesNotPublishOnFailure(t *testing.T) {
	for _, cause := range []string{"timeout", "refused", "mismatch", "source-deleted", "source-moved", "source-modified", "revoked", "target-deleted", "child-rejected"} {
		t.Run(cause, func(t *testing.T) {
			f := newCopyFixture(t)
			task, job := f.start(t, "folder-1")
			f.onTransfer = func() {
				sql := map[string]string{
					"source-deleted":  "UPDATE documents SET deleted_at=CURRENT_TIMESTAMP WHERE id='doc-1'",
					"source-moved":    "UPDATE documents SET p_id='' WHERE id='doc-1'",
					"source-modified": "UPDATE documents SET resource_version=resource_version+1 WHERE id='doc-1'",
					"revoked":         "UPDATE datasets SET create_user_id='other' WHERE id='dataset-2'",
					"target-deleted":  "UPDATE datasets SET deleted_at=CURRENT_TIMESTAMP WHERE id='dataset-2'",
					"child-rejected":  "CREATE TRIGGER inject BEFORE INSERT ON documents WHEN NEW.dataset_id = 'dataset-2' AND NEW.p_id <> '' BEGIN SELECT RAISE(ABORT, 'child failed'); END",
				}[cause]
				if sql != "" {
					if err := f.db.Exec(sql).Error; err != nil {
						t.Fatal(err)
					}
				} else {
					f.receipt = cause
				}
			}
			if _, err := runDocumentCopy(t.Context(), job, nil); err == nil {
				t.Fatal("unexpected success")
			}
			f.check(t, task, "FAILED", 0)
			assertBatchOriginal(t, f.path)
		})
	}
}

func TestBatchDeleteOriginalBlockedWhenInUse(t *testing.T) {
	for _, cause := range []string{"paper", "reader", "new-child", "moved-child", "revoked", "changed-version", "other-index-owner", "shared-kb", "trimmed-index-owner"} {
		t.Run(cause, func(t *testing.T) {
			f := newCopyFixture(t)
			var ds orm.Dataset
			var rows []orm.Document
			if err := f.db.Where("id=?", "dataset-1").Take(&ds).Error; err != nil {
				t.Fatal(err)
			}
			if err := f.db.Where("dataset_id=?", ds.ID).Find(&rows).Error; err != nil {
				t.Fatal(err)
			}
			var err error
			switch cause {
			case "paper":
				err = f.db.Create(&orm.PaperLibraryAttachment{ID: "x", PaperID: "p", DatasetID: "dataset-1", DocumentID: "doc-1"}).Error
			case "reader":
				err = f.db.Create(&orm.AsyncJob{ID: "job", JobType: ReadingPreparationJob, Status: "running", PayloadJSON: mustJSON(map[string]string{"dataset_id": "dataset-1", "document_id": "doc-1"}), NextRunAt: time.Now()}).Error
			case "new-child":
				err = f.db.Create(&orm.Document{ID: "new", DatasetID: "dataset-1", PID: "folder-1"}).Error
			case "moved-child":
				err = f.db.Exec("UPDATE documents SET p_id='' WHERE id='doc-1'").Error
			case "revoked":
				err = f.db.Exec("UPDATE datasets SET create_user_id='other' WHERE id='dataset-1'").Error
			case "changed-version":
				err = f.db.Exec("UPDATE documents SET resource_version=resource_version+1 WHERE id='doc-1'").Error
			case "shared-kb":
				err = f.db.Exec("UPDATE datasets SET kb_id=' kb-dataset-1 ' WHERE id='dataset-2'").Error
			case "trimmed-index-owner":
				err = f.db.Create(&orm.Document{ID: "other", DatasetID: ds.ID, LazyllmDocID: " worker-source "}).Error
			case "other-index-owner":
				err = f.db.Create(&orm.Document{ID: "other", DatasetID: ds.ID, LazyllmDocID: "worker-source"}).Error
			}
			if err != nil {
				t.Fatal(err)
			}
			if cause == "paper" || cause == "reader" {
				batchDeleteFixtureFolder(t, http.StatusConflict)
			} else {
				_, err = deleteDocumentBatch(f.request, ds, rows)
				var conflict *ResourceError
				if !errors.As(err, &conflict) || (conflict.Code != "CONFLICT" && conflict.Code != "FORBIDDEN") {
					t.Fatalf("unsafe stale selection: %v", err)
				}
			}
			assertBatchOriginal(t, f.path)
			var n int64
			if err := f.db.Model(&orm.Document{}).Where("deleted_at IS NOT NULL").Count(&n).Error; err != nil || n != 0 {
				t.Fatalf("lost rows: %d %v", n, err)
			}
		})
	}
}

func TestDocumentCopyDeniedRestartCannotOverwriteReceipts(t *testing.T) {
	f := newCopyFixture(t)
	f.receipt = "WAITING"
	task, job := f.start(t, "doc-1")
	if result, err := runDocumentCopy(t.Context(), job, nil); err == nil || !result.DeferAttempt {
		t.Fatalf("wanted pending, got %+v %v", result, err)
	}
	aclIndependenceGrant(t, f.db, "dataset-1", "other", acl.PermissionDatasetUpload)
	other := httptest.NewRequest(http.MethodPost, "/datasets/dataset-1/tasks:start", nil)
	other.Header.Set("X-User-Id", "other")
	for _, expected := range []string{"WORKING", "SUCCESS"} {
		var before, after orm.Task
		if err := f.db.Where("id=?", task.ID).Take(&before).Error; err != nil {
			t.Fatal(err)
		}
		result, _ := startTasksInternal(other, task.DatasetID, []string{task.ID})
		if len(result) != 1 || result[0].Status != "FAILED" {
			t.Fatalf("expected rejected restart: %+v", result)
		}
		if err := f.db.Where("id=?", task.ID).Take(&after).Error; err != nil {
			t.Fatal(err)
		}
		if string(before.Ext) != string(after.Ext) {
			t.Fatalf("rejection overwrote %s task", expected)
		}
		if expected == "WORKING" {
			f.check(t, task, "WORKING", 0)
			if err := f.db.Create(&readonlyorm.LazyLLMDocServiceTaskRow{TaskID: "worker-copy", DocID: f.targetID, KbID: "kb-dataset-2", Status: "SUCCESS"}).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := runDocumentCopy(t.Context(), job, nil); err != nil {
				t.Fatal(err)
			}
		}
		f.check(t, task, "SUCCESS", 1)
	}
}

func TestDocumentCopyMissingReceiptIsBounded(t *testing.T) {
	f := newCopyFixture(t)
	task, job := f.start(t, "doc-1")
	f.receipt = "WAITING"
	if res, err := runDocumentCopy(t.Context(), job, nil); err == nil || !res.DeferAttempt {
		t.Fatalf("%+v %v", res, err)
	}
	var p copyPayload
	if err := json.Unmarshal(job.PayloadJSON, &p); err != nil {
		t.Fatal(err)
	}
	p.Deadline = time.Now().Add(-time.Second)
	job.PayloadJSON = mustJSON(p)
	if res, err := runDocumentCopy(t.Context(), job, nil); err == nil || !res.Permanent {
		t.Fatalf("%+v %v", res, err)
	}
	f.check(t, task, "FAILED", 0)
}

func TestDocumentCopySurvivesInitialSQLFailure(t *testing.T) {
	f := newCopyFixture(t)
	task, job := f.start(t, "doc-1")
	if err := f.db.Exec("ALTER TABLE tasks RENAME TO detached_tasks").Error; err != nil {
		t.Fatal(err)
	}
	if res, err := runDocumentCopy(t.Context(), job, nil); err == nil || !res.DeferAttempt || res.Permanent {
		t.Fatalf("%+v %v", res, err)
	}
	if err := f.db.Exec("ALTER TABLE detached_tasks RENAME TO tasks").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := runDocumentCopy(t.Context(), job, nil); err != nil {
		t.Fatal(err)
	}
	f.check(t, task, "SUCCESS", 1)
}

func TestDocumentCopyRemainsFencedAfterTaskDeletion(t *testing.T) {
	f := newCopyFixture(t)
	task, job := f.start(t, "doc-1")
	f.onTransfer = func() {
		if err := f.db.Exec("UPDATE tasks SET deleted_at=CURRENT_TIMESTAMP WHERE id=?", task.ID).Error; err != nil {
			t.Fatal(err)
		}
	}
	if _, err := runDocumentCopy(t.Context(), job, nil); err == nil {
		t.Fatal("deleted task was published")
	}
	var n int64
	if err := f.db.Model(&orm.RejectedDocumentPublication{}).Where("dataset_id=? AND external_doc_id=?", "dataset-2", f.targetID).Count(&n).Error; err != nil || n != 1 {
		t.Fatalf("fence missing: %d %v", n, err)
	}
	if err := f.db.Model(&orm.Document{}).Where("dataset_id=?", "dataset-2").Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("unexpected visible copy: %d %v", n, err)
	}
}

func TestDocumentCopyActualRunner(t *testing.T) {
	f := newCopyFixture(t)
	task, job := f.start(t, "folder-1")
	var before orm.Dataset
	if err := f.db.Where("id=?", "dataset-2").Take(&before).Error; err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	runner := asyncjob.Start(ctx, f.db.DB, asyncjob.Options{JobTypes: []string{documentCopyJob}, Concurrency: 1, PollInterval: 10 * time.Millisecond, LockTTL: time.Minute})
	defer func() { cancel(); <-runner.Done() }()
	deadline := time.Now().Add(6 * time.Second)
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
	f.check(t, task, "SUCCESS", 2)
	var target orm.Dataset
	if err := f.db.Where("id=?", "dataset-2").Take(&target).Error; err != nil || target.ResourceVersion <= before.ResourceVersion {
		t.Fatalf("target version did not advance: %v", err)
	}
	var n int64
	if err := f.db.Model(&orm.RejectedDocumentPublication{}).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("fence after publication: %d %v", n, err)
	}
}

func TestDocumentCopyRestartAfterLostLease(t *testing.T) {
	f := newCopyFixture(t)
	task, job := f.start(t, "doc-1")
	if err := f.db.Model(&orm.AsyncJob{}).Where("id=?", job.ID).Update("status", "failed").Error; err != nil {
		t.Fatal(err)
	}
	var current orm.Task
	if err := f.db.Where("id=?", task.ID).Take(&current).Error; err != nil {
		t.Fatal(err)
	}
	rows := []orm.Task{current}
	projectCopyFailures(f.db.DB, rows)
	if got := buildTaskResponse(f.request, rows[0]); got.TaskState != "FAILED" || got.ErrMsg == "" {
		t.Fatalf("stale task presented as %+v", got)
	}
	for i := 0; i < 2; i++ {
		res, err := startCopyTasksInternal(f.request, task.DatasetID, []string{task.ID})
		if err != nil || len(res) != 1 || res[0].Status != "STARTED" {
			t.Fatalf("restart: %+v %v", res, err)
		}
	}
	var n int64
	if err := f.db.Model(&orm.AsyncJob{}).Where("status='pending'").Count(&n).Error; err != nil || n != 1 {
		t.Fatalf("pending jobs %d: %v", n, err)
	}
	if _, err := runDocumentCopy(t.Context(), job, nil); err != nil || f.sends != 0 {
		t.Fatalf("lost attempt took over: %d, %v", f.sends, err)
	}
}

func TestDocumentCopyConcurrentSourceDeletion(t *testing.T) {
	f := newCopyFixture(t)
	_, job := f.start(t, "doc-1")
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	f.onTransfer = func() { close(started); <-release }
	go func() { _, err := runDocumentCopy(t.Context(), job, nil); done <- err }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("job exited before transfer: %v", err)
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("copy never reached worker")
	}
	func() {
		defer close(release)
		batchDeleteFixtureFolder(t, http.StatusOK)
	}()
	if err := <-done; err == nil {
		t.Fatal("published a late result after source deletion")
	}
	var n int64
	if err := f.db.Model(&orm.Document{}).Where("dataset_id=?", "dataset-2").Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("dangling target: %d %v", n, err)
	}
	if err := f.db.Model(&orm.RejectedDocumentPublication{}).Where("dataset_id=? AND external_doc_id=?", "dataset-2", f.targetID).Count(&n).Error; err != nil || n != 1 {
		t.Fatalf("late target unprotected: %d %v", n, err)
	}
}

func TestDocumentCopyTargetFolderMustRemainLive(t *testing.T) {
	f := newCopyFixture(t)
	if err := f.db.Create(&orm.Document{ID: "folder", DatasetID: "dataset-2", DisplayName: "folder", DocumentType: "FOLDER"}).Error; err != nil {
		t.Fatal(err)
	}
	task, err := f.create("doc-1", "folder")
	if err != nil {
		t.Fatal(err)
	}
	result, err := startCopyTasksInternal(f.request, task.DatasetID, []string{task.ID})
	if err != nil || len(result) != 1 || result[0].Status != "STARTED" {
		t.Fatalf("%+v %v", result, err)
	}
	var job orm.AsyncJob
	if err = f.db.Where("job_type=?", documentCopyJob).Take(&job).Error; err != nil {
		t.Fatal(err)
	}
	f.onTransfer = func() {
		if e := f.db.Exec("UPDATE documents SET deleted_at=CURRENT_TIMESTAMP WHERE id='folder'").Error; e != nil {
			t.Fatal(e)
		}
	}
	if _, err = runDocumentCopy(t.Context(), asyncjob.Job{ID: job.ID, PayloadJSON: job.PayloadJSON, CreateUserID: job.CreateUserID}, nil); err == nil {
		t.Fatal("published to deleted folder")
	}
	f.check(t, task, "FAILED", 0)
}
