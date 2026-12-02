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
