package doc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lazymind/core/algo"
	"lazymind/core/asyncjob"
	"lazymind/core/common/orm"
	"lazymind/core/pdfir"
)

type preparationTestReporter struct{}

func (preparationTestReporter) SetProgress(context.Context, int64, int64) error { return nil }
func (preparationTestReporter) Heartbeat(context.Context) error                 { return nil }

func TestReadingPreparationModelFailureIsSafeAndScopeSpecific(t *testing.T) {
	for _, tc := range []struct {
		scope            string
		badOutput        bool
		noEvidence       bool
		mixed            bool
		contractMismatch bool
	}{
		{scope: "formula"}, {scope: "figure"}, {scope: "table"},
		{scope: "formula", badOutput: true}, {scope: "figure", noEvidence: true},
		{scope: "formula", badOutput: true, mixed: true}, {scope: "figure", contractMismatch: true},
	} {
		scope := tc.scope
		name := scope
		if tc.badOutput {
			name += "/invalid_output"
		}
		if tc.noEvidence {
			name += "/no_evidence"
		}
		if tc.mixed {
			name += "/and_no_evidence"
		}
		if tc.contractMismatch {
			name += "/contract_mismatch"
		}
		t.Run(name, func(t *testing.T) {
			installOriginalSourceTransport(t)
			db := newDocumentTestDB(t)
			if err := db.AutoMigrate(&orm.AsyncJob{}, &orm.UserModelProvider{}, &orm.UserModelProviderGroup{}, &orm.UserModelProviderGroupModel{}, &orm.UserSelectedModel{}); err != nil {
				t.Fatal(err)
			}
			for _, row := range []any{
				&orm.UserModelProvider{ID: "p", Name: "OpenAI", BaseModel: orm.BaseModel{CreateUserID: "owner"}},
				&orm.UserModelProviderGroup{ID: "g", UserModelProviderID: "p", BaseURL: "https://fixture.invalid/v1", APIKey: "fixture-key", IsVerified: true, CredentialRevision: 1, BaseModel: orm.BaseModel{CreateUserID: "owner"}},
				&orm.UserModelProviderGroupModel{ID: "m", UserModelProviderID: "p", UserModelProviderGroupID: "g", ProviderName: "OpenAI", Name: "study", ModelType: "llm", BaseModel: orm.BaseModel{CreateUserID: "owner"}},
				&orm.UserSelectedModel{UserID: "owner", ModelKey: "llm", UserModelProviderGroupModelID: "m"},
			} {
				if err := db.Create(row).Error; err != nil {
					t.Fatal(err)
				}
			}
			seedDocumentListDataset(t, db, "ds", "owner")
			source := filepath.Join(t.TempDir(), "paper.pdf")
			if err := os.WriteFile(source, []byte("%PDF-batch-timeout"), 0600); err != nil {
				t.Fatal(err)
			}
			seedDocumentListDoc(t, db, "ds", "doc", "paper.pdf", time.Now(), "owner", mustJSON(documentExt{StoredPath: source, OriginalFilename: "paper.pdf"}))
			hash, err := pdfir.SourceHash(source)
			if err != nil {
				t.Fatal(err)
			}
			blocks := map[string]pdfir.Block{
				"formula": {ID: "f", Type: "formula", Latex: "x^2", Text: "$$x^2$$"},
				"figure":  {ID: "v", Type: "image", Image: &pdfir.Image{Captions: []string{"Figure 1"}}},
				"table":   {ID: "t", Type: "table", Table: &pdfir.Table{Captions: []string{"Table 1"}}},
			}
			ir := pdfir.Document{Version: 1, SourceSHA256: hash, CoordinateSpace: "normalized_top_left", Blocks: []pdfir.Block{blocks[scope]}}
			for _, other := range []string{"formula", "figure", "table"} {
				if other != scope && !tc.noEvidence {
					ir.Blocks = append(ir.Blocks, blocks[other])
				}
			}
			if tc.noEvidence {
				ir.Blocks[0] = pdfir.Block{ID: "v", Type: "chart", Image: &pdfir.Image{}}
			}
			if tc.mixed {
				ir.Blocks = append(ir.Blocks, pdfir.Block{ID: "chart", Type: "chart"})
			}
			irPath := filepath.Join(t.TempDir(), "ir.json")
			if err := os.WriteFile(irPath, mustJSON(ir), 0600); err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&orm.AsyncJob{ID: "ir", JobType: pdfIRJobType, ResourceType: "document_pdf_ir", ResourceID: pdfIRResource("ds", "doc"), Status: "succeeded", PayloadJSON: mustJSON(pdfIRPayload{Revision: pdfir.Revision, DatasetID: "ds", DocumentID: "doc", SourceSHA256: hash}), ResultJSON: mustJSON(pdfIRResult{IRPath: irPath}), CreatedAt: time.Now()}).Error; err != nil {
				t.Fatal(err)
			}
			payload := readingPreparationPayload{DatasetID: "ds", DocumentID: "doc", SourceSHA256: hash, Scopes: []string{"formula", "figure", "table"}, ItemLimit: 10}
			payload.Regenerate = tc.badOutput
			if err := db.Create(&orm.AsyncJob{ID: "batch", JobType: ReadingPreparationJob, Status: "running", PayloadJSON: mustJSON(payload)}).Error; err != nil {
				t.Fatal(err)
			}
			previous := http.DefaultTransport
			calls := 0
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if strings.Contains(r.URL.Path, "identity/internal") {
					return testJSONResponse(200, `{"sub":"owner","tenant_id":"default","role":"user"}`), nil
				}
				if r.URL.Path == "/api/chat/llm-task:run" {
					calls++
					if tc.contractMismatch {
						return testJSONResponse(200, `{"status":"succeeded","output":{"summary":"Valid visual response","observations":[]},"usage":{"model_calls":1,"task_type":"paper.visual.explain","task_version":"obsolete"}}`), nil
					}
					if tc.badOutput {
						if calls <= 2 {
							return testJSONResponse(502, `{"detail":{"error_code":"invalid_model_output","message":"secret-provider-token","usage":{"model_calls":1}}}`), nil
						}
						if calls > 4 {
							return testJSONResponse(200, `{"status":"succeeded","output":{"summary":"Variable squared","reading":"The product multiplies x by itself to obtain the squared magnitude.","symbols":[]},"usage":{"model_calls":1,"task_type":"paper.formula.explain","task_version":"formula-explanation-v7-low-latency"}}`), nil
						}
						return testJSONResponse(200, `{"status":"succeeded","task_id":"visual","output":{"summary":"Visual result","observations":[]},"usage":{"model_calls":1,"task_type":"paper.visual.explain","task_version":"paper-reading-v2-grounded-findings"}}`), nil
					}
					return testJSONResponse(504, `{"detail":{"error_code":"request_timeout","message":"secret-provider-token","usage":{"model_calls":1}}}`), nil
				}
				return previous.RoundTrip(r)
			})
			t.Cleanup(func() { http.DefaultTransport = previous })
			t.Setenv("LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN", "test-token")
			t.Setenv("LAZYMIND_AUTH_SERVICE_URL", "http://auth.test")
			result, err := runReadingPreparation(t.Context(), asyncjob.Job{ID: "batch", CreateUserID: "owner", PayloadJSON: mustJSON(payload)}, preparationTestReporter{})
			if tc.contractMismatch {
				var taskErr *algo.StructuredTaskError
				outcome := preparationOutcome(result.ResultJSON)
				if !errors.As(err, &taskErr) || taskErr.Code != "invalid_model_output" || calls != 1 ||
					outcome.FailedScope != "figure" || len(outcome.FailedBlocks) != 0 {
					t.Fatalf("service contract mismatch should stop the batch: calls=%d error=%v outcome=%s", calls, err, result.ResultJSON)
				}
				return
			}
			if tc.noEvidence {
				outcome := preparationOutcome(result.ResultJSON)
				if err == nil || result.ErrorCode != "reading_evidence_unavailable" || calls != 0 ||
					outcome.FailedBlocks["v"] != "figure" || !strings.Contains(err.Error(), "PDF 原页") {
					t.Fatalf("missing chart should stop with a source message and no model calls: calls=%d code=%s error=%v outcome=%s", calls, result.ErrorCode, err, result.ResultJSON)
				}
				old := orm.AsyncJob{Status: "failed", ErrorCode: "handler_failed", ResultJSON: result.ResultJSON}
				status := preparationStatus(old)
				projectReadingEvidenceUnavailable(&status, old, &ir)
				if status.ErrorCode != "reading_evidence_unavailable" || !strings.Contains(status.ErrorMessage, "PDF 原页") {
					t.Fatalf("old failure did not project the source limitation: %+v", status)
				}
				ir.Blocks[0].Text = "Chart 1. Now contains source evidence."
				status = preparationStatus(old)
				projectReadingEvidenceUnavailable(&status, old, &ir)
				if status.ErrorCode != "handler_failed" {
					t.Fatalf("changed evidence was still blocked: %+v", status)
				}
				return
			}
			if tc.badOutput {
				var details struct {
					FailedBlocks map[string]string `json:"failed_blocks"`
					StudyItems   int               `json:"study_items"`
				}
				if e := json.Unmarshal(result.ResultJSON, &details); e != nil {
					t.Fatal(e)
				}
				if err == nil || result.ErrorCode == readingEvidenceUnavailableCode || calls != 4 || details.StudyItems != 2 || details.FailedBlocks["f"] != scope {
					t.Fatalf("bad block should leave two usable siblings: calls=%d error=%v outcome=%s", calls, err, result.ResultJSON)
				}
				paused := orm.AsyncJob{Status: "failed", ErrorMessage: err.Error(), PayloadJSON: mustJSON(payload), ResultJSON: result.ResultJSON}
				caps, e := readReadingCapabilities(pdfIRResponse{Document: &ir}, source, "ds", "doc", "owner", []orm.AsyncJob{paused})
				if e != nil || caps[0].Failed != 1 || caps[0].Status != "failed" || caps[1].Completed != 1 || caps[2].Completed != 1 {
					t.Fatalf("wrong durable capability status: %+v, error=%v", caps, e)
				}
				payload.Resume, payload.ResumeAfter, payload.ResumeFailed = true, len(ir.Blocks), details.FailedBlocks
				resume, e := runReadingPreparation(t.Context(), asyncjob.Job{ID: "batch", CreateUserID: "owner", PayloadJSON: mustJSON(payload)}, preparationTestReporter{})
				outcome := preparationOutcome(resume.ResultJSON)
				if tc.mixed {
					if e == nil || calls != 5 || resume.ErrorCode != readingEvidenceUnavailableCode ||
						len(outcome.FailedBlocks) != 1 || outcome.FailedBlocks["chart"] != "figure" || outcome.StudyItems != 1 {
						t.Fatalf("only the evidence miss should remain after resume: calls=%d error=%v outcome=%s", calls, e, resume.ResultJSON)
					}
					return
				}
				if e != nil || calls != 5 || len(outcome.FailedBlocks) != 0 || outcome.StudyItems != 1 {
					t.Fatalf("resume should run only the missing block: calls=%d error=%v outcome=%s", calls, e, resume.ResultJSON)
				}
				return
			}
			wantCalls := 1
			if scope == "formula" {
				wantCalls = 2
			} // Formula generation has one bounded retry.
			var taskErr *algo.StructuredTaskError
			if calls != wantCalls || !errors.As(err, &taskErr) || taskErr.Code != "request_timeout" {
				t.Fatalf("did not reach timeout boundary: calls=%d error=%v", calls, err)
			}
			if !strings.Contains(err.Error(), "超时") || !strings.Contains(err.Error(), "重试") || !strings.Contains(err.Error(), "模型") || strings.Contains(err.Error(), "request_timeout") || strings.Contains(err.Error(), "secret") {
				t.Errorf("unsafe or unhelpful batch error: %v", err)
			}
			var details struct {
				FailedScope   string `json:"failed_scope"`
				ModelRequests int    `json:"model_requests"`
			}
			if e := json.Unmarshal(result.ResultJSON, &details); e != nil {
				t.Fatal(e)
			}
			if details.FailedScope != scope || details.ModelRequests != wantCalls {
				t.Errorf("lost failure scope or accounting: %s", result.ResultJSON)
			}
			// Exercise the real failure finalizer: returning ResultJSON alone is
			// insufficient unless the runner durably saves it alongside the error.
			queued, enqueueErr := asyncjob.Enqueue(t.Context(), db.DB, asyncjob.EnqueueRequest{
				JobType: ReadingPreparationJob, ResourceType: "reading_manual", ResourceID: "ds/doc",
				IdempotencyKey: "runner-timeout", Payload: payload, CreateUserID: "owner", MaxAttempts: 1,
			})
			if enqueueErr != nil {
				t.Fatal(enqueueErr)
			}
			runnerCtx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			runner := asyncjob.Start(runnerCtx, db.DB, asyncjob.Options{
				JobTypes: []string{ReadingPreparationJob}, WorkerID: "scope-failure-test",
				Concurrency: 1, PollInterval: 5 * time.Millisecond, LockTTL: time.Minute,
			})
			t.Cleanup(func() {
				cancel()
				select {
				case <-runner.Done():
				case <-time.After(5 * time.Second):
					t.Error("preparation runner did not stop")
				}
			})
			var job orm.AsyncJob
			ticker := time.NewTicker(5 * time.Millisecond)
			defer ticker.Stop()
			for {
				// GORM leaves an existing pointer unchanged when a SQL column becomes NULL.
				job = orm.AsyncJob{}
				if e := db.Where("id = ?", queued.ID).Take(&job).Error; e != nil {
					t.Fatal(e)
				}
				if job.Status == string(asyncjob.StatusFailed) {
					break
				}
				select {
				case <-runnerCtx.Done():
					t.Fatalf("preparation did not finalize: status=%s error=%s", job.Status, job.ErrorMessage)
				case <-ticker.C:
				}
			}
			cancel()
			select {
			case <-runner.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("preparation runner did not stop after failure")
			}
			if job.ErrorMessage != err.Error() || job.LockedBy != "" || job.LockUntil != nil || job.FinishedAt == nil {
				t.Fatalf("wrong persisted failure: %+v", job)
			}
			details.FailedScope, details.ModelRequests = "", 0
			if e := json.Unmarshal(job.ResultJSON, &details); e != nil {
				t.Fatal(e)
			}
			if details.FailedScope != scope || details.ModelRequests != wantCalls || calls != 2*wantCalls {
				t.Errorf("runner lost scope/accounting: result=%s calls=%d", job.ResultJSON, calls)
			}
			for _, capability := range []string{"formula", "figure", "table"} {
				c := readingCapabilityStatus{ID: capability, Total: 1}
				finalizeReadingCapability(&c, true, []orm.AsyncJob{job})
				if capability == scope {
					if c.Status != "failed" || c.ErrorMessage != err.Error() {
						t.Errorf("lost targeted failure: %+v", c)
					}
				} else if c.Status != "not_requested" || c.ErrorMessage != "" {
					t.Errorf("unstarted scope incorrectly failed: %+v", c)
				}
			}
		})
	}
}

func TestReadingPreparationErrorPreservesCauseWithoutLeakingIt(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cause error
		want  string
	}{
		{"deadline", fmt.Errorf("secret endpoint: %w", context.DeadlineExceeded), "超时"},
		{"structured deadline", fmt.Errorf("secret token: %w", &algo.StructuredTaskError{Code: "request_timeout"}), "超时"},
		{"canceled", fmt.Errorf("secret endpoint: %w", context.Canceled), "中断"},
		{"provider", errors.New("secret token=/private/model.json"), "生成失败"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := readingPreparationModelError("formula", tc.cause)
			if !errors.Is(err, tc.cause) || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "/private") {
				t.Fatalf("wrong public error or cause: %v", err)
			}
			if strings.Contains(tc.name, "deadline") && (!strings.Contains(err.Error(), "重试") || !strings.Contains(err.Error(), "更换研读模型")) {
				t.Fatalf("timeout has no recovery: %v", err)
			}
		})
	}
}

func TestReadingPreparationScopedFailurePreservesCompletedAndPartialWork(t *testing.T) {
	for _, tc := range []struct {
		name, scope   string
		completed     int
		want, message string
	}{
		{"failed scope", "formula", 0, "failed", "safe timeout"},
		{"failed partial scope", "formula", 1, "partial", "safe timeout"},
		{"completed cache beats failed scope", "formula", 2, "succeeded", ""},
		{"other scope partial cache", "figure", 1, "partial", ""},
		{"other scope all cached", "figure", 2, "succeeded", ""},
		{"other scope not started", "figure", 0, "not_requested", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := readingCapabilityStatus{ID: tc.scope, Total: 2, Completed: tc.completed}
			job := orm.AsyncJob{Status: "failed", ErrorMessage: "safe timeout", PayloadJSON: mustJSON(readingPreparationPayload{Scopes: []string{"formula", "figure", "table"}}), ResultJSON: json.RawMessage(`{"failed_scope":"formula","model_requests":1}`)}
			finalizeReadingCapability(&c, true, []orm.AsyncJob{job})
			if c.Status != tc.want || c.ErrorMessage != tc.message {
				t.Fatalf("wrong scope outcome: %+v", c)
			}
		})
	}
}
