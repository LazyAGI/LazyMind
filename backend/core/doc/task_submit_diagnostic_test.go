package doc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"lazymind/core/common"
	"lazymind/core/common/orm"
)

const missingBindingReason = "knowledge base has no algorithm binding"

func TestTaskSubmissionFailureKeepsDiagnostic(t *testing.T) {
	for _, test := range []struct {
		name    string
		results []StartTaskResult
		want    string
	}{
		{name: "no results", want: submissionReasonMissing},
		{
			name:    "first available reason",
			results: []StartTaskResult{{}, {Message: missingBindingReason}, {Message: "unused reason"}},
			want:    "当前知识库缺少解析算法绑定，请恢复知识库配置后重试。",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := taskSubmissionFailure(test.results)
			var appErr *common.AppError
			if !errors.As(err, &appErr) || appErr.Code != 2001797 || err.Error() != test.want {
				t.Fatalf("unexpected submission failure: %#v", err)
			}
		})
	}
}

func TestTaskStartReportsParsePreflightFailure(t *testing.T) {
	t.Setenv("LAZYMIND_RAG_ENABLED", "true")
	db := newDocumentTestDB(t)
	seedDocumentServiceDataset(t, db, "library", "owner", time.Now().UTC())
	migrateTaskSubmissionSettings(t, db)
	if err := db.Model(&orm.Dataset{}).Where("id = ?", "library").Update("processing_level", ProcessingLevelIndexed).Error; err != nil {
		t.Fatal(err)
	}

	for _, kind := range []TaskType{TaskTypeParse, TaskTypeReparse} {
		t.Run(string(kind), func(t *testing.T) {
			task := orm.Task{ID: string(kind), DatasetID: "library", DocID: "paper", DisplayName: "paper.pdf", TaskType: string(kind)}
			if err := db.Create(&task).Error; err != nil {
				t.Fatal(err)
			}
			response := startTasksForDiagnosticTest(t, task.ID)
			if response.StartedCount != 0 || response.FailedCount != 1 || len(response.Tasks) != 1 {
				t.Fatalf("unexpected response: %+v", response)
			}
			result := response.Tasks[0]
			if result.DocumentID != task.DocID || result.DisplayName != task.DisplayName || result.Status != "FAILED" ||
				result.Message == "" || strings.Contains(result.Message, "no tasks submitted successfully") {
				t.Fatalf("preflight reason lost: %+v", result)
			}
		})
	}
}

func TestTaskStartKeepsIndividualParseSubmissionOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name string
		ids  []string
		want int
	}{
		{"all failed", []string{"broken"}, 0},
		{"partial", []string{"good", "broken"}, 1},
		{"all accepted", []string{"good"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("LAZYMIND_RAG_ENABLED", "true")
			db := newDocumentTestDB(t)
			seedDocumentServiceDataset(t, db, "library", "owner", time.Now().UTC())
			migrateTaskSubmissionSettings(t, db)
			if err := db.Model(&orm.Dataset{}).Where("id = ?", "library").Update("processing_level", ProcessingLevelParsed).Error; err != nil {
				t.Fatal(err)
			}
			for _, id := range tc.ids {
				doc := orm.Document{ID: id, DatasetID: "library", DisplayName: id + ".pdf",
					Ext: mustJSON(documentExt{StoredPath: "/fixtures/" + id + ".pdf"})}
				task := orm.Task{ID: id, DatasetID: doc.DatasetID, DocID: id, DisplayName: doc.DisplayName, TaskType: string(TaskTypeReparse)}
				for _, row := range []any{&doc, &task} {
					if err := db.Create(row).Error; err != nil {
						t.Fatal(err)
					}
				}
			}
			installDocumentServiceTransport(t, func(r *http.Request) (int, string) {
				if r.URL.Path != "/v1/docs/add" {
					return http.StatusNotFound, "{}"
				}
				var payload addRequest
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload.Items) != 1 {
					t.Fatalf("unexpected add request: %+v, %v", payload, err)
				}
				if strings.HasSuffix(payload.Items[0].FilePath, "/broken.pdf") {
					return http.StatusUnprocessableEntity, fmt.Sprintf(`{"detail":%q}`, missingBindingReason)
				}
				return http.StatusOK, `{"items":[{"doc_id":"remote-good","task_id":"remote-task","core_task_id":"good","core_document_id":"good"}]}`
			})

			response := startTasksForDiagnosticTest(t, tc.ids...)
			if response.RequestedCount != len(tc.ids) || response.StartedCount != tc.want || response.FailedCount != len(tc.ids)-tc.want {
				t.Fatalf("wrong counts: %+v", response)
			}
			for i, result := range response.Tasks {
				if result.TaskID != tc.ids[i] {
					t.Fatalf("response has wrong task order: %+v", response)
				}
				if result.TaskID == "broken" && (result.Status != "FAILED" || !strings.Contains(result.Message, "缺少解析算法绑定")) {
					t.Fatalf("upstream failure lost: %+v", result)
				}
			}
		})
	}
}

func TestPaperRetryReceiptKeepsSubmissionRejection(t *testing.T) {
	t.Setenv("LAZYMIND_RAG_ENABLED", "true")
	service, db, op := resourceFixture(t)
	migrateTaskSubmissionSettings(t, db)
	if err := db.Model(&orm.Dataset{}).Where("id = ?", "source").Updates(map[string]any{
		"processing_level": ProcessingLevelStored, "scene": "academic_papers",
	}).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	doc := orm.Document{ID: "paper", DatasetID: "source", DisplayName: "paper.pdf", ResourceVersion: 1,
		Ext: mustJSON(documentExt{StoredPath: "/fixtures/paper.pdf"})}
	state := newDocumentProcessingState(doc.DatasetID, doc.ID, now)
	state.ParseStatus, state.ParseErrorMessage = "failed", "previous attempt failed"
	for _, row := range []any{&doc, &state} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	installDocumentServiceTransport(t, func(r *http.Request) (int, string) {
		if r.URL.Path == "/v1/docs/add" {
			calls++
			return http.StatusUnprocessableEntity, fmt.Sprintf(`{"detail":%q}`, missingBindingReason)
		}
		return http.StatusNotFound, "{}"
	})
	op.OperationKey = "paper-retry"
	request := ReparseDocumentsRequest{KnowledgeBaseID: doc.DatasetID, DocumentIDs: []string{doc.ID}}
	for i := 0; i < 2; i++ {
		result, err := service.Reparse(t.Context(), op, request)
		if err != nil || result.Status != "failed" || len(result.Items) != 1 {
			t.Fatalf("expected failed receipt: %+v, %v", result, err)
		}
		item := result.Items[0]
		if item.ProcessingError == nil || item.ProcessingError.Stage != "submission" ||
			!strings.Contains(item.ProcessingError.Message, "缺少解析算法绑定") {
			t.Fatalf("submission reason lost: %+v", item.Error)
		}
	}
	if calls != 1 {
		t.Fatalf("receipt replay sent %d upstream calls", calls)
	}
}

func migrateTaskSubmissionSettings(t *testing.T, db *orm.DB) {
	t.Helper()
	if err := db.AutoMigrate(&orm.UserUIPreferences{}, &orm.UserModelProvider{}, &orm.UserModelProviderGroup{},
		&orm.UserModelProviderGroupModel{}, &orm.UserSelectedModel{}, &orm.UserSelectedProvider{}); err != nil {
		t.Fatal(err)
	}
}

func startTasksForDiagnosticTest(t *testing.T, ids ...string) StartTasksResponse {
	t.Helper()
	body := mustJSON(StartTaskRequest{TaskIDs: ids})
	r := httptest.NewRequest(http.MethodPost, "/datasets/library/tasks:start", strings.NewReader(string(body)))
	r.Header.Set("X-User-Id", "owner")
	r = mux.SetURLVars(r, map[string]string{"dataset": "library"})
	w := httptest.NewRecorder()
	StartTask(w, r)
	var response StartTasksResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); w.Code != http.StatusOK || err != nil {
		t.Fatalf("start response: %d %s, %v", w.Code, w.Body.String(), err)
	}
	return response
}

func TestPaperEnsureReturnsAndRetainsSubmissionReason(t *testing.T) {
	for _, test := range []struct {
		name, body string
		status     int
	}{
		{"detail behind summary", `{"message":"no tasks submitted successfully","detail":"kb has no algorithm binding: token=secret"}`, 422},
		{"document service conflict", `{"code":409,"msg":"kb has no algorithm binding: secret","data":{"biz_code":"E_STATE_CONFLICT","kb_id":"secret"}}`, 409},
		{"wrapped reason", `{"detail":"submit failed: kb has no algorithm binding: token=secret"}`, 422},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("LAZYMIND_RAG_ENABLED", "true")
			db, ds, document, _ := seedPaperImportPreparation(t, "academic_papers", ProcessingLevelStored, "demand")
			migrateTaskSubmissionSettings(t, db)
			calls := 0
			installDocumentServiceTransport(t, func(r *http.Request) (int, string) {
				if r.URL.Path == "/v1/docs/add" {
					calls++
					return test.status, test.body
				}
				return 404, "{}"
			})
			for _, method := range []string{"POST", "GET", "GET"} {
				r := httptest.NewRequest(method, "/ensure-parsed", nil)
				r.Header.Set("X-User-Id", "owner")
				r = mux.SetURLVars(r, map[string]string{"dataset": ds.ID, "document": document.ID})
				w := httptest.NewRecorder()
				EnsureParsed(w, r)
				var result EnsureDocumentParsedResult
				if method == "POST" {
					var response struct {
						Data EnsureDocumentParsedResult `json:"data"`
					}
					if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != 502 {
						t.Fatalf("%d %s", w.Code, w.Body)
					}
					result = response.Data
				} else if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
				if result.Status != "failed" || result.TaskID == "" || result.Error == nil || !strings.Contains(result.Error.Message, "缺少解析算法绑定") || strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), "no tasks submitted") {
					t.Fatalf("%s lost diagnostic: %d %s", method, w.Code, w.Body)
				}
			}
			if calls != 1 {
				t.Fatalf("unexpected submissions: %d", calls)
			}
		})
	}
}

func TestProcessingDiagnosticPrefersTaskReasonToPersistedSummary(t *testing.T) {
	state := orm.DocumentProcessingState{ParseStatus: "failed", ParseErrorCode: "READER_SUBMIT_FAILED", ParseErrorMessage: "no tasks submitted successfully"}
	for _, raw := range []string{"", "kb has no algorithm binding"} {
		d := processingDiagnostic(state, orm.Task{ID: "upload"}, "FAILED", "", raw)
		if d == nil || strings.Contains(d.Message, "no tasks submitted") || (raw != "" && !strings.Contains(d.Message, "缺少解析算法绑定")) || (raw == "" && strings.Contains(d.Message, "算法绑定")) {
			t.Fatalf("%+v", d)
		}
	}
}

func TestEnsurePaperWithoutStateOnlyClaimsOnExplicitRequest(t *testing.T) {
	t.Setenv("LAZYMIND_RAG_ENABLED", "true")
	db, ds, document, _ := seedPaperImportPreparation(t, "academic_papers", ProcessingLevelParsed, "demand")
	if err := db.Where("document_id=?", document.ID).Delete(&orm.DocumentProcessingState{}).Error; err != nil {
		t.Fatal(err)
	}
	s := mustDocumentService(t, db)
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set("X-User-Id", "owner")
	req := EnsureDocumentParsedRequest{UserID: "owner", DatasetID: ds.ID, DocumentID: document.ID, ObserveOnly: true}
	if got, err := s.EnsureDocumentParsed(r, req); err != nil || got.Status != "not_requested" {
		t.Fatalf("observation: %+v %v", got, err)
	}
	var n int64
	db.Model(&orm.DocumentProcessingState{}).Count(&n)
	if n != 0 {
		t.Fatal("observation mutated processing state")
	}
	req.ObserveOnly = false
	first, err := s.EnsureDocumentParsed(r, req)
	if err != nil || first.Status != "parsing" || first.TaskID == "" || first.TaskID == "import" {
		t.Fatalf("submission: %+v %v", first, err)
	}
	second, err := s.EnsureDocumentParsed(r, req)
	if err != nil || second.TaskID != first.TaskID {
		t.Fatalf("duplicate: %+v %v", second, err)
	}
	db.Model(&orm.AsyncJob{}).Where("job_type=?", paperProcessingJob).Count(&n)
	if n != 1 {
		t.Fatalf("queued %d jobs", n)
	}
}

func TestCanceledPaperSubmissionReleasesLatch(t *testing.T) {
	t.Setenv("LAZYMIND_RAG_ENABLED", "true")
	db, ds, document, _ := seedPaperImportPreparation(t, "academic_papers", ProcessingLevelStored, "demand")
	migrateTaskSubmissionSettings(t, db)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	installDocumentServiceTransport(t, func(r *http.Request) (int, string) {
		if r.URL.Path == "/v1/docs/add" {
			cancel()
			return 503, `{"detail":"service unavailable"}`
		}
		return 404, "{}"
	})
	s := mustDocumentService(t, db)
	r := httptest.NewRequest("POST", "/", nil)
	r.Header.Set("X-User-Id", "owner")
	req := EnsureDocumentParsedRequest{UserID: "owner", DatasetID: ds.ID, DocumentID: document.ID}
	result, err := s.EnsureDocumentParsed(r.WithContext(ctx), req)
	if err == nil || ctx.Err() == nil {
		t.Fatalf("expected canceled submission: %+v %v", result, err)
	}
	req.ObserveOnly = true
	got, err := s.EnsureDocumentParsed(r, req)
	if err != nil || got.Status != "failed" || got.Error == nil || got.TaskID != result.TaskID {
		t.Fatalf("after disconnect: %+v %v", got, err)
	}
	var state orm.DocumentProcessingState
	if err := db.Where("document_id=?", document.ID).Take(&state).Error; err != nil || state.ParseStatus != "failed" {
		t.Fatalf("%+v %v", state, err)
	}
}

func TestClearedPaperRequiresExplicitRetryAndAllowsAnotherAfterRejection(t *testing.T) {
	s, db, op := resourceFixture(t)
	doc := orm.Document{ID: "paper", DatasetID: "source", DisplayName: "paper.pdf", ResourceVersion: 1, Ext: []byte(`{}`)}
	state := newDocumentProcessingState(doc.DatasetID, doc.ID, time.Now().UTC())
	state.EmbeddingVersion = embeddingVersionReembedManual
	for _, row := range []any{&doc, &state} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	read := func() EnsureDocumentParsedResult {
		got, err := mustDocumentService(t, db).EnsureDocumentParsed(httptest.NewRequest("GET", "/", nil), EnsureDocumentParsedRequest{
			ObserveOnly: true, UserID: "user-1", DatasetID: doc.DatasetID, DocumentID: doc.ID,
		})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := read(); got.Status != "failed" || got.Error == nil || got.Error.Code != "REPARSE_REQUIRED" {
		t.Fatalf("before retry: %+v", got)
	}
	calls := 0
	s.submitReparse = func(context.Context, DatasetCatalogCaller, string, string) (StartTaskResult, error) {
		calls++
		if calls == 1 {
			return StartTaskResult{}, errors.New("kb has no algorithm binding")
		}
		return StartTaskResult{Status: "STARTED"}, nil
	}
	req := ReparseDocumentsRequest{KnowledgeBaseID: doc.DatasetID, DocumentIDs: []string{doc.ID}}
	op.OperationKey = "retry-1"
	if result, err := s.Reparse(t.Context(), op, req); err != nil || result.Status != "failed" {
		t.Fatalf("first retry: %+v %v", result, err)
	}
	if got := read(); got.Status != "failed" || got.Error == nil || !strings.Contains(got.Error.Message, "缺少解析算法绑定") {
		t.Fatalf("first rejection: %+v", got)
	}
	op.OperationKey = "retry-2"
	if result, err := s.Reparse(t.Context(), op, req); err != nil || result.Status != "succeeded" || calls != 2 {
		t.Fatalf("second retry: %+v %v calls=%d", result, err, calls)
	}
	if got := read(); got.Status != "parsing" {
		t.Fatalf("second retry: %+v", got)
	}
}
