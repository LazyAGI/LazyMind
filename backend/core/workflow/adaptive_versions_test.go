package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/mux"
	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/modelconfig"
	"lazymind/core/store"
	"lazymind/core/workflow/graphengine"
	workflowstore "lazymind/core/workflow/store"
)

func adaptiveFixture(t *testing.T) (*gorm.DB, orm.WorkflowSession, orm.WorkflowConversationVersion, map[string]string) {
	t.Helper()
	db := orm.MigrateTestDB(t, &orm.WorkflowResource{}, &orm.WorkflowRevision{}, &orm.WorkflowRevisionEntry{}, &orm.WorkflowBlob{}, &orm.WorkflowSession{}, &orm.WorkflowConversationVersion{}, &orm.WorkflowAdaptiveRun{}, &orm.WorkflowAdaptiveAssessment{}, &orm.WorkflowSessionStep{}, &orm.WorkflowSlotRevision{}, &orm.WorkflowRouteDecision{}, &orm.WorkflowAttemptInputBinding{}, &orm.WorkflowOutbox{}, &orm.WorkflowEvent{}, &orm.WorkflowSlotOrder{}, &orm.WorkflowApprovalPreference{}, &orm.UserWorkflowSetting{}, &orm.UserChatSettings{}, &orm.SubAgentTask{}, &orm.WorkflowInputBinding{}, &orm.WorkflowReviewCheckpoint{}, &orm.ChatHistory{}, &orm.TaskExecutionTiming{}, &orm.TaskAttemptTiming{}, &orm.WorkflowStepIntent{}, &orm.SubAgentArtifact{}, &orm.WorkflowTransitionCommand{}, &orm.TaskCenterTask{}, &orm.Conversation{}).DB
	store.Init(db, nil, nil)
	t.Cleanup(func() { store.Init(nil, nil, nil) })
	files := map[string]string{"workflow.yaml": `id: adaptive-test
name: Adaptive test
version: '0.5'
steps: [{id: a, label: A}, {id: b, label: B}]
slots: [{id: source, type: text}, {id: result, type: text}]
ui:
 tabs:
  - {id: a, step_id: a, label: A, slots: [{id: source}]}
  - {id: b, step_id: b, label: B, slots: [{id: result}]}
`, "scenario/state.yml": `transitions:
 __start__: [{to: a}]
 a: [{to: b}]
 b: [{to: __end__}]
steps:
 a: {label: A, mode: auto, prompt: 'Keep the user requirements.', outputs: [source], acceptance_criteria: ['Source must be grounded.']}
 b: {label: B, mode: human, prompt: 'Produce result.', inputs: [{material: source, required: true}], outputs: [result]}
`, "scenario/scenario.md": "Produce grounded outputs.", "assets/logo.bin": string([]byte{0xff, 0x00, 0xfe})}
	resource := orm.WorkflowResource{ID: "resource", WorkflowID: "adaptive-test", WorkflowRef: "builtin:adaptive-test", OwnerScope: "builtin", SourceType: "builtin", RelativeRoot: "workflows/test", Status: "active", CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := db.Create(&resource).Error; err != nil {
		t.Fatal(err)
	}
	rev, err := saveAdaptiveRevision(db, &resource, files, "baseline", "user-a")
	if err != nil {
		t.Fatal(err)
	}
	s := orm.WorkflowSession{ID: "session", ConversationID: "conversation", CreateUserID: "user-a", WorkflowID: resource.WorkflowID, WorkflowRef: resource.WorkflowRef, WorkflowRevisionID: rev.ID, WorkflowRevisionNo: rev.RevisionNo, GraphHash: rev.GraphHash, GraphSchemaVersion: rev.GraphSchemaVersion, WorkflowMode: "auto", Status: "waiting"}
	if err := db.Create(&s).Error; err != nil {
		t.Fatal(err)
	}
	response := adaptiveRequest(t, SetAdaptiveEnabled, http.MethodPut, s.ID, "", "user-a", `{"enabled":true}`)
	if response.Code != 200 {
		t.Fatal(response.Body.String())
	}
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	var v orm.WorkflowConversationVersion
	if err := db.First(&v, "id=?", s.AdaptiveVersionID).Error; err != nil {
		t.Fatal(err)
	}
	return db, s, v, files
}
func adaptiveRequest(t *testing.T, handler http.HandlerFunc, method, session, version, owner, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "/", strings.NewReader(body))
	req = mux.SetURLVars(req, map[string]string{"session_id": session, "version_id": version})
	req.Header.Set("X-User-Id", owner)
	req.Header.Set("Origin", "http://localhost")
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}
func updateProposal() adaptiveProposal {
	return adaptiveProposal{Assessment: testAdaptiveVerdict("needs_improvement", 0), Summary: "收紧内容要求", Operations: []adaptiveOperation{{Kind: "update_step", StepID: "a", StepLabel: "A", Description: "补充事实校验", Instruction: "Check the source evidence."}}}
}
func insertProposal() adaptiveProposal {
	return adaptiveProposal{Summary: "在生成前新增检查", Operations: []adaptiveOperation{{Kind: "insert_step", StepID: "check", StepLabel: "检查", Description: "保存检查报告供下一步使用", Instruction: "Verify facts against the source.", After: "a", Before: "b"}}}
}
func TestAdaptivePatchPreservesContractsAndConnectsNewMaterial(t *testing.T) {
	_, _, _, files := adaptiveFixture(t)
	for _, proposal := range []adaptiveProposal{updateProposal(), insertProposal()} {
		out, _, err := applyAdaptivePatch(files, proposal)
		if err != nil {
			t.Fatal(err)
		}
		result := graphengine.Compile(out["workflow.yaml"], out["scenario/state.yml"], out["scenario/scenario.md"], graphengine.ProfilePublish)
		if !result.Valid || result.Graph.Nodes["b"].Mode != "human" || !strings.Contains(result.Graph.Nodes["a"].Prompt, "Keep the user requirements.") {
			t.Fatalf("contracts changed: %+v", result)
		}
		if len(result.Graph.Nodes["a"].Acceptance) != 1 {
			t.Fatal("acceptance criteria changed")
		}
		if proposal.Operations[0].Kind == "insert_step" {
			snapshot := graphengine.RuntimeSnapshot{Attempts: []graphengine.AttemptFact{{StepID: "a", Status: "succeeded", Validity: "effective"}, {StepID: "check", Status: "succeeded", Validity: "effective"}}, Materials: []graphengine.MaterialValue{{MaterialID: "source", RevisionID: "r", Valid: true}}, Routes: []graphengine.RouteFact{{From: "a", Activated: []string{"check"}, Validity: "effective"}, {From: "check", Activated: []string{"b"}, Validity: "effective"}}}
			if got := graphengine.Project(result.Graph, snapshot); got.Nodes["b"].Readiness != "blocked" {
				t.Fatal("successor must wait for the new report")
			}
		}
	}
	if _, _, err := applyAdaptivePatch(files, adaptiveProposal{Summary: "bad", Operations: []adaptiveOperation{{Kind: "delete_step", StepID: "a", Description: "x", Instruction: "x"}}}); err == nil {
		t.Fatal("unsupported operation accepted")
	}
	if strings.Contains(files["scenario/state.yml"], "Additional requirement") {
		t.Fatal("input mutated")
	}
}
func TestAdaptiveCommitInvalidatesRoutesAndIsolatesConversation(t *testing.T) {
	db, s, parent, files := adaptiveFixture(t)
	for _, a := range []orm.WorkflowSessionStep{{ID: "a1", SessionID: s.ID, StepID: "a", TaskID: "task-a", Status: "succeeded", Validity: "effective"}, {ID: "b1", SessionID: s.ID, StepID: "b", TaskID: "task-b", Status: "succeeded", Validity: "effective"}} {
		if err := db.Create(&a).Error; err != nil {
			t.Fatal(err)
		}
	}
	route := orm.WorkflowRouteDecision{ID: "route", SessionID: s.ID, FromStepID: "a", SourceAttemptID: "a1", ActivatedJSON: json.RawMessage(`["b"]`), PrunedJSON: json.RawMessage(`[]`), BypassedJSON: json.RawMessage(`[]`), WitnessJSON: json.RawMessage(`[]`), Validity: "effective"}
	if err := db.Create(&route).Error; err != nil {
		t.Fatal(err)
	}
	proposal := insertProposal()
	out, affected, err := applyAdaptivePatch(files, proposal)
	if err != nil {
		t.Fatal(err)
	}
	if err := commitAdaptiveOptimization(t.Context(), db, s, parent, out, affected, proposal); err != nil {
		t.Fatal(err)
	}
	var updated orm.WorkflowSession
	db.First(&updated, "id=?", s.ID)
	if updated.WorkflowRevisionID == s.WorkflowRevisionID || updated.AdaptiveVersionID == parent.ID {
		t.Fatal("snapshot not pinned")
	}
	if _, err := loadSessionGraph(t.Context(), db, &orm.WorkflowSession{ID: "another-session", WorkflowRevisionID: updated.WorkflowRevisionID}); err == nil {
		t.Fatal("private revision used in another session")
	}
	graph, err := loadSessionGraph(t.Context(), db, &updated)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := loadRuntimeSnapshot(t.Context(), db, s.ID, graph)
	if err != nil {
		t.Fatal(err)
	}
	if graphengine.Project(graph, snapshot).Nodes["a"].Readiness != "ready" {
		t.Fatal("optimized predecessor is not ready to rerun")
	}
	admitted, err := prepareContinuation(t.Context(), db, s.ID)
	if err != nil || !admitted {
		t.Fatalf("optimized run cannot continue: %v", err)
	}
	var count int64
	db.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND validity='effective'", s.ID).Count(&count)
	if count != 0 {
		t.Fatal("dependent attempts remain valid")
	}
	db.First(&route, "id=?", route.ID)
	if route.Validity != "stale" {
		t.Fatal("old edge still active")
	}
	repository := workflowstore.New(db)
	packages, err := repository.ListWorkflowPackages(t.Context(), "user-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(packages) != 1 {
		t.Fatalf("local package leaked into catalog: %d", len(packages))
	}
	pkg, err := repository.GetWorkflowPackage(t.Context(), "user-a", s.WorkflowID, updated.WorkflowRevisionID)
	if err != nil {
		t.Fatal(err)
	}
	if string(pkg.Files["assets/logo.bin"]) != files["assets/logo.bin"] {
		t.Fatal("binary runtime asset changed")
	}
	if _, err := repository.GetWorkflowPackage(t.Context(), "user-b", s.WorkflowID, updated.WorkflowRevisionID); err == nil {
		t.Fatal("other owner read private snapshot")
	}
	if err := commitAdaptiveOptimization(t.Context(), db, s, parent, out, affected, proposal); !errors.Is(err, errAdaptiveConflict) {
		t.Fatalf("stale model result applied: %v", err)
	}
}
func TestAdaptiveSavePublishAndOwnership(t *testing.T) {
	db, s, parent, files := adaptiveFixture(t)
	req := adaptiveEditRequest{ExpectedVersion: 1, WorkflowYAML: files["workflow.yaml"], StateYAML: files["scenario/state.yml"] + "\n# edited\n", Scenario: files["scenario/scenario.md"], Scripts: "{}", Layout: "{}", Summary: "人工检查节点"}
	raw, _ := json.Marshal(req)
	if rec := adaptiveRequest(t, SaveAdaptiveVersion, "PUT", s.ID, parent.ID, "user-b", string(raw)); rec.Code != 404 {
		t.Fatalf("owner leak: %d", rec.Code)
	}
	other := s
	other.ID = "other"
	other.AdaptiveVersionID = ""
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	if rec := adaptiveRequest(t, GetAdaptiveVersion, "GET", other.ID, parent.ID, "user-a", ""); rec.Code != 404 {
		t.Fatalf("cross-session read: %d", rec.Code)
	}
	if rec := adaptiveRequest(t, SaveAdaptiveVersion, "PUT", s.ID, parent.ID, "user-a", string(raw)); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if rec := adaptiveRequest(t, SaveAdaptiveVersion, "PUT", s.ID, parent.ID, "user-a", string(raw)); rec.Code != 409 {
		t.Fatal("stale editor overwrote newer draft")
	}
	rec := adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, parent.ID, "user-a", `{"expectedVersion":2}`)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var published orm.WorkflowConversationVersion
	db.First(&published, "id=?", parent.ID)
	if published.PublishedVersion != "v0.5.1" {
		t.Fatalf("wrong patch version %s", published.PublishedVersion)
	}
	publishedFiles, err := adaptiveFiles(db, published.PublishedRevisionID)
	if err != nil {
		t.Fatal(err)
	}
	if publishedFiles["assets/logo.bin"] != files["assets/logo.bin"] {
		t.Fatal("publish lost binary asset")
	}
	db.First(&s, "id=?", s.ID)
	if s.WorkflowRevisionID != parent.RevisionID {
		t.Fatal("publish changed active execution")
	}
	original, err := adaptiveFiles(db, parent.RevisionID)
	if err != nil {
		t.Fatal(err)
	}
	if original["scenario/state.yml"] != files["scenario/state.yml"] {
		t.Fatal("editing changed immutable snapshot")
	}
	req.ExpectedVersion = 2
	raw, _ = json.Marshal(req)
	if rec := adaptiveRequest(t, SaveAdaptiveVersion, "PUT", s.ID, parent.ID, "user-a", string(raw)); rec.Code != 409 {
		t.Fatal("published snapshot still editable")
	}
	rec = adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, parent.ID, "user-a", `{"expectedVersion":2}`)
	if rec.Code != 200 {
		t.Fatal("publish retry not idempotent")
	}
	var resource orm.WorkflowResource
	db.First(&resource, "plugin_ref=?", "user:user-a:adaptive-test")
	if resource.Version != 1 {
		t.Fatal("duplicate published revision")
	}
}
func TestAdaptiveBoundaryEvaluatesAutomaticallyAndFencesStop(t *testing.T) {
	for _, stop := range []bool{false, true} {
		t.Run(map[bool]string{false: "apply", true: "stop"}[stop], func(t *testing.T) {
			db, s, parent, _ := adaptiveFixture(t)
			modelconfig.SetConversationResolver(func(context.Context, *gorm.DB, string, string) (map[string]any, error) { return map[string]any{}, nil })
			t.Cleanup(func() { modelconfig.SetConversationResolver(nil) })
			calls := 0
			changed, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "attempt", "a", "succeeded", "required source evidence is incomplete", func(ctx context.Context, e adaptiveEvaluation) (adaptiveProposal, error) {
				calls++
				if e.Intent != "{}" || e.WorkflowYAML == "" {
					t.Fatal("missing context")
				}
				if stop {
					db.Model(&s).Updates(map[string]any{"state_version": gorm.Expr("state_version+1"), "status": "stopped"})
				}
				return updateProposal(), nil
			})
			if calls != 1 {
				t.Fatalf("calls=%d", calls)
			}
			if stop {
				if !errors.Is(err, errAdaptiveConflict) || changed {
					t.Fatalf("stop was ignored: %v", err)
				}
			} else if err != nil || !changed {
				t.Fatalf("automatic optimization failed: %v", err)
			}
			db.First(&s, "id=?", s.ID)
			if stop && s.AdaptiveVersionID != parent.ID {
				t.Fatal("new version after stop")
			}
			_, err = optimizeAdaptiveBoundary(t.Context(), db, s.ID, "attempt", "a", "succeeded", "duplicate", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
				t.Fatal("duplicate evaluated")
				return adaptiveProposal{}, nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAdaptiveAssessmentNoChangeErrorAndRoundLimit(t *testing.T) {
	for _, scenario := range []string{"pass", "unavailable", "limit"} {
		t.Run(scenario, func(t *testing.T) {
			db, s, parent, _ := adaptiveFixture(t)
			modelconfig.SetConversationResolver(func(context.Context, *gorm.DB, string, string) (map[string]any, error) { return map[string]any{}, nil })
			t.Cleanup(func() { modelconfig.SetConversationResolver(nil) })
			if err := db.Model(&s).Update("status", SessionStatusCompleted).Error; err != nil {
				t.Fatal(err)
			}
			if scenario == "limit" {
				run, err := ensureAdaptiveRun(db, s)
				if err != nil {
					t.Fatal(err)
				}
				if err := db.Model(&run).Update("adjustments", run.AdjustmentLimit).Error; err != nil {
					t.Fatal(err)
				}
			}
			changed, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "finished", "a", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
				if scenario == "unavailable" {
					return adaptiveProposal{}, errors.New("model unavailable")
				}
				if scenario == "limit" {
					return updateProposal(), nil
				}
				return adaptiveProposal{Assessment: testAdaptiveVerdict("passed", 2), Summary: "输出满足要求", Operations: []adaptiveOperation{}}, nil
			})
			if changed {
				t.Fatal("unexpected graph mutation")
			}
			if (scenario != "unavailable") != (err == nil) {
				t.Fatalf("unexpected result: %v", err)
			}
			db.First(&parent, "id=?", parent.ID)
			db.First(&s, "id=?", s.ID)
			want := map[string]string{"pass": "passed", "unavailable": "pending", "limit": "failed"}[scenario]
			if parent.Outcome != want {
				t.Fatalf("false assessment: %s want %s", parent.Outcome, want)
			}
			if scenario == "unavailable" && s.AdaptiveError == "" {
				t.Fatal("error not surfaced to panel")
			}
			if scenario == "limit" && adaptiveResult(t, db, s).StopReason != "adjustment_budget" {
				t.Fatal("budget stop not surfaced")
			}
			var count int64
			db.Model(&orm.WorkflowConversationVersion{}).Where("session_id=?", s.ID).Count(&count)
			if count != 1 {
				t.Fatal("non-adjustment created a version")
			}
		})
	}
}

func TestAdaptiveSummaryAndLayoutEditDoNotInvalidateExecution(t *testing.T) {
	db, s, v, files := adaptiveFixture(t)
	request := adaptiveEditRequest{ExpectedVersion: 1, WorkflowYAML: files["workflow.yaml"], StateYAML: files["scenario/state.yml"], Scenario: files["scenario/scenario.md"], Scripts: "{}", Layout: `{"a":{"x":120,"y":80}}`, Summary: "更清楚的版本说明"}
	raw, _ := json.Marshal(request)
	if response := adaptiveRequest(t, SaveAdaptiveVersion, "PUT", s.ID, v.ID, "user-a", string(raw)); response.Code != 200 {
		t.Fatal(response.Body.String())
	}
	if err := db.First(&v, "id=?", v.ID).Error; err != nil {
		t.Fatal(err)
	}
	if v.HasUnvalidatedEdits {
		t.Fatal("presentation-only edit invalidated the execution assessment")
	}
}

func TestAdaptiveConcurrentFirstPublicationAllocatesDistinctPatchVersions(t *testing.T) {
	db, s, v, _ := adaptiveFixture(t)
	other := s
	other.ID = "other-session"
	other.ConversationID = "other-conversation"
	other.AdaptiveVersionID = "other-version"
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	otherVersion := v
	otherVersion.ID = other.AdaptiveVersionID
	otherVersion.SessionID = other.ID
	if err := db.Create(&otherVersion).Error; err != nil {
		t.Fatal(err)
	}
	responses := make(chan *httptest.ResponseRecorder, 2)
	for _, target := range []struct{ session, version string }{{s.ID, v.ID}, {other.ID, otherVersion.ID}} {
		go func(session, version string) {
			responses <- adaptiveRequest(t, PublishAdaptiveVersion, "POST", session, version, "user-a", `{"expectedVersion":1}`)
		}(target.session, target.version)
	}
	for i := 0; i < 2; i++ {
		response := <-responses
		if response.Code != 200 {
			t.Fatalf("concurrent publish failed: %s", response.Body.String())
		}
	}
	var rows []orm.WorkflowConversationVersion
	if err := db.Order("published_version").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].PublishedVersion != "v0.5.1" || rows[1].PublishedVersion != "v0.5.2" {
		t.Fatalf("incorrect concurrent labels: %+v", rows)
	}
}

func testAdaptiveVerdict(verdict string, met int) adaptiveVerdict {
	checks := []adaptiveCheck{{ID: "user_goal", Status: "unmet", Evidence: "Final output incomplete"}, {ID: "a:0", Status: "unmet", Evidence: "Source needs verification"}}
	for i := 0; i < met; i++ {
		checks[i].Status = "met"
		checks[i].Evidence = "Verified against supplied artifacts"
	}
	if verdict == "unknown" {
		for i := met; i < len(checks); i++ {
			checks[i].Status = "unknown"
		}
	}
	return adaptiveVerdict{Verdict: verdict, Checks: checks}
}

func TestAdaptiveInvalidDraftCannotPublishOrCreateFormalResource(t *testing.T) {
	db, s, parent, files := adaptiveFixture(t)
	req := adaptiveEditRequest{ExpectedVersion: 1, WorkflowYAML: files["workflow.yaml"], StateYAML: "steps: [", Scenario: files["scenario/scenario.md"], Scripts: "{}", Layout: "{}"}
	raw, _ := json.Marshal(req)
	if rec := adaptiveRequest(t, SaveAdaptiveVersion, "PUT", s.ID, parent.ID, s.CreateUserID, string(raw)); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if rec := adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, parent.ID, s.CreateUserID, `{"expectedVersion":1}`); rec.Code != 409 {
		t.Fatal("stale publication was not fenced")
	}
	if rec := adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, parent.ID, s.CreateUserID, `{"expectedVersion":2}`); rec.Code == 200 {
		t.Fatal("invalid draft published")
	}
	var current orm.WorkflowConversationVersion
	if err := db.First(&current, "id=?", parent.ID).Error; err != nil {
		t.Fatal(err)
	}
	if current.EditVersion != 2 || current.PublishedRevisionID != "" {
		t.Fatalf("rejected publish corrupted draft: %+v", current)
	}
	var count int64
	if err := db.Model(&orm.WorkflowResource{}).Where("plugin_ref=?", "user:user-a:adaptive-test").Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("invalid publication allocated formal resource: %d %v", count, err)
	}
	if rec := adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, parent.ID, "user-b", `{"expectedVersion":2}`); rec.Code != 404 {
		t.Fatal("cross-owner publication was admitted")
	}
}
