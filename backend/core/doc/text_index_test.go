package doc

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
)

func TestTextIndexInventoryUsesDocumentEvidenceAndPermissions(t *testing.T) {
	db := libraryKindTestDB(t)
	if err := db.AutoMigrate(&orm.DocumentProcessingState{}); err != nil {
		t.Fatal(err)
	}
	for _, item := range []any{
		&orm.Dataset{ID: "ds-kind", Scene: "academic_papers", ProcessingLevel: "parsed", BaseModel: orm.BaseModel{CreateUserID: "owner"}},
		&orm.Document{ID: "paper", DatasetID: "ds-kind", DisplayName: "Paper.pdf"},
		&orm.Document{ID: "folder", DatasetID: "ds-kind", DocumentType: "FOLDER"},
		&orm.Document{ID: "legacy-folder", DatasetID: "ds-kind", DisplayName: "kb1", Ext: json.RawMessage(`{"child_document_count":24}`)},
		&orm.DocumentProcessingState{DatasetID: "ds-kind", DocumentID: "paper", ParseStatus: "succeeded", IndexStatus: "succeeded"},
	} {
		if err := db.Create(item).Error; err != nil {
			t.Fatal(err)
		}
	}
	w := libraryKindRequest(t, GetTextIndex, "GET", "/api/core/datasets/ds-kind/text-index", "", "owner")
	if w.Code != 200 {
		t.Fatalf("inventory: %d %s", w.Code, w.Body.String())
	}
	var raw map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	documents := raw["documents"].([]any)
	if raw["total"] != float64(1) || len(documents) != 1 || documents[0].(map[string]any)["index_status"] != "succeeded" {
		t.Fatal(raw)
	}
	w = libraryKindRequest(t, GetTextIndex, "GET", "/api/core/datasets/ds-kind/text-index", "", "stranger")
	if w.Code != 403 {
		t.Fatalf("cross-owner inventory exposed: %d %s", w.Code, w.Body.String())
	}
}

func TestPaperKnowledgeDefaultsToParsedWithoutModel(t *testing.T) {
	libraryKindTestDB(t)
	w := libraryKindRequest(t, CreateDataset, "POST", "/datasets?dataset_id=ds-kind", `{"display_name":"Papers","scene":"academic_papers","tags":["test"]}`, "owner")
	if w.Code != 200 || libraryKindResponse(t, w)["processing_level"] != "parsed" {
		t.Fatalf("paper default: %d %s", w.Code, w.Body.String())
	}
}

func TestIndexedKnowledgeUploadDoesNotProbeUnavailableEmbedding(t *testing.T) {
	t.Setenv("LAZYMIND_RAG_ENABLED", "1")
	t.Setenv("LAZYMIND_UPLOAD_ROOT", t.TempDir())
	db := libraryKindTestDB(t)
	if err := db.AutoMigrate(&orm.DocumentProcessingState{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.Dataset{ID: "ds-kind", ProcessingLevel: "indexed", BaseModel: orm.BaseModel{CreateUserID: "owner"}}).Error; err != nil {
		t.Fatal(err)
	}
	for _, handler := range []http.HandlerFunc{UploadFile, BatchUploadTasks} {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		file, err := form.CreateFormFile("files", "paper.pdf")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = file.Write([]byte("%PDF-1.4\nretained original\n%%EOF"))
		_ = form.Close()
		r := httptest.NewRequest("POST", "/datasets/ds-kind/upload", &body)
		r.Header.Set("Content-Type", form.FormDataContentType())
		r.Header.Set("X-User-Id", "owner")
		r = mux.SetURLVars(r, map[string]string{"dataset": "ds-kind"})
		w := httptest.NewRecorder()
		handler(w, r)
		if w.Code != 200 {
			t.Fatalf("upload blocked by missing model: %d %s", w.Code, w.Body.String())
		}
	}
}

func TestVectorCleanupPreservesObservedParsing(t *testing.T) {
	document := orm.Document{ID: "paper", DatasetID: "library"}
	snapshot := processingSnapshot{
		states: map[string]orm.DocumentProcessingState{"paper": {ParseStatus: "succeeded", ChunkStatus: "succeeded", IndexStatus: "pending", EmbeddingVersion: embeddingVersionReembedManual}},
		tasks:  map[string]orm.Task{"paper": {ID: "old-index-task"}},
	}
	state, _ := snapshot.observe(document)
	if state.ParseStatus != "succeeded" || state.ChunkStatus != "succeeded" || state.IndexStatus != "pending" {
		t.Fatalf("vector cleanup invalidated parsed content: %+v", state)
	}
}

func TestTextIndexUsesAcceptedAttemptAndReportsMissingReceipt(t *testing.T) {
	t.Setenv("LAZYMIND_RAG_ENABLED", "true")
	t.Setenv("LAZYMIND_RUNTIME_MODE", "local")
	db := newDocumentTestDB(t)
	migrateTaskSubmissionSettings(t, db)
	seedSelectedEmbeddingForDocTest(t, db, "owner")
	now := time.Now().UTC()
	seedDocumentServiceDatasetWithKBAndAlgo(t, db, "ds-kind", "kb", "general_algo", "owner", now)
	for _, id := range []string{"accepted", "rejected"} {
		document := orm.Document{ID: id, DatasetID: "ds-kind", DisplayName: id + ".png", LazyllmDocID: "lazy-" + id}
		state := newDocumentProcessingState("ds-kind", id, now)
		state.ParseStatus, state.ChunkStatus, state.IndexStatus = "succeeded", "succeeded", "failed"
		state.EmbeddingVersion, state.IndexErrorMessage = embeddingVersionReembedManual, "previous failure"
		for _, row := range []any{&document, &state} {
			if err := db.Create(row).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	installDocumentServiceTransport(t, func(r *http.Request) (int, string) {
		switch r.URL.Path {
		case "/v1/docs/reparse":
			var req reparseRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.DocIDs) != 1 || req.Strategy != "reembed" {
				t.Fatalf("unexpected index request: %+v, %v", req, err)
			}
			if req.DocIDs[0] == "lazy-rejected" {
				return http.StatusOK, `{"task_ids":[]}`
			}
			return http.StatusOK, `{"task_ids":["new-index"]}`
		default:
			return http.StatusOK, `{"model_type":"embed","is_dynamic":false,"data":{"is_dynamic":false}}`
		}
	})
	r := httptest.NewRequest(http.MethodPost, "/api/core/datasets/ds-kind/text-index", strings.NewReader(`{"document_ids":["accepted","rejected"]}`))
	r = mux.SetURLVars(r, map[string]string{"dataset": "ds-kind"})
	r.Header.Set("X-User-Id", "owner")
	w := httptest.NewRecorder()
	ReindexText(w, r)
	var result StartTasksResponse
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != http.StatusOK || len(result.Tasks) != 2 {
		t.Fatalf("index submission: %d %s (%v)", w.Code, w.Body.String(), err)
	}
	outcomes := map[string]StartTaskResult{}
	for _, task := range result.Tasks {
		outcomes[task.DocumentID] = task
	}
	if outcomes["accepted"].Status != "STARTED" || outcomes["rejected"].Status != "FAILED" || !strings.Contains(outcomes["rejected"].Message, "未返回任务编号") {
		t.Fatalf("submission outcomes: %+v", outcomes)
	}

	for _, remoteStatus := range []string{"", "WAITING", "WORKING", "SUCCESS"} {
		if remoteStatus == "WAITING" {
			if err := db.Create(&readonlyorm.LazyLLMDocServiceTaskRow{TaskID: "new-index", DocID: "lazy-accepted", KbID: "kb", Status: remoteStatus}).Error; err != nil {
				t.Fatal(err)
			}
		} else if remoteStatus != "" {
			if err := db.Model(&readonlyorm.LazyLLMDocServiceTaskRow{}).Where("task_id = ?", "new-index").Update("status", remoteStatus).Error; err != nil {
				t.Fatal(err)
			}
		}
		w = httptest.NewRecorder()
		GetTextIndex(w, r)
		var inventory struct {
			Documents []struct {
				ID, Error string
				Parse     string `json:"parse_status"`
				Index     string `json:"index_status"`
			}
		}
		if err := json.Unmarshal(w.Body.Bytes(), &inventory); w.Code != http.StatusOK || err != nil || len(inventory.Documents) != 2 {
			t.Fatalf("index inventory: %d %s (%v)", w.Code, w.Body.String(), err)
		}
		want := map[string]string{"": "queued", "WAITING": "queued", "WORKING": "running", "SUCCESS": "succeeded"}[remoteStatus]
		for _, row := range inventory.Documents {
			if row.ID == "accepted" && (row.Parse != "succeeded" || row.Index != want || row.Error != "") {
				t.Fatalf("accepted %q: %+v", remoteStatus, row)
			}
			if row.ID == "rejected" && (row.Parse != "succeeded" || row.Index != "failed" || !strings.Contains(row.Error, "未返回任务编号")) {
				t.Fatalf("rejected %q: %+v", remoteStatus, row)
			}
		}
	}
}
