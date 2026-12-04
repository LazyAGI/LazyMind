package knowledge_market

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"gorm.io/gorm"

	"lazymind/core/asyncjob"
	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
	"lazymind/core/doc"
)

func TestMarketCancelIndexBeforeDispatchKeepsInstalledText(t *testing.T) {
	fixture := newMarketIndexCancelFixture(t, 2)
	fixture.checkText(t)
	fixture.checkCanCancelIndex(t, "waiting")

	response := fixture.cancel(t)
	if response["job_id"] != fixture.parentID {
		t.Fatalf("the response must identify the visible installation task: %+v", response)
	}
	var child orm.AsyncJob
	if err := fixture.db.Take(&child, "id = ?", fixture.childID).Error; err != nil || child.Status != "canceled" {
		t.Fatalf("the undispatched index job must be canceled: status=%q, err=%v", child.Status, err)
	}
	if len(fixture.cancelIDs) != 0 {
		t.Fatalf("an undispatched index must not send remote cancellation calls: %v", fixture.cancelIDs)
	}
	var dispatched int64
	if err := fixture.db.Unscoped().Model(&orm.Task{}).Where("dataset_id = ? AND task_type = ?", previewDatasetID, doc.TaskTypeReparse).
		Count(&dispatched).Error; err != nil || dispatched != 0 {
		t.Fatalf("cancellation registered %d document index tasks: %v", dispatched, err)
	}
	fixture.checkText(t)
}

func TestMarketCancelIndexOnlyStopsExactWaitingReceipts(t *testing.T) {
	fixture := newMarketIndexCancelFixture(t, 6)
	db := fixture.db
	if err := db.Model(&orm.AsyncJob{}).Where("id = ?", fixture.childID).Update("status", "succeeded").Error; err != nil {
		t.Fatal(err)
	}
	installed, err := loadMarketInstallRow(t.Context(), db, previewUserID, previewItemID)
	if err != nil || installed == nil {
		t.Fatalf("find installed fixture: %v", err)
	}
	cfg := decodeInstallConfig(installed)
	cfg.IndexDispatchJobID = fixture.childID
	if err := db.Model(installed).Update("config", previewJSON(t, cfg)).Error; err != nil {
		t.Fatal(err)
	}
	var dataset orm.Dataset
	if err := db.Take(&dataset, "id = ?", previewDatasetID).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	states := []struct{ remoteTaskID, receiptID, kbID, status, installID string }{
		{"index-success", "index-success", previewDatasetID, "SUCCESS", fixture.parentID},
		{"index-waiting", "index-waiting", previewDatasetID, "WAITING", fixture.parentID},
		{"index-working", "index-working", previewDatasetID, "WORKING", fixture.parentID},
		{"", "unbound-waiting", previewDatasetID, "WAITING", fixture.parentID},
		{"other-kb-waiting", "other-kb-waiting", "another-kb", "WAITING", fixture.parentID},
		{"other-install-waiting", "other-install-waiting", previewDatasetID, "WAITING", "another-install"},
	}
	for i, state := range states {
		original := fixture.imports[i]
		indexTaskID := "core-index-" + original.DocID
		fixture.save(t, &orm.Task{ID: indexTaskID, TaskType: string(doc.TaskTypeReparse), DatasetID: previewDatasetID,
			KbID: previewDatasetID, DocID: original.DocID, LazyllmTaskID: state.remoteTaskID, BaseModel: orm.BaseModel{CreatedAt: now},
			Ext: previewJSON(t, map[string]any{"processing_level": doc.ProcessingLevelIndexed, "processing_revision": dataset.ProcessingRevision,
				"market_index_origin": map[string]any{
					"install_job_id": state.installID, "import_task_id": original.ID, "document_version": 1,
				}})})
		if err := db.Model(&orm.DocumentProcessingState{}).Where("dataset_id = ? AND document_id = ?", previewDatasetID, original.DocID).
			Updates(map[string]any{"index_artifact_ref": "core-task:" + indexTaskID, "embedding_version": "reembed:manual"}).Error; err != nil {
			t.Fatal(err)
		}
		fixture.save(t, &readonlyorm.LazyLLMDocServiceTaskRow{TaskID: state.receiptID, KbID: state.kbID,
			DocID: original.DocID, TaskType: "DOC_REPARSE", Status: state.status, CreatedAt: now, UpdatedAt: now})
	}
	fixture.checkText(t)
	fixture.checkCanCancelIndex(t, "running")

	response := fixture.cancel(t)
	if response["canceled"] != float64(1) || response["running"] != float64(1) || response["unknown"] != float64(3) {
		t.Errorf("index cancellation must distinguish waiting, running and unknown tasks: %+v", response)
	}
	if !slices.Equal(fixture.cancelIDs, []string{"index-waiting"}) {
		t.Fatalf("remote cancellation must target only the bound waiting reembed: %v", fixture.cancelIDs)
	}
	for i, state := range states {
		want := state.status
		if state.receiptID == "index-waiting" {
			want = "CANCELED"
		}
		fixture.checkReceipt(t, state.kbID, fixture.imports[i].DocID, state.receiptID, "DOC_REPARSE", want)
	}
	var succeeded orm.Document
	if err := db.Take(&succeeded, "id = ?", fixture.imports[0].DocID).Error; err != nil {
		t.Fatal(err)
	}
	state, _, _, err := doc.ObserveDocumentProcessingDetails(t.Context(), db, db, succeeded)
	if err != nil || state.ParseStatus != "succeeded" || state.ChunkStatus != "succeeded" || state.IndexStatus != "succeeded" ||
		state.IndexArtifactRef != "core-task:core-index-"+succeeded.ID {
		t.Fatalf("the already successful index must stay bound and usable: %+v (%v)", state, err)
	}
	fixture.checkText(t)
}

func TestMarketCancelIndexRejectsWhileTextIsStillImporting(t *testing.T) {
	fixture := newMarketIndexCancelFixture(t, 2)
	db := fixture.db
	lease := time.Now().UTC().Add(time.Minute).Truncate(time.Microsecond)
	if err := db.Model(&orm.AsyncJob{}).Where("id = ?", fixture.parentID).Updates(map[string]any{
		"status": "running", "locked_by": "text-import-worker", "lock_until": lease, "finished_at": nil,
	}).Error; err != nil {
		t.Fatal(err)
	}
	imported := fixture.imports[0]
	if err := db.Model(&readonlyorm.LazyLLMDocServiceTaskRow{}).Where("task_id = ? AND task_type = 'DOC_ADD'", imported.LazyllmTaskID).
		Update("status", "WAITING").Error; err != nil {
		t.Fatal(err)
	}
	root := "/knowledge-market/tasks/" + fixture.parentID
	data := mustData(t, performGetWithUser(t, fixture.router, root, previewUserID))
	parse, _ := data["parse"].(map[string]any)
	if data["can_cancel"] != true || data["can_cancel_index"] == true || parse["pending"] != float64(1) {
		t.Fatalf("fixture must expose ordinary cancellation for a still-processing text import: %+v", data)
	}
	response := performPost(t, fixture.router, root+":cancel?scope=index", previewUserID)
	if response.Code != http.StatusConflict {
		t.Errorf("index cancellation while text is importing must return 409, got %d %s", response.Code, response.Body.String())
	}
	var parent, child orm.AsyncJob
	if err := db.Take(&parent, "id = ?", fixture.parentID).Error; err != nil || parent.Status != "running" ||
		parent.FinishedAt != nil || parent.LockedBy != "text-import-worker" || parent.LockUntil == nil || !parent.LockUntil.Equal(lease) {
		t.Errorf("index cancellation affected the active text import: status=%q, err=%v", parent.Status, err)
	}
	if err := db.Take(&child, "id = ?", fixture.childID).Error; err != nil || child.Status != "pending" {
		t.Errorf("index cancellation affected the waiting child before text was ready: status=%q, err=%v", child.Status, err)
	}
	fixture.checkReceipt(t, previewDatasetID, imported.DocID, imported.LazyllmTaskID, "DOC_ADD", "WAITING")
	if len(fixture.cancelIDs) != 0 {
		t.Errorf("rejected index cancellation made remote calls: %v", fixture.cancelIDs)
	}
	if !t.Failed() {
		ordinary := mustData(t, performPost(t, fixture.router, root+":cancel", previewUserID))
		if ordinary["stop_requested"] != true {
			t.Fatalf("the original cancel action must still accept stopping the text install: %+v", ordinary)
		}
	}
}

type marketIndexCancelFixture struct {
	db                *gorm.DB
	router            *mux.Router
	parentID, childID string
	pin               prebuiltRelease
	imports           []orm.Task
	cancelIDs         []string
}

func newMarketIndexCancelFixture(t *testing.T, count int) *marketIndexCancelFixture {
	t.Helper()
	t.Setenv("LAZYMIND_RAG_ENABLED", "true")
	t.Setenv("LAZYMIND_RUNTIME_MODE", "local")
	root := t.TempDir()
	t.Setenv("LAZYMIND_UPLOAD_ROOT", root)
	const docOrigin = "http://market-index-cancel.invalid"
	t.Setenv("LAZYMIND_DOCUMENT_SERVICE_URL", docOrigin)
	t.Setenv("LAZYMIND_DOCUMENT_WORKER_URL", docOrigin)
	var documents []prebuiltDocument
	for i := 0; i < count; i++ {
		documents = append(documents, previewDocument(fmt.Sprintf("document-%d", i), "v1", 120))
	}
	pin, _ := previewRelease(t, "v1", documents)
	pin.URL = previewOrigin + "/latest.json"
	db, router := previewMarket(t, pin)
	router.HandleFunc("/knowledge-market/tasks/{job_id}:cancel", MarketCancelTask).Methods(http.MethodPost)
	if err := db.AutoMigrate(&orm.DocumentProcessingState{}, &readonlyorm.LazyLLMDocRow{}); err != nil {
		t.Fatal(err)
	}
	fixture := &marketIndexCancelFixture{db: db, router: router, parentID: "index-cancel-install", pin: pin}
	installed, err := loadMarketInstallRow(t.Context(), db, previewUserID, previewItemID)
	if err != nil || installed == nil {
		t.Fatalf("find installed fixture: %v", err)
	}
	cfg := decodeInstallConfig(installed)
	if len(cfg.TaskIDs) != count {
		t.Fatalf("expected %d completed import tasks, got %v", count, cfg.TaskIDs)
	}
	now := time.Now().UTC()
	owner := orm.BaseModel{CreateUserID: previewUserID, CreatedAt: now, UpdatedAt: now}
	for _, id := range cfg.TaskIDs {
		var original orm.Task
		if err := db.Take(&original, "id = ?", id).Error; err != nil {
			t.Fatal(err)
		}
		fixture.imports = append(fixture.imports, original)
		path := filepath.Join(root, original.DocID+".md")
		if err := os.WriteFile(path, []byte("Synthetic retained body for "+original.DocID), 0o600); err != nil {
			t.Fatal(err)
		}
		fixture.save(t, &orm.Document{ID: original.DocID, DatasetID: previewDatasetID, LazyllmDocID: original.DocID,
			ResourceVersion: 1, DisplayName: original.DocID + ".md", BaseModel: owner,
			Ext: previewJSON(t, map[string]any{"stored_path": path, "original_filename": original.DocID + ".md",
				"content_type": "text/markdown", "prebuilt_path": filepath.Join(root, original.DocID+".jsonl.gz")})})
		fixture.save(t, &readonlyorm.LazyLLMDocRow{DocID: original.DocID, Filename: original.DocID + ".md",
			Path: path, UploadStatus: "SUCCESS", SourceType: "EXTERNAL", CreatedAt: now, UpdatedAt: now})
		fixture.save(t, &orm.DocumentProcessingState{DatasetID: previewDatasetID, DocumentID: original.DocID,
			ParseStatus: "succeeded", ChunkStatus: "succeeded", IndexStatus: "pending", UpdatedAt: now})
	}
	confirmation := installIndexConfirmation{Source: "own", ModelID: "fixture-model", Signature: "fixture-signed-model", Generation: 1}
	payload := installJobPayload{MarketItemID: previewItemID, UserID: previewUserID, Prebuilt: &pin,
		ProcessingLevel: doc.ProcessingLevelIndexed, IndexConfirmation: &confirmation}
	lease := now.Add(time.Minute)
	parent := orm.AsyncJob{ID: fixture.parentID, JobType: installJobType, ResourceType: "knowledge_market_item", ResourceID: previewItemID,
		CreateUserID: previewUserID, Status: "running", AttemptCount: 1, LockedBy: "fixture-worker", LockUntil: &lease,
		PayloadJSON: previewJSON(t, payload), CreatedAt: now, UpdatedAt: now}
	fixture.save(t, &parent)
	result, err := completePrebuiltMarketInstall(t.Context(), db, asyncjob.Job{ID: parent.ID, AttemptCount: 1}, payload, cfg,
		&doc.MarketImportResult{DatasetID: previewDatasetID, TaskIDs: cfg.TaskIDs})
	if err != nil {
		t.Fatalf("register the installation's indexing job: %v", err)
	}
	if err := db.Model(&parent).Updates(map[string]any{"status": "succeeded", "finished_at": now,
		"locked_by": "", "lock_until": nil, "result_json": result.ResultJSON}).Error; err != nil {
		t.Fatal(err)
	}
	var child orm.AsyncJob
	if err := db.Take(&child, "job_type = ? AND status = 'pending'", doc.MarketIndexJobType).Error; err != nil {
		t.Fatal(err)
	}
	fixture.childID = child.ID
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme+"://"+r.URL.Host != docOrigin {
			t.Errorf("unexpected outbound request %s %s%s", r.Method, r.URL.Host, r.URL.Path)
			return nil, fmt.Errorf("unexpected outbound host %s", r.URL.Host)
		}
		if r.Method == http.MethodGet && (r.URL.Path == "/ready" || r.URL.Path == "/v1/ready") {
			return testJSONResponse(http.StatusOK, `{}`), nil
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/tasks/cancel" {
			t.Errorf("unexpected algorithm request %s %s", r.Method, r.URL.Path)
			return testJSONResponse(http.StatusNotFound, `{}`), nil
		}
		var request doc.ExternalCancelTaskRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			return nil, err
		}
		fixture.cancelIDs = append(fixture.cancelIDs, request.TaskID)
		if request.TaskID != "index-waiting" {
			t.Errorf("canceling an unrelated or non-waiting task %q", request.TaskID)
			return testJSONResponse(http.StatusConflict, `{}`), nil
		}
		update := db.Model(&readonlyorm.LazyLLMDocServiceTaskRow{}).Where("task_id = ? AND kb_id = ? AND task_type = 'DOC_REPARSE' AND status = 'WAITING'",
			request.TaskID, previewDatasetID).Update("status", "CANCELED")
		if update.Error != nil || update.RowsAffected != 1 {
			t.Errorf("cancel stand-in did not apply the expected Worker transition: %v", update.Error)
			return testJSONResponse(http.StatusConflict, `{}`), nil
		}
		return testJSONResponse(http.StatusOK, `{"code":200,"data":{"task_id":"index-waiting","cancel_status":true,"status":"CANCELED"}}`), nil
	})
	previousTransport, previousHealth := http.DefaultTransport, marketHealthClient
	t.Cleanup(func() { http.DefaultTransport, marketHealthClient = previousTransport, previousHealth })
	http.DefaultTransport, marketHealthClient = transport, &http.Client{Transport: transport}
	return fixture
}

func (fixture *marketIndexCancelFixture) save(t *testing.T, row any) {
	t.Helper()
	if err := fixture.db.Create(row).Error; err != nil {
		t.Fatal(err)
	}
}

func (fixture *marketIndexCancelFixture) checkCanCancelIndex(t *testing.T, phase string) {
	t.Helper()
	data := mustData(t, performGetWithUser(t, fixture.router, "/knowledge-market/tasks/"+fixture.parentID, previewUserID))
	index, _ := data["index_progress"].(map[string]any)
	if data["display_state"] != "done" || data["can_cancel"] != false || index["state"] != phase {
		t.Fatalf("expected completed text and %s indexing before cancellation: %+v", phase, data)
	}
	if data["can_cancel_index"] != true {
		t.Errorf("the task detail must offer separate index cancellation: %+v", data)
	}
}

func (fixture *marketIndexCancelFixture) cancel(t *testing.T) map[string]any {
	t.Helper()
	return mustData(t, performPost(t, fixture.router, "/knowledge-market/tasks/"+fixture.parentID+":cancel?scope=index", previewUserID))
}

func (fixture *marketIndexCancelFixture) checkReceipt(t *testing.T, kb, document, taskID, taskType, status string) {
	t.Helper()
	var receipt readonlyorm.LazyLLMDocServiceTaskRow
	err := fixture.db.Take(&receipt, "kb_id = ? AND doc_id = ? AND task_id = ? AND task_type = ?", kb, document, taskID, taskType).Error
	if err != nil || receipt.Status != status {
		t.Fatalf("receipt %s/%s expected %s, got %s (%v)", kb, taskID, status, receipt.Status, err)
	}
}

func (fixture *marketIndexCancelFixture) checkText(t *testing.T) {
	t.Helper()
	var parent orm.AsyncJob
	if err := fixture.db.Take(&parent, "id = ?", fixture.parentID).Error; err != nil || parent.Status != "succeeded" {
		t.Fatalf("the original install must stay successful: status=%q, err=%v", parent.Status, err)
	}
	installed, err := loadMarketInstallRow(t.Context(), fixture.db, previewUserID, previewItemID)
	if err != nil || installed == nil || installed.InstallState != string(orm.InstallStateDone) || installed.DatasetID != previewDatasetID {
		t.Fatalf("the original text library must remain installed: %v", err)
	}
	cfg := decodeInstallConfig(installed)
	if cfg.Prebuilt == nil || *cfg.Prebuilt != fixture.pin || len(cfg.TaskIDs) != len(fixture.imports) {
		t.Fatalf("cancellation changed the installed version or text tasks: %+v", cfg)
	}
	service, err := doc.NewDocumentService(doc.DocumentServiceDeps{DB: fixture.db, LazyDB: fixture.db})
	if err != nil {
		t.Fatal(err)
	}
	for i, original := range fixture.imports {
		if cfg.TaskIDs[i] != original.ID {
			t.Fatalf("cancellation replaced the text task for %s", original.DocID)
		}
		fixture.checkReceipt(t, previewDatasetID, original.DocID, original.LazyllmTaskID, "DOC_ADD", "SUCCESS")
		content, err := service.ReadDocumentContent(t.Context(), doc.DocumentContentRequest{DatasetID: previewDatasetID,
			DocumentID: original.DocID, UserID: previewUserID, Caller: doc.DatasetCatalogCaller{UserID: previewUserID}})
		if err != nil || content.Text != "Synthetic retained body for "+original.DocID {
			t.Fatalf("the imported text for %s must remain readable: %v", original.DocID, err)
		}
	}
}
