package paperlibrary

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"lazymind/core/common/orm"
)

func TestReaderSnapshotMembershipAndIsolation(t *testing.T) {
	db := legacyTestDB(t)
	seedScaleLibrary(t, db, 5)
	now := time.Now().UTC()
	// One document shared by two entries; neither the detached third nor the
	// removed fourth nor a cross-library attachment may grant membership.
	rows := []orm.PaperLibraryAttachment{
		{ID: "shared", DatasetID: "scale", PaperID: "000001", DocumentID: "d000000", Kind: "pdf"},
		{ID: "detached", DatasetID: "scale", PaperID: "000002", DocumentID: "d000000", Kind: "pdf", DetachedAt: &now},
		{ID: "removed", DatasetID: "scale", PaperID: "000003", DocumentID: "d000000", Kind: "pdf"},
		{ID: "foreign", DatasetID: "foreign", PaperID: "000004", DocumentID: "d000000", Kind: "pdf"},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.PaperLibraryEntry{}).Where("dataset_id=? AND id=?", "scale", "000003").Update("removed_at", now).Error; err != nil {
		t.Fatal(err)
	}
	extra := `{"annotations":[
 {"id":"z","paperId":"000000","attachmentId":"a000000","page":1,"pdfRects":[[1,2,3,4]],"future":9007199254740993},
 {"id":"y","paperId":"000001","comment":"Paper annotation"},
 {"id":"x","paperId":"000001","attachmentId":"a000001","comment":"Other version"},
 {"id":"hidden","paperId":"000002","attachmentId":"a000002","comment":"private unrelated"},
 {"id":"invalid","paperId":"000000","attachmentId":"a000002","comment":"private mismatched"}],
 "mergeSnapshots":[{"secret":"private history"}],"papers":[{"id":"000000","secret":"private extras"}]}`
	if err := db.Model(&orm.PaperLibraryLegacyState{}).Where("dataset_id=?", "scale").Update("extras_json", json.RawMessage(extra)).Error; err != nil {
		t.Fatal(err)
	}
	load := func(document string, ids []string) View {
		v, err := LoadWithOptions(t.Context(), db, "scale", "reader", ids, LoadOptions{DocumentID: document, IncludeFolders: true})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	v := load("d000000", nil)
	if v.Counts != (Counts{PaperCount: 2, PDFAttachmentCount: 2}) || len(v.Data.Folders) != 0 || len(v.Data.Legacy) != 0 ||
		len(v.Data.Papers) != 2 || v.Data.Papers[0].ID != "000000" || v.Data.Papers[1].ID != "000001" || len(v.Data.Attachments) != 3 || len(v.Data.Notes) != 2 {
		t.Fatalf("unexpected graph: %+v", v)
	}
	for _, n := range v.Data.Notes {
		if n.Source == nil || n.Source.AttachmentID != "a"+n.PaperID || n.Source.Page != 3 {
			t.Fatalf("lost source: %+v", n)
		}
	}
	response, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	raw := string(response)
	for _, want := range []string{"Paper annotation", "Other version", "9007199254740993", `"pdfRects":[[1,2,3,4]]`} {
		if !strings.Contains(raw, want) {
			t.Errorf("missing %s in %s", want, raw)
		}
	}
	for _, bad := range []string{"private", `"id":"000002"`, "mergeSnapshots", "legacy"} {
		if strings.Contains(raw, bad) {
			t.Errorf("unexpected %s in %s", bad, raw)
		}
	}
	only := load("d000000", []string{"000000", "000002"})
	if len(only.Data.Papers) != 1 || only.Data.Papers[0].ID != "000000" || strings.Contains(string(only.Data.Extra), "000001") {
		t.Fatal("ids did not intersect document")
	}
	for _, ids := range [][]string{{}, {"000004"}} {
		if got := load("d000000", ids); got.PaperCount != 0 || len(got.Data.Extra) != 0 {
			t.Fatal("empty intersection exposed data")
		}
	}
	if err := db.Model(&orm.Document{}).Where("id=?", "d000000").Update("deleted_at", now).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.Document{}).Where("id=?", "d000004").Update("dataset_id", "foreign").Error; err != nil {
		t.Fatal(err)
	}
	for _, doc := range []string{"d000000", "d000004", "missing", "   ", "' OR 1=1 --"} {
		got := load(doc, nil)
		if got.Counts != (Counts{}) || len(got.Data.Legacy)+len(got.Data.Extra)+len(got.Data.Papers)+len(got.Data.Notes)+len(got.Data.Attachments)+len(got.Data.Folders) != 0 {
			t.Fatalf("unexpected response for %q", doc)
		}
	}
	full := load("", nil)
	if len(full.Data.Legacy) == 0 || string(full.Data.Extra) != extra || len(full.Data.Folders) != 1 || full.PaperCount != 4 {
		t.Fatal("full snapshot changed by reader filtering")
	}
}
