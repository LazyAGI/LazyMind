package knowledge_market

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"lazymind/core/asyncjob"
	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
	"lazymind/core/doc"
)

func TestCancelPrebuiltIndexStopsFollowingBatchAndRetryOnlySendsEligibleDocuments(t *testing.T) {
	const size = 21
	const docOrigin = "http://127.0.0.1:18128"
	const modelName = "text-embedding-3-small"
	t.Setenv("LAZYMIND_RAG_ENABLED", "true")
	t.Setenv("LAZYMIND_RUNTIME_MODE", "local")
	t.Setenv("LAZYMIND_DOCUMENT_SERVICE_URL", docOrigin)
	t.Setenv("LAZYMIND_ALGO_SERVICE_URL", docOrigin)
	t.Setenv("LAZYMIND_DOCUMENT_WORKER_URL", docOrigin)

	bundled := make([]prebuiltDocument, size)
	for i := range bundled {
		bundled[i] = previewDocument(fmt.Sprintf("note-%02d", i), "v1", 100)
	}
	pin, manifest := previewRelease(t, "v1", bundled)
	pin.URL = previewOrigin + "/latest.json"
	db, router := previewMarket(t, pin)
	router.HandleFunc("/knowledge-market/tasks/{job_id}:cancel", MarketCancelTask).Methods(http.MethodPost)
	router.HandleFunc("/knowledge-market/tasks/{job_id}:retry", MarketRetryTask).Methods(http.MethodPost)
	if err := db.AutoMigrate(&orm.DocumentProcessingState{}, &orm.EmbeddingIndexState{}, &orm.UserModelProvider{},
		&orm.UserModelProviderGroup{}, &orm.UserModelProviderGroupModel{}, &orm.UserSelectedModel{}); err != nil {
		t.Fatal(err)
	}
	save := func(row any) {
		t.Helper()
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	owner := orm.BaseModel{CreateUserID: previewUserID, CreatedAt: now, UpdatedAt: now}
	confirmation := installIndexConfirmation{Source: "own", ModelID: "cancel-batch-model", Generation: 7,
		Signature: "v1:4:" + strings.Repeat("a", 64) + ":" + strings.Repeat("b", 64)}
	save(&orm.UserModelProvider{ID: "cancel-batch-provider", Name: "OpenAI", BaseModel: owner})
	save(&orm.UserModelProviderGroup{ID: "cancel-batch-group", UserModelProviderID: "cancel-batch-provider",
		BaseURL: "https://fixture.invalid/v1", APIKey: "fixture-key", IsVerified: true, BaseModel: owner})
	save(&orm.UserModelProviderGroupModel{ID: confirmation.ModelID, UserModelProviderID: "cancel-batch-provider",
		UserModelProviderGroupID: "cancel-batch-group", ProviderName: "OpenAI", Name: modelName, ModelType: "embed", Enabled: true, BaseModel: owner})
	save(&orm.EmbeddingIndexState{Scope: "global", Phase: "ready", ActiveSource: confirmation.Source, ActiveModelID: confirmation.ModelID,
		ActiveModelName: modelName, Signature: confirmation.Signature, Generation: confirmation.Generation, UpdatedAt: now})
	if err := db.Model(&orm.Dataset{}).Where("id = ?", previewDatasetID).
		Update("ext", json.RawMessage(`{"algo_id":"general_algo","prebuilt_market":true}`)).Error; err != nil {
		t.Fatal(err)
	}
	installed, err := loadMarketInstallRow(t.Context(), db, previewUserID, previewItemID)
	if err != nil || installed == nil {
		t.Fatalf("load installed fixture: %v", err)
	}
	cfg := decodeInstallConfig(installed)
	var documentIDs []string
	for _, taskID := range cfg.TaskIDs {
		var task orm.Task
		if err := db.Take(&task, "id = ?", taskID).Error; err != nil {
			t.Fatal(err)
		}
		save(&orm.Document{ID: task.DocID, DatasetID: previewDatasetID, LazyllmDocID: task.DocID, DisplayName: task.DocID + ".md",
			BaseModel: owner, Ext: previewJSON(t, map[string]string{"prebuilt_path": "fixture/" + task.DocID + ".jsonl.gz"})})
		save(&orm.DocumentProcessingState{DatasetID: previewDatasetID, DocumentID: task.DocID,
			ParseStatus: "succeeded", ChunkStatus: "succeeded", IndexStatus: "pending", UpdatedAt: now})
		documentIDs = append(documentIDs, task.DocID)
	}
	if len(documentIDs) != size {
		t.Fatalf("fixture has %d text imports, want %d", len(documentIDs), size)
	}
	const parentID = "cancel-batch-install"
	parent := orm.AsyncJob{ID: parentID, JobType: installJobType, ResourceType: "knowledge_market_item", ResourceID: previewItemID,
		CreateUserID: previewUserID, Status: "succeeded", CreatedAt: now,
		PayloadJSON: previewJSON(t, installJobPayload{MarketItemID: previewItemID, UserID: previewUserID, Prebuilt: &pin,
			ProcessingLevel: doc.ProcessingLevelIndexed, IndexConfirmation: &confirmation}),
		ResultJSON: previewJSON(t, doc.MarketImportResult{DatasetID: previewDatasetID, TaskIDs: cfg.TaskIDs, Submitted: size})}
	save(&parent)
	child, err := asyncjob.Enqueue(t.Context(), db, asyncjob.EnqueueRequest{JobType: doc.MarketIndexJobType, ResourceType: parent.ResourceType,
		ResourceID: previewItemID, CreateUserID: previewUserID, IdempotencyKey: prebuiltIndexJobKey(parentID), MaxAttempts: 1,
		Payload: prebuiltIndexJobPayload{InstallJobID: parentID, DatasetID: previewDatasetID, Release: pin, Confirmation: confirmation, TaskIDs: cfg.TaskIDs}})
	if err != nil {
		t.Fatal(err)
	}

	firstRequest := make(chan []string, 1)
	acknowledge := make(chan struct{})
	releaseAck := sync.OnceFunc(func() { close(acknowledge) })
	type batchCall struct {
		DocumentIDs []string `json:"doc_ids"`
		Key         string   `json:"idempotency_key"`
	}
	var mu sync.Mutex
	var calls []batchCall
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		origin := r.URL.Scheme + "://" + r.URL.Host
		if origin == docOrigin && r.Method == http.MethodGet && (r.URL.Path == "/ready" || r.URL.Path == "/v1/ready") {
			return testJSONResponse(http.StatusOK, `{}`), nil
		}
		if origin == previewOrigin && r.Method == http.MethodGet {
			switch r.URL.Path {
			case "/latest.json":
				body, _ := json.Marshal(pin)
				return testJSONResponse(http.StatusOK, string(body)), nil
			case "/" + pin.ManifestPath:
				return testJSONResponse(http.StatusOK, string(manifest)), nil
			}
		}
		if origin == docOrigin && r.Method == http.MethodPost && r.URL.Path == "/v1/tasks/cancel" {
			var request doc.ExternalCancelTaskRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				return nil, err
			}
			var receipt readonlyorm.LazyLLMDocServiceTaskRow
			if err := db.Take(&receipt, "kb_id = ? AND task_id = ? AND task_type = 'DOC_REPARSE' AND status = 'WAITING'",
				previewDatasetID, request.TaskID).Error; err != nil {
				t.Errorf("cancel did not target the one known waiting receipt: %q (%v)", request.TaskID, err)
				return testJSONResponse(http.StatusConflict, `{}`), nil
			}
			if err := db.Model(&receipt).Update("status", "CANCELED").Error; err != nil {
				return nil, err
			}
			body, _ := json.Marshal(map[string]any{"code": 200, "data": map[string]any{
				"task_id": request.TaskID, "cancel_status": true, "status": "CANCELED",
			}})
			return testJSONResponse(http.StatusOK, string(body)), nil
		}
		if origin != docOrigin || r.URL.Path != "/v1/docs/reparse" || r.Method != http.MethodPost {
			err := fmt.Errorf("unexpected outbound request %s %s", r.Method, r.URL)
			t.Error(err)
			return nil, err
		}
		var call batchCall
		if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
			return nil, err
		}
		mu.Lock()
		calls = append(calls, call)
		first := len(calls) == 1
		mu.Unlock()
		if first {
			firstRequest <- call.DocumentIDs
			select {
			case <-acknowledge:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		}
		ids := make([]string, 0, len(call.DocumentIDs))
		for i, id := range call.DocumentIDs {
			taskID := "worker-index-retry-" + id
			if first {
				taskID = "worker-index-first-" + id
			}
			ids = append(ids, taskID)
			if first && i < 2 {
				// The response binds both task IDs, but their Worker status is not visible yet.
				continue
			}
			if err := db.Create(&readonlyorm.LazyLLMDocServiceTaskRow{KbID: previewDatasetID, DocID: id,
				TaskID: taskID, TaskType: "DOC_REPARSE", Status: "SUCCESS", CreatedAt: now, UpdatedAt: now}).Error; err != nil {
				return nil, err
			}
		}
		body, _ := json.Marshal(map[string]any{"task_ids": ids})
		return testJSONResponse(http.StatusOK, string(body)), nil
	})
	previousTransport, previousHealth := http.DefaultTransport, marketHealthClient
	t.Cleanup(func() { http.DefaultTransport, marketHealthClient = previousTransport, previousHealth })
	http.DefaultTransport, marketHealthClient = transport, &http.Client{Transport: transport}
	requests := func() []batchCall {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(calls)
	}
	RegisterAsyncJobs()
	ctx, cancelRunner := context.WithCancel(t.Context())
	runner := asyncjob.Start(ctx, db, asyncjob.Options{Concurrency: 1, PollInterval: 10 * time.Millisecond})
	defer func() { releaseAck(); cancelRunner(); <-runner.Done() }()
	var sent []string
	select {
	case sent = <-firstRequest:
	case <-time.After(5 * time.Second):
		t.Fatal("runner did not send the first real index batch")
	}
	remaining := slices.DeleteFunc(slices.Clone(documentIDs), func(id string) bool { return slices.Contains(sent, id) })
	if len(sent) != 20 || len(remaining) != 1 {
		t.Fatalf("expected 20 distinct submitted documents and one unsent document, got %v and %v", sent, remaining)
	}
	base := "/knowledge-market/tasks/" + parentID
	response := performPost(t, router, base+":cancel?scope=index", previewUserID)
	if response.Code != http.StatusOK {
		t.Fatalf("cancel the running index dispatch while waiting for its first receipt: HTTP %d %s", response.Code, response.Body.String())
	}
	releaseAck()
	var stopped orm.AsyncJob
	waitPrebuiltIndexAdmission(t, "the original index dispatch to release its lease", func() bool {
		stopped = orm.AsyncJob{}
		if err := db.Take(&stopped, "id = ?", child.ID).Error; err != nil {
			t.Fatal(err)
		}
		return stopped.Status != "running" && stopped.Status != "pending" && stopped.LockedBy == "" && stopped.LockUntil == nil
	})
	if got := requests(); len(got) != 1 || stopped.Status != "canceled" {
		t.Fatalf("cancel must stop the unsent batch after the first batch is acknowledged: requests=%v, job status=%s", got, stopped.Status)
	}
	var ready int64
	if err := db.Model(&readonlyorm.LazyLLMDocServiceTaskRow{}).Where("kb_id = ? AND task_type = 'DOC_ADD' AND status = 'SUCCESS'", previewDatasetID).
		Count(&ready).Error; err != nil || ready != size {
		t.Fatalf("still-readable text imports: got %d, want %d (%v)", ready, size, err)
	}
	var indexed int64
	if err := db.Model(&orm.Task{}).Where("dataset_id = ? AND task_type = ? AND lazyllm_task_id <> '' AND deleted_at IS NULL",
		previewDatasetID, doc.TaskTypeReparse).Count(&indexed).Error; err != nil || indexed != 20 {
		t.Fatalf("the 20 accepted Worker receipts must remain bound, got %d (%v)", indexed, err)
	}

	// One of the two delayed Worker statuses is now known and can be canceled exactly.
	// The other remains unknown and must not be replayed.
	waitingID := "worker-index-first-" + sent[0]
	save(&readonlyorm.LazyLLMDocServiceTaskRow{KbID: previewDatasetID, DocID: sent[0], TaskID: waitingID,
		TaskType: "DOC_REPARSE", Status: "WAITING", CreatedAt: now, UpdatedAt: now})
	response = performPost(t, router, base+":cancel?scope=index", previewUserID)
	cancelResult := mustData(t, response)
	if cancelResult["canceled"] != float64(1) || cancelResult["unknown"] != float64(1) {
		t.Fatalf("the delayed waiting task must be canceled while the other stays unknown: %+v", cancelResult)
	}
	var canceledReceipt readonlyorm.LazyLLMDocServiceTaskRow
	if err := db.Take(&canceledReceipt, "kb_id = ? AND doc_id = ? AND task_id = ? AND task_type = 'DOC_REPARSE' AND status = 'CANCELED'",
		previewDatasetID, sent[0], waitingID).Error; err != nil {
		t.Fatalf("the retry fixture requires an authoritative canceled receipt: %v", err)
	}
	response = performPost(t, router, base+":retry", previewUserID)
	if response.Code != http.StatusOK {
		t.Fatalf("continue the canceled index after in-flight work has settled: HTTP %d %s", response.Code, response.Body.String())
	}
	retryID, _ := mustData(t, response)["job_id"].(string)
	if retryID == "" || retryID == child.ID || retryID == parentID {
		t.Fatalf("expected a new index job, got %q", retryID)
	}
	waitPrebuiltIndexAdmission(t, "the two eligible documents to be indexed", func() bool {
		var retry orm.AsyncJob
		if err := db.Take(&retry, "id = ?", retryID).Error; err != nil {
			t.Fatal(err)
		}
		if retry.Status == "failed" {
			t.Fatalf("the retry failed: %s", retry.ErrorMessage)
		}
		return retry.Status == "succeeded"
	})
	want := slices.Sorted(slices.Values([]string{sent[0], remaining[0]}))
	if got := requests(); len(got) != 2 || !slices.Equal(slices.Sorted(slices.Values(got[1].DocumentIDs)), want) || got[1].Key == "" || got[1].Key == got[0].Key {
		t.Fatalf("retry must submit just the canceled and never-sent documents %v with a fresh key, got %v", want, got)
	}
}
