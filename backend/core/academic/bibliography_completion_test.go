package academic

import (
	"lazymind/core/common/orm"
	"strings"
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

func TestPdfConfirmationRestoresLocalFolderPaths(t *testing.T) {
	db := paperLibraryTestDB(t)
	base := orm.PaperLibraryFolder{DatasetID: "papers", ID: "destination", Name: "Destination", NameKey: "destination", Revision: 1}
	if err := db.Create(&base).Error; err != nil {
		t.Fatal(err)
	}
	leafIDs := map[string]string{}
	for _, branch := range []string{"a", "b"} {
		key, doc := "upload-"+branch, "pdf-"+branch
		draft := libraryDraft("paper-"+branch, "Paper "+branch, "")
		draft.FolderID = &base.ID
		uploadReceipt(t, db, "papers", doc, key, draft.ID, "hash-"+branch)
		if err := db.Model(&orm.PaperImportBatch{}).Where("id=?", key).Update("source_context_json", marshal(map[string]any{
			"folder_path": []string{"root", branch, "same"},
		})).Error; err != nil {
			t.Fatal(err)
		}
		for range 2 {
			out := confirmUpload(t, *draft, doc, key, true)
			if len(out.Data.Papers) != 1 || out.Data.Papers[0].FolderID == nil {
				t.Fatalf("missing placed paper: %+v", out.Data.Papers)
			}
			id := *out.Data.Papers[0].FolderID
			names := []string{}
			for cursor := id; cursor != ""; {
				var folder orm.PaperLibraryFolder
				if err := db.Where("dataset_id='papers' AND id=?", cursor).Take(&folder).Error; err != nil {
					t.Fatal(err)
				}
				names = append(names, folder.Name)
				cursor = folder.ParentID
			}
			if strings.Join(names, "/") != "same/"+branch+"/root/Destination" {
				t.Fatalf("incorrect folder path %v", names)
			}
			if previous := leafIDs[branch]; previous != "" && previous != id {
				t.Fatal("replay changed the folder")
			}
			leafIDs[branch] = id
		}
	}
	if leafIDs["a"] == leafIDs["b"] {
		t.Fatal("same-named folders under different parents were merged")
	}
}
