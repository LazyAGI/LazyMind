package doc

import (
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
		{name: "no results", want: "no tasks submitted successfully"},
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
