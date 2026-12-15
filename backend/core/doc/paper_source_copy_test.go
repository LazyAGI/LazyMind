package doc

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gorm.io/gorm"
	"lazymind/core/acl"
	"lazymind/core/common/orm"
)

const copySamplePDF = "%PDF-1.7\n1 0 obj\n<<>>\nendobj\n%%EOF\n"

type paperCopyFixture struct {
	db     *orm.DB
	caller DatasetCatalogCaller
	path   string
}

func paperCopyTestDB(t *testing.T) *paperCopyFixture {
	t.Helper()
	t.Setenv("TEST_DB_DRIVER", "sqlite")
	t.Setenv("LAZYMIND_RAG_ENABLED", "0")
	t.Setenv("LAZYMIND_UPLOAD_ROOT", t.TempDir())
	db := newDocumentTestDB(t)
	seedDocumentListDataset(t, db, "dataset-1", "user-1")
	installOriginalSourceTransport(t)
	if err := db.AutoMigrate(&orm.ACLModel{}, &orm.ACLGroupModel{}, &orm.UserGroupModel{}); err != nil {
		t.Fatal(err)
	}
	acl.InitStore(db)
	seedDocumentListDataset(t, db, "papers", "owner-2")
	if err := db.Exec("UPDATE datasets SET scene='academic_papers',processing_level='indexed' WHERE id='papers'").Error; err != nil {
		t.Fatal(err)
	}
	aclIndependenceGrant(t, db, "dataset-1", "reader", acl.PermissionDatasetRead)
	aclIndependenceGrant(t, db, "papers", "reader", acl.PermissionDatasetUpload)
	path := filepath.Join(uploadRoot(), "private-source-dir", "private-source-name.pdf")
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(copySamplePDF), 0600); err != nil {
		t.Fatal(err)
	}
	ext := newDocumentExt(path, "private-source-name.pdf", "private-source-name.pdf", int64(len(copySamplePDF)), "application/pdf", "private-relative/file.pdf", []string{"private-tag"})
	source := orm.Document{ID: "document", DatasetID: "dataset-1", DocumentType: "PDF", PID: "private-folder", DisplayName: "Reviewed.pdf", FileID: "private-file", Tags: mustJSON([]string{"private-tag"}), Ext: mustJSON(ext), LazyllmDocID: "private-worker"}
	if err := db.Create(&source).Error; err != nil {
		t.Fatal(err)
	}
	return &paperCopyFixture{db, DatasetCatalogCaller{UserID: "reader", Permissions: []string{"document.read", "document.write"}}, path}
}

func (f *paperCopyFixture) preview(t *testing.T) PaperSourcePDF {
	t.Helper()
	p, err := InspectPaperSource(t.Context(), f.db.DB, f.caller, "dataset-1", "document", "papers")
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(copySamplePDF))
	if p.Name != "Reviewed.pdf" || p.OriginalName != "private-source-name.pdf" || bytes.Contains(mustJSON(p), []byte("private-")) || p.Size != int64(len(copySamplePDF)) || p.SHA256 != hex.EncodeToString(hash[:]) || p.Version == "" {
		t.Fatalf("preview %+v", p)
	}
	return p
}

func (f *paperCopyFixture) copy(t *testing.T, p PaperSourcePDF, skip bool, commit func(*gorm.DB, OriginalImportResult) error) error {
	t.Helper()
	return CopyPaperSource(t.Context(), f.db.DB, f.caller, "dataset-1", "document", "papers", p.SHA256, p.Version,
		func(tx *gorm.DB, selected PaperSourcePDF) (bool, error) {
			if selected != p {
				t.Errorf("check snapshot %+v", selected)
			}
			return skip, nil
		}, commit)
}

func (f *paperCopyFixture) noWrites(t *testing.T) {
	t.Helper()
	for _, model := range []any{&orm.Document{}, &orm.Task{}, &orm.UploadedFile{}, &orm.DocumentProcessingState{}} {
		var n int64
		if err := f.db.Model(model).Where("dataset_id='papers'").Count(&n).Error; err != nil || n != 0 {
			t.Fatalf("leaked %T: %d %v", model, n, err)
		}
	}
	files := 0
	if err := filepath.WalkDir(uploadRoot(), func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			files++
		}
		return err
	}); err != nil || files != 1 {
		t.Fatalf("unexpected files %d %v", files, err)
	}
}

func TestPaperSourceCopyIndependentPDF(t *testing.T) {
	f := paperCopyTestDB(t)
	var before, after orm.Document
	if err := f.db.Where("id='document'").Take(&before).Error; err != nil {
		t.Fatal(err)
	}
	p := f.preview(t)
	f.noWrites(t)
	var target OriginalImportResult
	if err := f.copy(t, p, false, func(tx *gorm.DB, result OriginalImportResult) error {
		target = result
		var n int64
		if err := tx.Model(&orm.UploadedFile{}).Where("dataset_id='papers' AND status='BOUND' AND document_id=? AND content_hash=?", result.Document.ID, p.SHA256).Count(&n).Error; err != nil || n != 1 {
			t.Fatalf("bound row missing %d %v", n, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var te taskExt
	if err := json.Unmarshal(target.Task.Ext, &te); err != nil || te.ProcessingLevel != ProcessingLevelStored || te.TaskState != string(TaskStateSucceeded) || target.Task.LazyllmTaskID != "" {
		t.Fatalf("receipt %+v %v", te, err)
	}
	if target.Document.DatasetID != "papers" || target.Document.PID != "" || target.Document.LazyllmDocID != "" || target.Document.FileID == before.FileID || target.Document.ID == before.ID || target.Document.CreateUserID != "reader" {
		t.Fatal("target inherited source identity")
	}
	var uploaded orm.UploadedFile
	if err := f.db.Where("dataset_id='papers'").Take(&uploaded).Error; err != nil {
		t.Fatal(err)
	}
	for _, v := range []any{target.Task, target.Document, uploaded} {
		if bytes.Contains(mustJSON(v), []byte("private-")) {
			t.Fatalf("source data leaked into %T", v)
		}
	}
	if err := f.db.Where("id='document'").Take(&after).Error; err != nil || resourceHash(before) != resourceHash(after) {
		t.Fatalf("source changed %v", err)
	}
	if err := os.WriteFile(f.path, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	var meta documentExt
	if err := json.Unmarshal(target.Document.Ext, &meta); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(meta.StoredPath); err != nil || string(b) != copySamplePDF {
		t.Fatalf("independent bytes %q %v", b, err)
	}
	svc, _ := NewOriginalService(OriginalServiceDeps{DB: f.db.DB})
	if _, err := svc.PrepareDocumentOriginalBinding(t.Context(), f.caller, before, "papers", ""); err == nil {
		t.Fatal("read permission unexpectedly authorized move")
	}
}

func TestPaperSourceCopyRollbackAndSkip(t *testing.T) {
	for _, skip := range []bool{false, true} {
		f := paperCopyTestDB(t)
		p := f.preview(t)
		failure := errors.New("library save failed")
		called := false
		err := f.copy(t, p, skip, func(tx *gorm.DB, result OriginalImportResult) error {
			called = true
			return failure
		})
		if called == skip || skip && err != nil || !skip && !errors.Is(err, failure) {
			t.Fatalf("skip=%v called=%v err=%v", skip, called, err)
		}
		f.noWrites(t)
	}
}

func TestPaperSourceCopyRejectsChangedOrUnauthorized(t *testing.T) {
	for _, cause := range []string{"read", "write", "source", "target", "tenant", "prebuilt", "pdf", "office", "missing", "target-scene", "source-scene", "legacy-target", "renamed", "bytes", "digest", "symlink"} {
		t.Run(cause, func(t *testing.T) {
			f := paperCopyTestDB(t)
			p := f.preview(t)
			var err error
			switch cause {
			case "read":
				f.caller.Permissions = []string{"document.write"}
			case "write":
				f.caller.Permissions = []string{"document.read"}
			case "source":
				err = f.db.Where("resource_id='dataset-1'").Delete(&orm.ACLModel{}).Error
			case "target":
				err = f.db.Where("resource_id='papers'").Delete(&orm.ACLModel{}).Error
			case "tenant":
				err = f.db.Exec("UPDATE datasets SET tenant_id='other' WHERE id='dataset-1'").Error
			case "prebuilt":
				err = f.db.Exec("UPDATE datasets SET ext=? WHERE id='dataset-1'", mustJSON(map[string]bool{"prebuilt_market": true})).Error
			case "pdf":
				err = os.WriteFile(f.path, bytes.Repeat([]byte("x"), len(copySamplePDF)), 0600)
			case "office":
				err = f.db.Exec("UPDATE documents SET document_type='DOCX'").Error
			case "missing":
				err = f.db.Exec("UPDATE documents SET deleted_at=CURRENT_TIMESTAMP").Error
			case "target-scene":
				err = f.db.Exec("UPDATE datasets SET scene='general' WHERE id='papers'").Error
			case "legacy-target":
				err = f.db.Exec("UPDATE datasets SET scene='paper_collection' WHERE id='papers'").Error
			case "source-scene":
				err = f.db.Exec("UPDATE datasets SET scene='paper_collection' WHERE id='dataset-1'").Error
			case "renamed":
				err = f.db.Exec("UPDATE documents SET display_name='changed.pdf'").Error
			case "bytes":
				info, e := os.Stat(f.path)
				if e != nil {
					t.Fatal(e)
				}
				if e = os.WriteFile(f.path, []byte(strings.Replace(copySamplePDF, "1.7", "1.6", 1)), 0600); e != nil {
					t.Fatal(e)
				}
				err = os.Chtimes(f.path, info.ModTime(), info.ModTime())
			case "digest":
				p.SHA256 = strings.Repeat("0", 64)
			case "symlink":
				if err = os.Rename(f.path, f.path+".other"); err != nil {
					t.Fatal(err)
				}
				err = os.Symlink(f.path+".other", f.path)
			}
			if err != nil {
				t.Fatal(err)
			}
			if cause != "renamed" && cause != "bytes" && cause != "digest" {
				got, err := InspectPaperSource(t.Context(), f.db.DB, f.caller, "dataset-1", "document", "papers")
				if err == nil || got != (PaperSourcePDF{}) || strings.Contains(err.Error(), "private-") {
					t.Fatalf("preview leaked %+v %v", got, err)
				}
			}
			err = f.copy(t, p, false, func(*gorm.DB, OriginalImportResult) error { t.Error("published stale source"); return nil })
			if err == nil || strings.Contains(err.Error(), "private-") {
				t.Fatalf("wrong error %v", err)
			}
			f.noWrites(t)
		})
	}
}

func TestPaperSourceCopyRechecksBeforePublication(t *testing.T) {
	for _, cause := range []string{"source-revoked", "target-revoked", "moved", "changed", "redirect"} {
		t.Run(cause, func(t *testing.T) {
			f := paperCopyTestDB(t)
			p := f.preview(t)
			injected := false
			if cause == "redirect" {
				target := buildDatasetDocDir("", "papers", "")
				if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Dir(f.path), target); err != nil {
					t.Fatal(err)
				}
				injected = true
			} else if err := f.db.Callback().Query().Before("gorm:query").Register("test:before-paper-publish", func(tx *gorm.DB) {
				if _, locked := tx.Statement.Clauses["FOR"]; !locked || injected || tx.Statement.Table != "datasets" {
					return
				}
				injected = true
				updates := map[string]string{
					"source-revoked": "DELETE FROM acl_rows WHERE resource_id='dataset-1'",
					"target-revoked": "DELETE FROM acl_rows WHERE resource_id='papers'",
					"moved":          "UPDATE documents SET dataset_id='elsewhere' WHERE id='document'",
					"changed":        "UPDATE documents SET resource_version=resource_version+1 WHERE id='document'",
				}
				if err := tx.Session(&gorm.Session{NewDB: true}).Exec(updates[cause]).Error; err != nil {
					tx.AddError(err)
				}
			}); err != nil {
				t.Fatal(err)
			}
			err := CopyPaperSource(t.Context(), f.db.DB, f.caller, "dataset-1", "document", "papers", p.SHA256, p.Version,
				func(*gorm.DB, PaperSourcePDF) (bool, error) {
					t.Error("checked target title before authorization")
					return false, nil
				},
				func(*gorm.DB, OriginalImportResult) error { t.Error("published unauthorized source"); return nil })
			if err == nil || !injected {
				t.Fatalf("injected=%v err=%v", injected, err)
			}
			f.noWrites(t)
		})
	}
}
