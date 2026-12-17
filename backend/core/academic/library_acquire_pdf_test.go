package academic

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"gorm.io/gorm"

	"lazymind/core/asyncjob"
	"lazymind/core/common/orm"
)

func seedAcquisition(t *testing.T) (*gorm.DB, orm.PaperLibraryEntry) {
	t.Helper()
	db := paperLibraryTestDB(t)
	input := createImportRequest{EntryType: "bibliography", Format: "bib", BibliographyMode: bibliographySaveOnly, IdempotencyKey: "local", TargetDatasetID: "papers",
		Items: []selectedImportItem{{Paper: libraryDraft("a", "My edited title", "10.1234/exact")}, {Paper: libraryDraft("b", "Another paper", "10.1234/other")}}}
	if w := libraryRequest(t, "POST", "/imports", "papers", "owner", input); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var row orm.PaperLibraryEntry
	if err := db.Where("dataset_id=? AND id=?", "papers", "a").Take(&row).Error; err != nil {
		t.Fatal(err)
	}
	return db, row
}
func acquisitionPost(dataset, paper, user string, body any) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/acquire-pdf?target_dataset_id="+dataset, strings.NewReader(string(marshal(body))))
	r = mux.SetURLVars(r, map[string]string{"library_paper_id": paper})
	r.Header.Set("X-User-Id", user)
	w := httptest.NewRecorder()
	AcquireLibraryPDF(w, r)
	return w
}
func TestAcquireLibraryPDFIdempotentAndConcurrent(t *testing.T) {
	db, entry := seedAcquisition(t)
	send := func(key string) *httptest.ResponseRecorder {
		return acquisitionPost("papers", "a", "owner", libraryAcquirePDFRequest{entry.Revision, key})
	}
	replies := make(chan *httptest.ResponseRecorder, 6)
	for i := 0; i < 6; i++ {
		go func() { replies <- send("request") }()
	}
	var id string
	for i := 0; i < 6; i++ {
		w := <-replies
		var body map[string]string
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil || len(body) != 2 || body["status"] != "pending" || body["batch_id"] == "" || id != "" && id != body["batch_id"] {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		id = body["batch_id"]
	}
	if w := send("second"); w.Code != 409 || !strings.Contains(w.Body.String(), "PDF_ACQUISITION_ACTIVE") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := send("local"); w.Code != 409 || !strings.Contains(w.Body.String(), "IDEMPOTENCY_CONFLICT") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := acquisitionPost("papers", "b", "owner", libraryAcquirePDFRequest{entry.Revision, "request"}); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	var item orm.PaperImportItem
	if err := db.Where("batch_id=?", id).Take(&item).Error; err != nil || item.AcademicWorkID != entry.AcademicWorkID || item.LibraryPaperID != entry.ID || item.TitleSnapshot != "My edited title" || item.Stage != "metadata" || item.Status != "pending" {
		t.Fatalf("item %+v err %v", item, err)
	}
	var count int64
	if err := db.Model(&orm.AsyncJob{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("jobs %d %v", count, err)
	}
	var after orm.PaperLibraryEntry
	if err := db.Where("dataset_id=? AND id=?", "papers", "a").Take(&after).Error; err != nil || after.Revision != entry.Revision || string(after.MetadataJSON) != string(entry.MetadataJSON) {
		t.Fatalf("unexpected write %+v %v", after, err)
	}
	if err := db.Model(&orm.Dataset{}).Where("id=?", "papers").Update("create_user_id", "someone").Error; err != nil {
		t.Fatal(err)
	}
	if w := send("request"); w.Code != 403 || strings.Contains(w.Body.String(), id) {
		t.Fatal("withdrawn permission replay", w.Code, w.Body.String())
	}
}

func TestAcquireLibraryPDFRejectsIneligibleTargets(t *testing.T) {
	db, entry := seedAcquisition(t)
	valid := libraryAcquirePDFRequest{entry.Revision, "request"}
	check := func(dataset, user string, input any, status int) {
		t.Helper()
		w := acquisitionPost(dataset, "a", user, input)
		if w.Code != status {
			t.Fatalf("want %d got %d %s", status, w.Code, w.Body.String())
		}
	}
	check("papers", "guest", valid, 403)
	check("other", "owner", valid, 404)
	check("documents", "owner", valid, 422)
	check("papers", "owner", libraryAcquirePDFRequest{entry.Revision + 1, "request"}, 409)
	check("papers", "owner", libraryAcquirePDFRequest{entry.Revision, " "}, 400)
	check("papers&target_dataset_id=other", "owner", valid, 400)
	check("papers", "owner", map[string]any{"revision": entry.Revision, "idempotency_key": "request", "library_paper_id": "b"}, 400)
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	must(db.Create(&orm.PaperLibraryAttachment{DatasetID: "papers", PaperID: "a", ID: "att", Kind: "pdf", IsPrimary: true, DocumentID: "missing"}).Error)
	check("papers", "owner", valid, 409)
	must(db.Model(&orm.PaperLibraryAttachment{}).Where("id=?", "att").Update("detached_at", time.Now()).Error)
	must(db.Model(&orm.AcademicWork{}).Where("id=?", entry.AcademicWorkID).Update("metadata_provenance_json", json.RawMessage(`{"legacy_private_identity":true}`)).Error)
	check("papers", "owner", valid, 409)
	must(db.Model(&orm.PaperLibraryEntry{}).Where("id=?", "a").Update("removed_at", time.Now()).Error)
	check("papers", "owner", valid, 404)
	var count int64
	must(db.Model(&orm.PaperLibraryEntry{}).Where("id=? AND removed_at IS NOT NULL", "a").Count(&count).Error)
	if count != 1 {
		t.Fatal("removed entry restored")
	}
	must(db.Model(&orm.AsyncJob{}).Count(&count).Error)
	if count != 0 {
		t.Fatal("invalid request queued")
	}
}

func TestAcquireLibraryPDFRollbackAndActiveJob(t *testing.T) {
	db, entry := seedAcquisition(t)
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	must(db.Exec("CREATE TRIGGER reject_acquisition BEFORE INSERT ON async_jobs BEGIN SELECT RAISE(ABORT,'fault'); END").Error)
	input := libraryAcquirePDFRequest{entry.Revision, "request"}
	if w := acquisitionPost("papers", "a", "owner", input); w.Code != 500 {
		t.Fatal(w.Code, w.Body.String())
	}
	must(db.Exec("DROP TRIGGER reject_acquisition").Error)
	var count int64
	must(db.Model(&orm.PaperImportBatch{}).Where("idempotency_key=?", "request").Count(&count).Error)
	if count != 0 {
		t.Fatal("failed submission kept receipt")
	}
	importDraft(t, "papers", "auto", libraryDraft("other-id", "A new title", "10.1234/exact"))
	if w := acquisitionPost("papers", "a", "owner", input); w.Code != 409 || !strings.Contains(w.Body.String(), "PDF_ACQUISITION_ACTIVE") {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestAcquireLibraryPDFWorkerChecksLatestAuthorityAndMembership(t *testing.T) {
	for _, scenario := range []string{"local", "revoked", "edited", "removed", "other-paper", "detached"} {
		t.Run(scenario, func(t *testing.T) {
			db, entry := seedAcquisition(t)
			must := func(e error) {
				t.Helper()
				if e != nil {
					t.Fatal(e)
				}
			}
			input := libraryAcquirePDFRequest{entry.Revision, "request"}
			if w := acquisitionPost("papers", "a", "owner", input); w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			var batch orm.PaperImportBatch
			must(db.Where("idempotency_key=?", "request").Take(&batch).Error)
			dir := t.TempDir()
			file := filepath.Join(dir, "paper.pdf")
			must(os.WriteFile(file, []byte("%PDF-1.4"), 0600))
			must(db.Create(&orm.Document{ID: "source", DatasetID: "papers", DocumentType: "PDF", DisplayName: "paper.pdf", Ext: marshal(map[string]any{"stored_path": file})}).Error)
			must(db.Create(&orm.AcademicWorkDocument{DatasetID: "papers", AcademicWorkID: entry.AcademicWorkID, DocumentID: "source"}).Error)
			switch scenario {
			case "edited":
				must(db.Model(&entry).Update("revision", entry.Revision+1).Error)
			case "removed":
				must(db.Model(&entry).Update("removed_at", time.Now()).Error)
			case "other-paper", "detached":
				member := orm.PaperLibraryAttachment{DatasetID: "papers", Kind: "pdf", PaperID: "b", ID: "prior", DocumentID: "source", IsPrimary: true}
				if scenario == "detached" {
					now := time.Now()
					member.PaperID = "a"
					member.DetachedAt = &now
					member.IsPrimary = false
				}
				must(db.Create(&member).Error)
			}
			t.Setenv("LAZYMIND_AUTH_SERVICE_URL", "http://auth.test")
			t.Setenv("LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN", "test")
			prev := http.DefaultTransport
			http.DefaultTransport = importErrorTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != "/api/authservice/user/owner/identity/internal" {
					return prev.RoundTrip(r)
				}
				body := `{"sub":"owner","permissions":["document.read","document.write"]}`
				if scenario == "revoked" {
					body = `{"sub":"owner","permissions":["document.read"]}`
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
			})
			t.Cleanup(func() { http.DefaultTransport = prev })
			must(db.Model(&orm.AsyncJob{}).Where("id=?", batch.AsyncJobID).Updates(map[string]any{"status": "running", "attempt_count": 1}).Error)
			job := asyncjob.Job{ID: batch.AsyncJobID, AttemptCount: 1, CreateUserID: "owner", PayloadJSON: marshal(paperImportPayload{BatchID: batch.ID})}
			_, err := handlePaperImportJob(t.Context(), job, importErrorReporter{})
			var count int64
			must(db.Model(&orm.PaperLibraryAttachment{}).Where("dataset_id='papers' AND paper_id='a' AND document_id='source' AND is_primary AND detached_at IS NULL").Count(&count).Error)
			if scenario == "local" {
				if err != nil || count != 1 {
					t.Fatalf("attachment %d: %v", count, err)
				}
				if w := acquisitionPost("papers", "a", "owner", input); w.Code != 200 || !strings.Contains(w.Body.String(), batch.ID) || !strings.Contains(w.Body.String(), "succeeded") {
					t.Fatal(w.Code, w.Body.String())
				}
			} else if err == nil || count != 0 {
				t.Fatalf("unsafe publication %d: %v", count, err)
			}
			if scenario == "detached" {
				// The original was detached after submission. The operation must explain why
				// it cannot silently reattach the PDF or offer another futile download.
				var detail struct {
					Operation ImportOperation       `json:"operation"`
					Items     []ImportOperationItem `json:"items"`
				}
				w := libraryRequest(t, "GET", "/imports/"+batch.ID+"?view=operations", "papers", "owner", nil)
				must(json.Unmarshal(w.Body.Bytes(), &detail))
				if w.Code != 200 || len(detail.Items) != 1 || detail.Operation.Summary.Retryable != 0 || detail.Items[0].CanRetry || !strings.Contains(detail.Items[0].ErrorRecovery, "重新关联") {
					t.Errorf("detached operation %d %s", w.Code, w.Body)
				}
				must(db.Model(&orm.AsyncJob{}).Where("id=?", batch.AsyncJobID).Update("status", "failed").Error)
				req := httptest.NewRequest("POST", "/retry", strings.NewReader("{}"))
				req.Header.Set("X-User-Id", "owner")
				retry := httptest.NewRecorder()
				RetryImport(retry, mux.SetURLVars(req, map[string]string{"batch_id": batch.ID}))
				if retry.Code != 409 || !strings.Contains(retry.Body.String(), "PDF_REASSOCIATION_REQUIRED") {
					t.Errorf("retry %d %s", retry.Code, retry.Body)
				}
				w = acquisitionPost("papers", "a", "owner", libraryAcquirePDFRequest{entry.Revision, "new-request"})
				if w.Code != 409 || !strings.Contains(w.Body.String(), "PDF_REASSOCIATION_REQUIRED") {
					t.Errorf("fresh request %d %s", w.Code, w.Body)
				}
				must(db.Model(&orm.AsyncJob{}).Count(&count).Error)
				if count != 1 {
					t.Fatalf("created %d jobs", count)
				}
			}

		})
	}
}

func TestAcquireLibraryPDFRetryRejectsSupersededRequest(t *testing.T) {
	db, entry := seedAcquisition(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	input := libraryAcquirePDFRequest{entry.Revision, "request"}
	if w := acquisitionPost("papers", "a", "owner", input); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var batch orm.PaperImportBatch
	must(db.Where("idempotency_key=?", "request").Take(&batch).Error)
	var item orm.PaperImportItem
	must(db.Where("batch_id=?", batch.ID).Take(&item).Error)
	// A failed PDF lookup may have successfully saved fields. A retry must
	// retain that newer fence, but never accept subsequent unrelated edits.
	must(db.Model(&entry).Update("revision", input.Revision+1).Error)
	must(advanceAcquisitionRevision(&item, input.Revision+1))
	must(db.Model(&item).Updates(map[string]any{"presence_snapshot_json": item.PresenceSnapshotJSON, "status": "failed"}).Error)
	must(db.Model(&batch).Update("status", "failed").Error)
	must(db.Model(&orm.AsyncJob{}).Where("id=?", batch.AsyncJobID).Update("status", "failed").Error)
	retry := func(want int) {
		t.Helper()
		req := httptest.NewRequest("POST", "/retry", strings.NewReader("{}"))
		req.Header.Set("X-User-Id", "owner")
		req = mux.SetURLVars(req, map[string]string{"batch_id": batch.ID})
		w := httptest.NewRecorder()
		RetryImport(w, req)
		if w.Code != want {
			t.Fatalf("expected %d got %d %s", want, w.Code, w.Body.String())
		}
	}
	retry(200)
	var retried orm.PaperImportBatch
	must(db.Where("id=?", batch.ID).Take(&retried).Error)
	if retried.AsyncJobID == batch.AsyncJobID || retried.Status != "pending" {
		t.Fatal("retry did not submit")
	}
	must(db.Model(&item).Update("status", "failed").Error)
	must(db.Model(&retried).Update("status", "failed").Error)
	must(db.Model(&orm.AsyncJob{}).Where("id=?", retried.AsyncJobID).Update("status", "failed").Error)
	must(db.Model(&entry).Update("revision", input.Revision+2).Error)
	retry(409)
	var count int64
	must(db.Model(&orm.AsyncJob{}).Count(&count).Error)
	if count != 2 {
		t.Fatal("stale request submitted", count)
	}
}
