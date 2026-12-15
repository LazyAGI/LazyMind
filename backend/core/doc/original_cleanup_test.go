package doc

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lazymind/core/common/orm"

	"github.com/gorilla/mux"
	"gorm.io/gorm"
)

func TestResourceOriginalCleanupOwnership(t *testing.T) {
	for _, scenario := range []string{"exclusive", "foreign-tenant", "foreign-library", "copy", "live-source", "metadata-failure", "legacy-copy"} {
		t.Run(scenario, func(t *testing.T) {
			db, path, source := batchOriginalFixture(t)
			var upload orm.UploadedFile
			if err := db.Take(&upload).Error; err != nil {
				t.Fatal(err)
			}
			var err error
			switch scenario {
			case "foreign-tenant":
				err = db.Model(&upload).Update("tenant_id", "foreign").Error
			case "foreign-library":
				err = db.Model(&upload).Update("dataset_id", "foreign").Error
			case "legacy-copy", "copy":
				if scenario == "legacy-copy" {
					newDir := buildDatasetDocFileDir("", source.DatasetID, "", "legacy-upload")
					if err = os.Rename(filepath.Dir(path), newDir); err != nil {
						t.Fatal(err)
					}
					path = filepath.Join(newDir, "trial.pdf")
					source.Ext = mustJSON(documentExt{StoredPath: path, StoredName: "trial.pdf"})
					if err = db.Model(&upload).Updates(map[string]any{"upload_file_id": "legacy-upload", "ext": source.Ext}).Error; err != nil {
						t.Fatal(err)
					}
					if err = db.Model(&source).Updates(map[string]any{"file_id": "legacy-upload", "ext": source.Ext}).Error; err != nil {
						t.Fatal(err)
					}
				}
				err = db.Create(&orm.Document{ID: "clone", FileID: "clone", DatasetID: "target", Ext: source.Ext}).Error
			case "metadata-failure":
				err = db.Exec("CREATE TRIGGER fail_retire BEFORE UPDATE ON uploaded_files BEGIN SELECT RAISE(ABORT, 'failed'); END").Error
			}
			if err != nil {
				t.Fatal(err)
			}
			if scenario != "live-source" {
				if err = db.Model(&source).Update("deleted_at", time.Now().UTC()).Error; err != nil {
					t.Fatal(err)
				}
			}
			err = deleteUploadedFilesWithDB(context.Background(), db.DB, "", source.DatasetID, []orm.Document{source})
			if (err != nil) != (scenario == "metadata-failure") {
				t.Fatalf("cleanup: %v", err)
			}
			if scenario == "exclusive" {
				if _, e := os.Stat(path); !os.IsNotExist(e) {
					t.Fatalf("exclusive path not removed: %v", e)
				}
			} else {
				assertBatchOriginal(t, path)
			}
			var active int64
			if err = db.Model(&orm.UploadedFile{}).Where("deleted_at IS NULL").Count(&active).Error; err != nil {
				t.Fatal(err)
			}
			wantActive := scenario != "exclusive" && scenario != "copy" && scenario != "legacy-copy"
			if (active == 1) != wantActive {
				t.Fatalf("unexpected active upload count: %d", active)
			}
		})
	}
}

func TestMarketOriginalCleanupAfterCommit(t *testing.T) {
	for _, scenario := range []string{"exclusive", "copy", "rollback"} {
		t.Run(scenario, func(t *testing.T) {
			db, path, source := batchOriginalFixture(t)
			var ds orm.Dataset
			if err := db.Where("id = ?", source.DatasetID).Take(&ds).Error; err != nil {
				t.Fatal(err)
			}
			if scenario == "copy" {
				if err := db.Create(&orm.Document{ID: "clone", FileID: "clone", DatasetID: "target", Ext: source.Ext}).Error; err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "rollback" {
				if err := db.Exec("CREATE TRIGGER fail_retire BEFORE UPDATE ON uploaded_files BEGIN SELECT RAISE(ABORT, 'failed'); END").Error; err != nil {
					t.Fatal(err)
				}
			}
			_, err := ClearMarketDatasetDocuments(t.Context(), &ds)
			if (err != nil) != (scenario == "rollback") {
				t.Fatalf("market: %v", err)
			}
			if scenario == "exclusive" {
				if _, e := os.Stat(path); !os.IsNotExist(e) {
					t.Fatalf("exclusive path not removed: %v", e)
				}
			} else {
				assertBatchOriginal(t, path)
			}
			if scenario == "rollback" {
				for _, model := range []any{&orm.Document{}, &orm.Task{}, &orm.UploadedFile{}} {
					var active int64
					if err := db.Model(model).Where("deleted_at IS NULL").Count(&active).Error; err != nil || active == 0 {
						t.Fatalf("lost active %T on rollback: %v", model, err)
					}
				}
			}
		})
	}
}

func TestResourceDeleteSharedOriginalsOncePerDataset(t *testing.T) {
	for _, kind := range []string{"document", "knowledge_base"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("TEST_DB_DRIVER", "sqlite")
			db, _ := aclIndependenceFixture(t, false)
			svc, err := NewResourceService(ResourceServiceDeps{DB: db.DB})
			if err != nil {
				t.Fatal(err)
			}
			var refs []ResourceRef
			paths := map[string]string{}
			for _, id := range []string{"copy", "exclusive", "other"} {
				file := newUploadID()
				dir := buildDatasetDocFileDir("tenant-a", "source", "", file)
				path := filepath.Join(dir, id+".pdf")
				if err = os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(path, []byte("original"), 0600); err != nil {
					t.Fatal(err)
				}
				paths[id] = path
				meta := mustJSON(documentExt{StoredPath: path, StoredName: id + ".pdf"})
				doc := orm.Document{ID: id, DatasetID: "source", DisplayName: id + ".pdf", DocumentType: "PDF", FileID: file, Ext: meta}
				upload := orm.UploadedFile{UploadFileID: file, TenantID: "tenant-a", DatasetID: "source", DocumentID: id, Status: UploadedFileStateBound, Ext: meta}
				if err = db.Create(&doc).Error; err != nil {
					t.Fatal(err)
				}
				if err = db.Create(&upload).Error; err != nil {
					t.Fatal(err)
				}
				if id == "copy" {
					if err = db.Create(&orm.Document{ID: "clone", DatasetID: "target", FileID: "clone", Ext: meta}).Error; err != nil {
						t.Fatal(err)
					}
				}
				refs = append(refs, ResourceRef{Kind: "document", KnowledgeBaseID: "source", DocumentID: id})
			}
			if kind == "knowledge_base" {
				refs = []ResourceRef{{Kind: kind, KnowledgeBaseID: "source"}}
			}
			scans := 0
			if err = db.Callback().Row().After("gorm:row").Register("count:references", func(q *gorm.DB) {
				if strings.Contains(q.Statement.SQL.String(), "CAST(ext AS TEXT) LIKE") {
					scans++
				}
			}); err != nil {
				t.Fatal(err)
			}
			result, err := svc.Delete(t.Context(), ResourceOperationContext{Caller: aclIndependenceCaller("owner")}, DeleteResourcesRequest{Targets: refs})
			if err != nil || len(result.Items) != len(refs) {
				t.Fatalf("delete: %+v %v", result, err)
			}
			for _, item := range result.Items {
				if item.ResourceStatus != "deleted" || item.CleanupStatus != "submitted" || item.Error != nil {
					t.Fatalf("cleanup: %+v", item)
				}
			}
			if scans != 3 {
				t.Fatalf("reference scans: %d, want 3", scans)
			}
			assertBatchOriginal(t, paths["copy"])
			req := httptest.NewRequest("GET", "/datasets/target/documents/clone:download", nil)
			req.Header.Set("X-User-Id", "owner")
			req.Header.Set("X-Tenant-Id", "tenant-a")
			rec := httptest.NewRecorder()
			DownloadDocument(rec, mux.SetURLVars(req, map[string]string{"dataset": "target", "document": "clone"}))
			if rec.Code != 200 || rec.Body.String() != "original" {
				t.Fatalf("target copy download: %d %q", rec.Code, rec.Body.String())
			}
			for _, id := range []string{"exclusive", "other"} {
				if _, e := os.Stat(paths[id]); !os.IsNotExist(e) {
					t.Fatalf("exclusive path remains: %v", e)
				}
			}
		})
	}
}

func TestResourceCleanupNeverUsesLegacyDirectoryAlias(t *testing.T) {
	db, path, source := batchOriginalFixture(t)
	// A damaged legacy record may resolve "." to the entire files directory.
	// Even matching file_id and stored_path metadata must not authorize that.
	docID := "old-document"
	if err := db.Create(&orm.Document{ID: docID, DatasetID: source.DatasetID, FileID: "."}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.Document{}).Where("id = ?", docID).Update("deleted_at", time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"legacy-id", "."} {
		dir := buildDatasetDocFileDir("", source.DatasetID, "", id)
		meta := mustJSON(uploadedFileExt{StoredPath: filepath.Join(dir, "forged.pdf"), StoredName: "forged.pdf"})
		if err := db.Create(&orm.UploadedFile{UploadFileID: id, DatasetID: source.DatasetID, DocumentID: docID, Ext: meta}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := deleteUploadedFilesWithDB(t.Context(), db.DB, "", source.DatasetID, []orm.Document{{ID: docID, DatasetID: source.DatasetID}}); err != nil {
		t.Fatal(err)
	}
	assertBatchOriginal(t, path)
}
