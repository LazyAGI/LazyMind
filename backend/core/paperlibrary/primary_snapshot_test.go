package paperlibrary

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lazymind/core/common/orm"
)

func TestUnavailableDesignatedPrimaryKeepsIdentity(t *testing.T) {
	db := legacyTestDB(t)
	work := orm.AcademicWork{ID: "work", CanonicalTitle: "Shared", PublicationYear: 1990, AuthorsJSON: rawJSON([]string{"Author"}), ExternalIDsJSON: json.RawMessage("{}"), ProvenanceJSON: json.RawMessage("{}")}
	entry := orm.PaperLibraryEntry{DatasetID: "library", ID: "paper", AcademicWorkID: work.ID, MetadataJSON: json.RawMessage(`{"title":"My correction"}`), TagsJSON: json.RawMessage("[]")}
	for _, row := range []any{&work, &entry} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	for i, id := range []string{"appendix", "main"} {
		path := filepath.Join(dir, id)
		if i == 0 {
			if err := os.WriteFile(path, []byte("PDF"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		for _, row := range []any{
			&orm.Document{ID: id, DatasetID: entry.DatasetID, Ext: rawJSON(map[string]string{"stored_path": path})},
			&orm.PaperLibraryAttachment{ID: id, DatasetID: entry.DatasetID, PaperID: entry.ID, DocumentID: id, Kind: "pdf", IsPrimary: i == 1, CreatedAt: time.Unix(int64(100+i), 0)},
			&orm.AcademicWorkDocument{AcademicWorkID: work.ID, DatasetID: entry.DatasetID, DocumentID: id},
			&orm.AcademicDocumentState{DocumentID: id, DatasetID: entry.DatasetID, PaperID: work.ID, Kind: "paper", Status: "succeeded", MetadataJSON: rawJSON(map[string]any{"title": id, "year": 2010 + i})},
		} {
			if err := db.Create(row).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	check := func(doc string, year int, available bool) {
		t.Helper()
		got, err := BibliographyDocument(db, entry)
		if err != nil || got != doc {
			t.Fatalf("bibliography document %q, want %q: %v", got, doc, err)
		}
		meta, err := EffectiveMetadata(db, entry, work)
		if err != nil || meta.Title != "My correction" || meta.Year != year {
			t.Fatalf("effective metadata: %+v %v", meta, err)
		}
		for _, opt := range []LoadOptions{{IncludeFolders: true}, {OmitArchive: true}, {DocumentID: "appendix"}} {
			v, err := LoadWithOptions(t.Context(), db, entry.DatasetID, "", nil, opt)
			if err != nil || len(v.Data.Papers) != 1 || v.Data.Papers[0].Metadata.Title != meta.Title || v.Data.Papers[0].Metadata.Year != year {
				t.Fatalf("snapshot: %+v %v", v, err)
			}
			var saved Data
			if err := json.Unmarshal(rawJSON(v.Data), &saved); err != nil {
				t.Fatal(err)
			}
			if len(saved.Attachments) != 2 {
				t.Fatalf("lost attachment: %+v", saved)
			}
			for _, a := range saved.Attachments {
				if a.ContentRef != a.ID || a.IsPrimary != (a.ID == "main") || a.Available != (a.ID == "appendix" || available) {
					t.Fatalf("incorrect attachment state: %+v", a)
				}
			}
		}
	}
	check("main", 2011, false)
	if err := db.Model(&orm.PaperLibraryAttachment{}).Where("id=?", "main").Update("created_at", time.Unix(99, 0)).Error; err != nil {
		t.Fatal(err)
	}
	check("main", 2011, false)
	if err := os.WriteFile(filepath.Join(dir, "main"), []byte("PDF"), 0600); err != nil {
		t.Fatal(err)
	}
	check("main", 2011, true)
	if err := db.Model(&orm.Document{}).Where("id=?", "main").Update("deleted_at", time.Now()).Error; err != nil {
		t.Fatal(err)
	}
	check("", 1990, false)
	if err := db.Model(&orm.PaperLibraryAttachment{}).Where("id=?", "main").Update("is_primary", false).Error; err != nil {
		t.Fatal(err)
	}
	v, err := Load(t.Context(), db, entry.DatasetID, "", nil, false)
	if err != nil || len(v.Data.Attachments) != 2 || !v.Data.Attachments[1].IsPrimary || v.Data.Attachments[1].ID != "appendix" || v.Data.Papers[0].Metadata.Year != 2010 {
		t.Fatalf("legacy selection: %+v %v", v, err)
	}
}

func TestRestoreKeepsUnavailablePrimaryAndSupplementSeparate(t *testing.T) {
	db := legacyTestDB(t)
	path := filepath.Join(t.TempDir(), "supplement.pdf")
	if err := os.WriteFile(path, []byte("PDF"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, row := range []any{
		&orm.Dataset{ID: "library", Scene: "academic_papers", Ext: json.RawMessage("{}")},
		&orm.Document{ID: "supplement", DatasetID: "library", Ext: rawJSON(map[string]string{"stored_path": path})},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	backup := json.RawMessage(`{"schemaVersion":4,"folders":[],"notes":[],
		"papers":[{"id":"paper","metadata":{"title":"Original","authors":[],"identifiers":{}}}],
		"attachments":[
			{"id":"a","paperId":"paper","contentRef":"missing","name":"Main.pdf","kind":"pdf","isPrimary":true},
			{"id":"b","paperId":"paper","contentRef":"supplement","name":"Tables.pdf","kind":"pdf","isPrimary":false}
		]}`)
	if err := ImportSnapshot(t.Context(), db, "library", "owner", backup); err != nil {
		t.Fatal(err)
	}
	v, err := Load(t.Context(), db, "library", "owner", nil, true)
	if err != nil || len(v.Data.Attachments) != 2 {
		t.Fatalf("restore: %+v, %v", v, err)
	}
	var saved Data
	if err := json.Unmarshal(rawJSON(v.Data), &saved); err != nil {
		t.Fatal(err)
	}
	a, b := saved.Attachments[0], saved.Attachments[1]
	if !a.IsPrimary || a.Available || a.ContentRef != "missing" || b.IsPrimary || !b.Available || b.ContentRef != "supplement" {
		t.Fatalf("changed attachment roles: %+v", saved.Attachments)
	}
}
