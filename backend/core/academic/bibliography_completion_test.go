package academic

import (
	"lazymind/core/common/orm"
	"testing"
)

func TestPdfConfirmationQueuesIndependentBibliographyCompletionOnce(t *testing.T) {
	db := paperLibraryTestDB(t)
	paper := libraryDraft("paper", "Confirmed title", "")
	paper.Metadata.Year = 0
	paper.Metadata.Venue = ""
	paper.Metadata.Abstract = ""
	uploadReceipt(t, db, "papers", "pdf", "upload", "paper", "hash")
	confirmUpload(t, *paper, "pdf", "upload", true)
	confirmUpload(t, *paper, "pdf", "upload", true)
	var jobs []orm.AsyncJob
	if err := db.Where("job_type=?", bibliographyCompletionJob).Find(&jobs).Error; err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].ResourceID != "paper" || jobs[0].Status != "pending" {
		t.Fatalf("bibliography tasks: %+v", jobs)
	}
	var parsing int64
	if err := db.Model(&orm.Task{}).Count(&parsing).Error; err != nil {
		t.Fatal(err)
	}
	if parsing != 0 {
		t.Fatal("bibliography submission started a parse task")
	}
}

func TestPdfConfirmationSurvivesBibliographyQueueFailure(t *testing.T) {
	db := paperLibraryTestDB(t)
	paper := libraryDraft("paper", "Confirmed title", "")
	uploadReceipt(t, db, "papers", "pdf", "upload", "paper", "hash")
	if err := db.Migrator().DropTable(&orm.AsyncJob{}); err != nil {
		t.Fatal(err)
	}
	confirmUpload(t, *paper, "pdf", "upload", true)
	var attachment orm.PaperLibraryAttachment
	if err := db.Where("dataset_id=? AND paper_id=? AND document_id=? AND detached_at IS NULL", "papers", "paper", "pdf").Take(&attachment).Error; err != nil {
		t.Fatalf("confirmed PDF was rolled back after queue failure: %v", err)
	}
}
