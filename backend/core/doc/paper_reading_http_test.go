package doc

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/gorilla/mux"
	"lazymind/core/algo"
	"lazymind/core/common/orm"
	"lazymind/core/pdfir"
	"lazymind/core/readingpolicy"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPaperReadingHTTPACLCacheAndSourceFreshness(t *testing.T) {
	installOriginalSourceTransport(t)
	db := newDocumentTestDB(t)
	db.AutoMigrate(&orm.AsyncJob{})
	seedDocumentListDataset(t, db, "ds", "owner")
	seedDocumentListDoc(t, db, "ds", "doc", "paper.pdf", time.Now(), "owner", nil)
	source := filepath.Join(t.TempDir(), "paper.pdf")
	os.WriteFile(source, []byte("%PDF-original"), 0600)
	db.Model(&orm.Document{}).Where("id = ?", "doc").Update("ext", mustJSON(documentExt{StoredPath: source, OriginalFilename: "paper.pdf"}))
	hash, _ := pdfir.SourceHash(source)
	d := pdfir.Document{Version: 1, ProjectionVersion: pdfir.ProjectionVersion, SourceSHA256: hash, CoordinateSpace: "normalized_top_left", Blocks: []pdfir.Block{{ID: "p", Type: "text", Text: "An original paragraph.", Page: 0}, {ID: "p2", Type: "text", Text: "Another paragraph.", Page: 1}, {ID: "v", Type: "image", Page: 0, Image: &pdfir.Image{Captions: []string{"Figure 1: Architecture"}}}, {ID: "v2", Type: "table", Page: 1, Table: &pdfir.Table{Captions: []string{"Table 1: Results"}}}}}
	irpath := filepath.Join(t.TempDir(), "ir.json")
	os.WriteFile(irpath, mustJSON(d), 0600)
	db.Create(&orm.AsyncJob{ID: "job", JobType: pdfIRJobType, ResourceType: "document_pdf_ir", ResourceID: pdfIRResource("ds", "doc"), Status: "succeeded", PayloadJSON: mustJSON(pdfIRPayload{Revision: pdfir.Revision, SourceSHA256: hash}), ResultJSON: mustJSON(pdfIRResult{IRPath: irpath}), CreatedAt: time.Now()})
	calls := 0
	var generationErr error
	modelLoads := 0
	change := false
	revoke := false
	model := "one"
	modelUnavailable := false
	h := paperReadingHandler{model: formulaExplanationHandler{loadModel: func(context.Context, string) (map[string]any, string, string, error) {
		modelLoads++
		if modelUnavailable {
			return nil, "", "", errors.New("unavailable")
		}
		return map[string]any{"llm": "selected"}, model, "selected", nil
	}, generate: func(ctx context.Context, content, instruction string, cfg map[string]any) (string, error) {
		calls++
		if generationErr != nil {
			return "", generationErr
		}
		if revoke {
			db.Model(&orm.Dataset{}).Where("id = ?", "ds").Update("create_user_id", "other")
		}
		if change {
			os.WriteFile(source, []byte("%PDF-changed"), 0600)
		}
		if !strings.Contains(content, "original paragraph") && !strings.Contains(content, "Another paragraph") && !strings.Contains(content, "Table 1: Results") {
			t.Error("authoritative context missing")
		}
		if instruction != "paper.visual.explain" || (!strings.Contains(content, `"language":"zh"`) && !strings.Contains(content, `"language":"en"`)) {
			t.Error("visual task or language missing")
		}
		return `{"summary":"Contextual explanation","observations":[{"text":"Architecture","evidence_ids":["v"]}]}`, nil
	}}}
	block := "v"
	url := "/"
	call := func(user, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", url, strings.NewReader(body))
		r.Header.Set("X-User-Id", user)
		r = mux.SetURLVars(r, map[string]string{"dataset": "ds", "document": "doc", "block": block})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	url = "/?cached_only=true"
	if w := call("owner", `{}`); w.Code != 204 || modelLoads != 0 || calls != 0 {
		t.Fatalf("cold lookup generated work: status %d loads %d calls %d", w.Code, modelLoads, calls)
	}
	url = "/"
	for _, timeoutErr := range []error{context.DeadlineExceeded, &algo.StructuredTaskError{Code: "request_timeout"}} {
		generationErr = timeoutErr
		if w := call("owner", `{}`); w.Code != 504 || !strings.Contains(w.Body.String(), `"error_code":"request_timeout"`) {
			t.Fatalf("visual generation timeout lost classification: %d %s", w.Code, w.Body)
		}
	}
	generationErr = nil
	calls, modelLoads = 0, 0
	if w := call("stranger", `{}`); w.Code != 404 || calls != 0 {
		t.Fatal("unauthorized generation")
	}
	if w := call("owner", `{"language":"fr"}`); w.Code != 400 || calls != 0 {
		t.Fatal("invalid language accepted")
	}
	if w := call("owner", `{} {}`); w.Code != 400 || calls != 0 {
		t.Fatal("extra JSON accepted")
	}
	for _, bad := range []any{"", strings.Repeat("a", 63), strings.Repeat("g", 64), 42, nil} {
		body := string(mustJSON(map[string]any{"source_sha256": bad}))
		if w := call("owner", body); w.Code != 400 || modelLoads != 0 {
			t.Fatalf("invalid source hash accepted: %v %d", bad, w.Code)
		}
	}
	mismatch := string(mustJSON(map[string]any{"source_sha256": strings.Repeat("a", 64)}))
	if w := call("owner", mismatch); w.Code != 409 || modelLoads != 0 || calls != 0 {
		t.Fatalf("stale reader reached model/cache: status=%d loads=%d", w.Code, modelLoads)
	}
	{
		original := block
		block = "p"
		if w := call("owner", string(mustJSON(map[string]any{"source_sha256": strings.ToUpper(hash)}))); w.Code != 404 || calls != 0 {
			t.Fatal("wrong block kind generated")
		}
		block = original
	}
	w := call("owner", `{}`)
	if w.Code != 200 || calls != 1 {
		t.Fatalf("generation failed: %d %s", w.Code, w.Body)
	}
	var authoritative struct {
		Data struct {
			SourceSHA256 string `json:"source_sha256"`
		} `json:"data"`
	}
	json.Unmarshal(w.Body.Bytes(), &authoritative)
	if authoritative.Data.SourceSHA256 != hash {
		t.Fatal("response hash not authoritative")
	}
	url = "/?cached_only=true"
	if w := call("owner", `{}`); w.Code != 200 || w.Header().Get("X-Paper-Cache") != "hit" || calls != 1 {
		t.Fatalf("saved study was not restored: %d %s", w.Code, w.Body)
	}
	block = "v2"
	if w := call("owner", `{}`); w.Code != 204 || calls != 1 {
		t.Fatal("other block reused the saved study or started generation")
	}
	block, url = "v", "/"
	filepath.WalkDir(filepath.Join(filepath.Dir(source), ".lazymind-artifacts", "paper-reading"), func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() && strings.HasSuffix(path, ".json") {
			raw, _ := os.ReadFile(path)
			var cached map[string]any
			json.Unmarshal(raw, &cached)
			cached["source_sha256"] = "forged cached hash"
			os.WriteFile(path, mustJSON(cached), 0600)
		}
		return nil
	})
	if w := call("owner", string(mustJSON(map[string]any{"source_sha256": hash}))); w.Code != 200 || calls != 1 {
		t.Fatal("cache miss")
	} else {
		json.Unmarshal(w.Body.Bytes(), &authoritative)
		if authoritative.Data.SourceSHA256 != hash {
			t.Fatal("cached source hash trusted")
		}
		if !strings.Contains(w.Body.String(), `"model":"selected"`) {
			t.Fatal("cached generation model lost")
		}
	}
	{
		policy := readingpolicy.Defaults()
		policy.Preset = "custom"
		policy.Modes[readingpolicy.AIStudy] = readingpolicy.Disabled
		if _, err := readingpolicy.Save(context.Background(), db.DB, "owner", policy); err != nil {
			t.Fatal(err)
		}
		if w := call("owner", `{"force":true}`); w.Code != 403 || calls != 1 {
			t.Fatal("disabled visual force reached generation")
		}
		modelUnavailable = true
		loads := modelLoads
		if w := call("owner", `{}`); w.Code != 200 || modelLoads != loads {
			t.Fatal("cached visual requires a live model")
		}
		modelUnavailable = false
		policy.Preset = "demand"
		if _, err := readingpolicy.Save(context.Background(), db.DB, "owner", policy); err != nil {
			t.Fatal(err)
		}
	}
	beforeLoads := modelLoads
	if w := call("owner", mismatch); w.Code != 409 || calls != 1 || modelLoads != beforeLoads {
		t.Fatal("stale source reached existing cache")
	}

	if w := call("owner", `{"force":true}`); w.Code != 200 || calls != 2 {
		t.Fatal("force ignored")
	}
	if w := call("owner", `{"language":"en"}`); w.Code != 200 || calls != 3 {
		t.Fatal("language cache reused")
	}
	model = "two"
	expectedCalls := 3
	if w := call("owner", `{}`); w.Code != 200 || calls != expectedCalls {
		t.Fatal("incorrect model cache policy")
	}
	{
		original := block
		block = "v2"
		if w := call("owner", `{}`); w.Code != 200 || calls != expectedCalls+1 {
			t.Fatalf("block-specific cache reused: %d %s", w.Code, w.Body)
		}
		block = original
	}
	revoke = true
	if w := call("owner", `{"force":true}`); w.Code != 404 {
		t.Fatalf("revoked ACL returned generated result: %d", w.Code)
	}
	revoke = false
	db.Model(&orm.Dataset{}).Where("id = ?", "ds").Update("create_user_id", "owner")
	change = true
	if w := call("owner", `{"force":true}`); w.Code != 409 {
		t.Fatalf("stale generated result returned: %d %s", w.Code, w.Body)
	}
	if w := call("owner", `{}`); w.Code != 409 {
		t.Fatal("stale source cache returned")
	}
}
