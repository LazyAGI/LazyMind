package academic

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lazymind/core/asyncjob"
	"lazymind/core/common/orm"
	"lazymind/core/doc"
	"lazymind/core/paperlibrary"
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

func TestBibliographyStatusTracksLiveAttachmentsInTheRequestedLibrary(t *testing.T) {
	db := paperLibraryTestDB(t)
	paper := libraryDraft("same-paper-id", "A PDF pending completion", "")
	uploadReceipt(t, db, "papers", "local-pdf", "local-upload", paper.ID, "hash")
	confirmUpload(t, *paper, "local-pdf", "local-upload", true)

	if err := enqueueBibliographyCompletion(t.Context(), db, "other", paper.ID, "other-pdf", "owner", "owner"); err != nil {
		t.Fatal(err)
	}
	if err := enqueueBibliographyCompletion(t.Context(), db, "papers", paper.ID, "removed-pdf", "owner", "owner"); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.AsyncJob{}).Where("job_type=? AND idempotency_key<>?", bibliographyCompletionJob, "bibliography:papers:same-paper-id:local-pdf").
		Updates(map[string]any{"status": "failed", "error_message": "failure from another source"}).Error; err != nil {
		t.Fatal(err)
	}
	assertStatus := func(want string) {
		t.Helper()
		w := libraryRequest(t, http.MethodGet, "/library/"+paper.ID+"/bibliography", "papers", "owner", nil)
		var response struct {
			Data map[string]string `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != http.StatusOK || response.Data["status"] != want || response.Data["error"] != "" {
			t.Fatalf("bibliography state: HTTP %d %s (want %s)", w.Code, w.Body, want)
		}
	}
	assertStatus("pending")
	if err := db.Model(&orm.AsyncJob{}).Where("job_type=? AND idempotency_key=?", bibliographyCompletionJob, "bibliography:papers:same-paper-id:local-pdf").
		Update("status", "succeeded").Error; err != nil {
		t.Fatal(err)
	}
	assertStatus("incomplete")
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

func TestBibliographyCompletesFromSavedPdfAndRespectsConcurrentAuthorEdit(t *testing.T) {
	for _, mode := range []string{"filename", "concurrent author edit", "stored platform author", "concurrent primary switch"} {
		t.Run(mode, func(t *testing.T) {
			editAuthors := mode == "concurrent author edit"
			db := paperLibraryTestDB(t)
			if err := db.AutoMigrate(&orm.UploadedFile{}, &orm.UserSelectedModel{}, &orm.UserModelProviderGroup{}, &orm.UserModelProviderGroupModel{}); err != nil {
				t.Fatal(err)
			}
			t.Setenv("LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN", "fixture-token")
			t.Setenv("LAZYMIND_CHAT_SERVICE_URL", "https://bibliography.test")
			t.Setenv("LAZYMIND_UPLOAD_ROOT", t.TempDir())
			const filename = "可回溯的缓存调度方法_王五_CNKI.pdf"
			const original = "%PDF-1.7 fixture\n%%EOF"
			path := filepath.Join(doc.UploadRoot(), filename)
			if err := os.WriteFile(path, []byte(original), 0600); err != nil {
				t.Fatal(err)
			}
			draft := libraryDraft("paper", strings.TrimSuffix(filename, ".pdf"), "")
			draft.Metadata = paperlibrary.Metadata{}
			if err := json.Unmarshal([]byte(`{"title":"可回溯的缓存调度方法_王五_CNKI","authors":[],"titleSource":"filename","authorsSource":"missing"}`), &draft.Metadata); err != nil {
				t.Fatal(err)
			}
			if mode == "stored platform author" {
				draft.Metadata.Title = "可回溯的缓存调度方法"
				draft.Metadata.TitleSource = paperlibrary.MetadataSourcePDF
				draft.Metadata.Authors = []string{"CNKI"}
				draft.Metadata.AuthorsSource = paperlibrary.MetadataSourcePDF
			}
			uploadReceipt(t, db, "papers", "pdf", "upload", draft.ID, "hash")
			if err := db.Create(&orm.UploadedFile{UploadFileID: "original", DatasetID: "papers", DocumentID: "pdf", Status: doc.UploadedFileStateBound,
				Ext: marshal(map[string]string{"stored_path": path, "original_filename": filename}), BaseModel: orm.BaseModel{CreateUserID: "owner"}}).Error; err != nil {
				t.Fatal(err)
			}
			confirmed := confirmUpload(t, *draft, "pdf", "upload", true).Data.Papers[0]
			if mode == "concurrent primary switch" {
				uploadReceipt(t, db, "papers", "new-primary", "new-upload", draft.ID, "new-hash")
				confirmed = confirmUpload(t, confirmed, "new-primary", "new-upload", true).Data.Papers[0]
			}
			switched := false
			previous := http.DefaultTransport
			http.DefaultTransport = importErrorTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != "bibliography.test" || r.URL.Path != "/internal/academic/bibliography:extract" {
					t.Errorf("unexpected metadata lookup: %s", r.URL)
				}
				var input map[string]any
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input["pdf_base64"] != base64.StdEncoding.EncodeToString([]byte(original)) {
					t.Errorf("recognizer did not receive the saved PDF: %v", err)
				}
				if editAuthors {
					edit := draft.Metadata
					edit.Authors = []string{"用户校订"}
					w := libraryRequest(t, "PATCH", "/library/papers/paper", "papers", "owner", map[string]any{"revision": confirmed.Revision, "metadata": edit})
					if w.Code != http.StatusOK {
						t.Errorf("concurrent edit failed: %d %s", w.Code, w.Body)
					}
				}
				if mode == "concurrent primary switch" {
					w := libraryRequest(t, "PATCH", "/library/papers/paper", "papers", "owner", map[string]any{"revision": confirmed.Revision, "primary_attachment_id": "document-new-primary"})
					if w.Code != http.StatusOK {
						t.Errorf("concurrent switch failed: %d %s", w.Code, w.Body)
					}
					switched = w.Code == http.StatusOK
				}
				payload := `{"kind":"paper","title":"可回溯的缓存调度方法","authors":["张三","李四"]}`
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload)), Header: make(http.Header), Request: r}, nil
			})
			t.Cleanup(func() { http.DefaultTransport = previous })
			job := asyncjob.Job{CreateUserID: "owner", PayloadJSON: marshal(bibliographyCompletionInput{DatasetID: "papers", PaperID: draft.ID, DocumentID: "pdf"})}
			if _, err := runBibliographyCompletion(t.Context(), job, nil); err != nil {
				t.Fatal(err)
			}
			got := readLibrary(t, "papers").Data.Papers[0].Metadata
			if mode == "concurrent primary switch" {
				if !switched {
					t.Fatal("expected to switch primary while extracting the previous PDF")
				}
				if got.Title != draft.Metadata.Title || len(got.Authors) != 0 {
					t.Fatalf("old PDF overwrote new primary: %+v", got)
				}
				return
			}
			wantAuthors, wantSource := "张三,李四", "pdf"
			if editAuthors {
				wantAuthors, wantSource = "用户校订", "manual"
			}
			if got.Title != "可回溯的缓存调度方法" || strings.Join(got.Authors, ",") != wantAuthors {
				t.Fatalf("unexpected bibliography after completion: %+v", got)
			}
			var fields map[string]any
			_ = json.Unmarshal(marshal(got), &fields)
			if fields["titleSource"] != "pdf" || fields["authorsSource"] != wantSource {
				t.Fatalf("incorrect metadata sources: %v", fields)
			}
		})
	}
}

func TestBibliographyFollowsPrimaryPDFOnly(t *testing.T) {
	db := paperLibraryTestDB(t)
	paper := *libraryDraft("paper", "Attention Is All You Need", "")
	for _, id := range []string{"original", "supplement", "copy"} {
		hash := id
		if id == "copy" {
			hash = "original"
		}
		uploadReceipt(t, db, "papers", id, "upload-"+id, paper.ID, hash)
		paper = confirmUpload(t, paper, id, "upload-"+id, true).Data.Papers[0]
	}
	var jobs []orm.AsyncJob
	if err := db.Where("job_type=?", bibliographyCompletionJob).Find(&jobs).Error; err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].IdempotencyKey != bibliographyJobKey("papers", paper.ID, "original") {
		t.Errorf("only the primary should be queued, got %d jobs", len(jobs))
	}
	// Simulate a job from before an attachment switch or a server upgrade.
	if err := enqueueBibliographyCompletion(t.Context(), db, "papers", paper.ID, "supplement", "owner", "owner"); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.AsyncJob{}).Where("idempotency_key=?", bibliographyJobKey("papers", paper.ID, "supplement")).Updates(map[string]any{"status": "failed", "error_message": "obsolete error"}).Error; err != nil {
		t.Fatal(err)
	}
	w := libraryRequest(t, http.MethodGet, "/library/"+paper.ID+"/bibliography", "papers", "owner", nil)
	var response struct {
		Data map[string]string `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != http.StatusOK || response.Data["status"] != "pending" {
		t.Fatalf("wrong job displayed: %d %s", w.Code, w.Body)
	}
	job := asyncjob.Job{CreateUserID: "owner", PayloadJSON: marshal(bibliographyCompletionInput{DatasetID: "papers", PaperID: paper.ID, DocumentID: "supplement"})}
	if _, err := runBibliographyCompletion(t.Context(), job, nil); err != nil {
		t.Fatalf("stale job should be skipped before extraction: %v", err)
	}
}
