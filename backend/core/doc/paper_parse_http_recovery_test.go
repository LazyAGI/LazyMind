package doc

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"lazymind/core/acl"
	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
)

// Exercise both document handlers against a loopback DocServer fixture, including
// the transport-level and per-document rejections emitted by LazyLLM.
func TestPaperParseHTTPRecovery(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"binding conflict", 409, `{"code":409,"msg":"kb has no algorithm binding: hidden-kb","data":{"biz_code":"E_STATE_CONFLICT","kb_id":"hidden-kb"}}`},
		{"rejected item with stale task", 200, `{"code":200,"msg":"success","data":{"items":[{"doc_id":"remote","task_id":"old","accepted":false,"error_code":"E_STATE_CONFLICT","error_msg":"kb has no algorithm binding: hidden-kb"}]}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("LAZYMIND_RAG_ENABLED", "true")
			db, ds, document, _ := seedPaperImportPreparation(t, "academic_papers", ProcessingLevelStored, "demand")
			migrateTaskSubmissionSettings(t, db)
			if err := db.AutoMigrate(&orm.ACLModel{}, &orm.UserGroupModel{}, &orm.ACLGroupModel{}); err != nil {
				t.Fatal(err)
			}
			acl.InitStore(db)
			if err := db.Create(&orm.ACLModel{ResourceType: acl.ResourceTypeDB, ResourceID: ds.ID, GranteeType: acl.GranteeUser, TargetID: "reader", Permission: acl.PermissionDatasetRead}).Error; err != nil {
				t.Fatal(err)
			}
			var adds atomic.Int32
			var reparses atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v1/docs/add":
					var request addRequest
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.KbID != ds.KbID || request.ProcessingLevel != ProcessingLevelParsed || len(request.Items) != 1 || request.Items[0].Metadata["core_document_id"] != document.ID || request.IdempotencyKey == "" {
						t.Errorf("unexpected add request: %v", err)
					}
					if adds.Add(1) < 3 {
						w.WriteHeader(tc.status)
						fmt.Fprint(w, tc.body)
						return
					}
					fmt.Fprint(w, `{"code":200,"msg":"success","data":{"items":[{"doc_id":"remote","task_id":"accepted-task","accepted":true}]}}`)
				case "/v1/docs/reparse":
					if reparses.Add(1) == 1 {
						fmt.Fprint(w, `{"code":200,"msg":"success","data":{"task_ids":[]}}`)
						return
					}
					fmt.Fprint(w, `{"code":200,"msg":"success","data":{"task_ids":["reparse-task"]}}`)
				case "/v1/chunks":
					if r.URL.Query().Get("group") != RootNodeGroup || r.URL.Query().Get("doc_id") != "remote" {
						t.Errorf("unexpected roots: %s", r.URL)
					}
					fmt.Fprint(w, `{"items":[{"chunk_id":"root-1","content":"the current paper"}],"total":1}`)
				default:
					fmt.Fprint(w, `{"items":[]}`)
				}
			}))
			defer upstream.Close()
			for _, key := range []string{"LAZYMIND_ALGO_SERVICE_URL", "LAZYMIND_DOCUMENT_SERVICE_URL", "LAZYMIND_SCAN_CONTROL_PLANE_URL", "LAZYMIND_AUTH_SERVICE_URL"} {
				t.Setenv(key, upstream.URL)
			}
			router := mux.NewRouter()
			const path = "/datasets/{dataset}/documents/{document}"
			router.HandleFunc(path+"/parse-status", EnsureParsed).Methods("GET")
			router.HandleFunc(path+":ensure-parsed", EnsureParsed).Methods("POST")
			router.HandleFunc(path+":reparse", ReparseDocument).Methods("POST")
			call := func(user, method, suffix, key string, want int, result any) {
				t.Helper()
				r := httptest.NewRequest(method, "/datasets/ds/documents/paper"+suffix, strings.NewReader("{}"))
				r.Header.Set("X-User-Id", user)
				if key != "" {
					r.Header.Set("Idempotency-Key", key)
				}
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, r)
				if rec.Code != want || (result != nil && json.Unmarshal(rec.Body.Bytes(), result) != nil) || strings.Contains(rec.Body.String(), "hidden-kb") || strings.Contains(rec.Body.String(), "no tasks submitted") {
					t.Fatalf("%s %s returned %d %s", method, suffix, rec.Code, rec.Body)
				}
			}
			status := func(want string) EnsureDocumentParsedResult {
				t.Helper()
				var got EnsureDocumentParsedResult
				code := 200
				if want == "parsing" {
					code = 202
				}
				call("owner", "GET", "/parse-status", "", code, &got)
				if got.Status != want || (want != "failed" && got.Error != nil) {
					t.Fatalf("status=%+v want %s", got, want)
				}
				return got
			}
			status("not_requested")
			var failure struct {
				Code int                        `json:"code"`
				Data EnsureDocumentParsedResult `json:"data"`
			}
			call("owner", "POST", ":ensure-parsed", "", 502, &failure)
			if failure.Code != 2002214 {
				t.Fatalf("expected the catalogued parse submission error, got %+v", failure)
			}
			got := status("failed")
			if got.TaskID == "" || got.TaskID != failure.Data.TaskID || got.Error == nil || got.Error.Message != missingAlgorithmMessage || failure.Data.Error == nil || failure.Data.Error.Message != got.Error.Message {
				t.Fatalf("diagnostic lost: %+v %+v", got, failure.Data)
			}
			var read EnsureDocumentParsedResult
			call("reader", "GET", "/parse-status", "", 200, &read)
			if read.TaskID != got.TaskID {
				t.Fatalf("read-only status: %+v", read)
			}
			call("reader", "POST", ":reparse", "read-only", 403, nil)
			call("stranger", "GET", "/parse-status", "", 403, nil)
			retry := func(key, want string) ResourceOperationItem {
				t.Helper()
				var receipt ResourceOperationResult
				call("owner", "POST", ":reparse", key, 200, &receipt)
				if len(receipt.Items) != 1 || receipt.Items[0].ProcessingStatus != want {
					t.Fatalf("retry %q: %+v", key, receipt)
				}
				return receipt.Items[0]
			}
			rejected := retry("retry1", "failed")
			if rejected.ProcessingError == nil || rejected.ProcessingError.Message != missingAlgorithmMessage || rejected.TaskID == got.TaskID || status("failed").TaskID != rejected.TaskID {
				t.Fatalf("rejected receipt: %+v", rejected)
			}
			if retry("retry1", "failed").TaskID != rejected.TaskID || adds.Load() != 2 {
				t.Fatal("receipt replay resubmitted")
			}
			accepted := retry("retry2", "submitted")
			if accepted.TaskID == rejected.TaskID || adds.Load() != 3 {
				t.Fatalf("recovery: %+v", accepted)
			}
			now := time.Now().UTC()
			for _, row := range []any{
				&readonlyorm.LazyLLMDocRow{DocID: "remote", UploadStatus: "WAITING", CreatedAt: now, UpdatedAt: now},
				&readonlyorm.LazyLLMDocServiceTaskRow{DocID: "remote", TaskID: "accepted-task", KbID: ds.KbID, Status: "WORKING", CreatedAt: now, UpdatedAt: now},
				&readonlyorm.LazyLLMDocParseStateRow{DocID: "remote", CurrentTaskID: "accepted-task", KbID: ds.KbID, Status: "WORKING"},
			} {
				if err := db.Create(row).Error; err != nil {
					t.Fatal(err)
				}
			}
			status("parsing")
			if err := db.Model(&readonlyorm.LazyLLMDocServiceTaskRow{}).Where("task_id=?", "accepted-task").Update("status", "FAILED").Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&readonlyorm.LazyLLMDocParseStateRow{}).Where("current_task_id=?", "accepted-task").Update("status", "FAILED").Error; err != nil {
				t.Fatal(err)
			}
			status("failed")
			missing := retry("retry3", "failed")
			if missing.ProcessingError == nil || missing.ProcessingError.Message != missingParseReceiptMessage || status("failed").TaskID != missing.TaskID {
				t.Fatalf("missing receipt: %+v", missing)
			}
			// Older releases stored the same empty receipt as RUNNING. It
			// must still be possible to recover after an upgrade.
			legacy := taskExt{TaskState: string(TaskStateRunning), ProcessingLevel: ProcessingLevelParsed}
			if err := db.Model(&orm.Task{}).Where("id=?", missing.TaskID).Update("ext", mustJSON(legacy)).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&orm.DocumentProcessingState{}).Where("document_id=?", document.ID).Updates(map[string]any{
				"parse_status": "running", "parse_error_code": "", "parse_error_message": "",
			}).Error; err != nil {
				t.Fatal(err)
			}
			if failure := status("failed"); failure.Error == nil || failure.Error.Message != missingParseReceiptMessage {
				t.Fatalf("legacy missing receipt: %+v", failure)
			}
			retry("retry4", "submitted")
			if err := db.Create(&readonlyorm.LazyLLMDocServiceTaskRow{DocID: "remote", TaskID: "reparse-task", KbID: ds.KbID, Status: "SUCCESS", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&readonlyorm.LazyLLMDocParseStateRow{}).Where("current_task_id=?", "accepted-task").Updates(map[string]any{"status": "SUCCESS", "current_task_id": "reparse-task"}).Error; err != nil {
				t.Fatal(err)
			}
			status("parsed")
			var attempts int64
			if err := db.Model(&orm.Task{}).Where("dataset_id=? AND doc_id=?", ds.ID, document.ID).Count(&attempts).Error; err != nil || attempts != 6 || adds.Load() != 3 || reparses.Load() != 2 {
				t.Fatalf("attempts=%d calls=%d err=%v", attempts, adds.Load(), err)
			}
		})
	}
}

func TestAddBatchPartialRejection(t *testing.T) {
	t.Setenv("LAZYMIND_RAG_ENABLED", "true")
	db := newDocumentTestDB(t)
	seedDocumentServiceDataset(t, db, "library", "owner", time.Now().UTC())
	migrateTaskSubmissionSettings(t, db)
	if err := db.Model(&orm.Dataset{}).Where("id = ?", "library").Update("processing_level", ProcessingLevelParsed).Error; err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"one", "two"} {
		doc := orm.Document{ID: id, DatasetID: "library", DisplayName: id + ".pdf", Ext: mustJSON(documentExt{StoredPath: "/fixtures/" + id + ".pdf"})}
		task := orm.Task{ID: "task-" + id, DatasetID: "library", DocID: id, TaskType: string(TaskTypeParse), DisplayName: doc.DisplayName}
		for _, row := range []any{&doc, &task} {
			if err := db.Create(row).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	installDocumentServiceTransport(t, func(r *http.Request) (int, string) {
		if r.URL.Path != "/v1/docs/add" {
			return 404, "{}"
		}
		return 200, `{"code":200,"msg":"success","data":{"items":[{"doc_id":"two","task_id":"stale","accepted":false,"error_msg":"kb has no algorithm binding: hidden-kb"},{"doc_id":"one","task_id":"new","accepted":true}]}}`
	})
	got := startTasksForDiagnosticTest(t, "task-one", "task-two")
	if got.StartedCount != 1 || got.FailedCount != 1 || len(got.Tasks) != 2 || got.Tasks[0].Status != "STARTED" || got.Tasks[1].Message != missingAlgorithmMessage {
		t.Fatalf("receipt mismatch: %+v", got)
	}
	for id, want := range map[string]string{"task-one": "new", "task-two": ""} {
		var task orm.Task
		if err := db.Where("id=?", id).Take(&task).Error; err != nil || task.LazyllmTaskID != want {
			t.Fatalf("%s bound task %q, want %q: %v", id, task.LazyllmTaskID, want, err)
		}
	}
}

func TestPaperLegacySubmissionFailureIsRetryable(t *testing.T) {
	t.Setenv("LAZYMIND_RAG_ENABLED", "true")
	db, ds, doc, _ := seedPaperImportPreparation(t, "academic_papers", ProcessingLevelStored, "demand")
	migrateTaskSubmissionSettings(t, db)
	now := time.Now().UTC()
	task := orm.Task{ID: "legacy", DatasetID: ds.ID, DocID: doc.ID, TaskType: string(TaskTypeParse), Ext: mustJSON(taskExt{TaskState: string(TaskStateCreating), ProcessingLevel: ProcessingLevelParsed}), BaseModel: orm.BaseModel{CreatedAt: now, UpdatedAt: now}}
	if err := db.Create(&task).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.DocumentProcessingState{}).Where("document_id=?", doc.ID).Updates(map[string]any{"parse_status": "failed", "parse_error_code": "READER_SUBMIT_FAILED", "parse_error_message": "no tasks submitted successfully", "updated_at": now.Add(time.Second)}).Error; err != nil {
		t.Fatal(err)
	}
	installDocumentServiceTransport(t, func(r *http.Request) (int, string) {
		if r.URL.Path != "/v1/docs/add" {
			return 404, "{}"
		}
		return 200, `{"data":{"items":[{"doc_id":"paper","task_id":"new-task","accepted":true}]}}`
	})
	result, err := mustDocumentService(t, db).EnsureDocumentParsed(httptest.NewRequest("GET", "/", nil), EnsureDocumentParsedRequest{ObserveOnly: true, UserID: "owner", DatasetID: ds.ID, DocumentID: doc.ID})
	if err != nil || result.Status != "failed" || result.Error == nil || result.Error.Message != submissionReasonMissing {
		t.Fatalf("historical failure: %+v, %v", result, err)
	}
	r := httptest.NewRequest("POST", "/datasets/ds/documents/paper:reparse", nil)
	r.Header.Set("X-User-Id", "owner")
	r.Header.Set("Idempotency-Key", "legacy-retry")
	w := httptest.NewRecorder()
	ReparseDocument(w, mux.SetURLVars(r, map[string]string{"dataset": ds.ID, "document": doc.ID}))
	var receipt ResourceOperationResult
	if err := json.Unmarshal(w.Body.Bytes(), &receipt); err != nil || w.Code != 200 || len(receipt.Items) != 1 ||
		receipt.Items[0].ProcessingStatus != "submitted" || receipt.Items[0].TaskID == task.ID {
		t.Fatalf("retry after legacy failure: %d %s", w.Code, w.Body)
	}
}
