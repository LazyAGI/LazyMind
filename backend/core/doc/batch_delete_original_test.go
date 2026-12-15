package doc

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
)

func batchOriginalFixture(t *testing.T) (*orm.DB, string, orm.Document) {
	t.Helper()
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	t.Setenv("LAZYMIND_UPLOAD_ROOT", t.TempDir())
	db := newDocumentTestDB(t)
	if err := db.AutoMigrate(&readonlyorm.LazyLLMKBDocRow{}); err != nil {
		t.Fatal(err)
	}
	seedFolderWithSizedDoc(t, db, "dataset-1", "folder-1", "doc-1", 8)
	id := newUploadID()
	dir := buildDatasetDocFileDir("", "dataset-1", "", id)
	path := filepath.Join(dir, "trial.pdf")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	meta := mustJSON(uploadedFileExt{StoredPath: path, StoredName: "trial.pdf", FileSize: 8})
	if err := db.Create(&orm.UploadedFile{UploadFileID: id, DatasetID: "dataset-1", DocumentID: "doc-1", Status: UploadedFileStateBound, Ext: meta}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.Task{ID: "task-1", DatasetID: "dataset-1", DocID: "doc-1"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.Document{}).Where("id = ?", "doc-1").Update("ext", meta).Error; err != nil {
		t.Fatal(err)
	}
	var source orm.Document
	if err := db.Where("id = ?", "doc-1").Take(&source).Error; err != nil {
		t.Fatal(err)
	}
	return db, path, source
}

func batchDeleteFixtureFolder(t *testing.T, want int) {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/core/datasets/dataset-1:batchDelete", strings.NewReader(`{"names":["folder-1","doc-1"]}`))
	req.Header.Set("X-User-Id", "user-1")
	rec := httptest.NewRecorder()
	BatchDeleteDocument(rec, mux.SetURLVars(req, map[string]string{"dataset": "dataset-1"}))
	if rec.Code != want {
		t.Fatalf("delete: got %d, want %d: %s", rec.Code, want, rec.Body)
	}
}

func assertBatchOriginal(t *testing.T, path string) {
	t.Helper()
	if b, err := os.ReadFile(path); err != nil || string(b) != "original" {
		t.Fatalf("original no longer readable: %v", err)
	}
}

func TestBatchDeleteOriginalSurvivesRollback(t *testing.T) {
	for _, table := range []string{"documents", "tasks", "uploaded_files"} {
		t.Run(table, func(t *testing.T) {
			db, path, _ := batchOriginalFixture(t)
			if err := db.Exec(fmt.Sprintf("CREATE TRIGGER inject BEFORE UPDATE OF deleted_at ON %s BEGIN SELECT RAISE(ABORT, 'test rollback'); END", table)).Error; err != nil {
				t.Fatal(err)
			}
			batchDeleteFixtureFolder(t, http.StatusInternalServerError)
			assertBatchOriginal(t, path)
			for name, want := range map[string]int64{"documents": 2, "tasks": 1, "uploaded_files": 1} {
				var count int64
				if err := db.Table(name).Where("deleted_at IS NULL").Count(&count).Error; err != nil || count != want {
					t.Fatalf("%s: live %d, want %d, %v", name, count, want, err)
				}
			}
		})
	}
}

func TestBatchDeleteOriginalRemovesExclusiveUploadAfterCommit(t *testing.T) {
	db, path, _ := batchOriginalFixture(t)
	batchDeleteFixtureFolder(t, http.StatusOK)
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("exclusive directory remains: %v", err)
	}
	var count int64
	if err := db.Model(&orm.UploadedFile{}).Where("deleted_at IS NOT NULL").Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("upload tombstone: %v, %d", err, count)
	}
	batchDeleteFixtureFolder(t, http.StatusOK)
}

func TestBatchDeleteOriginalSurvivesFailedCommit(t *testing.T) {
	db, path, _ := batchOriginalFixture(t)
	conn, err := db.DB.DB()
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	// Unlike the statement failures above, every update succeeds. The foreign
	// key fails only at COMMIT, when removing bytes would still be unsafe.
	for _, sql := range []string{
		"PRAGMA foreign_keys=ON",
		"CREATE TABLE expected(id INTEGER PRIMARY KEY)",
		"CREATE TABLE missing(ref INTEGER REFERENCES expected(id) DEFERRABLE INITIALLY DEFERRED)",
		"CREATE TRIGGER inject AFTER UPDATE OF deleted_at ON uploaded_files BEGIN INSERT INTO missing VALUES (42); END",
	} {
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	batchDeleteFixtureFolder(t, http.StatusInternalServerError)
	assertBatchOriginal(t, path)
	var count int64
	if err := db.Table("documents").Where("deleted_at IS NULL").Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("rollback left %d documents: %v", count, err)
	}
}

func TestDocumentSubtreeCycle(t *testing.T) {
	db, path, _ := batchOriginalFixture(t)
	if err := db.Exec("UPDATE documents SET document_type='FOLDER', p_id=CASE WHEN id='folder-1' THEN 'doc-1' ELSE 'folder-1' END").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := loadDocumentSubtree(context.Background(), "dataset-1", "folder-1"); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected cycle: %v", err)
	}
	batchDeleteFixtureFolder(t, http.StatusInternalServerError)
	assertBatchOriginal(t, path)
}

func TestBatchDeleteOriginalRetainsUnknownOrSharedUpload(t *testing.T) {
	for _, cause := range []string{"foreign-owner", "missing-metadata", "shared-document-id", "shared-parse-path", "shared-upload", "live-task", "symlink-parent"} {
		t.Run(cause, func(t *testing.T) {
			db, path, _ := batchOriginalFixture(t)
			var upload orm.UploadedFile
			if err := db.Take(&upload).Error; err != nil {
				t.Fatal(err)
			}
			var err error
			switch cause {
			case "foreign-owner":
				err = db.Model(&upload).Update("tenant_id", "another").Error
			case "missing-metadata":
				err = db.Model(&upload).Update("ext", mustJSON(uploadedFileExt{})).Error
			case "shared-document-id":
				err = db.Create(&orm.Document{ID: "shared", DatasetID: "other", FileID: upload.UploadFileID}).Error
			case "shared-parse-path":
				err = db.Create(&orm.Document{ID: "shared", DatasetID: "other", Ext: mustJSON(documentExt{ParseStoredPath: path})}).Error
			case "shared-upload":
				err = db.Create(&orm.UploadedFile{UploadFileID: newUploadID(), DatasetID: "other", Ext: upload.Ext}).Error
			case "live-task":
				err = db.Create(&orm.Task{ID: "unfinished", DatasetID: "other", Ext: upload.Ext}).Error
			case "symlink-parent":
				linked := filepath.Dir(filepath.Dir(path))
				other := filepath.Join(uploadRoot(), "private")
				if err = os.Rename(linked, other); err != nil {
					t.Fatal(err)
				}
				err = os.Symlink(other, linked)
			}
			if err != nil {
				t.Fatal(err)
			}
			batchDeleteFixtureFolder(t, http.StatusOK)
			assertBatchOriginal(t, path)
		})
	}
}
