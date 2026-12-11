package doc

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lazymind/core/asyncjob"
	"lazymind/core/common/orm"
	"lazymind/core/readingpolicy"
)

func TestReadingQueueAdvancesAfterSourceDeletion(t *testing.T) {
	installOriginalSourceTransport(t)
	db := newDocumentTestDB(t)
	if err := db.AutoMigrate(&orm.AsyncJob{}); err != nil {
		t.Fatal(err)
	}
	scan := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/authservice/user/owner/identity/internal" {
			return testJSONResponse(http.StatusOK, `{"sub":"owner","role":"admin"}`), nil
		}
		return scan.RoundTrip(r)
	})
	t.Setenv("LAZYMIND_AUTH_SERVICE_URL", "http://auth.test")
	t.Setenv("LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN", "test")
	seedDocumentListDataset(t, db, "ds", "owner")
	ctx, cancel := context.WithCancel(t.Context())

	var parents []string
	for _, id := range []string{"old", "next"} {
		seedDocumentListDoc(t, db, "ds", id, id+".pdf", time.Now(), "owner", nil)
		source := filepath.Join(t.TempDir(), id+".pdf")
		if err := os.WriteFile(source, []byte("%PDF-"+id), 0600); err != nil {
			t.Fatal(err)
		}
		ext := documentExt{StoredPath: source, OriginalFilename: id + ".pdf"}
		if err := db.Model(&orm.Document{}).Where("id=?", id).Update("ext", mustJSON(ext)).Error; err != nil {
			t.Fatal(err)
		}
		hash, err := pdfIRHash(ext)
		if err != nil {
			t.Fatal(err)
		}
		job, err := enqueueReadingPreparation(ctx, db.DB, orm.Document{ID: id, DatasetID: "ds"}, "owner", []string{readingpolicy.PDFParse}, false, hash, 0)
		if err != nil {
			t.Fatal(err)
		}
		parents = append(parents, job.ID)
	}
	runner := asyncjob.Start(ctx, db.DB, asyncjob.Options{JobTypes: []string{ReadingPreparationJob}, Concurrency: 1, PollInterval: 20 * time.Millisecond})
	defer func() {
		cancel()
		<-runner.Done()
	}()

	getJob := func(id string) *orm.AsyncJob {
		t.Helper()
		job, err := asyncjob.Get(ctx, db.DB, id)
		if err != nil {
			t.Fatal(err)
		}
		return job
	}
	waitFor := func(description string, ready func() bool) {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for !ready() {
			if time.Now().After(deadline) {
				old, next := getJob(parents[0]), getJob(parents[1])
				t.Fatalf("%s: old=%s (%s), next=%s (%s)", description, old.Status, old.ErrorMessage, next.Status, next.ErrorMessage)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	waitFor("old parent is waiting on its child", func() bool {
		var count int64
		err := db.Model(&orm.AsyncJob{}).Where("job_type=? AND resource_id=? AND status=?", pdfIRJobType, pdfIRResource("ds", "old"), asyncjob.StatusPending).Count(&count).Error
		if err != nil {
			t.Fatal(err)
		}
		return count == 1
	})
	if got := getJob(parents[1]).Status; got != string(asyncjob.StatusPending) {
		t.Fatalf("next parent before deletion: %s", got)
	}
	// Model the tombstone a prior version or a generic resource delete wrote.
	if err := db.Model(&orm.Document{}).Where("id=?", "old").Update("deleted_at", time.Now()).Error; err != nil {
		t.Fatal(err)
	}
	waitFor("next parent takes the single worker slot", func() bool {
		return getJob(parents[1]).Status == string(asyncjob.StatusRunning)
	})
	if got := getJob(parents[0]); got.Status != string(asyncjob.StatusFailed) || got.ErrorCode != "document_deleted" {
		t.Fatalf("old parent: %+v", got)
	}
	var child orm.AsyncJob
	if err := db.Where("job_type=? AND resource_id=?", pdfIRJobType, pdfIRResource("ds", "old")).Take(&child).Error; err != nil {
		t.Fatal(err)
	}
	if child.Status != string(asyncjob.StatusCanceled) {
		t.Fatalf("old parse child: %+v", child)
	}
}
