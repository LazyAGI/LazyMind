package workflow

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/gorilla/mux"
	"lazymind/core/common/orm"
)

func authoringCall(t *testing.T, handler http.HandlerFunc, owner, draft string, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/", strings.NewReader(string(raw)))
	req.Header.Set("X-User-Id", owner)
	req = mux.SetURLVars(req, map[string]string{"draft_id": draft})
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

func TestAuthoringCreationReplaySurvivesLostReceiptAndRejectsChangedBody(t *testing.T) {
	db := newHandlerTestDB(t)
	if err := db.AutoMigrate(&orm.Conversation{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.Conversation{ID: "author-chat", BaseModel: orm.BaseModel{CreateUserID: "user-1"}}).Error; err != nil {
		t.Fatal(err)
	}
	body := CreateAuthoringDraftRequest{Name: "Reusable report", SourceType: "blank", Files: map[string]string{"workflow.yaml": "id: report"}, IdempotencyKey: "create-operation", TaskContext: &AuthoringTaskContext{ConversationID: "author-chat", Requests: []string{"Original source numbers", "Confirmed correction"}, AttachmentRefs: []string{"input.csv"}}}
	// The first response is deliberately discarded. No process-local state is used on replay.
	if rec := authoringCall(t, CreateAuthoringWorkflowDraft, "user-1", "", body); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if rec := authoringCall(t, CreateAuthoringWorkflowDraft, "user-1", "", body); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	var drafts []orm.WorkflowDraft
	if err := db.Find(&drafts).Error; err != nil || len(drafts) != 1 {
		t.Fatal(err, len(drafts))
	}
	saved := drafts[0]
	if !strings.Contains(saved.AuthoringContextJSON, "Confirmed correction") || saved.AuthoringRequestHash == "" {
		t.Fatal("missing durable source", saved.AuthoringContextJSON)
	}
	body.Name = "Different task"
	if rec := authoringCall(t, CreateAuthoringWorkflowDraft, "user-1", "", body); rec.Code != 409 {
		t.Fatal("changed request accepted", rec.Code)
	}
	body.Name = "Reusable report"
	if rec := authoringCall(t, CreateAuthoringWorkflowDraft, "other-owner", "", body); rec.Code != 403 {
		t.Fatal("foreign context accepted", rec.Code)
	}
	if err := db.Model(&saved).Update("deleted_at", "2026-12-03T00:00:00Z").Error; err != nil {
		t.Fatal(err)
	}
	if rec := authoringCall(t, CreateAuthoringWorkflowDraft, "user-1", "", body); rec.Code != 409 {
		t.Fatal("deleted operation recreated", rec.Code)
	}
}

func TestAuthoringConcurrentCreationIsOneDurableDraft(t *testing.T) {
	db := newHandlerTestDB(t)
	body := CreateAuthoringDraftRequest{Name: "One", SourceType: "blank", Files: map[string]string{"workflow.yaml": "id: one"}, IdempotencyKey: "parallel"}
	var wg sync.WaitGroup
	codes := make(chan int, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes <- authoringCall(t, CreateAuthoringWorkflowDraft, "user-1", "", body).Code
		}()
	}
	wg.Wait()
	close(codes)
	for code := range codes {
		if code != 200 {
			t.Fatalf("concurrent replay status=%d", code)
		}
	}
	var count int64
	if err := db.Model(&orm.WorkflowDraft{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestAuthoringBatchPatchIsAtomicAndPreservesUntouchedFiles(t *testing.T) {
	db := newHandlerTestDB(t)
	draft := orm.WorkflowDraft{ID: "batch-draft", CreatedBy: "user-1", Name: "Batch", Version: 1, WorkflowYAMLContent: "before", StateYAMLContent: "old state", StateLayoutContent: "keep layout", ScriptsContent: `{"scripts/keep.py":"keep","scripts/change.py":"old"}`, AuthoringContextJSON: `{"conversation_id":"chat","requests":["original"]}`}
	if err := db.Create(&draft).Error; err != nil {
		t.Fatal(err)
	}
	body := UpdateAuthoringDraftFilesRequest{ExpectedVersion: 1, Files: map[string]string{"workflow.yaml": "id: batch-v2", "scenario/state.yml": "new state", "scripts/change.py": "new"}, RequestUpdate: "use revised quantities"}
	if rec := authoringCall(t, UpdateAuthoringWorkflowDraftFile, "user-1", draft.ID, body); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"workflow_yaml_content":"id: batch-v2"`) {
		t.Fatal(rec.Code, rec.Body.String())
	}
	var got orm.WorkflowDraft
	if err := db.First(&got, "id=?", draft.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.Version != 2 || got.WorkflowYAMLContent != "id: batch-v2" || got.StateYAMLContent != "new state" || got.StateLayoutContent != "keep layout" || !strings.Contains(got.ScriptsContent, `"scripts/keep.py":"keep"`) || !strings.Contains(got.AuthoringContextJSON, "use revised quantities") {
		t.Fatalf("partial/lost patch: %+v", got)
	}
	if got.WorkflowID != "batch-v2" {
		t.Fatal("workflow identity did not follow the committed definition", got.WorkflowID)
	}
	body.Files["workflow.yaml"] = "stale overwrite"
	if rec := authoringCall(t, UpdateAuthoringWorkflowDraftFile, "user-1", draft.ID, body); rec.Code != 409 {
		t.Fatal("stale patch accepted", rec.Code)
	}
	body.ExpectedVersion = 2
	body.Files["../escape"] = "invalid"
	if rec := authoringCall(t, UpdateAuthoringWorkflowDraftFile, "user-1", draft.ID, body); rec.Code != 400 {
		t.Fatal("invalid patch accepted", rec.Code)
	}
	if err := db.First(&got, "id=?", draft.ID).Error; err != nil || got.Version != 2 || got.WorkflowYAMLContent != "id: batch-v2" {
		t.Fatal("failed patch wrote data", err)
	}
	delete(body.Files, "../escape")
	if rec := authoringCall(t, UpdateAuthoringWorkflowDraftFile, "other-owner", draft.ID, body); rec.Code != 404 {
		t.Fatal("foreign patch accepted", rec.Code)
	}
}

func TestAuthoringSavedReceiptHasExactVersionDiagnostics(t *testing.T) {
	db := newHandlerTestDB(t)
	body := CreateAuthoringDraftRequest{Name: "Invalid saved draft", SourceType: "blank", IdempotencyKey: "diagnosed", Diagnose: true, Files: map[string]string{"workflow.yaml": "id: incomplete"}}
	rec := authoringCall(t, CreateAuthoringWorkflowDraft, "user-1", "", body)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"draft_version":1`) || !strings.Contains(rec.Body.String(), `"valid":false`) {
		t.Fatal(rec.Code, rec.Body.String())
	}
	var count int64
	db.Model(&orm.WorkflowDraft{}).Count(&count)
	if count != 1 {
		t.Fatal("diagnostic rejection rolled back creation")
	}
}

func TestAuthoringImportedDraftBindsTaskAtomically(t *testing.T) {
	db := newHandlerTestDB(t)
	if err := db.AutoMigrate(&orm.Conversation{}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"task-chat", "other-chat"} {
		if err := db.Create(&orm.Conversation{ID: id, BaseModel: orm.BaseModel{CreateUserID: "user-1"}}).Error; err != nil {
			t.Fatal(err)
		}
	}
	draft := orm.WorkflowDraft{ID: "imported", CreatedBy: "user-1", Version: 1, WorkflowYAMLContent: "id: original", AuthoringContextJSON: "{}"}
	if err := db.Create(&draft).Error; err != nil {
		t.Fatal(err)
	}
	body := UpdateAuthoringDraftFilesRequest{ExpectedVersion: 1, TaskContext: &AuthoringTaskContext{ConversationID: "task-chat", Requests: []string{"16 people; 4 tables"}}}
	if rec := authoringCall(t, UpdateAuthoringWorkflowDraftFile, "user-1", draft.ID, body); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	var saved orm.WorkflowDraft
	if err := db.First(&saved, "id=?", draft.ID).Error; err != nil {
		t.Fatal(err)
	}
	if saved.Version != 2 || saved.WorkflowYAMLContent != "id: original" || !strings.Contains(saved.AuthoringContextJSON, "16 people") {
		t.Fatalf("binding lost data: %+v", saved)
	}
	// The old version cannot bind a different task, even for the same owner.
	body.TaskContext.ConversationID = "other-chat"
	if rec := authoringCall(t, UpdateAuthoringWorkflowDraftFile, "user-1", draft.ID, body); rec.Code != 409 {
		t.Fatal(rec.Code)
	}
	body.ExpectedVersion = 2
	body.Files = map[string]string{"workflow.yaml": "id: forbidden-replacement"}
	if rec := authoringCall(t, UpdateAuthoringWorkflowDraftFile, "user-1", draft.ID, body); rec.Code != 409 {
		t.Fatal(rec.Code)
	}
	if rec := authoringCall(t, UpdateAuthoringWorkflowDraftFile, "other-owner", draft.ID, body); rec.Code != 404 {
		t.Fatal(rec.Code)
	}
	if err := db.First(&saved, "id=?", draft.ID).Error; err != nil {
		t.Fatal(err)
	}
	if saved.Version != 2 || saved.WorkflowYAMLContent != "id: original" {
		t.Fatal("rejected binding partially changed files")
	}
	body.TaskContext = nil
	body.Files = map[string]string{"scenario/scenario.md": "corrected instructions"}
	body.RequestUpdate = "confirmed 20 people"
	if rec := authoringCall(t, UpdateAuthoringWorkflowDraftFile, "user-1", draft.ID, body); rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	if err := db.First(&saved, "id=?", draft.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(saved.AuthoringContextJSON, "16 people") || !strings.Contains(saved.AuthoringContextJSON, "20 people") {
		t.Fatal("amendment replaced original facts")
	}
}
