package doc

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"lazymind/core/common/orm"
	"lazymind/core/pdfir"
)

// Direct handler tests bypass the route's entry guard. Inject changes at the
// second identity verification, after decoding but before disclosure.
func installEvidenceIdentity(t *testing.T, beforeReply func()) {
	t.Helper()
	t.Setenv("LAZYMIND_AUTH_SERVICE_URL", "http://auth.test")
	previous := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/authservice/auth/validate" {
			return testJSONResponse(404, "{}"), nil
		}
		if beforeReply != nil {
			beforeReply()
		}
		switch r.Header.Get("Authorization") {
		case "Bearer revoked":
			return testJSONResponse(200, `{"sub":"owner","permissions":["qa.read"]}`), nil
		case "Bearer wrong-tenant":
			return testJSONResponse(200, `{"sub":"owner","tenant_id":"another","permissions":["document.read"]}`), nil
		case "Bearer owner":
			return testJSONResponse(200, `{"data":{"sub":"owner","permissions":["document.read"]}}`), nil
		default:
			return testJSONResponse(200, `{"sub":"stranger","permissions":["document.read"]}`), nil
		}
	})
	t.Cleanup(func() { http.DefaultTransport = previous })
}

func TestOriginalEvidenceSourceBoundaries(t *testing.T) {
	t.Setenv("LAZYMIND_UPLOAD_ROOT", t.TempDir())
	path := filepath.Join(uploadRoot(), "test.pdf")
	outside := filepath.Join(t.TempDir(), "test.pdf")
	link := filepath.Join(uploadRoot(), "link.pdf")
	for _, p := range []string{path, outside} {
		if err := os.WriteFile(p, []byte("%PDF-one"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	for _, ext := range []documentExt{
		{StoredPath: outside}, {StoredPath: link}, {StoredPath: path, SourceStoredPath: outside},
		{StoredPath: path, ParseStoredPath: outside}, {StoredPath: path, FileSize: 42},
		{StoredPath: path, PrebuiltSourceURL: "https://example.org"}, {StoredPath: path, ConvertRequired: true},
	} {
		if _, ok := inspectEvidenceSource(t.Context(), &orm.Document{Ext: mustJSON(ext)}); ok {
			t.Fatalf("accepted %+v", ext)
		}
	}
	raw := orm.Document{Ext: mustJSON(documentExt{StoredPath: dockerUploadRootMarker + "/test.pdf"})}
	row := raw
	snapshot, ok := inspectEvidenceSource(t.Context(), &row)
	hash, err := pdfir.SourceHash(path)
	if !ok || err != nil || snapshot.digest != hash || snapshot.path != path || snapshot.rowHash != resourceHash(raw) {
		t.Fatal("local path or digest not bound to original row")
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, ok := inspectEvidenceSource(cancelled, &row); ok {
		t.Fatal("canceled source read")
	}
}

func TestOriginalEvidenceRechecksBeforeReply(t *testing.T) {
	t.Setenv("LAZYMIND_UPLOAD_ROOT", t.TempDir())
	db := newDocumentTestDB(t)
	seedDocumentListDataset(t, db, "ds", "owner")
	path := filepath.Join(uploadRoot(), "paper.pdf")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(path, []byte("%PDF-one"), 0600))
	must(db.AutoMigrate(&orm.AsyncJob{}))
	seedDocumentListDoc(t, db, "ds", "doc", "paper.pdf", time.Now(), "owner", mustJSON(documentExt{StoredPath: path}))
	hash, err := pdfir.SourceHash(path)
	must(err)
	irpath := filepath.Join(t.TempDir(), "ir.json")
	must(os.WriteFile(irpath, mustJSON(pdfir.Document{SourceSHA256: hash, Version: 1, Pages: []pdfir.Page{{Index: 0}}, Blocks: []pdfir.Block{{Page: 0, Type: "text", Text: "Wind calibration result"}}}), 0600))
	must(db.Create(&orm.AsyncJob{ID: "job", JobType: pdfIRJobType, ResourceType: "document_pdf_ir", ResourceID: pdfIRResource("ds", "doc"), Status: "succeeded", PayloadJSON: mustJSON(pdfIRPayload{Revision: pdfir.Revision, DatasetID: "ds", DocumentID: "doc", SourceSHA256: hash}), ResultJSON: mustJSON(pdfIRResult{IRPath: irpath}), CreatedAt: time.Now()}).Error)
	var inject func()
	installEvidenceIdentity(t, func() {
		if inject != nil {
			inject()
			inject = nil
		}
	})
	call := func(token string, status int, expected string, change func()) {
		t.Helper()
		inject = change
		r := httptest.NewRequest("POST", "/", bytes.NewReader(mustJSON(map[string]any{"query": "wind", "sources": []OriginalEvidenceFile{{ID: "doc"}}})))
		r.Header.Set("X-User-Id", "owner")
		r.Header.Set("Authorization", "Bearer "+token)
		r = mux.SetURLVars(r, map[string]string{"dataset": "ds"})
		w := httptest.NewRecorder()
		findOriginalEvidence(w, r)
		body := w.Body.String()
		if inject != nil || w.Code != status || !strings.Contains(body, expected) || expected != "calibration" && (strings.Contains(body, "calibration") || strings.Contains(body, hash)) {
			t.Fatalf("expected %d %s: %d %s", status, expected, w.Code, body)
		}
	}
	call("owner", 200, "calibration", nil)
	for _, token := range []string{"revoked", "wrong-tenant", "stranger"} {
		call(token, 403, "", nil)
	}
	call("owner", 200, "changed", func() {
		replacement := filepath.Join(uploadRoot(), "replacement.pdf")
		must(os.WriteFile(replacement, []byte("%PDF-two"), 0600))
		must(os.Rename(replacement, path))
	})
	must(os.WriteFile(path, []byte("%PDF-one"), 0600))
	call("owner", 200, "changed", func() {
		must(db.Model(&orm.Document{}).Where("id=?", "doc").Update("resource_version", 42).Error)
	})
	call("owner", 200, "unavailable", func() {
		must(db.Model(&orm.Document{}).Where("id=?", "doc").Update("dataset_id", "other").Error)
	})
	must(db.Model(&orm.Document{}).Where("id=?", "doc").Update("dataset_id", "ds").Error)
	call("owner", 200, "unavailable", func() {
		must(db.Model(&orm.Document{}).Where("id=?", "doc").Update("deleted_at", time.Now()).Error)
	})
}
