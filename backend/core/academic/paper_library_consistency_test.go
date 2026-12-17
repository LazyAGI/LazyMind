package academic

import (
	"encoding/json"
	"testing"

	"lazymind/core/paperlibrary"
)

func TestLibrarySnapshotRestoredAnchor(t *testing.T) {
	db := paperLibraryTestDB(t)
	raw := json.RawMessage(`{"schemaVersion":4,"folders":[],"papers":[{"id":"one","metadata":{"title":"One","authors":[],"identifiers":{}}}],"notes":[{"id":"note","paperId":"one","content":"my notes","source":{"attachmentId":"a","page":11,"color":"yellow","quote":"Total shared memory","rects":[[0.1,0.2,0.6,0.4]]}}],"attachments":[{"id":"a","paperId":"one","name":"one.pdf","kind":"pdf","available":false}]}`)
	if err := paperlibrary.ImportSnapshot(t.Context(), db, "papers", "owner", raw); err != nil {
		t.Fatal(err)
	}
	got := readLibrary(t, "papers")
	if len(got.Data.Notes) != 1 || got.Data.Notes[0].Content != "my notes" {
		t.Fatal(got.Data.Notes)
	}
	if src := got.Data.Notes[0].Source; src == nil || src.Page != 11 || src.AttachmentID != "a" || src.Quote != "Total shared memory" || len(src.Rects) != 1 {
		t.Fatalf("restored note source missing: %+v", src)
	}
}

func TestLibraryStaleDeleteAfterChildWrite(t *testing.T) {
	for _, mode := range []string{"new-note", "merged-note", "merged-attachment"} {
		t.Run(mode, func(t *testing.T) {
			db := paperLibraryTestDB(t)
			before := importDraft(t, "papers", "paper", libraryDraft("one", "One", "10.1234/one")).Data.Papers[0]
			if mode == "new-note" {
				w := libraryRequest(t, "POST", "/library/papers/one/notes", "papers", "owner", map[string]any{"id": "note", "content": "my notes"})
				if w.Code != 200 {
					t.Fatal(w.Code, w.Body.String())
				}
			} else {
				raw := json.RawMessage(`{"schemaVersion":4,"folders":[],"papers":[{"id":"one","metadata":{"title":"One","authors":[],"identifiers":{"doi":"10.1234/one"}}}],"notes":[{"id":"note","paperId":"one","content":"my notes"}],"attachments":[]}`)
				if mode == "merged-attachment" {
					raw = json.RawMessage(`{"schemaVersion":4,"folders":[],"papers":[{"id":"one","metadata":{"title":"One","authors":[],"identifiers":{"doi":"10.1234/one"}}}],"notes":[],"attachments":[{"id":"a","paperId":"one","name":"one.pdf","kind":"pdf","available":false}]}`)
				}
				for range 2 {
					if err := paperlibrary.ImportSnapshot(t.Context(), db, "papers", "owner", raw); err != nil {
						t.Fatal(err)
					}
				}
			}
			after := readLibrary(t, "papers")
			if len(after.Data.Notes)+len(after.Data.Attachments) != 1 || after.Data.Papers[0].Revision != before.Revision+1 {
				t.Fatalf("expected a single import and revision increment: %+v", after.Data.Papers)
			}
			w := libraryRequest(t, "POST", "/library/papers:delete", "papers", "owner", map[string]any{"items": []libraryTarget{{ID: before.ID, Revision: before.Revision}}})
			current := readLibrary(t, "papers")
			if w.Code != 409 || len(current.Data.Papers) != 1 || len(current.Data.Notes)+len(current.Data.Attachments) != 1 {
				t.Fatalf("revision before=%d after=%d delete=%d papers left=%d notes left=%d attachments left=%d", before.Revision, after.Data.Papers[0].Revision, w.Code, len(current.Data.Papers), len(current.Data.Notes), len(current.Data.Attachments))
			}
		})
	}
}

func TestLibraryNoteRevisionAndIdempotentRetry(t *testing.T) {
	paperLibraryTestDB(t)
	before := importDraft(t, "papers", "paper", libraryDraft("one", "One", "10.1234/one")).Data.Papers[0]
	for _, step := range []struct {
		method, path, content string
		delta                 int64
	}{
		{"POST", "", "first", 1}, {"POST", "", "first", 1},
		{"PATCH", "/note", "edited", 2}, {"PATCH", "/note", "edited", 2},
		{"POST", "/note:delete", "", 3},
	} {
		body := map[string]any{"content": step.content}
		if step.path == "" {
			body["id"] = "note"
		}
		if step.content == "" {
			body = map[string]any{}
		}
		w := libraryRequest(t, step.method, "/library/papers/one/notes"+step.path, "papers", "owner", body)
		var changes libraryChanges
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &changes) != nil || len(changes.Data.Papers) != 1 || changes.Data.Papers[0].Revision != before.Revision+step.delta {
			t.Fatalf("step %+v: %d %s", step, w.Code, w.Body.String())
		}
	}
}

func TestLibraryMergedAnchorRevisionAndRollback(t *testing.T) {
	db := paperLibraryTestDB(t)
	before := importDraft(t, "papers", "paper", libraryDraft("one", "One", "10.1234/one")).Data.Papers[0]
	snapshot := func(page int, attachmentPaper string) error {
		graph := map[string]any{
			"papers":      []any{libraryDraft("alias", "Incoming", "10.1234/one"), libraryDraft("other", "Two", "10.1234/two")},
			"attachments": []any{map[string]any{"id": "a", "paperId": attachmentPaper, "kind": "pdf"}},
			"notes":       []any{map[string]any{"id": "n", "paperId": "alias", "content": "note", "source": map[string]any{"attachmentId": "a", "page": page}}},
		}
		return paperlibrary.ImportSnapshot(t.Context(), db, "papers", "owner", marshal(graph))
	}
	if snapshot(11, "other") == nil || snapshot(-1, "alias") == nil {
		t.Fatal("invalid anchor accepted")
	}
	current := readLibrary(t, "papers")
	if len(current.Data.Papers) != 1 || len(current.Data.Attachments) != 0 || current.Data.Papers[0].Revision != before.Revision {
		t.Fatal("failed snapshot changed paper or revision")
	}
	for range 2 {
		if err := snapshot(11, "alias"); err != nil {
			t.Fatal(err)
		}
	}
	current = readLibrary(t, "papers")
	if len(current.Data.Papers) != 2 || len(current.Data.Notes) != 1 || current.Data.Notes[0].PaperID != "one" || current.Data.Notes[0].Source == nil || current.Data.Notes[0].Source.Page != 11 {
		t.Fatal(current.Data.Notes)
	}
	for _, paper := range current.Data.Papers {
		if paper.ID == "one" && paper.Revision != before.Revision+1 {
			t.Fatalf("expected exactly one revision per changed paper after replay: %+v", paper)
		}
	}
}
