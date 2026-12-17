package academic

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"lazymind/core/acl"
	"lazymind/core/common/orm"
)

func TestConfirmPDFReplacementIsScopedAtomicAndReplayable(t *testing.T) {
	db := paperLibraryTestDB(t)
	paper := importDraft(t, "papers", "metadata", libraryDraft("paper", "Curated title", "10.1234/replace")).Data.Papers[0]
	for _, id := range []string{"original", "supplement"} {
		uploadReceipt(t, db, "papers", id, "upload-"+id, paper.ID, id)
		paper = confirmUpload(t, paper, id, "upload-"+id, true).Data.Papers[0]
	}
	if w := libraryRequest(t, "POST", "/library/papers/paper/notes", "papers", "owner", map[string]any{"id": "note", "content": "Keep my note", "source": map[string]any{"attachmentId": "document-original", "page": 3, "quote": "Original passage", "color": "yellow"}}); w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	paper = readLibrary(t, "papers").Data.Papers[0]
	// Explicit replacement must also work for a byte-for-byte duplicate with a new file name.
	uploadReceipt(t, db, "papers", "replacement", "replace", paper.ID, "original")
	request := func(target string, revision int64, confirmed bool, expected int) {
		t.Helper()
		draft := paper
		draft.Metadata.Title = "New file's suggested title"
		item := selectedImportItem{Paper: &draft, DocumentID: "replacement", ReplaceAttachmentID: target, Revision: revision, Confirmed: confirmed}
		w := libraryRequest(t, "POST", "/imports", "papers", "owner", createImportRequest{EntryType: "pdf_upload", TargetDatasetID: "papers", IdempotencyKey: "replace", Items: []selectedImportItem{item}})
		if w.Code != expected {
			t.Fatalf("wanted %d, got %d: %s", expected, w.Code, w.Body.String())
		}
		if expected == http.StatusOK {
			var receipt struct{ Status string }
			if err := json.Unmarshal(w.Body.Bytes(), &receipt); err != nil || receipt.Status != "succeeded" {
				t.Fatalf("confirmation receipt: status=%q err=%v", receipt.Status, err)
			}
		}
	}
	request("document-original", paper.Revision, false, http.StatusUnprocessableEntity)
	request("document-original", paper.Revision-1, true, http.StatusConflict)
	request("foreign-attachment", paper.Revision, true, http.StatusConflict)
	request("document-supplement", paper.Revision, true, http.StatusUnprocessableEntity)
	view := readLibrary(t, "papers")
	if view.PDFAttachmentCount != 2 || view.Data.Papers[0].Revision != paper.Revision {
		t.Fatal("invalid confirmation changed the library")
	}
	request("document-original", paper.Revision, true, http.StatusOK)
	request("document-original", paper.Revision, true, http.StatusOK)
	request("document-supplement", paper.Revision, true, http.StatusUnprocessableEntity)
	view = readLibrary(t, "papers")
	if view.PaperCount != 1 || view.PDFAttachmentCount != 2 || view.Data.Papers[0].Revision != paper.Revision+1 || view.Data.Papers[0].Metadata.Title != "Curated title" || len(view.Data.Notes) != 1 || view.Data.Notes[0].Content != "Keep my note" {
		t.Fatal("replacement modified paper details or replayed twice", view.Data)
	}
	for _, a := range view.Data.Attachments {
		if (a.ContentRef != "replacement" && a.ContentRef != "supplement") || a.IsPrimary != (a.ContentRef == "replacement") {
			t.Fatalf("unexpected active attachment %+v", a)
		}
	}
	var old orm.PaperLibraryAttachment
	if err := db.Where("id = ?", "document-original").Take(&old).Error; err != nil || old.DetachedAt == nil || old.IsPrimary {
		t.Fatal("old attachment still active", err)
	}

	anchor := view.Data.Notes[0].Source
	if anchor == nil || anchor.AttachmentID != old.ID || anchor.Page != 3 || anchor.Quote != "Original passage" {
		t.Fatalf("historical note anchor changed: %+v", anchor)
	}
	var original orm.Document
	if err := db.Where("dataset_id=? AND id=? AND deleted_at IS NULL", old.DatasetID, old.DocumentID).Take(&original).Error; err != nil || original.ID != "original" {
		t.Fatal("historical note no longer points to its original document", err)
	}

	// A revised supplementary PDF must keep its secondary position.
	paper = view.Data.Papers[0]
	uploadReceipt(t, db, "papers", "new-supplement", "revise", paper.ID, "different-bytes")
	revised := selectedImportItem{Paper: &paper, DocumentID: "new-supplement", ReplaceAttachmentID: "document-supplement", Revision: paper.Revision, Confirmed: true}
	w := libraryRequest(t, "POST", "/imports", "papers", "owner", createImportRequest{EntryType: "pdf_upload", TargetDatasetID: "papers", IdempotencyKey: "revise", Items: []selectedImportItem{revised}})
	if w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body.String())
	}
	view = readLibrary(t, "papers")
	if view.PDFAttachmentCount != 2 {
		t.Fatalf("unexpected number of active PDF attachments: %d", view.PDFAttachmentCount)
	}
	for _, a := range view.Data.Attachments {
		if (a.ContentRef != "replacement" && a.ContentRef != "new-supplement") || a.IsPrimary != (a.ContentRef == "replacement") {
			t.Fatalf("secondary replacement changed other attachments: %+v", a)
		}
	}
}

func TestReplacementRetainsSourceBibliographyWithoutFreezingManualOverrides(t *testing.T) {
	for _, source := range []string{"document-state", "verified-import"} {
		t.Run(source, func(t *testing.T) {
			db := paperLibraryTestDB(t)
			paper := importDraft(t, "papers", "metadata", libraryDraft("paper", "Shared title", "10.1234/sources")).Data.Papers[0]
			for _, id := range []string{"old", "secondary"} {
				uploadReceipt(t, db, "papers", id, "upload-"+id, paper.ID, id)
				paper = confirmUpload(t, paper, id, "upload-"+id, true).Data.Papers[0]
			}
			// Imported libraries may have no overrides, or only selected corrections.
			overrides := "{}"
			if source == "verified-import" {
				overrides = `{"venue":"My correction","authors":[]}`
			}
			if err := db.Model(&orm.PaperLibraryEntry{}).Where("id=?", paper.ID).Update("metadata_json", []byte(overrides)).Error; err != nil {
				t.Fatal(err)
			}
			oldMetadata := map[string]any{"title": "Old PDF title", "authors": []string{"First author"}, "abstract": "First version", "citation_count": 42, "venue": "Original venue", "year": 2018}
			if source == "document-state" {
				if err := db.Model(&orm.AcademicDocumentState{}).Where("document_id='old'").Update("metadata_json", marshal(oldMetadata)).Error; err != nil {
					t.Fatal(err)
				}
			} else {
				oldMetadata["paper_id"], oldMetadata["source_provider"] = paper.AcademicWorkID, "upload"
				if err := db.Model(&orm.PaperImportItem{}).Where("id='upload-old'").Update("selected_candidate_json", marshal(map[string]any{"source_provider": "upload", "verified_paper": oldMetadata})).Error; err != nil {
					t.Fatal(err)
				}
			}
			if err := db.Model(&orm.AcademicDocumentState{}).Where("document_id='secondary'").Update("metadata_json", marshal(map[string]any{"title": "Another version", "year": 2024})).Error; err != nil {
				t.Fatal(err)
			}
			paper = readLibrary(t, "papers").Data.Papers[0]
			if paper.Metadata.Title != "Old PDF title" || paper.Metadata.CitationCount == nil || *paper.Metadata.CitationCount != 42 {
				t.Fatal("missing source-specific test baseline", paper.Metadata)
			}
			uploadReceipt(t, db, "papers", "revised", "revise-old", paper.ID, "new-hash")
			item := selectedImportItem{Paper: &paper, DocumentID: "revised", ReplaceAttachmentID: "document-old", Revision: paper.Revision, Confirmed: true}
			w := libraryRequest(t, "POST", "/imports", "papers", "owner", createImportRequest{EntryType: "pdf_upload", TargetDatasetID: "papers", IdempotencyKey: "revise-old", Items: []selectedImportItem{item}})
			if w.Code != http.StatusOK {
				t.Fatal(w.Code, w.Body.String())
			}
			after := readLibrary(t, "papers").Data.Papers[0]
			if !reflect.DeepEqual(paper.Metadata, after.Metadata) {
				t.Fatalf("replacement changed effective metadata: before=%+v after=%+v", paper.Metadata, after.Metadata)
			}
			var entry orm.PaperLibraryEntry
			if err := db.Where("id=?", paper.ID).Take(&entry).Error; err != nil || string(entry.MetadataJSON) != overrides {
				t.Fatal("replacement changed manual overrides", string(entry.MetadataJSON), err)
			}
			w = libraryRequest(t, "PATCH", "/library/papers/paper", "papers", "owner", map[string]any{"revision": after.Revision, "primary_attachment_id": "document-secondary"})
			if w.Code != http.StatusOK {
				t.Fatal(w.Code, w.Body.String())
			}
			if got := readLibrary(t, "papers").Data.Papers[0].Metadata; got.Title != "Another version" || got.Year != 2024 {
				t.Fatal("replacement metadata leaked into another PDF version", got)
			}
		})
	}
}

func TestPDFReplacementRequiresEditAccessBeforeReadingReceipt(t *testing.T) {
	paperLibraryTestDB(t)
	acl.GetStore().AddACL(acl.ResourceTypeDB, "papers", "user", "contributor", acl.PermissionDatasetUpload, "owner", nil)
	// The receipt is intentionally absent. Authorization must run before lookup.
	w := libraryRequest(t, "POST", "/imports", "papers", "contributor", createImportRequest{
		EntryType: "pdf_upload", TargetDatasetID: "papers", IdempotencyKey: "absent",
		Items: []selectedImportItem{{ReplaceAttachmentID: "attachment"}},
	})
	if w.Code != http.StatusForbidden {
		t.Fatalf("replacement access: %d %s", w.Code, w.Body)
	}
}

func TestPDFReplacementPreservesImplicitPrimaryAfterDetachment(t *testing.T) {
	db := paperLibraryTestDB(t)
	paper := importDraft(t, "papers", "metadata", libraryDraft("paper", "Paper", "10.1234/fallback")).Data.Papers[0]
	for _, id := range []string{"original", "missing", "second", "third"} {
		uploadReceipt(t, db, "papers", id, "add-"+id, paper.ID, id)
		paper = confirmUpload(t, paper, id, "add-"+id, true).Data.Papers[0]
		if id != "missing" {
			path := filepath.Join(t.TempDir(), id+".pdf")
			if err := os.WriteFile(path, []byte("PDF"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&orm.Document{}).Where("id=?", id).Update("ext", marshal(map[string]string{"stored_path": path})).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	w := libraryRequest(t, "POST", "/library/papers/paper/attachments/document-original:detach", "papers", "owner", map[string]any{"revision": paper.Revision})
	if w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	paper = readLibrary(t, "papers").Data.Papers[0]
	uploadReceipt(t, db, "papers", "revised", "replace", paper.ID, "new-bytes")
	w = libraryRequest(t, "POST", "/imports", "papers", "owner", createImportRequest{
		EntryType: "pdf_upload", TargetDatasetID: "papers", IdempotencyKey: "replace",
		Items: []selectedImportItem{{DocumentID: "revised", Paper: &paper, Revision: paper.Revision, Confirmed: true, ReplaceAttachmentID: "document-second"}},
	})
	if w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	var primary orm.PaperLibraryAttachment
	if err := db.Where("dataset_id=? AND paper_id=? AND is_primary AND detached_at IS NULL", "papers", paper.ID).Take(&primary).Error; err != nil || primary.DocumentID != "revised" {
		t.Fatalf("replacement did not inherit the implicit primary: %s, %v", primary.DocumentID, err)
	}
}

func TestReplacementDoesNotPromoteAppendixWhenPrimaryMissing(t *testing.T) {
	db := paperLibraryTestDB(t)
	paper := importDraft(t, "papers", "metadata", libraryDraft("paper", "Paper", "10.1234/appendix")).Data.Papers[0]
	for _, id := range []string{"main", "appendix"} {
		uploadReceipt(t, db, "papers", id, "add-"+id, paper.ID, id)
		paper = confirmUpload(t, paper, id, "add-"+id, true).Data.Papers[0]
	}
	path := filepath.Join(t.TempDir(), "appendix.pdf")
	if err := os.WriteFile(path, []byte("PDF"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.Document{}).Where("id=?", "appendix").Update("ext", marshal(map[string]string{"stored_path": path})).Error; err != nil {
		t.Fatal(err)
	}
	uploadReceipt(t, db, "papers", "revised", "replace", paper.ID, "new-bytes")
	w := libraryRequest(t, "POST", "/imports", "papers", "owner", createImportRequest{
		EntryType: "pdf_upload", TargetDatasetID: "papers", IdempotencyKey: "replace",
		Items: []selectedImportItem{{DocumentID: "revised", Paper: &paper, Revision: paper.Revision, Confirmed: true, ReplaceAttachmentID: "document-appendix"}},
	})
	if w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	var primary []orm.PaperLibraryAttachment
	if err := db.Where("dataset_id=? AND paper_id=? AND is_primary AND detached_at IS NULL", "papers", paper.ID).Find(&primary).Error; err != nil || len(primary) != 1 || primary[0].DocumentID != "main" {
		t.Fatalf("unexpected primary: %+v, %v", primary, err)
	}
}
