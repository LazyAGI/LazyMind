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
	"lazymind/core/store"
)

func TestPrebuiltIndexResumesAfterTextRetry(t *testing.T) {
	const sourceOrigin, docOrigin = "http://127.0.0.1:18117", "http://127.0.0.1:18129"
	const itemID, userID, kbID = "local-prebuilt-demo", "retry-reader", "retry-kb"
	const failedSource, retryReceiptID = "tool-shelf.md", "retry-worker-receipt"
	const modelName, generation = "text-embedding-3-small", 7
	t.Setenv("LAZYMIND_UPLOAD_ROOT", t.TempDir())
	t.Setenv("LAZYMIND_READONLY_SCHEMA", "")
	t.Setenv("LAZYMIND_RAG_ENABLED", "true")
	t.Setenv("LAZYMIND_RUNTIME_MODE", "local")
	t.Setenv("LAZYMIND_DOCUMENT_SERVICE_URL", docOrigin)
	t.Setenv("LAZYMIND_ALGO_SERVICE_URL", docOrigin)
	t.Setenv("LAZYMIND_DOCUMENT_WORKER_URL", docOrigin)

	db := newUpdateTestDB(t)
	if err := db.AutoMigrate(&orm.Task{}, &orm.DocumentProcessingState{}, &orm.EmbeddingIndexState{},
		&orm.UserModelProvider{}, &orm.UserModelProviderGroup{}, &orm.UserModelProviderGroupModel{}, &orm.UserSelectedModel{},
		&orm.UserReadingPolicy{}, &orm.RejectedDocumentPublication{}, &readonlyorm.LazyLLMDocRow{},
		&readonlyorm.LazyLLMKBDocRow{}, &readonlyorm.LazyLLMDocServiceTaskRow{}); err != nil {
		t.Fatal(err)
	}
	if err := SeedCatalog(t.Context(), db, writeCatalog(t, coexistenceCatalog)); err != nil {
		t.Fatal(err)
	}
	store.Init(db, db, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })

	now := time.Now().UTC()
	owner := orm.BaseModel{CreateUserID: userID, CreatedAt: now, UpdatedAt: now}
	confirmation := installIndexConfirmation{Source: "own", ModelID: "retry-embed", Generation: generation,
		Signature: "v1:4:" + strings.Repeat("a", 64) + ":" + strings.Repeat("b", 64)}
	for _, row := range []any{
		&orm.UserModelProvider{ID: "retry-provider", Name: "OpenAI", BaseModel: owner},
		&orm.UserModelProviderGroup{ID: "retry-group", UserModelProviderID: "retry-provider", BaseURL: "https://fixture.invalid/v1",
			APIKey: "fixture-key", IsVerified: true, BaseModel: owner},
		&orm.UserModelProviderGroupModel{ID: confirmation.ModelID, UserModelProviderID: "retry-provider", UserModelProviderGroupID: "retry-group",
			ProviderName: "OpenAI", Name: modelName, ModelType: "embed", Enabled: true, BaseModel: owner},
		&orm.EmbeddingIndexState{Scope: "global", Phase: "ready", ActiveSource: confirmation.Source, ActiveModelID: confirmation.ModelID,
			ActiveModelName: modelName, Signature: confirmation.Signature, Generation: generation, UpdatedAt: now},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}

	bundle, _ := prebuiltDemoFiles(t)
	var mu sync.Mutex
	var imports []prebuiltIndexAdmissionAdd
	var reembeds []prebuiltIndexAdmissionCall
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		origin := r.URL.Scheme + "://" + r.URL.Host
		if origin == sourceOrigin && r.Method == http.MethodGet {
			if data, ok := bundle[r.URL.Path]; ok {
				return testJSONResponse(http.StatusOK, string(data)), nil
			}
		}
		if origin == docOrigin {
			switch r.Method + " " + r.URL.Path {
			case "GET /ready", "GET /v1/algo/general_algo/groups":
				return testJSONResponse(http.StatusOK, `{"code":200,"data":[]}`), nil
			case "POST /v1/kbs":
				return testJSONResponse(http.StatusOK, `{"data":{"kb_id":"retry-kb"}}`), nil
			case "GET /v1/kbs/" + kbID:
				return testJSONResponse(http.StatusOK, `{"data":{"kb_id":"retry-kb","owner_id":"retry-reader","algo_ids":["general_algo"]}}`), nil
			case "POST /v1/docs/add":
				var call prebuiltIndexAdmissionAdd
				if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
					return nil, err
				}
				mu.Lock()
				first := len(imports) == 0
				imports = append(imports, call)
				mu.Unlock()
				items := make([]map[string]string, 0, len(call.Items))
				for _, item := range call.Items {
					taskID, status := "initial-"+item.ID, "SUCCESS"
					if !first {
						taskID, status = retryReceiptID, "WAITING"
					} else if item.Metadata["source_path"] == failedSource {
						status = "FAILED"
					}
					row := readonlyorm.LazyLLMDocServiceTaskRow{TaskID: taskID, TaskType: "DOC_ADD", DocID: item.ID,
						KbID: kbID, Status: status, CreatedAt: now, UpdatedAt: now}
					if err := db.WithContext(r.Context()).Create(&row).Error; err != nil {
						return nil, err
					}
					items = append(items, map[string]string{"doc_id": item.ID, "task_id": taskID})
				}
				return testJSONResponse(http.StatusOK, string(previewJSON(t, map[string]any{"data": map[string]any{"items": items}}))), nil
			case "POST /v1/docs/reparse":
				var call prebuiltIndexAdmissionCall
				if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
					return nil, err
				}
				mu.Lock()
				reembeds = append(reembeds, call)
				mu.Unlock()
				return testJSONResponse(http.StatusOK, `{"task_ids":["retry-index-a","retry-index-b"]}`), nil
			}
		}
		err := fmt.Errorf("unexpected outbound request %s %s", r.Method, r.URL)
		t.Error(err)
		return nil, err
	})
	previousTransport, previousHealth := http.DefaultTransport, marketHealthClient
	t.Cleanup(func() { http.DefaultTransport, marketHealthClient = previousTransport, previousHealth })
	http.DefaultTransport, marketHealthClient = transport, &http.Client{Transport: transport}

	pin, err := readPrebuiltRelease(t.Context(), sourceOrigin+"/latest.json", itemID)
	if err != nil {
		t.Fatal(err)
	}
	payload := installJobPayload{MarketItemID: itemID, UserID: userID, Prebuilt: pin,
		ProcessingLevel: doc.ProcessingLevelIndexed, IndexConfirmation: &confirmation}
	parent, err := asyncjob.Enqueue(t.Context(), db, asyncjob.EnqueueRequest{JobType: installJobType, ResourceType: "knowledge_market_item",
		ResourceID: itemID, CreateUserID: userID, IdempotencyKey: "fixture-indexed-install", Payload: payload, MaxAttempts: 2})
	if err != nil {
		t.Fatal(err)
	}
	RegisterAsyncJobs()
	ctx, cancel := context.WithCancel(t.Context())
	runner := asyncjob.Start(ctx, db, asyncjob.Options{Concurrency: 1, PollInterval: 10 * time.Millisecond})
	stop := sync.OnceFunc(func() { cancel(); <-runner.Done() })
	defer stop()
	waitForSuccess := func(jobID string) orm.AsyncJob {
		t.Helper()
		var job orm.AsyncJob
		waitPrebuiltIndexAdmission(t, "job "+jobID+" to succeed", func() bool {
			if err := db.Take(&job, "id = ?", jobID).Error; err != nil {
				t.Fatal(err)
			}
			if job.Status == "failed" || job.Status == "canceled" {
				t.Fatalf("job %s status=%s error=%q", job.ID, job.Status, job.ErrorMessage)
			}
			return job.Status == "succeeded"
		})
		return job
	}
	waitForSuccess(parent.ID)
	var originalIndex orm.AsyncJob
	if err := db.Take(&originalIndex, "job_type = ? AND idempotency_key = ?", doc.MarketIndexJobType, prebuiltIndexJobKey(parent.ID)).Error; err != nil {
		t.Fatal(err)
	}
	waitForSuccess(originalIndex.ID)

	router := marketRouter()
	router.HandleFunc("/knowledge-market/tasks/{job_id}:retry", MarketRetryTask).Methods(http.MethodPost)
	response := mustTaskData(t, performPost(t, router, "/knowledge-market/tasks/"+parent.ID+":retry", userID))
	retryID, _ := response["job_id"].(string)
	if retryID == "" || retryID == parent.ID {
		t.Fatalf("text retry did not queue a new job: %v", response)
	}
	retried := waitForSuccess(retryID)
	var result doc.MarketImportResult
	if err := json.Unmarshal(retried.ResultJSON, &result); err != nil || result.Submitted != 1 || len(result.TaskIDs) != 2 {
		t.Fatalf("expected one retried text and both original import tasks: %s (%v)", retried.ResultJSON, err)
	}
	var index orm.AsyncJob
	if err := db.Take(&index, "job_type = ? AND idempotency_key = ?", doc.MarketIndexJobType, prebuiltIndexJobKey(retryID)).Error; err != nil {
		t.Fatalf("successful text retry did not register the confirmed index continuation: %v", err)
	}
	waitPrebuiltIndexAdmission(t, "index continuation to wait for the retried text receipt", func() bool {
		if err := db.Take(&index, "id = ?", index.ID).Error; err != nil {
			t.Fatal(err)
		}
		return index.Status == "pending" && index.ErrorMessage == errPrebuiltIndexWaitingForText.Error()
	})
	mu.Lock()
	premature := len(reembeds)
	mu.Unlock()
	if premature != 0 {
		t.Fatalf("indexing submitted while the text retry was waiting: %d calls", premature)
	}
	updated := db.Model(&readonlyorm.LazyLLMDocServiceTaskRow{}).Where("task_id = ? AND status = ?", retryReceiptID, "WAITING").UpdateColumn("status", "SUCCESS")
	if updated.Error != nil || updated.RowsAffected != 1 {
		t.Fatalf("could not complete the retried text receipt: rows=%d err=%v", updated.RowsAffected, updated.Error)
	}
	waitForSuccess(index.ID)
	stop()
	if len(imports) != 2 || len(imports[0].Items) != 2 || len(imports[1].Items) != 1 ||
		imports[1].Items[0].Metadata["source_path"] != failedSource || imports[1].KbID != kbID ||
		imports[1].Level != doc.ProcessingLevelChunked || len(imports[1].Model) != 0 {
		t.Fatalf("expected only the failed file to be resubmitted as text to the existing KB: %+v", imports)
	}
	if len(reembeds) != 1 {
		t.Fatalf("expected one reembed submission, got %d", len(reembeds))
	}
	call := reembeds[0]
	wantDocuments := []string{imports[0].Items[0].ID, imports[0].Items[1].ID}
	embed, _ := call.Model["embed_main"].(map[string]any)
	if call.KbID != kbID || call.Level != doc.ProcessingLevelIndexed || call.Strategy != "reembed" ||
		!slices.Equal(slices.Sorted(slices.Values(call.DocumentIDs)), slices.Sorted(slices.Values(wantDocuments))) ||
		embed["model"] != modelName || call.Model["_embedding_generation"] != float64(generation) {
		t.Fatalf("expected both original documents to be indexed in the same KB with the confirmed model: docs=%v", call.DocumentIDs)
	}
}
