package academic

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"gorm.io/gorm"
	"lazymind/core/acl"
	"lazymind/core/common/orm"
	"lazymind/core/paperlibrary"
)

func libraryPDFFixture(t *testing.T) (*gorm.DB, libraryPDFRequest) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LAZYMIND_UPLOAD_ROOT", root)
	db := paperLibraryTestDB(t)
	if err := db.AutoMigrate(&orm.UploadedFile{}); err != nil {
		t.Fatal(err)
	}
	seedLibraryPDF(t, db, "doc", "FA3.pdf", "v1")
	return db, libraryPDFRequest{Source: "documents", Document: "doc", Target: "papers"}
}

func seedLibraryPDF(t *testing.T, db *gorm.DB, id, name, data string) {
	t.Helper()
	body := []byte("%PDF-1.7\n" + data + "\n%%EOF")
	path := filepath.Join(os.Getenv("LAZYMIND_UPLOAD_ROOT"), id+".pdf")
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	row := orm.Document{ID: id, DatasetID: "documents", DisplayName: name, DocumentType: "PDF", Ext: marshal(map[string]any{"stored_path": path, "original_filename": name, "file_size": len(body), "relative_path": "private/path"}), Tags: marshal([]string{"private"}), BaseModel: orm.BaseModel{CreateUserID: "owner"}}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
}

func libraryPDFCall(fn http.HandlerFunc, user string, req libraryPDFRequest) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/", bytes.NewReader(marshal(req)))
	r.Header.Set("X-User-Id", user)
	w := httptest.NewRecorder()
	fn(w, r)
	return w
}

func checkedLibraryPDF(t *testing.T, fn http.HandlerFunc, user string, req libraryPDFRequest, want string) libraryPDFResult {
	t.Helper()
	w := libraryPDFCall(fn, user, req)
	var out libraryPDFResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Status != want || out.Version == "" || len(out.SHA256) != 64 || strings.Contains(w.Body.String(), "private") {
		t.Fatalf("want %s, got %d %s", want, w.Code, w.Body.String())
	}
	return out
}
func confirmLibraryPDFRequest(req libraryPDFRequest, out libraryPDFResult, key string) libraryPDFRequest {
	req.SHA256, req.Version, req.Key, req.Confirmed = out.SHA256, out.Version, key, true
	return req
}
func checkLibraryPDFCounts(t *testing.T, db *gorm.DB, n int64) {
	t.Helper()
	for _, row := range []any{&orm.PaperLibraryEntry{}, &orm.PaperLibraryAttachment{}, &orm.AcademicWorkDocument{}, &orm.UploadedFile{}, &orm.Document{}, &orm.Task{}, &orm.DocumentProcessingState{}} {
		var count int64
		if err := db.Model(row).Where("dataset_id='papers'").Count(&count).Error; err != nil || count != n {
			t.Fatalf("%T count=%d want=%d: %v", row, count, n, err)
		}
	}
}

func TestLibraryPDFPreviewCopyAndReplay(t *testing.T) {
	db, req := libraryPDFFixture(t)
	preview := checkedLibraryPDF(t, PreviewLibraryPDF, "owner", req, "ready")
	checkLibraryPDFCounts(t, db, 0)
	var jobs int64
	if err := db.Model(&orm.AsyncJob{}).Count(&jobs).Error; err != nil || jobs != 0 {
		t.Fatalf("preview queued jobs %v %d", err, jobs)
	}
	req = confirmLibraryPDFRequest(req, preview, "key")
	saved := checkedLibraryPDF(t, ImportLibraryPDF, "owner", req, "imported")
	if saved.BatchID == "" || saved.PaperID == "" || saved.DocumentID == "" || saved.DocumentID == req.Document {
		t.Fatal(saved)
	}
	if again := checkedLibraryPDF(t, ImportLibraryPDF, "owner", req, "imported"); again != saved {
		t.Fatal(again)
	}
	checkedLibraryPDF(t, PreviewLibraryPDF, "owner", req, "already_present")
	req.Key = "second"
	if dup := checkedLibraryPDF(t, ImportLibraryPDF, "owner", req, "already_present"); dup.DocumentID != saved.DocumentID {
		t.Fatal(dup)
	}
	if err := db.Model(&orm.AsyncJob{}).Where("job_type=?", bibliographyCompletionJob).Count(&jobs).Error; err != nil || jobs != 1 {
		t.Fatalf("completion jobs %v %d", err, jobs)
	}
	checkLibraryPDFCounts(t, db, 1)
	if err := os.Remove(filepath.Join(os.Getenv("LAZYMIND_UPLOAD_ROOT"), "doc.pdf")); err != nil {
		t.Fatal(err)
	}
	var target orm.Document
	if err := db.Where("id=?", saved.DocumentID).Take(&target).Error; err != nil || !paperlibrary.OriginalAvailable(target) || documentFileHash(target) != preview.SHA256 || strings.Contains(string(target.Ext), "private/path") {
		t.Fatalf("copy %s %v", target.Ext, err)
	}
	view := readLibrary(t, "papers")
	if view.PaperCount != 1 || view.Data.Papers[0].Metadata.TitleSource != "filename" || view.Data.Papers[0].Metadata.Title != "FA3" || len(view.Data.Attachments) != 1 || !view.Data.Attachments[0].IsPrimary {
		t.Fatalf("library %#v", view)
	}
}

func TestLibraryPDFVariantMustConfirmAndCannotRestore(t *testing.T) {
	db, req := libraryPDFFixture(t)
	seedLibraryPDF(t, db, "second", "FA3.pdf", "other encoding")
	req2 := req
	req2.Document = "second"
	req2 = confirmLibraryPDFRequest(req2, checkedLibraryPDF(t, PreviewLibraryPDF, "owner", req2, "ready"), "second")
	first := checkedLibraryPDF(t, ImportLibraryPDF, "owner", confirmLibraryPDFRequest(req, checkedLibraryPDF(t, PreviewLibraryPDF, "owner", req, "ready"), "first"), "imported")
	if w := libraryPDFCall(ImportLibraryPDF, "owner", req2); w.Code != 409 || !strings.Contains(w.Body.String(), "VARIANT_CONFIRMATION_REQUIRED") {
		t.Fatal(w.Code, w.Body.String())
	}
	checkLibraryPDFCounts(t, db, 1)
	if err := db.Model(&orm.Document{}).Where("id=?", first.DocumentID).Update("display_name", "renamed.pdf").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.PaperLibraryAttachment{}).Where("paper_id=?", first.PaperID).Update("name", "renamed.pdf").Error; err != nil {
		t.Fatal(err)
	}
	checkedLibraryPDF(t, PreviewLibraryPDF, "owner", req2, "variant")
	req2.AllowVariant = true
	second := checkedLibraryPDF(t, ImportLibraryPDF, "owner", req2, "imported")
	if second.PaperID == first.PaperID || second.DocumentID == first.DocumentID {
		t.Fatal(second)
	}
	checkLibraryPDFCounts(t, db, 2)
	if err := db.Model(&orm.PaperLibraryEntry{}).Where("id=?", first.PaperID).Update("removed_at", gorm.Expr("CURRENT_TIMESTAMP")).Error; err != nil {
		t.Fatal(err)
	}
	req = confirmLibraryPDFRequest(req, checkedLibraryPDF(t, PreviewLibraryPDF, "owner", req, "variant"), "third")
	req.AllowVariant = true
	third := checkedLibraryPDF(t, ImportLibraryPDF, "owner", req, "imported")
	if third.PaperID == first.PaperID || third.PaperID == second.PaperID {
		t.Fatal(third)
	}
	checkLibraryPDFCounts(t, db, 3)
}

func TestLibraryPDFTargetAndReadOnlySource(t *testing.T) {
	db, req := libraryPDFFixture(t)
	acl.GetStore().AddACL(acl.ResourceTypeDB, "documents", "user", "guest", acl.PermissionDatasetRead, "owner", nil)
	acl.GetStore().AddACL(acl.ResourceTypeDB, "other", "user", "guest", acl.PermissionDatasetRead, "owner", nil)
	if w := libraryPDFCall(PreviewLibraryPDF, "guest", req); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	acl.GetStore().AddACL(acl.ResourceTypeDB, "papers", "user", "guest", acl.PermissionDatasetUpload, "owner", nil)
	w := libraryPDFCall(ListLibraryPDFTargets, "guest", req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"dataset_id":"papers"`) || strings.Contains(w.Body.String(), `"dataset_id":"other"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	req = confirmLibraryPDFRequest(req, checkedLibraryPDF(t, PreviewLibraryPDF, "guest", req, "ready"), "guest")
	checkedLibraryPDF(t, ImportLibraryPDF, "guest", req, "imported")
	if err := db.Model(&orm.Dataset{}).Where("id='documents'").Update("tenant_id", "different").Error; err != nil {
		t.Fatal(err)
	}
	if w := libraryPDFCall(ImportLibraryPDF, "guest", req); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	checkLibraryPDFCounts(t, db, 1)
}
func TestLibraryPDFConcurrentRequest(t *testing.T) {
	db, req := libraryPDFFixture(t)
	req = confirmLibraryPDFRequest(req, checkedLibraryPDF(t, PreviewLibraryPDF, "owner", req, "ready"), "race")
	var wg sync.WaitGroup
	result := make([]*httptest.ResponseRecorder, 4)
	for i := range result {
		wg.Add(1)
		go func() {
			defer wg.Done()
			item := req
			if i > 1 {
				item.Key = "other"
			}
			result[i] = libraryPDFCall(ImportLibraryPDF, "owner", item)
		}()
	}
	wg.Wait()
	for _, w := range result {
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if result[0].Body.String() != result[1].Body.String() || result[2].Body.String() != result[3].Body.String() {
		t.Fatal("non-idempotent replay")
	}
	checkLibraryPDFCounts(t, db, 1)
}

func TestLibraryPDFRollbackAndProcessingReceipt(t *testing.T) {
	db, req := libraryPDFFixture(t)
	if err := db.Model(&orm.Dataset{}).Where("id='papers'").Update("processing_level", "indexed").Error; err != nil {
		t.Fatal(err)
	}
	req = confirmLibraryPDFRequest(req, checkedLibraryPDF(t, PreviewLibraryPDF, "owner", req, "ready"), "rollback")
	if err := db.Exec("CREATE TRIGGER block_receipt BEFORE INSERT ON paper_library_attachments BEGIN SELECT RAISE(ABORT,'intentional abort'); END").Error; err != nil {
		t.Fatal(err)
	}
	if w := libraryPDFCall(ImportLibraryPDF, "owner", req); w.Code != 503 || strings.Contains(w.Body.String(), "intentional") {
		t.Fatal(w.Code, w.Body.String())
	}
	checkLibraryPDFCounts(t, db, 0)
	for _, row := range []any{&orm.AsyncJob{}, &orm.AcademicWork{}, &orm.PaperImportBatch{}, &orm.PaperImportItem{}} {
		var count int64
		if err := db.Model(row).Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("uncommitted %T retained %d", row, count)
		}
	}
	if err := db.Exec("DROP TRIGGER block_receipt").Error; err != nil {
		t.Fatal(err)
	}
	out := checkedLibraryPDF(t, ImportLibraryPDF, "owner", req, "imported")
	req.AllowVariant = true
	if w := libraryPDFCall(ImportLibraryPDF, "owner", req); w.Code != 409 || !strings.Contains(w.Body.String(), "IDEMPOTENCY_CONFLICT") {
		t.Fatal(w.Code, w.Body.String())
	}
	w := libraryRequest(t, "GET", "/imports/"+out.BatchID+"?view=operations", "papers", "owner", nil)
	var page struct {
		Operation ImportOperation       `json:"operation"`
		Items     []ImportOperationItem `json:"items"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || page.Operation.Summary.Ready != 1 || len(page.Items) != 1 || page.Items[0].CurrentState != "ready" {
		t.Fatalf("persistent receipt %d %s", w.Code, w.Body.String())
	}
}
func TestLibraryPDFNoImplicitLegacyConversion(t *testing.T) {
	db, req := libraryPDFFixture(t)
	if err := db.Create(&orm.PaperLibrary{DatasetID: "papers", DataJSON: marshal(map[string]any{})}).Error; err != nil {
		t.Fatal(err)
	}
	if w := libraryPDFCall(ListLibraryPDFTargets, "owner", req); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := libraryPDFCall(PreviewLibraryPDF, "owner", req); w.Code != 409 || !strings.Contains(w.Body.String(), "CONFLICT") {
		t.Fatal(w.Code, w.Body.String())
	}
	var count int64
	if err := db.Model(&orm.PaperLibraryLegacyState{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatal("preview altered legacy data", count, err)
	}
	checkLibraryPDFCounts(t, db, 0)
}
func TestLibraryPDFOriginalNameAndArxivHints(t *testing.T) {
	db, req := libraryPDFFixture(t)
	if err := db.Model(&orm.Document{}).Where("id='doc'").Update("display_name", "renamed-2407.08608v1.pdf").Error; err != nil {
		t.Fatal(err)
	}
	checkedLibraryPDF(t, ImportLibraryPDF, "owner", confirmLibraryPDFRequest(req, checkedLibraryPDF(t, PreviewLibraryPDF, "owner", req, "ready"), "renamed"), "imported")
	for i, name := range map[string]string{"name": "FA3.pdf", "arxiv": "2407.08608v2 new.pdf"} {
		seedLibraryPDF(t, db, i, name, "changed")
		req.Document = i
		checkedLibraryPDF(t, PreviewLibraryPDF, "owner", req, "variant")
	}
	seedLibraryPDF(t, db, "same", "unrelated-name.pdf", "v1")
	req.Document = "same"
	checkedLibraryPDF(t, PreviewLibraryPDF, "owner", req, "already_present")
	req = confirmLibraryPDFRequest(req, checkedLibraryPDF(t, PreviewLibraryPDF, "owner", req, "already_present"), "ready")
	if err := db.Model(&orm.Document{}).Where("id='same'").Update("display_name", "after.pdf").Error; err != nil {
		t.Fatal(err)
	}
	if w := libraryPDFCall(ImportLibraryPDF, "owner", req); w.Code != 409 || !strings.Contains(w.Body.String(), "SOURCE_CHANGED") {
		t.Fatal(w.Code, w.Body.String())
	}
	checkLibraryPDFCounts(t, db, 1)
}

func TestLibraryPDFMissingTargetDigestUsesSizeThenVerifiesBytes(t *testing.T) {
	db, req := libraryPDFFixture(t)
	checkedLibraryPDF(t, ImportLibraryPDF, "owner", confirmLibraryPDFRequest(req, checkedLibraryPDF(t, PreviewLibraryPDF, "owner", req, "ready"), "setup"), "imported")
	if err := db.Model(&orm.AcademicWorkDocument{}).Where("dataset_id='papers'").Update("content_sha256", "").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.UploadedFile{}).Where("dataset_id='papers'").Update("content_hash", "").Error; err != nil {
		t.Fatal(err)
	}
	seedLibraryPDF(t, db, "another", "renamed.pdf", "v1")
	req.Document = "another"
	checkedLibraryPDF(t, PreviewLibraryPDF, "owner", req, "already_present")
	seedLibraryPDF(t, db, "further", "third.pdf", "v2")
	req.Document = "further"
	checkedLibraryPDF(t, PreviewLibraryPDF, "owner", req, "ready")
}
