package academic

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"lazymind/core/asyncjob"
	"lazymind/core/common/orm"
	"lazymind/core/paperlibrary"
)

func TestBibliographySaveOnlyCommitsWithoutAcquisition(t *testing.T) {
	for _, format := range []string{"bib", "ris", "csv"} {
		t.Run(format, func(t *testing.T) {
			db := paperLibraryTestDB(t)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			input := createImportRequest{EntryType: "bibliography", Format: format, TargetDatasetID: "papers", BibliographyMode: bibliographySaveOnly, IdempotencyKey: "local",
				Items: []selectedImportItem{{Paper: libraryDraft("first", "Imported title", "10.1234/bib")}, {Paper: libraryDraft("second", "No DOI", "")}}}
			input.Items[0].Paper.Metadata.Authors = nil
			if format == "bib" {
				input.Items[0].CitationKey = "LocalKey"
				input.Items[0].BibTeX = paperlibrary.BibTeXFields{"type": "article", "pages": "10--12"}
			}
			submit := func(want int) {
				t.Helper()
				w := libraryRequest(t, "POST", "/imports", "papers", "owner", input)
				if w.Code != want {
					t.Fatalf("expected %d got %d %s", want, w.Code, w.Body.String())
				}
				if want == 200 && format == "bib" && (!strings.Contains(w.Body.String(), "LocalKey") || !strings.Contains(w.Body.String(), "10--12")) {
					t.Fatalf("lost bibliography fields %s", w.Body.String())
				}
			}
			submit(200)
			submit(200)
			var batches []orm.PaperImportBatch
			must(db.Find(&batches).Error)
			if len(batches) != 1 {
				t.Fatal("duplicate batch", len(batches))
			}
			b := batches[0]
			if b.Status != "succeeded" || b.AsyncJobID != "" || b.CompletedItems != 2 || b.TotalItems != 2 || !isSaveOnlyBibliography(b) || isMetadataEnrichmentBatch(b) {
				t.Fatalf("batch %+v", b)
			}
			var items []orm.PaperImportItem
			must(db.Where("batch_id=?", b.ID).Find(&items).Error)
			if len(items) != 2 {
				t.Fatal(len(items))
			}
			for _, item := range items {
				if item.Status != "succeeded" || item.Stage != "done" || item.ResultKind != "metadata_only" || item.DocumentID != "" {
					t.Fatalf("item %+v", item)
				}
			}
			// The same request key cannot be used to opt back into remote work.
			input.BibliographyMode = ""
			submit(422)
			input.BibliographyMode = bibliographySaveOnly
			for _, handler := range []http.HandlerFunc{RetryImport, CancelImport} {
				r := httptest.NewRequest("POST", "/", strings.NewReader("{}"))
				r.Header.Set("X-User-Id", "owner")
				r = mux.SetURLVars(r, map[string]string{"batch_id": b.ID})
				w := httptest.NewRecorder()
				handler(w, r)
				if w.Code != 409 {
					t.Fatalf("completed receipt mutated: %d %s", w.Code, w.Body.String())
				}
			}
			result, err := handlePaperImportJob(t.Context(), asyncjob.Job{PayloadJSON: marshal(paperImportPayload{BatchID: b.ID})}, nil)
			if err == nil || !result.Permanent || result.ErrorCode != "bibliography_save_only" {
				t.Fatalf("unexpected worker outcome %+v %v", result, err)
			}
			var saved orm.PaperImportBatch
			must(db.Take(&saved, "id=?", b.ID).Error)
			if saved.Status != "succeeded" || saved.AsyncJobID != "" {
				t.Fatalf("receipt changed %+v", saved)
			}
			for _, model := range []any{&orm.AsyncJob{}, &orm.Document{}, &orm.PaperLibraryAttachment{}} {
				var n int64
				must(db.Model(model).Count(&n).Error)
				if n != 0 {
					t.Fatalf("unexpected %T rows %d", model, n)
				}
			}
			got := readLibrary(t, "papers").Data.Papers
			if len(got) != 2 {
				t.Fatal("missing records")
			}
			for _, p := range got {
				if p.ID == "first" && (p.Metadata.Title != "Imported title" || len(p.Metadata.Authors) > 0) {
					t.Fatalf("metadata changed %+v", p.Metadata)
				}
			}
		})
	}
}

func TestBibliographySaveOnlyProtectsEditsAndAllowsExplicitEnrichment(t *testing.T) {
	db := paperLibraryTestDB(t)
	input := createImportRequest{EntryType: "bibliography", Format: "ris", TargetDatasetID: "papers", BibliographyMode: bibliographySaveOnly, IdempotencyKey: "local", Items: []selectedImportItem{{Paper: libraryDraft("first", "Imported title", "10.1234/bib")}}}
	submit := func(want int) {
		t.Helper()
		w := libraryRequest(t, "POST", "/imports", "papers", "owner", input)
		if w.Code != want {
			t.Fatalf("expected %d got %d %s", want, w.Code, w.Body.String())
		}
	}
	submit(200)
	first := readLibrary(t, "papers").Data.Papers[0]
	first.Metadata.Title = "Manual title"
	if w := libraryRequest(t, "PATCH", "/library/papers/first", "papers", "owner", map[string]any{"revision": first.Revision, "metadata": first.Metadata}); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	submit(200)
	input.IdempotencyKey = "duplicate"
	submit(200)
	var duplicate orm.PaperImportBatch
	if err := db.Take(&duplicate, "idempotency_key=?", "duplicate").Error; err != nil || duplicate.SkippedItems != 1 || duplicate.AsyncJobID != "" {
		t.Fatalf("duplicate %+v %v", duplicate, err)
	}
	// A deliberate new automatic request can enrich an existing paper with
	// no PDF. Old clients continue to use exactly the original request hash.
	input.BibliographyMode = ""
	input.IdempotencyKey = "automatic"
	submit(200)
	submit(200)
	var auto orm.PaperImportBatch
	if err := db.Take(&auto, "idempotency_key=?", "automatic").Error; err != nil || auto.Status != "pending" || auto.AsyncJobID == "" || !isMetadataEnrichmentBatch(auto) {
		t.Fatalf("auto %+v %v", auto, err)
	}
	var policy struct {
		Hash string `json:"request_hash"`
	}
	legacyHash := sourceHash([]string{string(marshal(struct {
		Items                      []selectedImportItem
		Folders                    []paperlibrary.Folder
		FolderID, Format, FileName string
	}{input.Items, input.Folders, input.FolderID, input.Format, input.FileName}))})
	if json.Unmarshal(auto.PolicySnapshotJSON, &policy) != nil || policy.Hash != legacyHash {
		t.Fatalf("legacy request hash changed: %s", auto.PolicySnapshotJSON)
	}
	input.BibliographyMode = bibliographySaveOnly
	submit(422)
	var jobs int64
	if err := db.Model(&orm.AsyncJob{}).Count(&jobs).Error; err != nil || jobs != 1 {
		t.Fatalf("jobs=%d err=%v", jobs, err)
	}
	if got := readLibrary(t, "papers").Data.Papers; len(got) != 1 || got[0].Metadata.Title != "Manual title" {
		t.Fatalf("manual edit lost %+v", got)
	}
}

func TestBibliographySaveOnlyRejectsAmbiguousModesAndOtherEntrypoints(t *testing.T) {
	db := paperLibraryTestDB(t)
	for _, tc := range []struct {
		kind   string
		mode   any
		source bool
	}{
		{"bibliography", nil, false}, {"bibliography", "auto", false}, {"bibliography", "save_only ", false}, {"bibliography", false, false}, {"bibliography", "save_only", true},
		{"conversation_sources", "save_only", false}, {"paper_link", "save_only", false}, {"pdf_upload", "save_only", false}, {"reference", "save_only", false},
	} {
		req := map[string]any{"entry_type": tc.kind, "bibliography_mode": tc.mode, "target_dataset_id": "papers", "format": "bib", "idempotency_key": "invalid", "items": []selectedImportItem{{Paper: libraryDraft("first", "A title", "10.1234/x")}}}
		if tc.source {
			req["source_context"] = map[string]any{}
		}
		if w := libraryRequest(t, "POST", "/imports", "papers", "owner", req); w.Code != 400 {
			t.Fatalf("%+v accepted %d %s", tc, w.Code, w.Body.String())
		}
	}
	for _, model := range []any{&orm.PaperImportBatch{}, &orm.PaperLibraryEntry{}, &orm.AsyncJob{}} {
		var count int64
		if err := db.Model(model).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("unexpected %T rows %d %v", model, count, err)
		}
	}
}
