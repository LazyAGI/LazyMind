package worker_test

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lazymind/scan_control_plane/internal/coreclient"
	"github.com/lazymind/scan_control_plane/internal/sourceengine/connector"
	"github.com/lazymind/scan_control_plane/internal/sourceengine/crawl"
	"github.com/lazymind/scan_control_plane/internal/sourceengine/state"
	"github.com/lazymind/scan_control_plane/internal/sourceengine/task"
	"github.com/lazymind/scan_control_plane/internal/sourceengine/tree"
	"github.com/lazymind/scan_control_plane/internal/sourceengine/worker"
	store "github.com/lazymind/scan_control_plane/internal/store/source"
)

func newDeleteTestSource(t *testing.T) (*sql.DB, *store.SQLRepository, store.SourceObject) {
	t.Helper()
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("sqlite", ":memory:")
	check(err)
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)
	repo := store.NewSQLRepositoryWithDriver("sqlite", db)
	check(repo.AutoMigrate())
	now := time.Now().UTC()
	seed := newWorkerIdempotencyStore(now)
	file := seed.seedPendingTask("file", "v1", state.SourceStateNew, state.PendingActionCreate)
	check(repo.CreateSourceWithBindings(ctx, store.SourceCreateRecord{
		Source:   seed.sources[file.SourceID],
		Bindings: []store.Binding{seed.bindings[workerIdempotencyBindingKey(file.SourceID, file.BindingID)]},
	}))
	object := seed.objects[workerIdempotencyKey(file.SourceID, file.BindingID, file.ObjectKey)]
	check(repo.UpsertObjects(ctx, []store.SourceObject{object}))
	return db, repo, object
}

func TestDeleteAfterRepeatedSuccessfulCreate(t *testing.T) {
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	_, repo, object := newDeleteTestSource(t)
	now := time.Now().UTC()
	clock := func() time.Time { return now }
	reducer := state.NewDBStateReducer(repo, state.WithClock(clock))
	planner := task.NewDBTaskPlanner(repo, task.WithClock(clock))
	core := newWorkerIdempotencyCoreClient()
	temp := &workerIdempotencyTempObjectStore{Objects: map[string][]byte{"file": []byte("test")}}
	parser := worker.NewDefaultParseWorker(repo, mustRegistry(t, &workerSpyConnector{exportVersion: "v1"}), core, reducer, temp, worker.WithClock(clock))
	run := func(action string) store.ParseTask {
		t.Helper()
		request := task.GenerateRequest{SourceID: object.SourceID, BindingID: object.BindingID}
		result, err := planner.GenerateTasks(ctx, request)
		check(err)
		if len(result.TaskIDs) != 1 {
			t.Fatalf("expected one %s task: %+v", action, result)
		}
		again, err := planner.GenerateTasks(ctx, request)
		check(err)
		if len(again.TaskIDs) != 1 || again.TaskIDs[0] != result.TaskIDs[0] {
			t.Fatalf("repeated scan did not reuse the active %s", action)
		}
		check(parser.RunOnce(ctx, "parser"))
		item, err := repo.GetParseTask(ctx, result.TaskIDs[0])
		check(err)
		if item.Task.TaskAction != action || item.Task.Status != worker.TaskStatusSucceeded || item.Task.TargetVersionID != "v1" {
			t.Fatalf("unexpected %s result: %+v", action, item.Task)
		}
		return item.Task
	}
	var previous string
	for range 2 {
		now = now.Add(time.Minute)
		_, err := reducer.ReduceSeenObjects(ctx, crawl.ReduceSeenInput{
			SourceID: object.SourceID, BindingID: object.BindingID, BindingGeneration: 1, Objects: []store.SourceObject{object},
		})
		check(err)
		created := run(task.TaskActionCreate)
		if created.CoreDocumentID == "" || created.CoreDocumentID == previous {
			t.Fatalf("expected a new Core document: %+v", created)
		}
		now = now.Add(time.Minute)
		_, err = reducer.ReduceMissingObjects(ctx, crawl.ReduceMissingInput{
			SourceID: object.SourceID, BindingID: object.BindingID, BindingGeneration: 1, RunSucceeded: true,
			Coverage: crawl.Coverage{ScopeType: connector.ScopeTypeFull, Complete: true, CoveredTargetRoot: true},
		})
		check(err)
		deleted := run(task.TaskActionDelete)
		if deleted.CoreDocumentID != created.CoreDocumentID {
			t.Fatalf("deleted %q, want %q", deleted.CoreDocumentID, created.CoreDocumentID)
		}
		previous = created.CoreDocumentID
	}
}

func TestDeleteAfterFailedCreate(t *testing.T) {
	const (
		legacy       = "legacy dead letter"
		taskOnly     = "legacy Core task ID only"
		stale        = "legacy ID from previous deletion"
		unresolved   = "unresolved Core task"
		download     = "export failed before submission"
		upload       = "upload rejected before task creation"
		invalid      = "Core rejected invalid original"
		recreated    = "same version restored after deletion"
		interrupted  = "submitted save interrupted then export failed"
		early        = "delete during interrupted retry lease"
		earlyUnknown = "delete during unconfirmed retry lease"
		unknown      = "interrupted submission cannot be confirmed"
		reload       = "submitted save interrupted with readable file"
		mismatch     = "lookup returned a different task"
		responseLost = "task response lost then export failed"
		start        = "start failed after creation"
		rejected     = "Core rejected delete"
		saveFailed   = "delete commit failed"
	)
	for _, scenario := range []string{
		"parse failed", legacy, taskOnly, stale, unresolved, download, upload, invalid, recreated,
		interrupted, early, earlyUnknown, unknown, reload, mismatch, responseLost, start, rejected, saveFailed,
	} {
		t.Run(scenario, func(t *testing.T) {
			oldBuild := scenario == legacy || scenario == taskOnly || scenario == unresolved || scenario == stale
			noTask := scenario == download || scenario == upload || scenario == invalid || scenario == recreated
			beforeExpiry := scenario == early || scenario == earlyUnknown
			lostSave := beforeExpiry || scenario == interrupted || scenario == unknown || scenario == reload || scenario == mismatch
			unconfirmed := scenario == unresolved || scenario == responseLost || scenario == unknown || scenario == earlyUnknown || scenario == mismatch
			expectLink := !noTask && (!lostSave || scenario == reload) && scenario != responseLost
			ctx := t.Context()
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			db, repo, object := newDeleteTestSource(t)
			reducer := state.NewDBStateReducer(repo)
			_, err := reducer.ReduceSeenObjects(ctx, crawl.ReduceSeenInput{
				SourceID: object.SourceID, BindingID: object.BindingID, BindingGeneration: 1, Objects: []store.SourceObject{object},
			})
			check(err)
			now := time.Now().Add(time.Minute)
			planner := task.NewDBTaskPlanner(repo, task.WithClock(func() time.Time { return now }))
			plan := func() string {
				t.Helper()
				result, err := planner.GenerateTasks(ctx, task.GenerateRequest{SourceID: object.SourceID, BindingID: object.BindingID})
				check(err)
				if len(result.TaskIDs) != 1 {
					t.Fatalf("expected one task: %+v", result)
				}
				return result.TaskIDs[0]
			}

			var deletes atomic.Int32
			var wrongDeletes atomic.Int32
			var submittedID atomic.Value
			mux := http.NewServeMux()
			mux.HandleFunc("POST /datasets/dataset-1/uploads", func(w http.ResponseWriter, r *http.Request) {
				if submittedID.Load() != nil {
					t.Error("uploaded again after Core created the task")
				}
				if scenario == upload {
					http.Error(w, "empty file", 400)
					return
				}
				io.WriteString(w, `{"files":[{"upload_file_id":"upload"}]}`)
			})
			mux.HandleFunc("POST /datasets/dataset-1/tasks", func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					AllowPartial bool `json:"allow_partial"`
					Items        []struct {
						TaskID string `json:"task_id"`
					} `json:"items"`
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Items) != 1 {
					t.Errorf("invalid create request: %+v, %v", req, err)
					return
				}
				if scenario == invalid {
					if !req.AllowPartial {
						http.Error(w, `{"code":2000203,"message":"Invalid request"}`, http.StatusBadRequest)
						return
					}
					io.WriteString(w, `{"tasks":[],"outcomes":[{"input_index":0,"task_ids":[],"status":"FAILED","code":"INVALID_ARGUMENT","message":"PDF is incomplete"}]}`)
					return
				}
				if lostSave {
					id := req.Items[0].TaskID
					if id == "" {
						id = "assigned-by-core"
					}
					submittedID.Store(id)
					json.NewEncoder(w).Encode(map[string]string{"task_id": id, "document_id": "doc"})
					return
				}
				if scenario == responseLost {
					return // empty response after POST
				}
				io.WriteString(w, `{"tasks":[{"task_id":"parse","document_id":"doc"}]}`)
			})
			mux.HandleFunc("POST /datasets/dataset-1/tasks:start", func(w http.ResponseWriter, r *http.Request) {
				if scenario == start {
					http.Error(w, "start failed", http.StatusBadGateway)
				}
			})
			mux.HandleFunc("GET /datasets/dataset-1/tasks/parse", func(w http.ResponseWriter, r *http.Request) {
				if scenario == taskOnly {
					io.WriteString(w, `{"task_state":"FAILED","document_id":"doc"}`)
					return
				}
				io.WriteString(w, `{"task_state":"FAILED","err_msg":"bad file"}`)
			})
			mux.HandleFunc("GET /datasets/dataset-1/tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
				if scenario == unknown || scenario == earlyUnknown || r.PathValue("id") != submittedID.Load() {
					http.NotFound(w, r)
					return
				}
				if scenario == mismatch {
					io.WriteString(w, `{"task_id":"other","task_state":"FAILED","document_id":"old"}`)
					return
				}
				json.NewEncoder(w).Encode(map[string]string{"task_id": r.PathValue("id"), "task_state": "FAILED", "document_id": "doc"})
			})
			mux.HandleFunc("DELETE /datasets/dataset-1/documents/doc", func(w http.ResponseWriter, r *http.Request) {
				if deletes.Add(1) > 1 && scenario == saveFailed {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if scenario == rejected {
					http.Error(w, "forbidden", http.StatusForbidden)
				}
			})
			mux.HandleFunc("DELETE /datasets/dataset-1/documents/old", func(w http.ResponseWriter, r *http.Request) {
				wrongDeletes.Add(1)
				w.WriteHeader(http.StatusNotFound)
			})
			server := httptest.NewServer(mux)
			defer server.Close()
			core, err := coreclient.NewHTTPCoreClient(server.URL, server.Client())
			check(err)
			conn := &workerSpyConnector{exportVersion: "v1"}
			if scenario == download || scenario == recreated {
				conn.exportErr = errors.New("unreadable file")
			}
			temp := &workerIdempotencyTempObjectStore{Objects: map[string][]byte{"file": []byte("bad file")}}
			attempts := int64(1)
			if scenario == responseLost || scenario == upload || scenario == invalid {
				attempts = 2
			}
			parser := worker.NewDefaultParseWorker(repo, mustRegistry(t, conn), core, reducer, temp, worker.WithDeadLetterAfter(attempts), worker.WithClock(func() time.Time { return now }))
			createID := plan()
			if beforeExpiry {
				// The first attempt did not reach Core. Retry that same task.
				conn.exportErr = errors.New("unreadable file")
				check(parser.RunOnce(ctx, "parser"))
				conn.exportErr = nil
				if plan() != createID {
					t.Fatal("expected to retry the original CREATE")
				}
			}
			if lostSave {
				_, err = db.Exec(`CREATE TRIGGER fail_submit BEFORE UPDATE OF status ON parse_tasks WHEN NEW.status = 'SUBMITTED' BEGIN SELECT RAISE(ABORT, 'test interruption'); END`)
				check(err)
				if err := parser.RunOnce(ctx, "parser"); err == nil || submittedID.Load() == nil {
					t.Fatal("expected interruption after Core created the document")
				}
				_, err = db.Exec("DROP TRIGGER fail_submit")
				check(err)
				if !beforeExpiry {
					now = now.Add(2 * time.Minute)
					if scenario != reload {
						conn.exportErr = errors.New("unreadable on retry")
					}
				}
			}
			if !beforeExpiry {
				check(parser.RunOnce(ctx, "parser"))
			}
			if attempts == 2 {
				if scenario == responseLost {
					conn.exportErr = errors.New("unreadable on retry")
				}
				now = now.Add(time.Minute)
				check(parser.RunOnce(ctx, "parser"))
			}
			if expectLink && scenario != start {
				submitted, err := repo.GetParseTask(ctx, createID)
				check(err)
				if submitted.Document.CoreDocumentID != "doc" || submitted.State.BaselineVersion != "" {
					t.Errorf("submitted document link or baseline incorrect: %+v", submitted.Document)
				}
				check(worker.NewCoreResultReconciler(repo, core, reducer, worker.WithReconcilerClock(func() time.Time { return now })).RunOnce(ctx, "poll"))
			}
			failed, err := repo.GetParseTask(ctx, createID)
			check(err)
			if beforeExpiry {
				if failed.Task.Status != worker.TaskStatusRunning || failed.Task.LeaseUntil == nil || !failed.Task.LeaseUntil.After(now) {
					t.Fatalf("expected an interrupted CREATE with a live lease: %+v", failed.Task)
				}
			} else if failed.Task.Status != worker.TaskStatusFailed || failed.State.BaselineVersion != "" || failed.Document.ParseStatus != "FAILED" {
				t.Fatalf("expected first import failure: %+v", failed.Task)
			}
			if oldBuild {
				failed.Document.CoreDocumentID = ""
				if scenario == stale {
					previous := failed.Task.CreatedAt.Add(-time.Hour)
					failed.State.LastSyncedAt = &previous
					check(repo.SaveDocumentState(ctx, *failed.State))
					failed.Document.CoreDocumentID = "old"
					failed.Document.CurrentVersionID = "old-version"
					prior := failed.Task
					prior.TaskID, prior.IdempotencyKey = "previous-create", "previous-key"
					prior.CoreDocumentID, prior.CreatedAt = "old", previous.Add(-time.Minute)
					check(repo.CreateParseTask(ctx, prior))
				}
				check(repo.UpdateDocument(ctx, *failed.Document))
				if scenario == taskOnly || scenario == unresolved {
					failed.Task.CoreDocumentID = ""
					check(repo.SaveParseTask(ctx, failed.Task))
				}
			} else if expectLink && failed.Document.CoreDocumentID != "doc" {
				t.Errorf("failed create lost the Core document ID: %+v", failed.Document)
			}
			_, err = reducer.ReduceMissingObjects(ctx, crawl.ReduceMissingInput{
				SourceID: object.SourceID, BindingID: object.BindingID, BindingGeneration: 1, RunSucceeded: true,
				Coverage: crawl.Coverage{ScopeType: connector.ScopeTypeFull, Complete: true, CoveredTargetRoot: true},
			})
			check(err)
			if scenario == saveFailed {
				failed.State.BaselineVersion = "v1"
				failed.State.SourceState = state.SourceStateDeleted
				failed.State.PendingAction = state.PendingActionDelete
				check(repo.SaveDocumentState(ctx, *failed.State))
			}
			deleteID := plan()
			if oldBuild {
				// Previous builds exhausted DELETE retries before sending the request.
				const reason = "source_document_id is required for delete"
				pending, err := repo.GetParseTask(ctx, deleteID)
				check(err)
				dead, _, err := repo.RetryOrDeadLetterTask(ctx, pending.Task, reason, time.Now(), 1, 0)
				check(err)
				check(reducer.ApplyTaskFailure(ctx, state.TaskFailureInput{Task: dead, ErrorCode: reason, Phase: "parse"}))
				if plan() != deleteID {
					t.Fatal("rescan did not restore the failed delete")
				}
			}
			if scenario == saveFailed {
				_, err = db.Exec(`CREATE TRIGGER fail_save BEFORE UPDATE OF status ON parse_tasks WHEN NEW.status = 'SUCCEEDED' BEGIN SELECT RAISE(ABORT, 'test interruption'); END`)
				check(err)
				if err := parser.RunOnce(ctx, "parser"); err == nil {
					t.Fatal("expected interrupted delete commit")
				}
				_, err = db.Exec("DROP TRIGGER fail_save")
				check(err)
				now = now.Add(2 * time.Minute)
			}
			check(parser.RunOnce(ctx, "parser"))
			if scenario == responseLost {
				now = now.Add(time.Minute)
				check(parser.RunOnce(ctx, "parser"))
			}
			if beforeExpiry {
				now = now.Add(2 * time.Minute)
				check(parser.RunOnce(ctx, "parser"))
			}
			if scenario == "parse failed" || scenario == recreated || scenario == rejected {
				// The watch event can follow a full sync that already processed this deletion.
				event := object
				event.DeletedAtSource = &now
				event.SourceVersion = "deleted:" + now.Format(time.RFC3339Nano)
				_, err = reducer.ReduceSeenObjects(ctx, crawl.ReduceSeenInput{
					SourceID: object.SourceID, BindingID: object.BindingID, BindingGeneration: 1, Objects: []store.SourceObject{event},
				})
				check(err)
			}
			deleted, err := repo.GetParseTask(ctx, deleteID)
			check(err)
			list, err := tree.NewDBSourceDocumentQuery(repo, tree.TreeQueryLimits{}).ListDocuments(ctx, tree.SourceDocumentListRequest{SourceID: object.SourceID, BindingID: object.BindingID})
			check(err)
			wantDeletes := int32(1)
			if noTask || unconfirmed {
				wantDeletes = 0
			}
			if scenario == saveFailed {
				wantDeletes = 2
			}
			if wrongDeletes.Load() != 0 {
				t.Error("targeted a previous document")
			}
			if deletes.Load() != wantDeletes {
				t.Errorf("Core deletes = %d, want %d", deletes.Load(), wantDeletes)
			}
			if scenario == rejected || unconfirmed {
				if deleted.Task.Status != worker.TaskStatusFailed || list.Total != 1 || list.Summary["failed_task_count"] != int64(1) {
					t.Fatalf("only the current delete failure should be visible: %+v, %+v", deleted.Task, list)
				}
				return
			}
			if deleted.Task.Status != worker.TaskStatusSucceeded || deleted.Document.CoreDocumentID != "" || deleted.State.PendingAction != "" || len(deleted.State.LastError) != 0 || list.Total != 0 || list.Summary["failed_task_count"] != int64(0) {
				t.Fatalf("document or failure still visible after cleanup: %+v, %+v", deleted.Task, list)
			}
			history, err := repo.GetParseTask(ctx, createID)
			check(err)
			if beforeExpiry {
				if history.Task.Status != worker.TaskStatusSuperseded {
					t.Fatalf("expired CREATE was not superseded: %+v", history.Task)
				}
			} else if history.Task.Status != worker.TaskStatusFailed {
				t.Error("original failure history lost")
			}
			if scenario == download || scenario == recreated {
				now = now.Add(time.Minute)
				if scenario == recreated {
					conn.exportErr = nil
				} else {
					object.SourceVersion = "v2"
				}
				seen := crawl.ReduceSeenInput{SourceID: object.SourceID, BindingID: object.BindingID, BindingGeneration: 1, Objects: []store.SourceObject{object}}
				_, err = reducer.ReduceSeenObjects(ctx, seen)
				check(err)
				nextID := plan()
				check(parser.RunOnce(ctx, "parser"))
				if scenario == recreated {
					check(worker.NewCoreResultReconciler(repo, core, reducer, worker.WithReconcilerClock(func() time.Time { return now })).RunOnce(ctx, "poll"))
					if nextID == createID {
						t.Error("reused a CREATE from before the previous deletion")
					}
					wantDeletes = 1
				}
				seen.Objects[0].DeletedAtSource = &now
				seen.Objects[0].SourceVersion = "deleted"
				_, err = reducer.ReduceSeenObjects(ctx, seen)
				check(err)
				secondID := plan()
				check(parser.RunOnce(ctx, "parser"))
				second, err := repo.GetParseTask(ctx, secondID)
				check(err)
				if second.Task.Status != worker.TaskStatusSucceeded || second.State.DocumentListVisible || deletes.Load() != wantDeletes {
					t.Fatalf("second deletion issued %d Core deletes, want %d: %+v", deletes.Load(), wantDeletes, second.Task)
				}
			}
		})
	}
}
