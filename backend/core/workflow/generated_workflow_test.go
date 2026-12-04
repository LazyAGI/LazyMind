package workflow

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"gorm.io/gorm"
	"lazymind/core/common/orm"
	workflowstore "lazymind/core/workflow/store"
)

func generatedDraftFixture(t *testing.T) (*gorm.DB, orm.WorkflowDraft, map[string]string) {
	t.Helper()
	db, session, _, files := adaptiveFixture(t)
	if err := db.Model(&session).Update("dismissed", true).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&orm.WorkflowDraft{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.Conversation{ID: session.ConversationID, BaseModel: orm.BaseModel{CreateUserID: session.CreateUserID}}).Error; err != nil {
		t.Fatal(err)
	}
	draft := orm.WorkflowDraft{ID: uuid.NewString(), CreatedBy: session.CreateUserID, Name: "Generated workflow", Version: 1,
		SourceType: "blank", WorkflowYAMLContent: files["workflow.yaml"], StateYAMLContent: files["scenario/state.yml"],
		ScenarioContent: files["scenario/scenario.md"], ScriptsContent: "{}", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := db.Create(&draft).Error; err != nil {
		t.Fatal(err)
	}
	return db, draft, files
}

func startGeneratedRequest(t *testing.T, draft, owner, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	r = mux.SetURLVars(r, map[string]string{"draft_id": draft})
	r.Header.Set("X-User-Id", owner)
	r.Header.Set("Origin", "http://localhost")
	w := httptest.NewRecorder()
	StartGeneratedWorkflow(w, r)
	return w
}

const generatedStartBody = `{"expected_version":1,"conversation_id":"conversation","request_context":"Analyze and deliver a grounded report","workflow_mode":"auto"}`

func TestGeneratedWorkflowStartsUnpublishedEditableInitialVersion(t *testing.T) {
	db, draft, _ := generatedDraftFixture(t)
	for range 2 {
		rec := startGeneratedRequest(t, draft.ID, draft.CreatedBy, generatedStartBody)
		if rec.Code != 200 {
			t.Fatal(rec.Code, rec.Body.String())
		}
	}
	var s orm.WorkflowSession
	if err := db.First(&s, "id=?", draft.ID).Error; err != nil {
		t.Fatal(err)
	}
	if s.AdaptiveEnabled || s.AdaptiveVersionID == "" || s.WorkflowID == "adaptive-test" || s.WorkflowMode != "auto" {
		t.Fatalf("wrong generated run: %+v", s)
	}
	var count int64
	if err := db.Model(&orm.WorkflowConversationVersion{}).Where("session_id=?", s.ID).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("duplicate initial versions: %d, %v", count, err)
	}
	packages, err := workflowstore.New(db).ListWorkflowPackages(t.Context(), draft.CreatedBy)
	if err != nil {
		t.Fatal(err)
	}
	for _, pkg := range packages {
		if pkg.WorkflowID == s.WorkflowID {
			t.Fatal("unpublished workflow leaked into catalog")
		}
	}
	response := adaptiveRequest(t, GetAdaptiveVersion, "GET", s.ID, s.AdaptiveVersionID, s.CreateUserID, "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"editable":true`) || !strings.Contains(response.Body.String(), `"canPublish":true`) || !strings.Contains(response.Body.String(), `"isBaseline":true`) {
		t.Fatal(response.Body.String())
	}
	if rec := startGeneratedRequest(t, draft.ID, "user-b", generatedStartBody); rec.Code != 404 {
		t.Fatal("another owner started the draft", rec.Code)
	}
	if rec := startGeneratedRequest(t, draft.ID, draft.CreatedBy, strings.Replace(generatedStartBody, "grounded report", "different report", 1)); rec.Code != 409 {
		t.Fatal("replay changed the bound request", rec.Code)
	}
	second := draft
	second.ID = uuid.NewString()
	if err := db.Create(&second).Error; err != nil {
		t.Fatal(err)
	}
	if rec := startGeneratedRequest(t, second.ID, draft.CreatedBy, generatedStartBody); rec.Code != 409 {
		t.Fatal("another draft replaced a live workflow", rec.Code, rec.Body.String())
	}
	if err := db.Model(&orm.WorkflowResource{}).Where("source_type=?", generatedWorkflowSource).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("conflicting start left a generated resource: %d, %v", count, err)
	}
}

func TestGeneratedWorkflowReplayChecksFrozenPackage(t *testing.T) {
	for _, change := range []string{"state", "scenario", "layout", "mode", "unchanged_content"} {
		t.Run(change, func(t *testing.T) {
			db, draft, _ := generatedDraftFixture(t)
			if rec := startGeneratedRequest(t, draft.ID, draft.CreatedBy, generatedStartBody); rec.Code != 200 {
				t.Fatal(rec.Code, rec.Body.String())
			}
			var before orm.WorkflowSession
			if err := db.First(&before, "id=?", draft.ID).Error; err != nil {
				t.Fatal(err)
			}
			updates := map[string]any{"version": 2}
			body := strings.Replace(generatedStartBody, `"expected_version":1`, `"expected_version":2`, 1)
			switch change {
			case "state":
				updates["state_yaml_content"] = strings.Replace(draft.StateYAMLContent, "Produce result.", "Produce a revised result.", 1)
			case "scenario":
				updates["scenario_content"] = draft.ScenarioContent + "\nVerify revised requirements.\n"
			case "layout":
				updates["state_layout_content"] = `{"a":{"x":20,"y":30}}`
			case "mode":
				body = strings.Replace(body, `"workflow_mode":"auto"`, `"workflow_mode":"dynamic"`, 1)
			}
			if err := db.Model(&draft).Updates(updates).Error; err != nil {
				t.Fatal(err)
			}
			want := http.StatusConflict
			if change == "unchanged_content" {
				want = http.StatusOK
			}
			if rec := startGeneratedRequest(t, draft.ID, draft.CreatedBy, body); rec.Code != want {
				t.Fatalf("replay status=%d want=%d: %s", rec.Code, want, rec.Body.String())
			}
			var after orm.WorkflowSession
			if err := db.First(&after, "id=?", draft.ID).Error; err != nil {
				t.Fatal(err)
			}
			if after.WorkflowRevisionID != before.WorkflowRevisionID || after.StateVersion != before.StateVersion || after.WorkflowMode != before.WorkflowMode {
				t.Fatal("replay changed the existing execution")
			}
		})
	}
}

func TestGeneratedInitialVersionCanBeEditedAndPublishedWithoutChangingRun(t *testing.T) {
	db, draft, _ := generatedDraftFixture(t)
	if rec := startGeneratedRequest(t, draft.ID, draft.CreatedBy, generatedStartBody); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var s orm.WorkflowSession
	if err := db.First(&s, "id=?", draft.ID).Error; err != nil {
		t.Fatal(err)
	}
	files, err := adaptiveFiles(db, s.WorkflowRevisionID)
	if err != nil {
		t.Fatal(err)
	}
	req := adaptiveEditRequest{ExpectedVersion: 1, WorkflowYAML: files["workflow.yaml"],
		StateYAML: strings.Replace(files["scenario/state.yml"], "Produce result.", "Produce a concise grounded result.", 1),
		Scenario:  files["scenario/scenario.md"], Scripts: "{}", Layout: "{}", Summary: "完善初始工作流"}
	body, _ := json.Marshal(req)
	rec := adaptiveRequest(t, SaveAdaptiveVersion, "PUT", s.ID, s.AdaptiveVersionID, s.CreateUserID, string(body))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "concise grounded") {
		t.Fatal("edited initial snapshot was not returned", rec.Body.String())
	}
	if rec := adaptiveRequest(t, SaveAdaptiveVersion, "PUT", s.ID, s.AdaptiveVersionID, s.CreateUserID, string(body)); rec.Code != 409 {
		t.Fatal("stale initial save accepted", rec.Code)
	}
	for range 2 {
		rec = adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, s.AdaptiveVersionID, s.CreateUserID, `{"expectedVersion":2}`)
		if rec.Code != 200 {
			t.Fatal(rec.Body.String())
		}
	}
	var published orm.WorkflowConversationVersion
	if err := db.First(&published, "id=?", s.AdaptiveVersionID).Error; err != nil {
		t.Fatal(err)
	}
	if published.PublishedVersion != "v0.1" || published.Ordinal != 0 {
		t.Fatalf("first publication lost initial identity: %+v", published)
	}
	var resource orm.WorkflowResource
	if err := db.First(&resource, "plugin_ref=?", "user:"+s.CreateUserID+":"+s.WorkflowID).Error; err != nil || resource.Version != 1 { // workflow-naming: persistence
		t.Fatalf("first publication not idempotent: %+v, %v", resource, err)
	}
	var current orm.WorkflowSession
	if err := db.First(&current, "id=?", s.ID).Error; err != nil || current.WorkflowRevisionID != s.WorkflowRevisionID || current.AdaptiveEnabled {
		t.Fatal("publication changed the running workflow", err)
	}
	assertAdaptiveCanPublish(t, s.ID, published.ID, false)
	// The editor copy and its publication do not redefine the initial start identity.
	if rec := startGeneratedRequest(t, draft.ID, draft.CreatedBy, generatedStartBody); rec.Code != 200 {
		t.Fatal("unchanged start rejected after version editing", rec.Code, rec.Body.String())
	}
}

func TestGeneratedWorkflowRejectsDisabledAndInvalidDraftsAtomically(t *testing.T) {
	for _, reason := range []string{"disabled", "invalid", "stale"} {
		t.Run(reason, func(t *testing.T) {
			db, draft, _ := generatedDraftFixture(t)
			body := generatedStartBody
			switch reason {
			case "disabled":
				if err := db.Model(&orm.Conversation{}).Where("id=?", "conversation").Update("enable_plugin", false).Error; err != nil { // workflow-naming: persistence
					t.Fatal(err)
				}
			case "invalid":
				if err := db.Model(&draft).Update("state_yaml_content", "steps: [invalid").Error; err != nil {
					t.Fatal(err)
				}
			case "stale":
				body = strings.Replace(body, `"expected_version":1`, `"expected_version":2`, 1)
			}
			if rec := startGeneratedRequest(t, draft.ID, draft.CreatedBy, body); rec.Code < 400 {
				t.Fatal("invalid start accepted", rec.Body.String())
			}
			var count int64
			if err := db.Model(&orm.WorkflowResource{}).Where("source_type=?", generatedWorkflowSource).Count(&count).Error; err != nil || count != 0 {
				t.Fatalf("failed start left a resource: %d, %v", count, err)
			}
		})
	}
}

func TestGeneratedWorkflowPinsInputsAndRejectsChangedReplay(t *testing.T) {
	db, draft, files := generatedDraftFixture(t)
	manifest := strings.Replace(files["workflow.yaml"], "slots: [", "slots: [{id: request, type: text, external: true}, ", 1)
	if err := db.Model(&draft).Update("plugin_yaml_content", manifest).Error; err != nil { // workflow-naming: persistence
		t.Fatal(err)
	}
	repository := workflowstore.New(db)
	startWith := func(content string) *httptest.ResponseRecorder {
		data := []byte(content)
		resource, _, err := repository.ImportInputResource(t.Context(), draft.CreatedBy, "request.txt", "text/plain", fmt.Sprintf("sha256:%x", sha256.Sum256(data)), data)
		if err != nil {
			t.Fatal(err)
		}
		var request StartGeneratedWorkflowRequest
		if err := json.Unmarshal([]byte(generatedStartBody), &request); err != nil {
			t.Fatal(err)
		}
		request.InputBindings = map[string]any{"request": map[string]any{"resource_id": resource.ID}}
		body, _ := json.Marshal(request)
		return startGeneratedRequest(t, draft.ID, draft.CreatedBy, string(body))
	}
	for range 2 {
		if rec := startWith("original input"); rec.Code != 200 {
			t.Fatal(rec.Body.String())
		}
	}
	if rec := startWith("changed input"); rec.Code != 409 {
		t.Fatal("changed startup input was accepted", rec.Code, rec.Body.String())
	}
	bindings, err := repository.ListInputBindings(t.Context(), draft.CreatedBy, draft.ID)
	if err != nil || len(bindings) != 1 {
		t.Fatalf("startup input was duplicated: %+v, %v", bindings, err)
	}
}
