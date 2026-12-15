package academic

import (
	"context"
	"encoding/json"
	"gorm.io/gorm"
	"slices"
	"testing"
	"time"

	"lazymind/core/paperlibrary"
)

const filingSnapshot = `{
"folders":[{"id":"a","name":"A"},{"id":"b","name":"B"},{"id":"c","name":"C"}],
"papers":[
{"id":"one","folderId":"a","collectionIds":["a","b"],"metadata":{"title":"One","authors":[],"identifiers":{}},"opaque":9007199254740993},
{"id":"two","folderId":"a","metadata":{"title":"Two","authors":[],"identifiers":{}}},
{"id":"three","metadata":{"title":"Three","authors":[],"identifiers":{}}}
],"notes":[],"attachments":[]}`

type filingPaper struct {
	ID            string
	FolderID      string
	Revision      int64
	CollectionIDs []string
	Opaque        int64
}

func filingResponse(t *testing.T, raw []byte) map[string]filingPaper {
	t.Helper()
	var out struct {
		Data struct{ Papers []filingPaper }
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	papers := map[string]filingPaper{}
	for _, p := range out.Data.Papers {
		papers[p.ID] = p
	}
	return papers
}

func TestScopedLibraryFiling(t *testing.T) {
	db := paperLibraryTestDB(t)
	if err := paperlibrary.ImportSnapshot(t.Context(), db, "papers", "owner", json.RawMessage(filingSnapshot)); err != nil {
		t.Fatal(err)
	}
	move := func(source any, target string, status int, items ...libraryTarget) map[string]filingPaper {
		t.Helper()
		w := libraryRequest(t, "POST", "/library/papers:move", "papers", "owner", map[string]any{"items": items, "source_folder_id": source, "folder_id": target})
		if w.Code != status {
			t.Fatalf("expected %d got %d %s", status, w.Code, w.Body)
		}
		return filingResponse(t, w.Body.Bytes())
	}
	check := func(p filingPaper, revision int64, primary string, ids ...string) {
		t.Helper()
		if p.Revision != revision || p.FolderID != primary || !slices.Equal(p.CollectionIDs, ids) || p.ID == "one" && p.Opaque != 9007199254740993 {
			t.Fatalf("unexpected filing: %+v", p)
		}
	}
	one, two, three := libraryTarget{"one", 1}, libraryTarget{"two", 1}, libraryTarget{"three", 1}
	move(nil, "c", 400, one)
	move("", "", 400, one)
	move("b", "c", 409, one, two)
	move("unknown", "c", 409, one)
	move("b", "missing", 404, one)
	check(move("b", "b", 200, one)["one"], 1, "a", "a", "b")
	check(move("", "b", 200, one)["one"], 1, "a", "a", "b")
	check(move("b", "c", 200, one)["one"], 2, "a", "a", "c")
	move("a", "b", 409, one, two)
	one.Revision++
	batch := move("a", "b", 200, one, two)
	check(batch["one"], 3, "b", "b", "c")
	check(batch["two"], 2, "b", "b")
	check(move("", "c", 200, three)["three"], 2, "c", "c")
	one.Revision++
	check(move("b", "", 200, one)["one"], 4, "c", "c")
	one.Revision++
	check(move("", "a", 200, one)["one"], 5, "c", "c", "a")
	one.Revision++
	check(move("a", "", 200, one)["one"], 6, "c", "c")
	one.Revision++
	check(move("c", "", 200, one)["one"], 7, "")
	if err := paperlibrary.ImportSnapshot(t.Context(), db, "papers", "owner", json.RawMessage(filingSnapshot)); err != nil {
		t.Fatal(err)
	}
	view, _ := json.Marshal(readLibrary(t, "papers"))
	check(filingResponse(t, view)["one"], 7, "")
}

func TestDeletingSecondaryFolderReturnsUpdatedPaper(t *testing.T) {
	db := paperLibraryTestDB(t)
	if err := paperlibrary.ImportSnapshot(t.Context(), db, "papers", "owner", json.RawMessage(filingSnapshot)); err != nil {
		t.Fatal(err)
	}
	w := libraryRequest(t, "POST", "/library/folders/b:delete", "papers", "owner", map[string]any{"revision": 1})
	papers := filingResponse(t, w.Body.Bytes())
	p := papers["one"]
	if w.Code != 200 || len(papers) != 1 || p.Revision != 2 || p.FolderID != "a" || !slices.Equal(p.CollectionIDs, []string{"a"}) {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestScopedFilingKeepsLegacyCollectionsSeparate(t *testing.T) {
	db := paperLibraryTestDB(t)
	raw := json.RawMessage(`{"folders":[{"id":"a","name":"A"}],"collections":[{"id":"legacy","name":"Legacy"}],"papers":[{"id":"one","folderId":"a","collectionIds":["legacy"],"metadata":{"title":"One","authors":[],"identifiers":{}}}],"notes":[],"attachments":[]}`)
	if err := paperlibrary.ImportSnapshot(t.Context(), db, "papers", "owner", raw); err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"items": []libraryTarget{{"one", 1}}, "source_folder_id": "a"}
	w := libraryRequest(t, "POST", "/library/papers:move", "papers", "owner", body)
	if w.Code != 400 {
		t.Fatal(w.Body.String())
	}
	body["folder_id"] = ""
	w = libraryRequest(t, "POST", "/library/papers:move", "papers", "owner", body)
	p := filingResponse(t, w.Body.Bytes())["one"]
	if w.Code != 200 || p.Revision != 2 || p.FolderID != "" || !slices.Equal(p.CollectionIDs, []string{"legacy"}) {
		t.Fatal(w.Body.String())
	}
}

func TestDeletingSubtreePromotesSupplementaryMembershipsOnce(t *testing.T) {
	db := paperLibraryTestDB(t)
	raw := json.RawMessage(`{"folders":[{"id":"p","name":"Parent"},{"id":"b","name":"B","parentId":"p"},{"id":"leaf","name":"Leaf","parentId":"b"},{"id":"x","name":"Outside"}],
	"papers":[
	{"id":"one","folderId":"x","collectionIds":["x","b","leaf"],"metadata":{"title":"One","authors":[],"identifiers":{}}},
	{"id":"two","folderId":"x","collectionIds":["x","p","leaf"],"metadata":{"title":"Two","authors":[],"identifiers":{}}},
	{"id":"three","folderId":"x","collectionIds":["x"],"metadata":{"title":"Three","authors":[],"identifiers":{}}}
	],"notes":[],"attachments":[]}`)
	if err := paperlibrary.ImportSnapshot(t.Context(), db, "papers", "owner", raw); err != nil {
		t.Fatal(err)
	}
	w := libraryRequest(t, "POST", "/library/folders/b:delete", "papers", "owner", map[string]any{"revision": 1})
	papers := filingResponse(t, w.Body.Bytes())
	if w.Code != 200 || len(papers) != 2 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, id := range []string{"one", "two"} {
		p := papers[id]
		if p.Revision != 2 || p.FolderID != "x" || !slices.Equal(p.CollectionIDs, []string{"x", "p"}) {
			t.Fatalf("lost sibling or duplicated parent: %+v", p)
		}
	}
}

func TestLibrarySnapshotSurvivesConcurrentFolderDeletion(t *testing.T) {
	db := paperLibraryTestDB(t)
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	pool.SetMaxOpenConns(2)
	if err = db.Exec("PRAGMA journal_mode=WAL").Error; err != nil {
		t.Fatal(err)
	}
	if err = paperlibrary.ImportSnapshot(t.Context(), db, "papers", "owner", json.RawMessage(filingSnapshot)); err != nil {
		t.Fatal(err)
	}
	// Force the write between the two SELECTs. WAL permits a second connection
	// to commit while the first continues reading its original snapshot.
	interleaved := false
	if err = db.Callback().Query().After("gorm:query").Register("test:interleave_folder_delete", func(q *gorm.DB) {
		if interleaved || q.Statement.Table != "paper_library_entries" {
			return
		}
		interleaved = true
		q.AddError(db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("UPDATE paper_library_entries SET folder_id='',revision=revision+1 WHERE dataset_id='papers' AND folder_id='a'").Error; err != nil {
				return err
			}
			if err := paperlibrary.RemoveFolderExtras(t.Context(), tx, "papers", []string{"a"}, ""); err != nil {
				return err
			}
			return tx.Exec("DELETE FROM paper_library_folders WHERE dataset_id='papers' AND id='a'").Error
		}))
	}); err != nil {
		t.Fatal(err)
	}
	before, err := paperlibrary.Load(t.Context(), db, "papers", "owner", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if !interleaved || len(before.Data.Folders) != 3 || before.Data.Papers[0].Revision != 1 {
		t.Fatalf("mixed revisions: folders=%d, papers=%+v", len(before.Data.Folders), before.Data.Papers)
	}
	after, err := paperlibrary.Load(t.Context(), db, "papers", "owner", nil, true)
	if err != nil || len(after.Data.Folders) != 2 || after.PaperCount != 3 {
		t.Fatal(err, after)
	}
}

func TestLibrarySnapshotReusesCallerTransaction(t *testing.T) {
	db := paperLibraryTestDB(t)
	if err := paperlibrary.ImportSnapshot(t.Context(), db, "papers", "owner", json.RawMessage(filingSnapshot)); err != nil {
		t.Fatal(err)
	}
	tx := db.Begin()
	defer tx.Rollback()
	if err := tx.Exec("UPDATE paper_library_folders SET name='Pending' WHERE dataset_id='papers' AND id='a'").Error; err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	view, err := paperlibrary.Load(ctx, tx, "papers", "owner", nil, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, folder := range view.Data.Folders {
		if folder.ID == "a" && folder.Name == "Pending" {
			return
		}
	}
	t.Fatal("caller transaction was not visible")
}
