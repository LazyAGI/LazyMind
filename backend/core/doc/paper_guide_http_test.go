package doc

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gorilla/mux"
	"github.com/rs/zerolog"
	"gorm.io/gorm"
	"lazymind/core/acl"
	"lazymind/core/asyncjob"
	"lazymind/core/common/orm"
	applog "lazymind/core/log"
	"lazymind/core/paperguide"
	"lazymind/core/pdfir"
	"lazymind/core/readingpolicy"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func guideHTTPFixture(t *testing.T) (*orm.DB, string, string) {
	t.Helper()
	installOriginalSourceTransport(t)
	t.Setenv("LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN", "test-internal")
	previous := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/identity/internal") {
			parts := strings.Split(r.URL.Path, "/")
			user := parts[len(parts)-3]
			return testJSONResponse(200, `{"sub":"`+user+`","tenant_id":"default","role":"user"}`), nil
		}
		return previous.RoundTrip(r)
	})
	t.Cleanup(func() { http.DefaultTransport = previous })
	db := newDocumentTestDB(t)
	if e := db.AutoMigrate(&orm.AsyncJob{}, &orm.PaperGuide{}, &orm.PaperGuideRevision{}, &orm.PaperGuideStep{}, &orm.PaperGuideProgress{}, &orm.UserModelProvider{}, &orm.UserModelProviderGroup{}, &orm.UserModelProviderGroupModel{}, &orm.UserSelectedModel{}); e != nil {
		t.Fatal(e)
	}
	seedDocumentListDataset(t, db, "guide-ds", "owner")
	db.Model(&orm.Dataset{}).Where("id = ?", "guide-ds").Update("scene", "academic_papers")
	seedDocumentListDoc(t, db, "guide-ds", "guide-doc", "paper.pdf", time.Now(), "owner", nil)
	source := filepath.Join(t.TempDir(), "paper.pdf")
	if e := os.WriteFile(source, []byte("%PDF-guide-source"), 0600); e != nil {
		t.Fatal(e)
	}
	db.Model(&orm.Document{}).Where("id = ?", "guide-doc").Update("ext", mustJSON(documentExt{StoredPath: source, OriginalFilename: "paper.pdf"}))
	hash, _ := pdfir.SourceHash(source)
	rawArchive, ir := guidePrecisionFixture(t, hash)
	path := filepath.Join(t.TempDir(), "ir.json")
	if e := os.WriteFile(path, mustJSON(ir), 0600); e != nil {
		t.Fatal(e)
	}
	rawPath := filepath.Join(filepath.Dir(path), "mineru-result.zip")
	os.WriteFile(rawPath, rawArchive, 0600)
	db.Create(&orm.AsyncJob{ID: "guide-ir", JobType: pdfIRJobType, ResourceType: "document_pdf_ir", ResourceID: pdfIRResource("guide-ds", "guide-doc"), Status: "succeeded", PayloadJSON: mustJSON(pdfIRPayload{Revision: pdfir.Revision, DatasetID: "guide-ds", DocumentID: "guide-doc", SourceSHA256: hash}), ResultJSON: mustJSON(pdfIRResult{IRPath: path, RawPath: rawPath}), CreatedAt: time.Now()})
	for _, row := range []any{&orm.UserModelProvider{ID: "p", Name: "OpenAI", BaseModel: orm.BaseModel{CreateUserID: "owner"}}, &orm.UserModelProviderGroup{ID: "g", UserModelProviderID: "p", BaseURL: "https://fixture.invalid/v1", APIKey: "secret-do-not-persist", IsVerified: true, BaseModel: orm.BaseModel{CreateUserID: "owner"}}, &orm.UserModelProviderGroupModel{ID: "a", UserModelProviderID: "p", UserModelProviderGroupID: "g", ProviderName: "OpenAI", Name: "first", ModelType: "llm", BaseModel: orm.BaseModel{CreateUserID: "owner"}}, &orm.UserModelProviderGroupModel{ID: "b", UserModelProviderID: "p", UserModelProviderGroupID: "g", ProviderName: "OpenAI", Name: "second", ModelType: "llm", BaseModel: orm.BaseModel{CreateUserID: "owner"}}, &orm.UserSelectedModel{UserID: "owner", ModelKey: "llm", UserModelProviderGroupModelID: "a"}} {
		if e := db.Create(row).Error; e != nil {
			t.Fatal(e)
		}
	}
	return db, hash, source
}
func guideRequest(method, body, user string, vars map[string]string) *http.Request {
	r := httptest.NewRequest(method, "/", strings.NewReader(body))
	r.Header.Set("X-User-Id", user)
	if vars == nil {
		vars = map[string]string{}
	}
	vars["dataset"] = "guide-ds"
	vars["document"] = "guide-doc"
	return mux.SetURLVars(r, vars)
}
func TestPaperGuideHTTPDefaultAvailabilityReuseModelOverrideAndACL(t *testing.T) {
	db, hash, _ := guideHTTPFixture(t)
	req := `{"language":"zh","expected_source_hash":"` + hash + `","model_ref":"own:b","idempotency_key":"one"}`
	call := func(user string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		GeneratePaperGuide(w, guideRequest("POST", req, user, nil))
		return w
	}
	get := httptest.NewRecorder()
	GetPaperGuide(get, guideRequest("GET", "", "owner", nil))
	var status struct {
		Data paperguide.StatusResponse `json:"data"`
	}
	if err := json.Unmarshal(get.Body.Bytes(), &status); get.Code != 200 || err != nil || !status.Data.Enabled {
		t.Fatalf("guide unavailable by default: %d %s", get.Code, get.Body)
	}
	w := call("owner")
	if w.Code != 202 {
		t.Fatalf("generate: %d %s", w.Code, w.Body)
	}
	var envelope struct {
		Data paperguide.RevisionView `json:"data"`
	}
	if e := json.Unmarshal(w.Body.Bytes(), &envelope); e != nil {
		t.Fatal(e)
	}
	if envelope.Data.Model.Ref != "own:b" {
		t.Fatal("ignored per-run model")
	}
	p, e := readingpolicy.Load(t.Context(), db.DB, "owner")
	if e != nil || p.StudyModelRef != "" {
		t.Fatal("changed global preferences")
	}
	var revision orm.PaperGuideRevision
	db.Where("id = ?", envelope.Data.ID).Take(&revision)
	if strings.Contains(revision.ModelJSON, "secret") || strings.Contains(w.Body.String(), "fixture.invalid") {
		t.Fatal("secret or endpoint leaked")
	}
	if w = call("owner"); w.Code != 200 {
		t.Fatalf("cached guide unavailable: %d %s", w.Code, w.Body)
	}
	if w = call("stranger"); w.Code != 404 {
		t.Fatalf("cross-owner access: %d %s", w.Code, w.Body)
	}
	get = httptest.NewRecorder()
	GetPaperGuide(get, guideRequest("GET", "", "owner", nil))
	if get.Code != 200 || get.Header().Get("ETag") == "" {
		t.Fatalf("status %d %s", get.Code, get.Body)
	}
	r := guideRequest("GET", "", "owner", nil)
	r.Header.Set("If-None-Match", get.Header().Get("ETag"))
	get = httptest.NewRecorder()
	GetPaperGuide(get, r)
	if get.Code != 304 {
		t.Fatal("ETag not honored")
	}
	oldETag := r.Header.Get("If-None-Match")
	db.Model(&orm.PaperGuideRevision{}).Where("id = ?", revision.ID).Update("calls_used", 3)
	changed := httptest.NewRecorder()
	GetPaperGuide(changed, r)
	if changed.Code != 200 || changed.Header().Get("ETag") == oldETag {
		t.Fatal("ETag hid a changed request budget")
	}
	db.Model(&orm.Document{}).Where("id = ?", "guide-doc").Update("deleted_at", time.Now())
	get = httptest.NewRecorder()
	GetPaperGuide(get, guideRequest("GET", "", "owner", nil))
	if get.Code != 404 {
		t.Fatal("deleted document readable")
	}
}

func TestPaperGuideHTTPRevalidatesStatusWhenOnlyCurrentIRChanges(t *testing.T) {
	db, hash, _ := guideHTTPFixture(t)
	generated := httptest.NewRecorder()
	GeneratePaperGuide(generated, guideRequest("POST", `{"expected_source_hash":"`+hash+`","model_ref":"own:a","idempotency_key":"revalidate"}`, "owner", nil))
	var initial struct {
		Data paperguide.RevisionView `json:"data"`
	}
	if e := json.Unmarshal(generated.Body.Bytes(), &initial); generated.Code != http.StatusAccepted || e != nil {
		t.Fatalf("generate: %d %s", generated.Code, generated.Body)
	}
	if e := db.Model(&orm.PaperGuideRevision{}).Where("id = ?", initial.Data.ID).Updates(map[string]any{"status": "complete", "stage": "completed"}).Error; e != nil {
		t.Fatal(e)
	}
	if e := db.Model(&orm.PaperGuide{}).Where("candidate_revision_id = ?", initial.Data.ID).Updates(map[string]any{"published_revision_id": initial.Data.ID, "candidate_revision_id": ""}).Error; e != nil {
		t.Fatal(e)
	}
	revision := func() paperguide.RevisionResponse {
		t.Helper()
		r := guideRequest("GET", "", "owner", map[string]string{"revision": initial.Data.ID})
		r.URL.RawQuery = "after_version=" + strconv.FormatInt(initial.Data.Version, 10)
		w := httptest.NewRecorder()
		GetPaperGuideRevision(w, r)
		var out struct {
			Data paperguide.RevisionResponse `json:"data"`
		}
		if e := json.Unmarshal(w.Body.Bytes(), &out); w.Code != http.StatusOK || e != nil {
			t.Fatalf("revision: %d %s", w.Code, w.Body)
		}
		return out.Data
	}
	status := func(etag string) *httptest.ResponseRecorder {
		r := guideRequest("GET", "", "owner", nil)
		r.Header.Set("If-None-Match", etag)
		w := httptest.NewRecorder()
		GetPaperGuide(w, r)
		return w
	}
	first := status("")
	tag := first.Header().Get("ETag")
	if first.Code != http.StatusOK || tag == "" || !revision().SourceCurrent {
		t.Fatalf("initial current source: %d %s", first.Code, first.Body)
	}
	if unchanged := status(tag); unchanged.Code != http.StatusNotModified || unchanged.Body.Len() != 0 {
		t.Fatalf("unchanged conditional status: %d %s", unchanged.Code, unchanged.Body)
	}

	// Point the synthetic parser job at a new verified projection for the same
	// PDF. Neither the old artifacts nor the stored guide rows change.
	var job orm.AsyncJob
	if e := db.Where("id = ?", "guide-ir").Take(&job).Error; e != nil {
		t.Fatal(e)
	}
	var artifact pdfIRResult
	if e := json.Unmarshal(job.ResultJSON, &artifact); e != nil {
		t.Fatal(e)
	}
	archive, ir := guidePrecisionFixtureWithBodyBox(t, hash, "85")
	dir := t.TempDir()
	artifact.IRPath = filepath.Join(dir, "ir.json")
	artifact.RawPath = filepath.Join(dir, "verified-upgrade.zip")
	if e := os.WriteFile(artifact.IRPath, mustJSON(ir), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(artifact.RawPath, archive, 0600); e != nil {
		t.Fatal(e)
	}
	if e := db.Model(&job).Update("result_json", mustJSON(artifact)).Error; e != nil {
		t.Fatal(e)
	}
	source, e := (paperGuideSource{}).Load(t.Context(), paperguide.Scope{OwnerID: "owner", DatasetID: "guide-ds", DocumentID: "guide-doc", Language: "zh"}, false)
	if e != nil || source.Hash != hash || source.Snapshot == nil || source.Snapshot.IRDigest == initial.Data.IRDigest {
		t.Fatalf("fixture did not change only the current IR: %+v %v", source, e)
	}
	changed := status(tag)
	newTag := changed.Header().Get("ETag")
	if changed.Code != http.StatusOK || newTag == "" || newTag == tag {
		t.Fatalf("conditional status hid the new IR: %d %s", changed.Code, changed.Body)
	}
	if changed.Body.String() != first.Body.String() {
		t.Fatalf("the existing public status representation changed: %s", changed.Body)
	}
	if delta := revision(); delta.SourceCurrent || delta.ID != initial.Data.ID || delta.Version != initial.Data.Version || delta.Run.Stage != "completed" || len(delta.Sections) != 0 {
		t.Fatalf("expected only stale currentness in the incremental revision: %+v", delta)
	}
	if unchanged := status(newTag); unchanged.Code != http.StatusNotModified || unchanged.Body.Len() != 0 {
		t.Fatalf("unchanged upgraded conditional status: %d %s", unchanged.Code, unchanged.Body)
	}
}
func TestPaperGuideReadOnlyMissingIRDoesNotEnqueueParse(t *testing.T) {
	db, _, _ := guideHTTPFixture(t)
	scope := paperguide.Scope{OwnerID: "owner", DatasetID: "guide-ds", DocumentID: "guide-doc", Language: "zh"}
	state, e := (paperGuideSource{}).Load(t.Context(), scope, false)
	if e != nil || state.Snapshot == nil {
		t.Fatalf("source: %v", e)
	}
	db.Delete(&orm.AsyncJob{}, "id = ?", "guide-ir")
	state, e = (paperGuideSource{}).Load(t.Context(), scope, false)
	if e != nil || state.Snapshot != nil {
		t.Fatal("missing IR should be read-only")
	}
	var n int64
	db.Model(&orm.AsyncJob{}).Count(&n)
	if n != 0 {
		t.Fatal("read triggered a parse")
	}
}

func TestPaperGuideModelFreezeIgnoresKeysButTracksProtocolAndSettings(t *testing.T) {
	db, _, _ := guideHTTPFixture(t)
	scope := paperguide.Scope{OwnerID: "owner", DatasetID: "guide-ds", DocumentID: "guide-doc", Language: "zh"}
	first, _, e := resolvePaperGuideModel(t.Context(), scope, "own:b")
	if e != nil {
		t.Fatal(e)
	}
	db.Model(&orm.UserModelProviderGroup{}).Where("id = ?", "g").Updates(map[string]any{"api_key": "rotated-secret", "credential_revision": 2})
	second, _, e := resolvePaperGuideModel(t.Context(), scope, "own:b")
	if e != nil || first != second {
		t.Fatal("key rotation changed frozen model")
	}
	db.Model(&orm.UserModelProviderGroup{}).Where("id = ?", "g").Update("base_url", "https://changed.invalid/v1")
	changed, _, e := resolvePaperGuideModel(t.Context(), scope, "own:b")
	if e != nil || changed.ParametersHash == first.ParametersHash {
		t.Fatal("endpoint change silently resumed")
	}
	safe := safeGuideModelConfig(map[string]any{"llm": map[string]any{"api_key": "secret", "source": "openai_responses", "base_url": "https://user:password@example.invalid/v1?api_key=secret&version=1", "advanced": map[string]any{"Authorization": "Bearer secret", "max_tokens": 512}}})
	raw, _ := json.Marshal(safe)
	if strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "password") || !strings.Contains(string(raw), "max_tokens") {
		t.Fatalf("unsafe/incorrect config projection %s", raw)
	}
}

func TestPaperGuideReaderCanGenerateButCannotPrepareMissingIR(t *testing.T) {
	db, hash, _ := guideHTTPFixture(t)
	if err := db.AutoMigrate(&orm.ACLModel{}, &orm.UserGroupModel{}, &orm.ACLGroupModel{}); err != nil {
		t.Fatal(err)
	}
	aclIndependenceGrant(t, db, "guide-ds", "reader", acl.PermissionDatasetRead)
	db.Model(&orm.UserSelectedModel{}).Where("user_id = ?", "owner").Update("share", true)
	body := `{"expected_source_hash":"` + hash + `","model_ref":"shared:a","idempotency_key":"reader-one"}`
	response := httptest.NewRecorder()
	GeneratePaperGuide(response, guideRequest("POST", body, "reader", nil))
	if response.Code != 202 {
		t.Fatalf("read-only generation: %d %s", response.Code, response.Body)
	}
	db.Delete(&orm.AsyncJob{}, "id = ?", "guide-ir")
	scope := paperguide.Scope{OwnerID: "reader", DatasetID: "guide-ds", DocumentID: "guide-doc", Language: "zh"}
	_, err := (paperGuideSource{}).Load(t.Context(), scope, true)
	if err != paperguide.ErrPreparation {
		t.Fatalf("read-only parser request: %v", err)
	}
	var count int64
	db.Model(&orm.AsyncJob{}).Where("job_type = ?", pdfIRJobType).Count(&count)
	if count != 0 {
		t.Fatal("reader enqueued a parser")
	}
	db.Delete(&orm.ACLModel{}, "resource_id = ? AND target_id = ?", "guide-ds", "reader")
	response = httptest.NewRecorder()
	GetPaperGuide(response, guideRequest("GET", "", "reader", nil))
	if response.Code != 404 {
		t.Fatal("revoked reader still read the guide")
	}
}

func TestPaperGuideGeneralPDFRejectsGenerationAndResume(t *testing.T) {
	db, hash, _ := guideHTTPFixture(t)
	db.Model(&orm.Dataset{}).Where("id = ?", "guide-ds").Update("scene", "general")
	body := `{"expected_source_hash":"` + hash + `","model_ref":"own:a","idempotency_key":"general"}`
	w := httptest.NewRecorder()
	GeneratePaperGuide(w, guideRequest("POST", body, "owner", nil))
	if w.Code != 403 {
		t.Fatalf("general PDF generated: %d %s", w.Code, w.Body)
	}
	var count int64
	db.Model(&orm.AsyncJob{}).Where("job_type = ?", paperguide.JobType).Count(&count)
	if count != 0 {
		t.Fatal("general PDF queued guide")
	}
	db.Model(&orm.Dataset{}).Where("id = ?", "guide-ds").Update("scene", "academic_papers")
	w = httptest.NewRecorder()
	GeneratePaperGuide(w, guideRequest("POST", body, "owner", nil))
	if w.Code != 202 {
		t.Fatalf("academic PDF rejected: %d %s", w.Code, w.Body)
	}
	var rev orm.PaperGuideRevision
	db.Take(&rev)
	db.Model(&orm.Dataset{}).Where("id = ?", "guide-ds").Update("scene", "general")
	calls := 0
	service := paperGuideService()
	service.Call = func(context.Context, string, map[string]any, map[string]any) (json.RawMessage, error) {
		calls++
		return nil, nil
	}
	_, err := service.Run(t.Context(), asyncjob.Job{ID: rev.JobID, PayloadJSON: mustJSON(paperguide.JobPayload{RevisionID: rev.ID, Epoch: rev.Epoch})}, guideCheckpointFence{db: db.DB})
	if err == nil || calls != 0 {
		t.Fatalf("ineligible stage invoked model: %d %v", calls, err)
	}
	w = httptest.NewRecorder()
	ResumePaperGuide(w, guideRequest("POST", "", "owner", map[string]string{"run": rev.ID}))
	if w.Code != 403 {
		t.Fatalf("ineligible resume: %d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	GetPaperGuide(w, guideRequest("GET", "", "owner", nil))
	if w.Code != 200 {
		t.Fatalf("historical read gated: %d %s", w.Code, w.Body)
	}
}

type guideCheckpointFence struct {
	db     *gorm.DB
	inside *bool
}

func (f guideCheckpointFence) WithLease(ctx context.Context, fn func(*gorm.DB) error) error {
	return f.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if f.inside != nil {
			*f.inside = true
			defer func() { *f.inside = false }()
		}
		return fn(tx)
	})
}
func (guideCheckpointFence) SetProgress(context.Context, int64, int64) error { return nil }
func (guideCheckpointFence) Heartbeat(context.Context) error                 { return nil }

func TestPaperGuideSharedReaderCheckpointDoesNotResolveGroupsInTransaction(t *testing.T) {
	db, hash, _ := guideHTTPFixture(t)
	if err := db.AutoMigrate(&orm.ACLModel{}, &orm.UserGroupModel{}, &orm.ACLGroupModel{}); err != nil {
		t.Fatal(err)
	}
	aclIndependenceGrant(t, db, "guide-ds", "reader", acl.PermissionDatasetRead)
	service := paperGuideService()
	scope := paperguide.Scope{OwnerID: "reader", DatasetID: "guide-ds", DocumentID: "guide-doc", Language: "zh"}
	rev, err := service.Repo.Create(t.Context(), paperguide.CreateRevision{Scope: scope, SourceSHA256: hash, Model: paperguide.ModelIdentity{ID: "fixture"}})
	if err != nil {
		t.Fatal(err)
	}
	inside := false
	type requestMarker struct{}
	ctx := context.WithValue(t.Context(), requestMarker{}, true)
	outsideAuth := 0
	previous := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if inside {
			t.Error("checkpoint made HTTP call while lease/domain transaction held")
		}
		outsideAuth++
		if strings.HasSuffix(r.URL.Path, "/groups/internal") && r.Context().Value(requestMarker{}) != true {
			t.Error("group resolution lost request context")
		}
		return previous.RoundTrip(r)
	})
	defer func() { http.DefaultTransport = previous }()
	fence := guideCheckpointFence{db.DB, &inside}
	if err = service.Repo.PutStep(ctx, fence, rev.ID, rev.Epoch, paperguide.StepWrite{Key: "fixture", InputHash: "h", Output: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if outsideAuth == 0 {
		t.Fatal("group membership was not prepared outside checkpoint")
	}
	db.Delete(&orm.ACLModel{}, "resource_id = ? AND target_id = ?", "guide-ds", "reader")
	err = service.Repo.PutStep(ctx, fence, rev.ID, rev.Epoch, paperguide.StepWrite{Key: "revoked", InputHash: "h", Output: json.RawMessage(`{}`)})
	if !errors.Is(err, paperguide.ErrForbidden) {
		t.Fatalf("revoked reader checkpoint: %v", err)
	}
}

func TestPaperGuideModelTokenLimitsUseConfiguredUnitsAndMinimum(t *testing.T) {
	db, _, _ := guideHTTPFixture(t)
	scope := paperguide.Scope{OwnerID: "owner", DatasetID: "guide-ds", DocumentID: "guide-doc", Language: "zh"}
	for _, tc := range []struct {
		window, input string
		want          int
	}{{"1M", "128K", 131072}, {"128K", "1M", 131072}, {"32768", "128K", 32768}, {"invalid", "64K", 65536}, {"", "", 32768}, {"999999999999999999999M", "", 32768}} {
		db.Model(&orm.UserModelProviderGroupModel{}).Where("id = ?", "a").Updates(map[string]any{"max_input_tokens": tc.window, "input_token_limit": tc.input})
		model, _, err := resolvePaperGuideModel(t.Context(), scope, "own:a")
		if err != nil || model.ContextTokens != tc.want {
			t.Fatalf("%s/%s: got %d want %d (%v)", tc.window, tc.input, model.ContextTokens, tc.want, err)
		}
	}
	for _, tc := range []struct {
		output  string
		overlap int
	}{{"32K", 0}, {"112K", 16 * 1024}} {
		db.Model(&orm.UserModelProviderGroupModel{}).Where("id = ?", "a").Updates(map[string]any{
			"max_input_tokens": "128K", "input_token_limit": "32K", "max_output_tokens": tc.output,
		})
		model, _, err := resolvePaperGuideModel(t.Context(), scope, "own:a")
		if err != nil || model.ContextTokens != 32*1024 || model.OutputReserveTokens != tc.overlap {
			t.Fatalf("output %s overlaps the input allowance by %d, got %+v (%v)", tc.output, tc.overlap, model, err)
		}
	}

}

func TestPaperGuideCatalogPathDoesNotReuseLegacySnapshot(t *testing.T) {
	_, hash, _ := guideHTTPFixture(t)
	scope := paperguide.Scope{OwnerID: "owner", DatasetID: "guide-ds", DocumentID: "guide-doc", Language: "zh"}
	state, err := (paperGuideSource{}).Load(t.Context(), scope, false)
	if err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(filepath.Dir(state.Path), hash+"-"+state.Snapshot.IRDigest+".json")
	if err = os.MkdirAll(filepath.Dir(legacyPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(legacyPath, []byte("legacy sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	state, err = (paperGuideSource{}).Load(t.Context(), scope, true)
	if err != nil || state.Path == legacyPath || !strings.Contains(state.Path, paperguide.SourceCatalogVersion) {
		t.Fatalf("snapshot cache mixed versions: %s %v", state.Path, err)
	}
	raw, err := os.ReadFile(legacyPath)
	if err != nil || string(raw) != "legacy sentinel" {
		t.Fatal("overwrote legacy file")
	}
	current, err := (paperGuideSource{}).Read(t.Context(), state.Path)
	if err != nil || paperguide.ValidateSnapshot(current, current.Identity, current.IRDigest) != nil {
		t.Fatal("new snapshot not verifiable")
	}
}

func TestPaperGuideOldContractReportsRegenerationWithoutSourceChange(t *testing.T) {
	db, hash, _ := guideHTTPFixture(t)
	body := `{"expected_source_hash":"` + hash + `","model_ref":"own:a","idempotency_key":"old-contract"}`
	w := httptest.NewRecorder()
	GeneratePaperGuide(w, guideRequest("POST", body, "owner", nil))
	if w.Code != 202 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var rev orm.PaperGuideRevision
	if err := db.Take(&rev).Error; err != nil {
		t.Fatal(err)
	}
	db.Model(&rev).Update("fingerprint", "legacy-contract")
	w = httptest.NewRecorder()
	ResumePaperGuide(w, guideRequest("POST", "", "owner", map[string]string{"run": rev.ID}))
	if w.Code != 409 || !strings.Contains(w.Body.String(), "paper_guide_regeneration_required") || !strings.Contains(w.Body.String(), "2004413") {
		t.Fatalf("wrong version error: %d %s", w.Code, w.Body)
	}
	w = httptest.NewRecorder()
	GetPaperGuide(w, guideRequest("GET", "", "owner", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "paper_guide_regeneration_required") {
		t.Fatalf("old candidate status: %d %s", w.Code, w.Body)
	}
	var jobs int64
	db.Model(&orm.AsyncJob{}).Where("job_type = ?", paperguide.JobType).Count(&jobs)
	if jobs != 1 {
		t.Fatal("old resume enqueued a new paid run")
	}
}

func TestPaperGuideHTTPQualityStopPreservesPublishedCheckpoints(t *testing.T) {
	const qualityCode = "paper_guide_review_required"
	for _, stage := range []string{"paused", "canceled"} {
		t.Run(stage, func(t *testing.T) {
			db, hash, _ := guideHTTPFixture(t)
			t.Setenv("LAZYMIND_CHAT_SERVICE_URL", "http://fixture.invalid")
			providerCalls := 0
			previous := http.DefaultTransport
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Hostname() == "fixture.invalid" {
					providerCalls++
					return nil, errors.New("unexpected model request")
				}
				return previous.RoundTrip(r)
			})
			t.Cleanup(func() { http.DefaultTransport = previous })
			call := func(handler http.HandlerFunc, method, body, user string, vars map[string]string) *httptest.ResponseRecorder {
				t.Helper()
				w := httptest.NewRecorder()
				handler(w, guideRequest(method, body, user, vars))
				return w
			}
			generate := func(key string, regenerate bool) {
				t.Helper()
				body := fmt.Sprintf(`{"expected_source_hash":%q,"model_ref":"own:a","idempotency_key":%q,"regenerate":%t}`, hash, key, regenerate)
				if w := call(GeneratePaperGuide, "POST", body, "owner", nil); w.Code != http.StatusAccepted {
					t.Fatalf("generate: %d %s", w.Code, w.Body)
				}
			}
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			generate("quality", false)
			var rev orm.PaperGuideRevision
			check(db.Take(&rev).Error)
			check(db.Model(&rev).Updates(map[string]any{
				"stage": "paused", "status": "partial", "error_code": qualityCode,
				"calls_used": 12, "planned_calls": 12, "correction_count": 1, "active_millis": 15000,
				"change_version": 6,
			}).Error)
			check(db.Model(&orm.AsyncJob{}).Where("id = ?", rev.JobID).Update("status", "failed").Error)
			check(db.Create(&orm.PaperGuideStep{
				ID: "plan", RevisionID: rev.ID, StepKey: "plan", InputHash: "frozen-plan", Epoch: rev.Epoch, Version: 1,
				OutputJSON: `{"questions":["Which result follows?"],"claims":[]}`,
			}).Error)
			bindings := []map[string]any{}
			for i, role := range paperguide.Roles() {
				version := 1
				if role == paperguide.RoleQuestion {
					version = 2
				}
				key := fmt.Sprintf("section:%s:v%d", role, version)
				block := paperguide.GuideBlock{
					ID: string(role) + "-block", Kind: "paragraph", Text: "Synthetic passage for " + string(role) + ".",
					Attribution: paperguide.AttributionPaper, ClaimIDs: []string{}, EvidenceIDs: []string{},
				}
				section := paperguide.GuideSection{
					Role: role, Title: string(role), Version: version, PublicationStatus: "published",
					Blocks: []paperguide.GuideBlock{block}, Claims: []paperguide.GuideClaim{}, ClaimIDs: []string{},
				}
				check(db.Create(&orm.PaperGuideStep{
					ID: key, RevisionID: rev.ID, StepKey: key, InputHash: "frozen-" + key, Epoch: rev.Epoch,
					OutputJSON: string(mustJSON(section)), Version: int64(i + 2), Published: true,
				}).Error)
				bindings = append(bindings, map[string]any{"key": key, "version": version})
			}
			check(db.Create(&orm.PaperGuideStep{
				ID: "whole-review", RevisionID: rev.ID, StepKey: "whole_review:1", InputHash: "frozen-review", Epoch: rev.Epoch,
				OutputJSON: `{"findings":[{"target_type":"block","target_id":"question-block","issue_type":"coherence","suggestion":"Clarify the result."}]}`,
				ReviewJSON: string(mustJSON(bindings)), Version: 6,
			}).Error)
			if stage == "canceled" {
				if w := call(CancelPaperGuide, "POST", "", "owner", map[string]string{"run": rev.ID}); w.Code != http.StatusOK {
					t.Fatalf("cancel: %d %s", w.Code, w.Body)
				}
			}
			type persisted struct {
				Guide    orm.PaperGuide
				Revision orm.PaperGuideRevision
				Steps    []orm.PaperGuideStep
				Jobs     []orm.AsyncJob
			}
			readPersisted := func() (got persisted) {
				t.Helper()
				check(db.Take(&got.Guide, "id = ?", rev.GuideID).Error)
				check(db.Take(&got.Revision, "id = ?", rev.ID).Error)
				check(db.Order("step_key").Find(&got.Steps, "revision_id = ?", rev.ID).Error)
				check(db.Order("id").Find(&got.Jobs).Error)
				return got
			}
			vars := map[string]string{"revision": rev.ID, "run": rev.ID}
			readRevision := func() paperguide.RevisionResponse {
				t.Helper()
				w := call(GetPaperGuideRevision, "GET", "", "owner", vars)
				var payload struct {
					Data paperguide.RevisionResponse `json:"data"`
				}
				if err := json.Unmarshal(w.Body.Bytes(), &payload); w.Code != http.StatusOK || err != nil {
					t.Fatalf("revision response: %d %s", w.Code, w.Body)
				}
				if !strings.Contains(w.Body.String(), `"resume_block_reason":"`+qualityCode+`"`) {
					t.Errorf("revision omitted the quality resume block")
				}
				return payload.Data
			}
			before := readPersisted()
			status := call(GetPaperGuide, "GET", "", "owner", nil)
			if status.Code != http.StatusOK || !strings.Contains(status.Body.String(), `"can_generate":true`) ||
				!strings.Contains(status.Body.String(), `"resume_block_reason":"`+qualityCode+`"`) {
				t.Errorf("status omitted the quality resume block or generation availability: %d %s", status.Code, status.Body)
			}
			revision := readRevision()
			if len(revision.Sections) != 4 || !revision.SourceCurrent || revision.Plan == nil || revision.ReviewSummary == nil ||
				revision.Sections[1].Key != "section:question:v2" || revision.Sections[1].PublicationStatus != "correction_required" ||
				revision.Run.Stage != stage || revision.Run.ErrorCode != qualityCode {
				t.Fatalf("incorrect quality-stop fixture: %+v", revision)
			}
			w := call(ResumePaperGuide, "POST", "", "stranger", vars)
			if w.Code != http.StatusNotFound || strings.Contains(w.Body.String(), qualityCode) {
				t.Errorf("resume bypassed access check: %d %s", w.Code, w.Body)
			}
			w = call(ResumePaperGuide, "POST", "", "owner", vars)
			if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"code":2004411`) ||
				!strings.Contains(w.Body.String(), `"error_code":"`+qualityCode+`"`) {
				t.Errorf("quality stop accepted or misclassified: %d %s", w.Code, w.Body)
			}
			if after := readPersisted(); !reflect.DeepEqual(before, after) {
				t.Errorf("rejected resume changed persisted state: guide epoch %d -> %d, revision epoch %d -> %d, jobs %d -> %d",
					before.Guide.Epoch, after.Guide.Epoch, before.Revision.Epoch, after.Revision.Epoch, len(before.Jobs), len(after.Jobs))
			}
			if after := readRevision(); !reflect.DeepEqual(revision, after) {
				t.Error("resume changed the readable revision")
			}
			if providerCalls != 0 {
				t.Errorf("resume dispatched %d provider requests", providerCalls)
			}
		})
	}
}

func TestPaperGuideHTTPResumePreservesExistingEligibility(t *testing.T) {
	for _, tc := range []struct {
		name, stage, code, change string
		status                    int
		wantCode                  string
	}{
		{"ordinary cancel", "canceled", "", "", 200, ""},
		{"transient timeout", "paused", "paper_guide_model_timeout", "", 200, ""},
		{"transient request failure", "paused", "paper_guide_model_request_failed", "", 200, ""},
		{"provider balance restored", "paused", "paper_guide_model_balance_exhausted", "", 200, ""},
		{"unknown error", "paused", "unknown_failure", "", 200, ""},
		{"changed model", "paused", "paper_guide_review_required", "model", 422, "paper_guide_model_unavailable"},
		{"changed source", "paused", "paper_guide_review_required", "source", 409, "paper_guide_source_changed"},
		{"old contract", "paused", "paper_guide_review_required", "contract", 409, "paper_guide_regeneration_required"},
		{"superseded candidate", "paused", "paper_guide_review_required", "candidate", 409, "paper_guide_conflict"},
		{"exhausted budget", "paused", "paper_guide_review_required", "budget", 422, "paper_guide_budget_exhausted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, hash, source := guideHTTPFixture(t)
			generate := func(key string, regenerate bool) {
				t.Helper()
				w := httptest.NewRecorder()
				body := fmt.Sprintf(`{"expected_source_hash":%q,"model_ref":"own:a","idempotency_key":%q,"regenerate":%t}`, hash, key, regenerate)
				GeneratePaperGuide(w, guideRequest("POST", body, "owner", nil))
				if w.Code != http.StatusAccepted {
					t.Fatalf("generate: %d %s", w.Code, w.Body)
				}
			}
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			generate("resume-control", false)
			var rev orm.PaperGuideRevision
			check(db.Take(&rev).Error)
			check(db.Model(&rev).Updates(map[string]any{"stage": tc.stage, "error_code": tc.code, "calls_used": 1}).Error)
			check(db.Model(&orm.AsyncJob{}).Where("id = ?", rev.JobID).Update("status", "failed").Error)
			switch tc.change {
			case "model":
				check(db.Model(&orm.UserModelProviderGroup{}).Where("id = ?", "g").Update("base_url", "https://changed.invalid/v1").Error)
			case "source":
				check(os.WriteFile(source, []byte("%PDF-new-synthetic-source"), 0600))
			case "contract":
				fingerprint := sha256.Sum256(mustJSON([]any{rev.SourceSHA256, rev.IRDigest, paperguide.SourceCatalogVersion, "paper-guide-v14", json.RawMessage(rev.ModelJSON)}))
				check(db.Model(&rev).Update("fingerprint", fmt.Sprintf("%x", fingerprint)).Error)
			case "candidate":
				generate("replacement", true)
			case "budget":
				check(db.Model(&rev).Update("calls_used", paperguide.MaxCalls).Error)
			}
			var beforeJobs, afterJobs int64
			check(db.Model(&orm.AsyncJob{}).Where("job_type = ?", paperguide.JobType).Count(&beforeJobs).Error)
			if tc.status == http.StatusOK {
				w := httptest.NewRecorder()
				GetPaperGuide(w, guideRequest("GET", "", "owner", nil))
				if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "resume_block_reason") {
					t.Fatalf("ordinary resume projected a blocker: %d %s", w.Code, w.Body)
				}
			}
			w := httptest.NewRecorder()
			ResumePaperGuide(w, guideRequest("POST", "", "owner", map[string]string{"run": rev.ID}))
			if w.Code != tc.status || tc.wantCode != "" && !strings.Contains(w.Body.String(), tc.wantCode) {
				t.Fatalf("resume: got %d %s, want %d %s", w.Code, w.Body, tc.status, tc.wantCode)
			}
			check(db.Model(&orm.AsyncJob{}).Where("job_type = ?", paperguide.JobType).Count(&afterJobs).Error)
			if tc.status == http.StatusOK {
				var queued orm.PaperGuideRevision
				check(db.Take(&queued, "id = ?", rev.ID).Error)
				if afterJobs != beforeJobs+1 || queued.Stage != "queued" || queued.ErrorCode != "" || queued.Epoch != rev.Epoch+1 || queued.CallsUsed != 1 || queued.JobID == rev.JobID {
					t.Fatalf("ordinary resume did not requeue with preserved spend: %+v (jobs %d -> %d)", queued, beforeJobs, afterJobs)
				}
			} else if afterJobs != beforeJobs {
				t.Fatalf("rejected resume enqueued a new job: %d -> %d", beforeJobs, afterJobs)
			}
		})
	}
}

func TestPaperGuideAdapterPreservesDeadlineAndCancellation(t *testing.T) {
	guideHTTPFixture(t)
	t.Setenv("LAZYMIND_CHAT_SERVICE_URL", "http://fixture.invalid")
	for _, deadline := range []bool{true, false} {
		var ctx context.Context
		var cancel context.CancelFunc
		want := context.Canceled
		if deadline {
			ctx, cancel = context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
			want = context.DeadlineExceeded
		} else {
			ctx, cancel = context.WithCancel(t.Context())
			cancel()
		}
		_, err := paperGuideService().Call(ctx, "paper.explainer.plan", map[string]any{}, map[string]any{})
		cancel()
		if !errors.Is(err, want) {
			t.Fatalf("lost safe context cause: deadline=%t err=%v", deadline, err)
		}
	}
}

func TestPaperGuideModelFailureHTTPMapping(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
		code   string
	}{
		{paperguide.ErrModelTimeout, 504, "2004414"},
		{paperguide.ErrModelRequest, 502, "2004415"},
		{paperguide.ErrModelBalance, 402, "2004417"},
		{paperguide.ErrEvidence, 422, "2004406"},
	} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.Header.Set("X-Request-ID", "caller-supplied")
		paperGuideError(w, r, tc.err)
		requestID := w.Header().Get("X-Request-ID")
		var envelope struct {
			Data struct {
				RequestID string `json:"request_id"`
			} `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil || requestID == "" || requestID == "caller-supplied" || envelope.Data.RequestID != requestID {
			t.Fatalf("missing correlated paper guide error reference: %s", w.Body)
		}
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) || !strings.Contains(w.Body.String(), tc.err.Error()) {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
}

func TestGuideErrorReferenceMatchesLogAndRedactsWrappedCause(t *testing.T) {
	var output strings.Builder
	previous := applog.Logger
	applog.Logger = zerolog.New(&output)
	t.Cleanup(func() { applog.Logger = previous })
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/?source=PRIVATE_PATH", nil)
	paperGuideError(w, req, fmt.Errorf("PRIVATE_DETAIL: %w", paperguide.ErrEvidence))
	var entry struct {
		RequestID string `json:"request_id"`
		Code      string `json:"error_code"`
	}
	if err := json.Unmarshal([]byte(output.String()), &entry); err != nil {
		t.Fatal(err)
	}
	if entry.RequestID == "" || entry.RequestID != w.Header().Get("X-Request-ID") || entry.Code != paperguide.ErrEvidence.Error() ||
		strings.Contains(output.String()+w.Body.String(), "PRIVATE_") {
		t.Fatal("failure must be traceable without disclosing provider or source details")
	}
}

func TestPaperGuideClientContractFailuresReachRunnerAsEvidenceErrors(t *testing.T) {
	for _, kind := range []string{"task_type", "task_version", "model_calls", "transport", "timeout", "token_limit", "section_schema", "balance_exhausted", "credit_balance_exhausted", "rate_limited"} {
		t.Run(kind, func(t *testing.T) {
			db, hash, _ := guideHTTPFixture(t)
			if kind == "token_limit" {
				// Both caps fit concurrently within the full window. Planning must
				// reach the provider, which reports its own normalized token limit.
				if err := db.Model(&orm.UserModelProviderGroupModel{}).Where("id = ?", "a").Updates(map[string]any{
					"max_input_tokens": "128K", "input_token_limit": "32K", "max_output_tokens": "32K",
				}).Error; err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("LAZYMIND_CHAT_SERVICE_URL", "http://fixture.invalid")
			previous := http.DefaultTransport
			calls := 0
			var tasks []string
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != "/api/chat/llm-task:run" {
					return previous.RoundTrip(r)
				}
				calls++
				if kind == "section_schema" {
					var request struct {
						Task string `json:"task_type"`
					}
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
						t.Fatal(err)
					}
					tasks = append(tasks, request.Task)
					switch request.Task {
					case "paper.explainer.plan":
						plan := paperguide.ExplainerPlan{Title: "Synthetic paper", Subtitle: "Explanation"}
						for _, id := range []string{"overview", "why-it-matters", "big-idea", "how-it-works", "rank-playground", "results", "limitations", "glossary"} {
							plan.Chapters = append(plan.Chapters, paperguide.ExplainerChapterPlan{ID: id, Title: id})
						}
						return testJSONResponse(200, string(mustJSON(map[string]any{"status": "succeeded", "output": plan,
							"usage": map[string]any{"task_type": request.Task, "task_version": paperguide.TaskVersion, "model_calls": 1}}))), nil
					case "paper.explainer.chapter":
						// The registered Algorithm task rejects the entire marked response.
						return testJSONResponse(502, `{"detail":{"error_code":"invalid_model_output","usage":{"model_calls":1,"elapsed_ms":19}}}`), nil
					default:
						t.Fatalf("unexpected task after rejected SECTION: %s", request.Task)
					}
				}
				if kind == "transport" {
					return nil, errors.New("provider-secret")
				}
				if kind == "token_limit" {
					return testJSONResponse(400, `{"detail":{"error_code":"token_limit","usage":{"model_calls":1}}}`), nil
				}
				if kind == "timeout" {
					return testJSONResponse(504, `{"detail":{"error_code":"task_timeout","usage":{"model_calls":1,"elapsed_ms":120000}}}`), nil
				}
				if kind == "balance_exhausted" || kind == "credit_balance_exhausted" {
					return testJSONResponse(402, fmt.Sprintf(`{"detail":{"error_code":%q,"usage":{"model_calls":1}}}`, kind)), nil
				}
				if kind == "rate_limited" {
					return testJSONResponse(429, `{"detail":{"error_code":"rate_limited","usage":{"model_calls":1}}}`), nil
				}
				usage := map[string]any{"task_type": "paper.explainer.plan", "task_version": paperguide.TaskVersion, "model_calls": 1, "elapsed_ms": 19}
				if kind == "model_calls" {
					usage[kind] = 2
				} else {
					usage[kind] = "wrong"
				}
				return testJSONResponse(200, string(mustJSON(map[string]any{"status": "succeeded", "output": map[string]any{}, "usage": usage}))), nil
			})
			t.Cleanup(func() { http.DefaultTransport = previous })
			w := httptest.NewRecorder()
			GeneratePaperGuide(w, guideRequest("POST", `{"expected_source_hash":"`+hash+`","model_ref":"own:a","idempotency_key":"contract"}`, "owner", nil))
			if w.Code != 202 {
				t.Fatalf("generate: %d %s", w.Code, w.Body)
			}
			var rev orm.PaperGuideRevision
			if err := db.Take(&rev).Error; err != nil {
				t.Fatal(err)
			}
			var logs strings.Builder
			previousLogger := applog.Logger
			applog.Logger = zerolog.New(zerolog.SyncWriter(&logs))
			t.Cleanup(func() { applog.Logger = previousLogger })
			service := paperGuideService()
			service.ChapterConcurrency = 1
			result, err := service.Run(t.Context(), asyncjob.Job{ID: rev.JobID, PayloadJSON: mustJSON(paperguide.JobPayload{RevisionID: rev.ID, Epoch: rev.Epoch})}, guideCheckpointFence{db: db.DB})
			want, class := paperguide.ErrEvidence, "schema"
			wantCalls := 1
			if kind == "section_schema" {
				wantCalls = 9
				if !reflect.DeepEqual(tasks, []string{"paper.explainer.plan", "paper.explainer.chapter", "paper.explainer.chapter", "paper.explainer.chapter", "paper.explainer.chapter", "paper.explainer.chapter", "paper.explainer.chapter", "paper.explainer.chapter", "paper.explainer.chapter"}) {
					t.Fatalf("wrong SECTION retry sequence: %v", tasks)
				}
			}
			if kind == "transport" {
				want, class = paperguide.ErrModelRequest, "transport"
			}
			if kind == "token_limit" {
				want, class = paperguide.ErrContext, "context"
			}
			if kind == "timeout" {
				want, class = paperguide.ErrModelTimeout, "timeout"
			}
			if kind == "balance_exhausted" || kind == "credit_balance_exhausted" {
				want, class = paperguide.ErrModelBalance, "balance_exhausted"
			}
			if kind == "rate_limited" {
				want, class = paperguide.ErrModelRequest, "rate_limited"
			}
			if !errors.Is(err, want) || result.ErrorCode != want.Error() || calls != wantCalls {
				t.Fatalf("result=%+v err=%v calls=%d", result, err, calls)
			}
			if err = db.First(&rev, "id = ?", rev.ID).Error; err != nil {
				t.Fatal(err)
			}
			if rev.ErrorCode != want.Error() || rev.Stage != "paused" || rev.CallsUsed != wantCalls || rev.RecoveryCalls != 0 {
				t.Fatalf("bad persisted failure: %+v", rev)
			}
			if kind == "section_schema" {
				var written int64
				if err = db.Model(&orm.PaperGuideStep{}).Where("revision_id = ? AND (step_key LIKE ? OR published = ?)", rev.ID, "section:%", true).Count(&written).Error; err != nil || written != 0 ||
					rev.PlannedCalls != wantCalls || rev.CorrectionCount != 0 {
					t.Fatalf("rejected SECTION left a draft/publication or changed repair counters: written=%d rev=%+v err=%v", written, rev, err)
				}
			}
			var markers []orm.PaperGuideStep
			if err = db.Where("revision_id = ? AND step_key LIKE ?", rev.ID, "request:%").Find(&markers).Error; err != nil {
				t.Fatal(err)
			}
			if len(markers) != wantCalls {
				t.Fatalf("markers=%d", len(markers))
			}
			for _, marker := range markers {
				var diagnostic struct {
					Class string `json:"error_class"`
				}
				wantMarkerClass := class
				if kind == "section_schema" && strings.HasPrefix(marker.StepKey, "request:fast:plan:") {
					wantMarkerClass = "success"
				}
				if wantMarkerClass != "success" && (!strings.Contains(logs.String(), marker.StepKey) ||
					!strings.Contains(logs.String(), rev.JobID) || strings.Contains(logs.String(), "provider-secret")) {
					t.Fatal("the displayed job ID must lead to the failed model attempt without exposing provider data")
				}
				if json.Unmarshal([]byte(marker.OutputJSON), &diagnostic) != nil || diagnostic.Class != wantMarkerClass || strings.Contains(marker.OutputJSON, "provider-secret") {
					t.Fatalf("wrong safe diagnostic: %s", marker.OutputJSON)
				}
			}
		})
	}
}

func TestPaperGuideAdapterSelectsHTTPDeadlineWithoutChangingOptions(t *testing.T) {
	guideHTTPFixture(t)
	t.Setenv("LAZYMIND_CHAT_SERVICE_URL", "http://fixture.invalid")
	for _, tc := range []struct {
		task  string
		limit time.Duration
	}{
		{"paper.explainer.plan", 120 * time.Second},
		{"paper.explainer.chapter", 5 * time.Minute},
		{"paper.explainer.plan", 2 * time.Second},
	} {
		t.Run(tc.task+"/"+tc.limit.String(), func(t *testing.T) {
			previous := http.DefaultTransport
			t.Cleanup(func() { http.DefaultTransport = previous })
			ctx := context.Background()
			var parent time.Time
			if tc.limit == 2*time.Second {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, tc.limit)
				defer cancel()
				parent, _ = ctx.Deadline()
			}
			calls := 0
			http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				calls++
				deadline, ok := r.Context().Deadline()
				remaining := time.Until(deadline)
				if !ok || remaining > tc.limit || remaining < tc.limit-time.Second || !parent.IsZero() && !deadline.Equal(parent) {
					t.Errorf("transport deadline=%v remaining=%v, want %v (parent=%v)", deadline, remaining, tc.limit, parent)
				}
				var request struct {
					TaskType string            `json:"task_type"`
					Options  map[string]string `json:"options"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Fatal(err)
				}
				if request.TaskType != tc.task || !reflect.DeepEqual(request.Options, map[string]string{"task_version": paperguide.TaskVersion}) {
					t.Fatalf("wire contract changed: %+v", request)
				}
				return testJSONResponse(200, string(mustJSON(map[string]any{"status": "succeeded", "output": map[string]any{"accepted": true}, "usage": map[string]any{"model_calls": 1, "task_type": tc.task, "task_version": paperguide.TaskVersion}}))), nil
			})
			if _, err := paperGuideService().Call(ctx, tc.task, map[string]any{}, nil); err != nil || calls != 1 {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
		})
	}
}

func TestFlashpapersHTTPTaskVersion(t *testing.T) {
	for _, task := range []string{"paper.explainer.plan", "paper.explainer.chapter"} {
		t.Run(task, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Task    string            `json:"task_type"`
					Options map[string]string `json:"options"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
				}
				if request.Task != task || request.Options["task_version"] != paperguide.TaskVersion {
					t.Errorf("incorrect new transport: %+v", request)
				}
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(map[string]any{"status": "succeeded", "output": map[string]any{"accepted": true}, "usage": map[string]any{"model_calls": 1, "task_type": task, "task_version": paperguide.TaskVersion}})
			}))
			defer server.Close()
			t.Setenv("LAZYMIND_CHAT_SERVICE_URL", server.URL)
			if _, err := paperGuideService().Call(t.Context(), task, map[string]any{}, map[string]any{}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPaperGuideRegeneratesWithVerifiedSnapshotAfterFrozenFileCorruption(t *testing.T) {
	db, hash, source := guideHTTPFixture(t)
	generate := func(body string) paperguide.RevisionView {
		t.Helper()
		out := httptest.NewRecorder()
		GeneratePaperGuide(out, guideRequest("POST", body, "owner", nil))
		var envelope struct {
			Data paperguide.RevisionView `json:"data"`
		}
		if err := json.Unmarshal(out.Body.Bytes(), &envelope); out.Code != http.StatusAccepted || err != nil {
			t.Fatalf("generate: %d %s", out.Code, out.Body)
		}
		return envelope.Data
	}
	loadRevision := func(id string) orm.PaperGuideRevision {
		t.Helper()
		var row orm.PaperGuideRevision
		if err := db.Where("id = ?", id).Take(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row
	}

	body := `"language":"zh","expected_source_hash":"` + hash + `"`
	published := loadRevision(generate(`{` + body + `,"idempotency_key":"first"}`).ID)
	if err := db.Model(&orm.PaperGuideRevision{}).Where("id = ?", published.ID).
		Updates(map[string]any{"status": "complete", "stage": "completed"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.PaperGuide{}).Where("id = ?", published.GuideID).
		Updates(map[string]any{"published_revision_id": published.ID, "candidate_revision_id": ""}).Error; err != nil {
		t.Fatal(err)
	}
	corrupted := `{"catalog_version":`
	if err := os.WriteFile(published.SnapshotPath, []byte(corrupted), 0600); err != nil {
		t.Fatal(err)
	}

	read := guideRequest("GET", "", "owner", map[string]string{"revision": published.ID})
	read.URL.RawQuery = "language=zh"
	out := httptest.NewRecorder()
	GetPaperGuideRevision(out, read)
	if out.Code != http.StatusUnprocessableEntity || !strings.Contains(out.Body.String(), paperguide.ErrEvidence.Error()) {
		t.Errorf("read damaged revision: %d %s", out.Code, out.Body)
	}

	replacement := loadRevision(generate(`{` + body + `,"idempotency_key":"replacement","regenerate":true}`).ID)
	if replacement.ID == published.ID || replacement.SnapshotPath == published.SnapshotPath || replacement.JobID == "" {
		t.Fatalf("replacement does not have a separate snapshot and job: %+v", replacement)
	}
	frozen, err := (paperGuideSource{}).Read(t.Context(), replacement.SnapshotPath)
	identity := paperguide.SourceIdentity{SourceSHA256: hash, DatasetID: "guide-ds", DocumentID: "guide-doc", OwnerID: "owner"}
	if err != nil || replacement.IRDigest != published.IRDigest || paperguide.ValidateSnapshot(frozen, identity, replacement.IRDigest) != nil {
		t.Fatalf("replacement snapshot failed validation: %v", err)
	}
	var guide orm.PaperGuide
	if err := db.Where("id = ?", published.GuideID).Take(&guide).Error; err != nil {
		t.Fatal(err)
	}
	if guide.PublishedRevisionID != published.ID || guide.CandidateRevisionID != replacement.ID ||
		loadRevision(published.ID).SnapshotPath != published.SnapshotPath {
		t.Fatal("replacement changed the published revision or its snapshot")
	}
	if raw, err := os.ReadFile(published.SnapshotPath); err != nil || string(raw) != corrupted {
		t.Fatalf("historical frozen file changed: %v", err)
	}
	if digest, err := pdfir.SourceHash(source); err != nil || digest != hash {
		t.Fatalf("original PDF changed: %v", err)
	}

	// A second damaged file must never be handed to a worker.
	if err := os.WriteFile(replacement.SnapshotPath, []byte(corrupted), 0600); err != nil {
		t.Fatal(err)
	}
	out = httptest.NewRecorder()
	GeneratePaperGuide(out, guideRequest("POST", `{`+body+`,"idempotency_key":"unreadable","regenerate":true}`, "owner", nil))
	var jobs int64
	if err := db.Model(&orm.AsyncJob{}).Where("job_type = ?", PaperGuideJobType).Count(&jobs).Error; err != nil {
		t.Fatal(err)
	}
	if out.Code != http.StatusUnprocessableEntity || !strings.Contains(out.Body.String(), paperguide.ErrEvidence.Error()) || jobs != 2 {
		t.Fatalf("generate with no verified frozen file: status=%d jobs=%d body=%s", out.Code, jobs, out.Body)
	}
}

func TestPaperGuideGenerateWithoutMinerUReportsConfiguration(t *testing.T) {
	db, hash, _ := guideHTTPFixture(t)
	if err := db.AutoMigrate(&orm.UserSelectedProvider{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Where("id = ?", "guide-ir").Delete(&orm.AsyncJob{}).Error; err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	GeneratePaperGuide(w, guideRequest("POST", `{"expected_source_hash":"`+hash+`","model_ref":"own:a"}`, "owner", nil))
	var result struct {
		Code int
		Data struct {
			ErrorCode string `json:"error_code"`
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 409 || result.Code != 2004418 || result.Data.ErrorCode != "paper_guide_mineru_configuration_required" {
		t.Fatalf("missing parser: %d %s", w.Code, w.Body)
	}
}
