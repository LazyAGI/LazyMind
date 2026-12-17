package paperlibrary

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"lazymind/core/common/orm"
)

// BenchmarkSQLiteLibraryRead exercises the actual snapshot, availability probes
// and JSON wire projection. Set -benchtime=3x for comparable sample counts.
func BenchmarkSQLiteLibraryRead(b *testing.B) {
	b.Setenv("TEST_DB_DRIVER", "sqlite")
	b.Setenv("TEST_DB_DSN", "")
	for _, size := range []int{1000, 10000} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			db := orm.MigrateTestDB(b, legacyModels()...).DB.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
			archive := seedScaleLibrary(b, db, size)
			counts, err := Statistics(b.Context(), db, []string{"scale"})
			if err != nil || counts["scale"] != (Counts{PaperCount: int64(size), PDFAttachmentCount: int64(size)}) {
				b.Fatalf("statistics %+v: %v", counts, err)
			}
			for _, mode := range []string{"light", "full", "reader", "reader-annotations", "light-annotations"} {
				b.Run(mode, func(b *testing.B) {
					reader := strings.HasPrefix(mode, "reader")
					if strings.HasSuffix(mode, "-annotations") {
						seedScaleAnnotations(b, db, size)
					}
					load := func() View {
						var v View
						var err error
						if reader {
							v, err = LoadWithOptions(b.Context(), db, "scale", "reader", nil, LoadOptions{DocumentID: "d000000"})
						} else if mode == "full" {
							v, err = Load(b.Context(), db, "scale", "reader", nil, true)
						} else {
							v, err = LoadWithOptions(b.Context(), db, "scale", "reader", nil, LoadOptions{IncludeFolders: true, OmitArchive: true})
						}
						if err != nil {
							b.Fatal(err)
						}
						return v
					}
					// Validate a warm-up response outside the timed loop.
					raw, err := json.Marshal(load())
					if err != nil {
						b.Fatal(err)
					}
					var decoded View
					if err = json.Unmarshal(raw, &decoded); err != nil {
						b.Fatal(err)
					}
					wantArchive := archive
					if mode != "full" {
						wantArchive = nil
					}
					wantCounts := counts["scale"]
					if reader {
						wantCounts = Counts{PaperCount: 1, PDFAttachmentCount: 1}
					}
					if !bytes.Equal(decoded.Data.Legacy, wantArchive) || decoded.Counts != wantCounts {
						b.Fatalf("unexpected archive or counts: %d, %+v", len(decoded.Data.Legacy), decoded.Counts)
					}
					if reader {
						if len(decoded.Data.Folders) != 0 || len(decoded.Data.Papers) != 1 || len(decoded.Data.Attachments) != 1 || len(decoded.Data.Notes) != 1 || decoded.Data.Papers[0].ID != "000000" || decoded.Data.Attachments[0].ContentRef != "d000000" || decoded.Data.Notes[0].Source == nil || decoded.Data.Notes[0].Source.AttachmentID != "a000000" {
							b.Fatal("wrong reader graph")
						}
					} else {
						checkScaleGraph(b, decoded.Data, size)
					}
					if strings.HasSuffix(mode, "-annotations") && (bytes.Count(raw, []byte("highlight-")) != len(decoded.Data.Papers) || !bytes.Contains(raw, []byte("highlight-000000"))) {
						b.Fatal("wrong annotation scope")
					}
					wireBytes := len(raw)
					b.ReportAllocs()
					var loadTime, encodeTime time.Duration
					for b.Loop() {
						start := time.Now()
						v := load()
						mid := time.Now()
						body, err := json.Marshal(v)
						end := time.Now()
						if err != nil || len(body) != wireBytes {
							b.Fatalf("response changed: %d: %v", len(body), err)
						}
						loadTime += mid.Sub(start)
						encodeTime += end.Sub(mid)
					}
					b.ReportMetric(float64(loadTime.Nanoseconds())/float64(b.N)/1e6, "ms-load/op")
					b.ReportMetric(float64(encodeTime.Nanoseconds())/float64(b.N)/1e6, "ms-json/op")
					b.ReportMetric(float64(wireBytes), "wire-B/op")
				})
			}
		})
	}
}

func seedScaleLibrary(b testing.TB, db *gorm.DB, size int) []byte {
	b.Helper()
	dir := b.TempDir()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	abstract := strings.Repeat("abc ", 300)
	var works []orm.AcademicWork
	var entries []orm.PaperLibraryEntry
	var docs []orm.Document
	var links []orm.AcademicWorkDocument
	var members []orm.PaperLibraryAttachment
	var notes []orm.PaperLibraryNote
	var states []orm.AcademicUserPaperState
	for i := range size {
		id := fmt.Sprintf("%06d", i)
		path := filepath.Join(dir, id+".pdf")
		// The loader probes presence only, it does not parse or read the PDF.
		if err := os.WriteFile(path, []byte("%PDF-1.4\n%%EOF\n"), 0600); err != nil {
			b.Fatal(err)
		}
		ext, err := json.Marshal(map[string]string{"stored_path": path})
		if err != nil {
			b.Fatal(err)
		}
		works = append(works, orm.AcademicWork{ID: "w" + id, CanonicalTitle: "Research study " + id, AuthorsJSON: json.RawMessage(`["Jane Doe","Y. Yu"]`), ExternalIDsJSON: json.RawMessage("{}"), ProvenanceJSON: json.RawMessage("{}"), Abstract: abstract, PublicationYear: 2025, Venue: "Synthetic"})
		entries = append(entries, orm.PaperLibraryEntry{DatasetID: "scale", ID: id, AcademicWorkID: "w" + id, FolderID: "research", TagsJSON: json.RawMessage(`["reading"]`), MetadataJSON: json.RawMessage("{}"), CreatedAt: now})
		docs = append(docs, orm.Document{ID: "d" + id, DatasetID: "scale", DisplayName: id + ".pdf", Ext: ext})
		links = append(links, orm.AcademicWorkDocument{DatasetID: "scale", AcademicWorkID: "w" + id, DocumentID: "d" + id, SourceProvider: "arxiv", SourceVersion: "v2", ContentSHA256: fmt.Sprintf("%064x", i)})
		members = append(members, orm.PaperLibraryAttachment{DatasetID: "scale", ID: "a" + id, PaperID: id, DocumentID: "d" + id, Kind: "pdf", Name: id + ".pdf", IsPrimary: true, CreatedAt: now})
		notes = append(notes, orm.PaperLibraryNote{DatasetID: "scale", ID: "n" + id, PaperID: id, Title: "Evidence", Content: "Note " + id, SourceJSON: fmt.Sprintf(`{"attachmentId":"a%s","page":3}`, id), CreatedAt: now, UpdatedAt: now})
		states = append(states, orm.AcademicUserPaperState{UserID: "reader", DatasetID: "scale", PaperID: "w" + id, ReadingStatus: "reading"})
	}
	for _, rows := range []any{
		&orm.Dataset{ID: "scale", Scene: "academic_papers", ProcessingLevel: "stored", Ext: json.RawMessage("{}")},
		&orm.PaperLibraryLegacyState{DatasetID: "scale", ExtrasJSON: json.RawMessage("{}"), MigratedAt: &now},
		&orm.PaperLibraryFolder{DatasetID: "scale", ID: "research", Name: "Research", NameKey: "research"},
		&works, &entries, &docs, &links, &members, &notes, &states,
	} {
		if err := db.CreateInBatches(rows, 100).Error; err != nil {
			b.Fatal(err)
		}
	}
	// Use the same graph as a synthetic historical archive, never a user backup.
	v, err := LoadWithOptions(b.Context(), db, "scale", "reader", nil, LoadOptions{IncludeFolders: true, OmitArchive: true})
	if err != nil {
		b.Fatal(err)
	}
	archive, err := json.Marshal(v.Data)
	if err != nil {
		b.Fatal(err)
	}
	if err = db.Create(&orm.PaperLibrary{DatasetID: "scale", DataJSON: archive, Revision: 1}).Error; err != nil {
		b.Fatal(err)
	}
	return archive
}

func checkScaleGraph(b *testing.B, d Data, size int) {
	b.Helper()
	if len(d.Papers) != size || len(d.Attachments) != size || len(d.Notes) != size || len(d.Folders) != 1 || d.Folders[0].ID != "research" {
		b.Fatalf("graph counts: %d %d %d %d", len(d.Papers), len(d.Attachments), len(d.Notes), len(d.Folders))
	}
	for i := range size {
		id := fmt.Sprintf("%06d", i)
		p, a, n := d.Papers[i], d.Attachments[i], d.Notes[i]
		if p.ID != id || p.AcademicWorkID != "w"+id || p.Metadata.Title != "Research study "+id || len(p.Metadata.Abstract) < 1199 || p.FolderID == nil || *p.FolderID != "research" || p.Status != "reading" ||
			len(p.AttachmentIDs) != 1 || p.AttachmentIDs[0] != a.ID || a.ID != "a"+id || a.PaperID != id || a.ContentRef != "d"+id || !a.Available || !a.IsPrimary || a.ContentHash != fmt.Sprintf("%064x", i) ||
			len(p.NoteIDs) != 1 || p.NoteIDs[0] != n.ID || n.ID != "n"+id || n.PaperID != id || n.Content != "Note "+id || n.Source == nil || n.Source.AttachmentID != a.ID || n.Source.Page != 3 {
			b.Fatalf("incorrect projection for %s: %+v %+v %+v", id, p, a, n)
		}
	}
}

func seedScaleAnnotations(b *testing.B, db *gorm.DB, size int) {
	b.Helper()
	var extra strings.Builder
	extra.WriteString(`{"annotations":[`)
	for i := range size {
		if i > 0 {
			extra.WriteByte(',')
		}
		fmt.Fprintf(&extra, `{"id":"highlight-%06d","paperId":"%06d","attachmentId":"a%06d","page":3,"pdfRects":[[10,20,30,40]],"comment":"A note."}`, i, i, i)
	}
	extra.WriteString(`]}`)
	if err := db.Model(&orm.PaperLibraryLegacyState{}).Where("dataset_id=?", "scale").Update("extras_json", json.RawMessage(extra.String())).Error; err != nil {
		b.Fatal(err)
	}
}
