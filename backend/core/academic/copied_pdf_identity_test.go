package academic

import (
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
	"lazymind/core/state"
	"lazymind/core/store"
)

func TestCopiedPDFPrintedIdentity(t *testing.T) {
	for _, mode := range []string{"printed", "model_only", "wrong_hash", "contradiction", "different_version", "unbound_job", "public_owner", "edited", "sample"} {
		t.Run(mode, func(t *testing.T) {
			db, req := libraryPDFFixture(t)
			t.Setenv("LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN", "local-test")
			t.Setenv("LAZYMIND_CHAT_SERVICE_URL", "https://bibliography.test")
			if err := db.AutoMigrate(&orm.UserSelectedModel{}, &orm.UserModelProviderGroup{}, &orm.UserModelProviderGroupModel{}); err != nil {
				t.Fatal(err)
			}
			seedLibraryPDF(t, db, "misleading", "2311.10418v1.pdf", "source")
			req.Document = "misleading"
			const title = "FlashAttention: Fast and Memory-Efficient Exact Attention with IO-Awareness"
			const id = "2205.14135"
			if mode == "sample" {
				if os.Getenv("FA1_PDF") == "" {
					t.Skip("optional paired public PDF and printed extraction result")
				}
				data, err := os.ReadFile(os.Getenv("FA1_PDF"))
				if err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(doc.UploadRoot(), "misleading.pdf")
				if err = os.WriteFile(path, data, 0600); err != nil {
					t.Fatal(err)
				}
				if err = db.Model(&orm.Document{}).Where("id=?", req.Document).Update("ext", marshal(map[string]any{"stored_path": path, "original_filename": "2311.10418v1.pdf", "file_size": len(data)})).Error; err != nil {
					t.Fatal(err)
				}
			}
			if mode == "public_owner" {
				if _, _, err := findOrCreateWork(t.Context(), db, WorkInput{ArxivID: id, Title: "A public title"}); err != nil {
					t.Fatal(err)
				}
			}
			out := checkedLibraryPDF(t, ImportLibraryPDF, "owner", confirmLibraryPDFRequest(req, checkedLibraryPDF(t, PreviewLibraryPDF, "owner", req, "ready"), "identity"), "imported")
			var job orm.AsyncJob
			if err := db.Where("job_type=?", bibliographyCompletionJob).Take(&job).Error; err != nil {
				t.Fatal(err)
			}
			initial := readLibrary(t, "papers").Data.Papers[0]
			if mode == "unbound_job" {
				job.PayloadJSON = marshal(bibliographyCompletionInput{DatasetID: "papers", PaperID: out.PaperID, DocumentID: out.DocumentID})
			}
			if mode == "edited" {
				if err := db.Model(&orm.PaperLibraryEntry{}).Where("id=?", out.PaperID).Update("revision", 77).Error; err != nil {
					t.Fatal(err)
				}
			}
			response := map[string]any{"kind": "paper", "title": title, "arxiv_id": id, "authors": []string{"Tri Dao"}, "year": 2022, "source_sha256": out.SHA256, "printed_arxiv_stamp": id + "v2"}
			switch mode {
			case "model_only":
				delete(response, "printed_arxiv_stamp")
			case "wrong_hash":
				response["source_sha256"] = "wrong"
			case "contradiction":
				response["arxiv_id"] = "2407.08608"
			case "different_version":
				response["arxiv_id"] = id + "v1"
			case "sample":
				body, err := os.ReadFile(os.Getenv("FA1_EXTRACT"))
				if err != nil {
					t.Fatal(err)
				}
				response = nil
				if err := json.Unmarshal(body, &response); err != nil {
					t.Fatal(err)
				}
			}
			prior := http.DefaultTransport
			http.DefaultTransport = importErrorTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != "/internal/academic/bibliography:extract" {
					return prior.RoundTrip(r)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(marshal(response)))), Header: make(http.Header), Request: r}, nil
			})
			defer func() { http.DefaultTransport = prior }()
			if _, err := runBibliographyCompletion(t.Context(), asyncjob.Job{CreateUserID: "owner", PayloadJSON: job.PayloadJSON}, nil); err != nil {
				t.Fatal(err)
			}
			got := readLibrary(t, "papers").Data
			paper := got.Papers[0]
			var work orm.AcademicWork
			if err := db.Where("id=?", initial.AcademicWorkID).Take(&work).Error; err != nil {
				t.Fatal(err)
			}
			if paper.AcademicWorkID != initial.AcademicWorkID || work.ArxivIDBase != "" || work.DOINormalized != "" {
				t.Fatal("global identifier claimed or switched")
			}
			if mode != "printed" && mode != "public_owner" && mode != "sample" {
				if paper.Metadata.Identifiers.Arxiv != "" || paper.ArxivVersion != "" || got.Attachments[0].SourceVersion != "" {
					t.Fatal("untrusted identity attached", paper)
				}
				return
			}
			if paper.Metadata.Identifiers.Arxiv != id || paper.ArxivVersion != "v2" || got.Attachments[0].SourceVersion != "v2" || work.CanonicalTitle != title {
				t.Fatalf("bibliography: %#v; work: %s", paper, work.CanonicalTitle)
			}
			if mode == "sample" && (!strings.Contains(paper.Metadata.Abstract, "off model") || !strings.Contains(paper.Metadata.Abstract, "IO-aware")) {
				t.Fatalf("broken abstract %s", paper.Metadata.Abstract)
			}
			if mode == "public_owner" {
				var public orm.AcademicWork
				if err := db.Where("arxiv_id_base=?", id).Take(&public).Error; err != nil || public.CanonicalTitle != "A public title" {
					t.Fatal("public metadata altered")
				}
				checkCopiedVersionPresence(t, paper, out.DocumentID, public)
			}
			paper.Metadata.Title = "My private correction"
			w := libraryRequest(t, "PATCH", "/library/papers/"+paper.ID, "papers", "owner", map[string]any{"revision": paper.Revision, "metadata": paper.Metadata})
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body.String())
			}
			changed := readLibrary(t, "papers").Data.Papers[0]
			if changed.Metadata.Identifiers.Arxiv != id || changed.AcademicWorkID != initial.AcademicWorkID || changed.Metadata.Title != paper.Metadata.Title {
				t.Fatal("editing title switched identity", changed)
			}
			if mode == "printed" {
				w := libraryRequest(t, "POST", "/library/papers/"+changed.ID+"/attachments/"+got.Attachments[0].ID+":detach", "papers", "owner", map[string]any{"revision": changed.Revision})
				if w.Code != 200 {
					t.Fatal(w.Code, w.Body)
				}
				detached := readLibrary(t, "papers").Data.Papers[0]
				// Fail during download before any external PDF request.
				t.Setenv("LAZYMIND_UPLOAD_ROOT", t.TempDir())
				if err := os.WriteFile(paperPDFCacheRoot(), nil, 0600); err != nil {
					t.Fatal(err)
				}
				if err := acquisitionEnrichment(t, db, detached); err == nil || !strings.Contains(err.Error(), "academic-pdf-cache") {
					t.Fatalf("expected cache failure during download, got %v", err)
				}
				refreshed := readLibrary(t, "papers").Data.Papers[0]
				if refreshed.Metadata.Abstract != "New abstract" || refreshed.Metadata.Identifiers.Arxiv != id || refreshed.ArxivVersion != "v2" || refreshed.AcademicWorkID != initial.AcademicWorkID || len(refreshed.AttachmentIDs) != 0 {
					t.Fatalf("after enrichment: %+v", refreshed)
				}
				if err := db.Where("id=?", initial.AcademicWorkID).Take(&work).Error; err != nil || work.ArxivIDBase != "" {
					t.Fatal("published private identifier", err)
				}
			}

		})
	}
}

func checkCopiedVersionPresence(t *testing.T, paper paperlibrary.Paper, document string, public orm.AcademicWork) {
	t.Helper()
	db := store.DB()
	prior := store.State()
	shared, err := state.NewSQLiteStore(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	store.Init(db, store.LazyLLMDB(), shared)
	defer func() { store.Init(db, store.LazyLLMDB(), prior); _ = shared.Close() }()
	ref := PaperRef{PaperID: public.ID, Title: paper.Metadata.Title, ArxivID: paper.Metadata.Identifiers.Arxiv, SourceVersion: "v2", SourceProvider: "arxiv", PDFURL: "https://arxiv.org/pdf/2205.14135v2"}
	candidate := FulltextCandidate{URL: ref.PDFURL, SourceProvider: "arxiv", Version: "v2"}
	for _, mismatch := range []struct{ version, title string }{{"v1", ref.Title}, {"v2", "An unrelated title"}} {
		d, _, err := printedCopyPresence(db, "papers", ref.ArxivID, mismatch.version, mismatch.title)
		if err != nil || d.DocumentID != "" {
			t.Fatalf("mismatched copy: %+v %v", d, err)
		}
	}
	token, err := saveImportPreview(t.Context(), "owner", "papers", []PreviewItem{{WorkID: public.ID, Paper: ref, Candidates: []FulltextCandidate{candidate}}}, map[string]PaperRef{public.ID: ref}, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := libraryRequest(t, "POST", "/imports", "papers", "owner", createImportRequest{EntryType: "paper_link", TargetDatasetID: "papers", PreviewToken: token, IdempotencyKey: "link", Items: []selectedImportItem{{WorkID: public.ID, Candidate: candidate}}})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var item orm.PaperImportItem
	if err := db.Where("status='skipped' AND document_id=?", document).Take(&item).Error; err != nil || item.LibraryPaperID != paper.ID {
		t.Fatal("did not reuse pinned PDF", err)
	}
	checkLibraryPDFCounts(t, db, 1)
}
