package paperlibrary

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"lazymind/core/common/orm"
)

func TestSummaryRetainsListRelationshipsAndCompleteness(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	db := legacyTestDB(t)
	seedScaleLibrary(t, db, 3)
	const extra = `{
	  "notes":[{"id":"n000000","paperId":"000000","comment":"extension note"}],
	  "annotations":[{"id":"highlight","paperId":"000000","comment":"annotation text"}],
	  "attachments":[{"id":"a000000","paperId":"000000","source":"custom","processingError":"warn"}],
	  "papers":[{"id":"000000","metadata":{"abstract":"stale abstract","future":9007199254740993},"collectionIds":["second"]}],
	  "migrationSnapshots":[{"id":"migration"}],"mergeSnapshots":[{"id":"merge"}]
	}`
	for _, q := range []*gorm.DB{
		db.Model(&orm.PaperLibraryLegacyState{}).Where("dataset_id=?", "scale").Update("extras_json", json.RawMessage(extra)),
		db.Model(&orm.PaperLibraryEntry{}).Where("dataset_id=?", "scale").Update("import_method", "upload"),
		db.Model(&orm.PaperLibraryEntry{}).Where("id=?", "000001").Update("metadata_json", json.RawMessage(`{"abstract":""}`)),
		db.Model(&orm.PaperLibraryNote{}).Where("paper_id=?", "000002").Delete(&orm.PaperLibraryNote{}),
		db.Create(&orm.PaperLibraryNote{DatasetID: "scale", PaperID: "000000", ID: "a-first", Content: "private", CreatedAt: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)}),
	} {
		if q.Error != nil {
			t.Fatal(q.Error)
		}
	}
	load := func(opt LoadOptions, ids []string) View {
		t.Helper()
		v, err := LoadWithOptions(t.Context(), db, "scale", "reader", ids, opt)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	opt := LoadOptions{IncludeFolders: true, OmitArchive: true}
	full := load(opt, nil)
	want := decodedProjection(t, full.Data)
	delete(want, "annotations")
	want["notes"] = []any{}
	for _, p := range want["papers"].([]any) {
		delete(p.(map[string]any)["metadata"].(map[string]any), "abstract")
	}
	opt.SummaryOnly = true
	s := load(opt, nil)
	if !s.SummaryOnly || s.Counts != full.Counts || len(s.Data.Notes) != 0 || !reflect.DeepEqual(want, decodedProjection(t, s.Data)) {
		t.Fatalf("summary diverged: %+v", s)
	}
	if s.Data.Papers[0].Incomplete || !s.Data.Papers[1].Incomplete || !reflect.DeepEqual(s.Data.Papers[0].NoteIDs, []string{"a-first", "n000000"}) || len(s.Data.Papers[2].NoteIDs) != 0 {
		t.Fatal("incomplete filter, note order or note counts changed")
	}
	raw, err := json.Marshal(s)
	if err != nil || !bytes.Contains(raw, []byte(`"summary_only":true`)) || !bytes.Contains(raw, []byte(`"notes":[]`)) || bytes.Contains(raw, []byte(`"abstract":`)) || bytes.Contains(s.Data.Extra, []byte("extension note")) {
		t.Fatalf("unexpected summary %s: %v", raw, err)
	}
	for _, v := range []View{load(opt, []string{"000000"}), load(LoadOptions{SummaryOnly: true, DocumentID: "d000000", OmitArchive: true}, nil), load(LoadOptions{SummaryOnly: true}, nil)} {
		if v.SummaryOnly || len(v.Data.Notes) < 2 || v.Data.Notes[0].Content != "private" || v.Data.Notes[1].Source == nil || v.Data.Papers[0].Metadata.Abstract == "" {
			t.Fatal("partial, reader or archive view was trimmed")
		}
	}
	opt.SummaryOnly = false
	if after := load(opt, nil); !reflect.DeepEqual(full, after) {
		t.Fatal("summary changed persisted data")
	}
}

func TestSummaryNeverDecodesNoteSources(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	db := legacyTestDB(t)
	seedScaleLibrary(t, db, 1)
	if err := db.Model(&orm.PaperLibraryNote{}).Where("dataset_id=?", "scale").Update("source_json", `{"page":"broken"}`).Error; err != nil {
		t.Fatal(err)
	}
	opt := LoadOptions{SummaryOnly: true, OmitArchive: true}
	v, err := LoadWithOptions(t.Context(), db, "scale", "reader", nil, opt)
	if err != nil || !v.SummaryOnly || len(v.Data.Papers[0].NoteIDs) != 1 {
		t.Fatalf("summary: %+v %v", v, err)
	}
	opt.SummaryOnly = false
	if _, err := LoadWithOptions(t.Context(), db, "scale", "reader", nil, opt); err == nil {
		t.Fatal("full read silently accepted bad source")
	}
}

func BenchmarkSQLiteSummary(b *testing.B) {
	b.Setenv("TEST_DB_DRIVER", "sqlite")
	b.Setenv("TEST_DB_DSN", "")
	const size = 10000
	db := orm.MigrateTestDB(b, legacyModels()...).DB.Session(&gorm.Session{Logger: logger.Default.LogMode(logger.Silent)})
	seedScaleLibrary(b, db, size)
	seedScaleAnnotations(b, db, size)
	if err := db.Model(&orm.PaperLibraryNote{}).Where("dataset_id=?", "scale").Update("content", strings.Repeat("Evidence ", 128)).Error; err != nil {
		b.Fatal(err)
	}
	for _, mode := range []string{"list", "summary"} {
		b.Run(mode, func(b *testing.B) {
			opt := LoadOptions{IncludeFolders: true, OmitArchive: true, SummaryOnly: mode == "summary"}
			load := func() []byte {
				v, err := LoadWithOptions(b.Context(), db, "scale", "reader", nil, opt)
				if err != nil || v.PaperCount != size || v.PDFAttachmentCount != size || len(v.Data.Papers[size-1].NoteIDs) != 1 || v.SummaryOnly != opt.SummaryOnly {
					b.Fatalf("bad snapshot: %v", err)
				}
				body, err := json.Marshal(v)
				if err != nil {
					b.Fatal(err)
				}
				return body
			}
			raw := load()
			for _, token := range []string{"highlight-", "Evidence Evidence", `"abstract":`} {
				if bytes.Contains(raw, []byte(token)) == opt.SummaryOnly {
					b.Fatalf("unexpected %s", token)
				}
			}
			wire := len(raw)
			b.ReportAllocs()
			for b.Loop() {
				if len(load()) != wire {
					b.Fatal("response changed")
				}
			}
			b.ReportMetric(float64(wire), "wire-B/op")
		})
	}
}

func TestSummaryEscapedKeysAndEmptyLibrary(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	db := legacyTestDB(t)
	now := time.Now().UTC()
	extras := json.RawMessage(`{"no\u0074es":[{"id":"n"}],"anno\u0074ations":[{"id":"a"}],"migrationSnapshots":[{"id":"x","data":{"notes":[{"id":"archive"}]}}]}`)
	if err := db.Create(&orm.PaperLibraryLegacyState{DatasetID: "empty", ExtrasJSON: extras, MigratedAt: &now}).Error; err != nil {
		t.Fatal(err)
	}
	s, err := LoadWithOptions(t.Context(), db, "empty", "reader", nil, LoadOptions{SummaryOnly: true, OmitArchive: true})
	if err != nil {
		t.Fatal(err)
	}
	if !s.SummaryOnly || s.PaperCount != 0 || s.Data.Notes == nil || len(s.Data.Notes) != 0 {
		t.Fatalf("empty summary: %+v", s)
	}
	raw := decodedProjection(t, s.Data)
	if raw["annotations"] != nil || raw["migrationSnapshots"] == nil || !bytes.Contains(s.Data.Extra, []byte("archive")) {
		t.Fatalf("bad projection: %s", s.Data.Extra)
	}
}
