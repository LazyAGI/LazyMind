package doc

import (
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
	"lazymind/core/store"
)

func TestLibraryKeywordParity(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	db := newDocumentTestDB(t)
	now := time.Now().UTC().Truncate(time.Second)
	seedDocumentServiceDatasetWithKBAndAlgo(t, db, "ds", "kb", "general_algo", "owner", now)
	docs := []orm.Document{
		{ID: "root", DocumentType: "FOLDER", DisplayName: "Root Case"},
		{ID: "legacy", PID: "root", DisplayName: "Nested Folder"},
		{ID: "hit", PID: "legacy", DocumentType: "PDF", DisplayName: "Renamed", LazyllmDocID: "ext", Tags: mustJSON([]string{"标签 & École", "100%_done"}), Ext: mustJSON(documentExt{StoredPath: " /new/local.pdf ", RelativePath: "not-indexed", OriginalFilename: "other.pdf"})},
		{ID: "external", PID: "root", DocumentType: "PDF", LazyllmDocID: "remote"},
		{ID: "dangling", PID: "root", DocumentType: "PDF", DisplayName: "Plain", LazyllmDocID: "missing", Ext: mustJSON(documentExt{StoredPath: "/lost/local.pdf"})},
		{ID: "stray", PID: "hit", DisplayName: "Invalid child", DocumentType: "PDF"},
		{ID: "outside", LazyllmDocID: "hit", DisplayName: "Outside", DocumentType: "PDF"},
		{ID: "gone", PID: "root", DisplayName: "Hidden", DocumentType: "PDF"},
		{ID: "foreign", PID: "root", DisplayName: "Access denied", DocumentType: "PDF"},
	}
	for i := range docs {
		docs[i].DatasetID = "ds"
		docs[i].UpdatedAt = now
	}
	docs[2].CreateUserName = "Élodie"
	docs[7].DeletedAt = &now
	docs[8].DatasetID = "other"
	if err := db.Create(&docs).Error; err != nil {
		t.Fatal(err)
	}
	bases := []readonlyorm.LazyLLMDocRow{{DocID: "ext", Filename: "Old external.pdf", Path: "/masked/secret"}, {DocID: "remote", Filename: "Cloud.pdf", Path: "/host/visible.pdf"}}
	if err := db.Create(&bases).Error; err != nil {
		t.Fatal(err)
	}
	for _, pid := range []string{"", "root", "legacy", "hit"} {
		var scoped []orm.Document
		if pid == "" {
			if err := db.Where("dataset_id = ? AND deleted_at IS NULL", "ds").Find(&scoped).Error; err != nil {
				t.Fatal(err)
			}
		} else {
			var err error
			scoped, err = loadDocumentSubtree(t.Context(), "ds", pid)
			if err != nil {
				t.Fatal(err)
			}
		}
		for _, kw := range []string{" PDF ", "OLD external", "/new/local", "masked", "visible", "élo", "标签 & éCOLE", "100%_", "plain", "lost", "not-indexed", "case", "outside", "denied", "hidden", "invalid"} {
			for _, offset := range []int{0, 1, 5} {
				want, total, err := mergeLibraryDocuments(t.Context(), db.DB, db.DB, scoped, "ds", kw, 1, offset)
				if err != nil {
					t.Fatal(err)
				}
				got, n, err := loadDatasetDocuments(t.Context(), "ds", kw, pid, true, 1, offset)
				if err != nil || total != n || !reflect.DeepEqual(got, want) {
					t.Fatalf("scope=%q query=%q page=%d got %+v %d err=%v want %+v %d", pid, kw, offset, got, n, err, want, total)
				}
			}
		}
	}
	if _, _, err := loadDatasetDocuments(t.Context(), "ds", "kw", "foreign", true, 10, 0); err == nil {
		t.Fatal("expected missing folder")
	}
}

func TestLibraryKeywordSeparateSources(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	db := newDocumentTestDB(t)
	lazy := orm.OpenTestDB(t)
	if err := lazy.AutoMigrate(&readonlyorm.LazyLLMDocRow{}, &readonlyorm.LazyLLMDocServiceTaskRow{}); err != nil {
		t.Fatal(err)
	}
	store.Init(db.DB, lazy.DB, nil)
	t.Cleanup(func() { store.Init(db.DB, db.DB, nil) })
	now := time.Now().UTC().Truncate(time.Second)
	seedDocumentServiceDatasetWithKBAndAlgo(t, db, "ds", "kb", "general_algo", "owner", now)
	docs := []orm.Document{
		{ID: "Z", DatasetID: "ds", LazyllmDocID: "file", DocumentType: "PDF"},
		{ID: "A", DatasetID: "ds", DisplayName: "Needle", DocumentType: "PDF"},
		{ID: "C", DatasetID: "ds", PID: "D", DocumentType: "FOLDER"},
		{ID: "D", DatasetID: "ds", PID: "C", DocumentType: "FOLDER"},
	}
	if err := db.Create(&docs).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.Document{}).Where("id = ?", "Z").UpdateColumn("updated_at", time.Time{}).Error; err != nil {
		t.Fatal(err)
	}
	if err := lazy.Create(&readonlyorm.LazyLLMDocRow{DocID: "file", Filename: "Needle.pdf", UpdatedAt: now.Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	rows, n, err := loadDatasetDocuments(t.Context(), "ds", "needle", "C", false, 1, 0)
	if err != nil || n != 2 || len(rows) != 1 || rows[0].DocID != "Z" || rows[0].Filename != "Needle.pdf" {
		t.Fatalf("unexpected external filename or fallback timestamp ordering %+v %d %v", rows, n, err)
	}
	if _, _, err := loadDatasetDocuments(t.Context(), "ds", "needle", "C", true, 20, 0); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected cycle error, got %v", err)
	}
}

func TestLibraryKeywordScale(t *testing.T) {
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	db := newDocumentTestDB(t)
	const n = 10000
	now := time.Now().UTC().Truncate(time.Second)
	seedDocumentServiceDatasetWithKBAndAlgo(t, db, "ds", "kb", "general_algo", "owner", now)
	payload := mustJSON(map[string]any{"stored_path": "/library/path", "unused": strings.Repeat("x", 1000)})
	for start := 0; start < n; start += 100 {
		var docs []orm.Document
		var tasks []orm.Task
		var bases []readonlyorm.LazyLLMDocRow
		var receipts []readonlyorm.LazyLLMDocServiceTaskRow
		for i := start; i < start+100; i++ {
			id := fmt.Sprintf("doc%05d", i)
			ext := "ext" + id
			docs = append(docs, orm.Document{ID: id, DatasetID: "ds", DisplayName: "Public title", DocumentType: "PDF", LazyllmDocID: ext, Ext: payload, BaseModel: orm.BaseModel{UpdatedAt: now}})
			bases = append(bases, readonlyorm.LazyLLMDocRow{DocID: ext, Filename: "Remote.pdf", UploadStatus: "SUCCESS"})
			tasks = append(tasks, orm.Task{ID: "task" + id, DatasetID: "ds", DocID: id, Ext: payload})
			receipts = append(receipts, readonlyorm.LazyLLMDocServiceTaskRow{TaskID: "receipt" + id, DocID: ext, KbID: "kb", Status: "SUCCESS"})
		}
		for _, v := range []any{&docs, &bases, &tasks, &receipts} {
			if err := db.Create(v).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	loaded, tasks, remote := 0, 0, 0
	if err := db.Callback().Query().After("gorm:query").Register("test:keyword-count", func(tx *gorm.DB) {
		switch tx.Statement.Dest.(type) {
		case *[]orm.Document:
			loaded += int(tx.RowsAffected)
		case *[]orm.Task:
			tasks += int(tx.RowsAffected)
		case *[]readonlyorm.LazyLLMDocServiceTaskRow:
			remote += int(tx.RowsAffected)
		}
	}); err != nil {
		t.Fatal(err)
	}
	for _, kw := range []string{"public", "remote"} {
		loaded, tasks, remote = 0, 0, 0
		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		begin := time.Now()
		rows, total, err := loadDatasetDocuments(t.Context(), "ds", kw, "", true, 20, 5000)
		elapsed := time.Since(begin)
		runtime.ReadMemStats(&after)
		t.Logf("%s elapsed=%v allocated=%.2fMiB docs=%d tasks=%d receipts=%d", kw, elapsed, float64(after.TotalAlloc-before.TotalAlloc)/(1<<20), loaded, tasks, remote)
		if err != nil || total != n || len(rows) != 20 || rows[0].DocID != "doc05000" || rows[19].DocID != "doc05019" {
			t.Fatalf("bad page %v %d %d", err, total, len(rows))
		}
		if loaded > 40 || tasks > 40 || remote > 40 {
			t.Errorf("unpaged enrichment %d %d %d", loaded, tasks, remote)
		}
	}
}
