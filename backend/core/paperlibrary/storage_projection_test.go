package paperlibrary

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"lazymind/core/common/orm"
)

func TestSnapshotIDSetEquivalence(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	db := legacyTestDB(t)
	ids := []string{"a", "1", "01", "1.2", "中文", "quote'\"", "?()", "paper\\path", "<tag>", "000009", "x') OR 1=1 --", "🙂"}
	for i := range 520 {
		ids = append(ids, fmt.Sprintf("paper-%03d", i))
	}
	// Compare both bindings against the same corpus, with duplicates, a
	// look-alike and a nonmember. Numeric strings must not become numbers.
	corpus := append(append([]string(nil), ids...), "other", "001")
	payload, err := json.Marshal(corpus)
	if err != nil {
		t.Fatal(err)
	}
	read := func(keys any) []string {
		var got []string
		if err := db.Raw("SELECT value FROM json_each(?) WHERE value IN ? ORDER BY key", string(payload), keys).Scan(&got).Error; err != nil {
			t.Fatal(err)
		}
		return got
	}
	ids = append(ids, ids[0])
	if !reflect.DeepEqual(read(ids), read(orm.StringIDSet(db, ids))) {
		t.Fatal("packed membership changed")
	}
	for _, bad := range []string{"a\x00b", "\xff"} {
		ids[0] = bad
		if !reflect.DeepEqual(orm.StringIDSet(db, ids), ids) {
			t.Fatal("unsafe key was re-encoded")
		}
	}
}

func TestLargeSnapshotMatchesSubset(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	db := legacyTestDB(t)
	seedScaleLibrary(t, db, 515)
	opt := LoadOptions{IncludeFolders: true, OmitArchive: true}
	load := func(ids []string) View {
		v, err := LoadWithOptions(t.Context(), db, "scale", "reader", ids, opt)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	all := load(nil)
	if len(all.Data.Papers) != 515 || len(all.Data.Notes) != 515 || len(all.Data.Attachments) != 515 {
		t.Fatal("incomplete library")
	}
	ids := make([]string, 0, 512)
	for i := range 512 {
		ids = append(ids, all.Data.Papers[i+2].ID)
	}
	selected := load(ids)
	if selected.PaperCount != 512 || selected.PDFAttachmentCount != 512 || !reflect.DeepEqual(selected.Data.Papers, all.Data.Papers[2:514]) || !reflect.DeepEqual(selected.Data.Attachments, all.Data.Attachments[2:514]) || !reflect.DeepEqual(selected.Data.Notes, all.Data.Notes[2:514]) {
		t.Fatal("large subset changed projected membership or order")
	}
	for _, i := range []int{0, 306, 511} {
		one := load(ids[i : i+1])
		if !reflect.DeepEqual(one.Data.Papers, selected.Data.Papers[i:i+1]) || !reflect.DeepEqual(one.Data.Attachments, selected.Data.Attachments[i:i+1]) || !reflect.DeepEqual(one.Data.Notes, selected.Data.Notes[i:i+1]) {
			t.Fatalf("subset differs for %d", i)
		}
	}
}

func TestSparseAuxiliaryKeepsEquivalentProjection(t *testing.T) {
	data := Data{
		Legacy:      json.RawMessage(`{"old":9007199254740993}`),
		Papers:      []Paper{{ID: "p", Metadata: Metadata{Title: "Verified <title>", Authors: []string{"A", "B"}}}},
		Attachments: []Attachment{{ID: "a", PaperID: "p", ContentRef: "d", Available: true}},
		Notes:       []Note{{ID: "n", PaperID: "p", Content: "body", Source: &NoteSource{AttachmentID: "a", Page: 5}}},
	}
	const fields = `"legacy":{"wrong":1},"annotations":[{"id":"mark","paperId":"p","future":9007199254740993}],"unknown":{"extension":true},"papers":[{"id":"p","metadata":{"title":"wrong","extra":5}}]`
	// Force all four collections through the per-entity merge with stale
	// unmatched records. The fast path must preserve the same JSON values.
	data.Extra = json.RawMessage(`{` + fields + `,"attachments":[{"id":"stale"}],"notes":[{"id":"removed"}],"folders":[{"id":"hidden"}]}`)
	want := decodedProjection(t, data)
	data.Extra = json.RawMessage(`{` + fields + `,"notes":[],"folders":null}`)
	if got := decodedProjection(t, data); !reflect.DeepEqual(got, want) {
		t.Fatalf("sparse projection changed: %+v, want %+v", got, want)
	}
}

func TestLargeReaderAnnotationSetPreservesIDBoundaries(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	db := legacyTestDB(t)
	extras := json.RawMessage(`{"annotations":[{"id":"one","paperId":"01"},{"id":"other","paperId":"1"}]}`)
	if err := db.Create(&orm.PaperLibraryLegacyState{DatasetID: "library", ExtrasJSON: extras}).Error; err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 70000)
	for i := range ids {
		ids[i] = "01"
	}
	raw, err := readerAnnotations(db, "library", ids, nil)
	if err != nil || string(raw) != `{"annotations":[{"id":"one","paperId":"01"}]}` {
		t.Fatalf("IDs selected wrong annotations: %s %v", raw, err)
	}
}
