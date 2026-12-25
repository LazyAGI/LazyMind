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
	for _, id := range []string{"accepted", "rejected", "retained"} {
		document := orm.Document{ID: id, DatasetID: "ds-kind", DisplayName: id + ".png", LazyllmDocID: "lazy-" + id}
		state := newDocumentProcessingState("ds-kind", id, now)
		state.ParseStatus, state.ChunkStatus, state.IndexStatus = "succeeded", "succeeded", "failed"
		state.EmbeddingVersion, state.IndexErrorMessage = embeddingVersionReembedManual, "previous failure"
		if id == "retained" {
			document.DisplayName, document.LazyllmDocID = "retained.pdf", ""
			document.Ext = mustJSON(documentExt{StoredPath: "/fixtures/retained.pdf"})
			state.ParseStatus, state.ChunkStatus, state.IndexStatus = "pending", "pending", "pending"
			state.EmbeddingVersion, state.IndexErrorMessage = "", ""
		}
		for _, row := range []any{&document, &state} {
			if err := db.Create(row).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	acceptedSubmissions := 0
	installDocumentServiceTransport(t, func(r *http.Request) (int, string) {
		switch r.URL.Path {
		case "/v1/docs/add":
			var req addRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Items) != 1 || !strings.HasSuffix(req.Items[0].FilePath, "/retained.pdf") {
				t.Fatalf("unexpected retained index request: %+v, %v", req, err)
			}
			return http.StatusUnprocessableEntity, `{"detail":"knowledge base has no algorithm binding"}`
		case "/v1/docs/reparse":
			var req reparseRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.DocIDs) != 1 || req.Strategy != "reembed" {
				t.Fatalf("unexpected index request: %+v, %v", req, err)
			}
			if req.DocIDs[0] == "lazy-accepted" {
				acceptedSubmissions++
				if acceptedSubmissions == 1 {
					return http.StatusOK, `{"task_ids":["new-index"]}`
				}
			}
			return http.StatusOK, `{"task_ids":[]}`
		default:
			return http.StatusOK, `{"model_type":"embed","is_dynamic":false,"data":{"is_dynamic":false}}`
		}
	})
	r := httptest.NewRequest(http.MethodPost, "/api/core/datasets/ds-kind/text-index", strings.NewReader(`{"document_ids":["accepted","rejected","retained"]}`))
	r = mux.SetURLVars(r, map[string]string{"dataset": "ds-kind"})
	r.Header.Set("X-User-Id", "owner")
	w := httptest.NewRecorder()
	ReindexText(w, r)
	var result StartTasksResponse
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != http.StatusOK || len(result.Tasks) != 3 {
		t.Fatalf("index submission: %d %s (%v)", w.Code, w.Body.String(), err)
	}
	outcomes := map[string]StartTaskResult{}
	for _, task := range result.Tasks {
		outcomes[task.DocumentID] = task
	}
	if outcomes["accepted"].Status != "STARTED" || outcomes["rejected"].Status != "FAILED" || !strings.Contains(outcomes["rejected"].Message, "未返回任务编号") {
		t.Fatalf("submission outcomes: %+v", outcomes)
	}
	if outcomes["retained"].Status != "FAILED" || !strings.Contains(outcomes["retained"].Message, "缺少解析算法绑定") {
		t.Fatalf("retained file lost its submission error: %+v", outcomes["retained"])
	}

	// A second client may still have this document selected from before the
	// first response. Rejection of its request must leave the accepted job visible.
	duplicate := httptest.NewRequest(http.MethodPost, "/api/core/datasets/ds-kind/text-index", strings.NewReader(`{"document_ids":["accepted"]}`))
	duplicate = mux.SetURLVars(duplicate, map[string]string{"dataset": "ds-kind"})
	duplicate.Header.Set("X-User-Id", "owner")
	w = httptest.NewRecorder()
	ReindexText(w, duplicate)
	var duplicateResult StartTasksResponse
	if err := json.Unmarshal(w.Body.Bytes(), &duplicateResult); err != nil || w.Code != http.StatusOK || len(duplicateResult.Tasks) != 1 ||
		duplicateResult.Tasks[0].Status != "FAILED" || !strings.Contains(duplicateResult.Tasks[0].Message, "未返回任务编号") {
		t.Fatalf("second submission: %d %s (%v)", w.Code, w.Body.String(), err)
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
		if err := json.Unmarshal(w.Body.Bytes(), &inventory); w.Code != http.StatusOK || err != nil || len(inventory.Documents) != 3 {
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
			if row.ID == "retained" && (row.Parse != "pending" || row.Index != "failed" || !strings.Contains(row.Error, "缺少解析算法绑定")) {
				t.Fatalf("retained %q: %+v", remoteStatus, row)
			}
		}
	}
}

func TestAcceptedIndexInitializesHistoricalDocumentState(t *testing.T) {
	t.Setenv("LAZYMIND_RAG_ENABLED", "true")
	db := newDocumentTestDB(t)
	now := time.Now().UTC()
	seedDocumentServiceDatasetWithKBAndAlgo(t, db, "ds", "kb", "general_algo", "owner", now)
	dataset := orm.Dataset{ID: "ds", ProcessingRevision: 1}
	document := orm.Document{ID: "legacy", DatasetID: "ds", LazyllmDocID: "worker-legacy"}
	task := orm.Task{ID: "explicit-index", DatasetID: "ds", DocID: document.ID, TaskType: string(TaskTypeReparse),
		BaseModel: orm.BaseModel{CreatedAt: now},
		Ext:       mustJSON(taskExt{IndexRequested: true, ProcessingLevel: ProcessingLevelIndexed, ProcessingRevision: 1})}
	for _, row := range []any{&document, &task} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := publishReparseSubmission(t.Context(), db.DB, dataset, task, document, ProcessingLevelIndexed, "worker-index", now); err != nil {
		t.Fatal(err)
	}
	var state orm.DocumentProcessingState
	if err := db.Where("dataset_id = ? AND document_id = ?", "ds", document.ID).Take(&state).Error; err != nil ||
		state.IndexStatus != "queued" || state.IndexArtifactRef != "core-task:"+task.ID {
		t.Fatalf("accepted historical document has no queued receipt: %+v (%v)", state, err)
	}
	remote := readonlyorm.LazyLLMDocServiceTaskRow{TaskID: "worker-index", DocID: document.LazyllmDocID, KbID: "kb", Status: "SUCCESS"}
	if err := db.Create(&remote).Error; err != nil {
		t.Fatal(err)
	}
	syncProcessingTaskStates(httptest.NewRequest(http.MethodGet, "/", nil), dataset.ID)
	if err := db.Where("dataset_id = ? AND document_id = ?", "ds", document.ID).Take(&state).Error; err != nil || state.IndexStatus != "succeeded" {
		t.Fatalf("historical document did not reach its terminal state: %+v (%v)", state, err)
	}
	if err := publishReparseSubmission(t.Context(), db.DB, dataset, task, document, ProcessingLevelIndexed, "worker-index", now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := db.Where("dataset_id = ? AND document_id = ?", "ds", document.ID).Take(&state).Error; err != nil || state.IndexStatus != "succeeded" {
		t.Fatalf("replaying the same receipt reset terminal state: %+v (%v)", state, err)
	}
}

func TestTextIndexRejectsReceiptFromClearedEmbeddingGeneration(t *testing.T) {
	t.Setenv("LAZYMIND_RAG_ENABLED", "true")
	t.Setenv("LAZYMIND_RUNTIME_MODE", "local")
	db := newDocumentTestDB(t)
	migrateTaskSubmissionSettings(t, db)
	seedSelectedEmbeddingForDocTest(t, db, "owner")
	if err := db.AutoMigrate(&orm.EmbeddingIndexState{}); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	seedDocumentServiceDatasetWithKBAndAlgo(t, db, "ds", "kb", "general_algo", "owner", now)
	document := orm.Document{ID: "doc", DatasetID: "ds", DisplayName: "doc.png", LazyllmDocID: "worker-doc"}
	state := newDocumentProcessingState("ds", document.ID, now)
	state.ParseStatus, state.ChunkStatus = "succeeded", "succeeded"
	embedding := orm.EmbeddingIndexState{
		Scope: "global", Generation: 8, Phase: "ready",
		ActiveModelID: "embedding-model", ActiveSource: "own", ActiveModelName: "text-embedding-3-small", ActiveProviderName: "OpenAI",
		Signature: "v1:3:" + strings.Repeat("a", 64) + ":" + strings.Repeat("b", 64),
	}
	for _, row := range []any{&document, &state, &embedding} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	var seen bool
	installDocumentServiceTransport(t, func(r *http.Request) (int, string) {
		if r.URL.Path != "/v1/docs/reparse" {
			return http.StatusOK, `{"model_type":"embed","is_dynamic":false,"data":{"is_dynamic":false}}`
		}
		var req reparseRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.ModelConfig["_embedding_generation"] != float64(8) {
			t.Fatalf("request did not carry the admitted generation: %+v (%v)", req, err)
		}
		seen = true
		// The worker completes, then a clear invalidates its result before
		// this response is delivered to Core.
		remote := readonlyorm.LazyLLMDocServiceTaskRow{TaskID: "old-vector-success", DocID: document.LazyllmDocID, KbID: "kb", Status: "SUCCESS"}
		if err := db.Create(&remote).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&embedding).Updates(map[string]any{"generation": 9, "phase": "cleared"}).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Model(&state).Updates(map[string]any{
			"embedding_version": embeddingVersionReembedManual, "index_status": "pending", "index_artifact_ref": "",
		}).Error; err != nil {
			t.Fatal(err)
		}
		return http.StatusOK, `{"task_ids":["old-vector-success"]}`
	})
	r := httptest.NewRequest(http.MethodPost, "/api/core/datasets/ds/text-index", strings.NewReader(`{"document_ids":["doc"]}`))
	r = mux.SetURLVars(r, map[string]string{"dataset": "ds"})
	r.Header.Set("X-User-Id", "owner")
	w := httptest.NewRecorder()
	ReindexText(w, r)
	var result StartTasksResponse
	if err := json.Unmarshal(w.Body.Bytes(), &result); !seen || err != nil || len(result.Tasks) != 1 || result.Tasks[0].Status != "FAILED" {
		t.Fatalf("stale receipt should be rejected: %d %s (%v)", w.Code, w.Body.String(), err)
	}
	syncProcessingTaskStates(r, "ds")
	if err := db.Take(&state, "dataset_id = ? AND document_id = ?", "ds", document.ID).Error; err != nil ||
		state.EmbeddingVersion != embeddingVersionReembedManual || state.IndexStatus != "pending" || state.IndexArtifactRef != "" {
		t.Fatalf("stale receipt changed the cleared index: %+v (%v)", state, err)
	}
}

func TestManualIndexProvisionsStoredLibraryBeforeSubmission(t *testing.T) {
	for _, mode := range []string{"missing", "unbound", "bound", "unavailable", "changed"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("LAZYMIND_RAG_ENABLED", "true")
			t.Setenv("LAZYMIND_RUNTIME_MODE", "local")
			db := newDocumentTestDB(t)
			migrateTaskSubmissionSettings(t, db)
			seedSelectedEmbeddingForDocTest(t, db, "owner")
			ds := orm.Dataset{ID: "ds", KbID: "kb", DisplayName: "stored", ProcessingLevel: ProcessingLevelStored, ProcessingRevision: 3, Ext: mustJSON(map[string]any{"custom": "keep"}), BaseModel: orm.BaseModel{CreateUserID: "owner"}}
			doc := orm.Document{ID: "doc", DatasetID: "ds", DisplayName: "notes.md", Ext: mustJSON(documentExt{StoredPath: "/fixtures/notes.md"})}
			state := newDocumentProcessingState("ds", "doc", time.Now().UTC().Add(-time.Hour))
			state.ParseStatus, state.ParseErrorCode, state.ParseErrorMessage = "failed", "READER_SUBMIT_FAILED", "no tasks submitted successfully"
			state.EmbeddingVersion = embeddingVersionRebuildRequired
			for _, row := range []any{&ds, &doc, &state} {
				if err := db.Create(row).Error; err != nil {
					t.Fatal(err)
				}
			}
			bound, adds := false, 0
			installDocumentServiceTransport(t, func(r *http.Request) (int, string) {
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/kbs/kb":
					switch mode {
					case "missing":
						return 404, `{}`
					case "unavailable":
						return 503, `{}`
					case "changed":
						if err := db.Model(&ds).Update("processing_revision", 4).Error; err != nil {
							t.Fatal(err)
						}
						fallthrough
					case "bound":
						bound = true
						return 200, `{"data":{"algo_ids":["general_algo"]}}`
					}
					return 200, `{"data":{"algo_ids":[]}}`
				case "GET /v1/algo/list":
					return 200, `{"data":{"items":[{"algo_id":"general_algo"}]}}`
				case "POST /v1/kbs", "POST /v1/kbs/kb":
					var body kbCreateRequest
					if json.NewDecoder(r.Body).Decode(&body) != nil || body.AlgoID != "general_algo" || bound || (mode == "missing") != (r.URL.Path == "/v1/kbs") {
						t.Fatalf("unexpected binding %s %+v", r.URL.Path, body)
					}
					bound = true
					return 200, `{}`
				case "POST /v1/docs/add":
					adds++
					if !bound {
						t.Fatal("submitted without algorithm binding")
					}
					return 200, `{"items":[{"doc_id":"remote-doc","task_id":"remote-task","core_document_id":"doc"}]}`
				}
				return 200, `{"model_type":"embed","is_dynamic":false,"data":{"is_dynamic":false}}`
			})
			r := httptest.NewRequest(http.MethodPost, "/api/core/datasets/ds/text-index", strings.NewReader(`{"document_ids":["doc"]}`))
			r = mux.SetURLVars(r, map[string]string{"dataset": "ds"})
			r.Header.Set("X-User-Id", "owner")
			w := httptest.NewRecorder()
			ReindexText(w, r)
			var result StartTasksResponse
			if json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Tasks) != 1 {
				t.Fatalf("response %s", w.Body.String())
			}
			if mode == "changed" {
				if adds != 0 || result.Tasks[0].Status != "FAILED" || !strings.Contains(result.Tasks[0].Message, "配置已更改") {
					t.Fatalf("stale configuration submitted: %s", w.Body.String())
				}
				return
			}
			if mode == "unavailable" {
				if adds != 0 || result.Tasks[0].Status != "FAILED" || result.Tasks[0].Message == "" {
					t.Fatalf("unexpected submission %s", w.Body.String())
				}
				return
			}
			if adds != 1 || result.Tasks[0].Status != "STARTED" {
				t.Fatalf("submission %s", w.Body.String())
			}
			w = httptest.NewRecorder()
			GetTextIndex(w, r)
			var inventory struct {
				Documents []struct {
					Parse string `json:"parse_status"`
					Index string `json:"index_status"`
					Error string `json:"error"`
				} `json:"documents"`
			}
			if json.Unmarshal(w.Body.Bytes(), &inventory) != nil || len(inventory.Documents) != 1 || inventory.Documents[0].Parse != "running" || inventory.Documents[0].Index != "queued" || inventory.Documents[0].Error != "" {
				t.Fatalf("stale retry status: %s", w.Body.String())
			}
			var saved orm.Dataset
			if db.First(&saved, "id=?", "ds").Error != nil || saved.ProcessingLevel != ProcessingLevelStored || saved.ProcessingRevision != 3 || parseDatasetAlgo(saved.Ext).AlgoID != "general_algo" || knowledgeExt(saved.Ext)["custom"] != "keep" {
				t.Fatalf("stored library changed: %+v", saved)
			}
		})
	}
}
