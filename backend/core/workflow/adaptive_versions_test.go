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
	db := orm.MigrateTestDB(t, &orm.WorkflowResource{}, &orm.WorkflowRevision{}, &orm.WorkflowRevisionEntry{}, &orm.WorkflowBlob{}, &orm.WorkflowSession{}, &orm.WorkflowConversationVersion{}, &orm.WorkflowAdaptiveRun{}, &orm.WorkflowAdaptiveAssessment{}, &orm.WorkflowSessionStep{}, &orm.WorkflowSlotRevision{}, &orm.WorkflowHumanArtifact{}, &orm.WorkflowRouteDecision{}, &orm.WorkflowAttemptInputBinding{}, &orm.WorkflowOutbox{}, &orm.WorkflowEvent{}, &orm.WorkflowSlotOrder{}, &orm.WorkflowApprovalPreference{}, &orm.UserWorkflowSetting{}, &orm.UserChatSettings{}, &orm.SubAgentTask{}, &orm.SubAgentStep{}, &orm.WorkflowInputBinding{}, &orm.WorkflowInputResource{}, &orm.WorkflowReviewCheckpoint{}, &orm.ChatHistory{}, &orm.TaskExecutionTiming{}, &orm.TaskAttemptTiming{}, &orm.WorkflowStepIntent{}, &orm.SubAgentArtifact{}, &orm.WorkflowTransitionCommand{}, &orm.TaskCenterTask{}, &orm.Conversation{}).DB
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
`, "scenario/scenario.md": "## 场景描述\n\nProduce grounded outputs.\n\n## 工作流程\n\n### a（A）\n\nKeep the user requirements and produce grounded source material.\n\n### b（B）\n\nUse the source material to produce the result after human confirmation.\n", "assets/logo.bin": string([]byte{0xff, 0x00, 0xfe})}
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
	if err := db.Create(&orm.WorkflowSlotRevision{ID: "retained-source", SessionID: s.ID, SlotID: "source", Slot: "source", StepID: "a", Attempt: 0, Revision: 1, ProducerAttemptID: "a1", Selected: true, Validity: "effective", ContentSnapshot: json.RawMessage(`"source"`)}).Error; err != nil {
		t.Fatal(err)
	}
	out, affected, err := applyAdaptivePatch(files, proposal)
	if err != nil {
		t.Fatal(err)
	}
	if err := commitAdaptiveOptimization(t.Context(), db, s, parent, out, affected, proposal); err != nil {
		t.Fatal(err)
	}
	var updated orm.WorkflowSession
	db.First(&updated, "id=?", s.ID)
	var committed orm.WorkflowConversationVersion
	if err := db.First(&committed, "id=?", updated.AdaptiveVersionID).Error; err != nil {
		t.Fatal(err)
	}
	if committed.Summary != proposal.Operations[0].Description {
		t.Fatalf("version notes describe an assessment instead of changes: %q", committed.Summary)
	}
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
	if graphengine.Project(graph, snapshot).Nodes["check"].Readiness != "ready" {
		t.Fatal("inserted step is not ready against retained predecessor output")
	}
	admitted, err := prepareContinuation(t.Context(), db, s.ID)
	if err != nil || !admitted {
		t.Fatalf("optimized run cannot continue: %v", err)
	}
	var count int64
	db.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND validity='effective'", s.ID).Count(&count)
	if count != 1 {
		t.Fatal("only the unchanged predecessor should remain valid")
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
	db, s, parent, files := adaptiveEditableFixture(t)
	if rec := adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, parent.ID, "user-b", `{"expectedVersion":1}`); rec.Code != 404 {
		t.Fatal("owner leak", rec.Code)
	}
	rec := adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, parent.ID, "user-a", `{"expectedVersion":1}`)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var published orm.WorkflowConversationVersion
	db.First(&published, "id=?", parent.ID)
	if published.PublishedVersion != "v0.5.1" {
		t.Fatal(published.PublishedVersion)
	}
	publishedFiles, err := adaptiveFiles(db, published.PublishedRevisionID)
	if err != nil || publishedFiles["assets/logo.bin"] != files["assets/logo.bin"] {
		t.Fatal("lost runtime assets", err)
	}
	assertAdaptiveCanPublish(t, s.ID, parent.ID, false)
	// Retrying a successful publication must not allocate another revision.
	rec = adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, parent.ID, "user-a", `{"expectedVersion":1}`)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	req := adaptiveEditRequest{ExpectedVersion: 1, WorkflowYAML: files["workflow.yaml"], StateYAML: strings.Replace(files["scenario/state.yml"], "Produce result.", "Produce a concise grounded result.", 1), Scenario: files["scenario/scenario.md"], Scripts: "{}", Layout: "{}", Summary: "手动收紧结果要求"}
	raw, _ := json.Marshal(req)
	if rec := adaptiveRequest(t, SaveAdaptiveVersion, "PUT", s.ID, parent.ID, "user-b", string(raw)); rec.Code != 404 {
		t.Fatal("owner leak", rec.Code)
	}
	other := s
	other.ID = "other"
	other.AdaptiveVersionID = ""
	if err := db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	if rec := adaptiveRequest(t, GetAdaptiveVersion, "GET", other.ID, parent.ID, "user-a", ""); rec.Code != 404 {
		t.Fatal("cross-session read", rec.Code)
	}
	if rec := adaptiveRequest(t, SaveAdaptiveVersion, "PUT", s.ID, parent.ID, "user-a", string(raw)); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if rec := adaptiveRequest(t, SaveAdaptiveVersion, "PUT", s.ID, parent.ID, "user-a", string(raw)); rec.Code != 409 {
		t.Fatal("stale save accepted")
	}
	assertAdaptiveCanPublish(t, s.ID, parent.ID, true)
	rec = adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, parent.ID, "user-a", `{"expectedVersion":2}`)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var response struct {
		Data struct {
			ID         string
			CanPublish bool
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Data.ID == parent.ID || response.Data.CanPublish {
		t.Fatal("manual publication did not open the new saved snapshot")
	}
	var manual orm.WorkflowConversationVersion
	if err := db.First(&manual, "id=?", response.Data.ID).Error; err != nil {
		t.Fatal(err)
	}
	if manual.DisplayVersion != "v0.5.2" || manual.PublishedVersion != manual.DisplayVersion || manual.SourceVersionID != parent.ID || manual.SourceEditVersion != 2 {
		t.Fatalf("bad manual history: %+v", manual)
	}
	if manual.Selection == "adopted" || manual.Outcome == "passed" {
		t.Fatal("manual publish claimed unperformed acceptance")
	}
	assertAdaptiveCanPublish(t, s.ID, manual.ID, false)
	original, err := adaptiveFiles(db, published.PublishedRevisionID)
	if err != nil || original["scenario/state.yml"] != publishedFiles["scenario/state.yml"] {
		t.Fatal("published history mutated", err)
	}
	var restored orm.WorkflowConversationVersion
	db.First(&restored, "id=?", parent.ID)
	var restoredFiles map[string]string
	json.Unmarshal([]byte(restored.FilesJSON), &restoredFiles)
	if !sameAdaptivePublication(restoredFiles, publishedFiles) || restored.DisplayVersion != "v0.5.1" {
		t.Fatal("source history was overwritten")
	}
	db.First(&s, "id=?", s.ID)
	if s.WorkflowRevisionID != parent.RevisionID || s.AdaptiveVersionID != parent.ID {
		t.Fatal("publish changed active execution")
	}
	// A lost response retries the consumed save, despite the source now being restored.
	rec = adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, parent.ID, "user-a", `{"expectedVersion":2}`)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	json.Unmarshal(rec.Body.Bytes(), &response)
	if response.Data.ID != manual.ID {
		t.Fatal("publish retry changed identity")
	}
	var resource orm.WorkflowResource
	if err := db.Where(&orm.WorkflowResource{WorkflowRef: "user:user-a:adaptive-test"}).First(&resource).Error; err != nil {
		t.Fatal(err)
	}
	if resource.Version != 2 {
		t.Fatal("duplicate published revision", resource.Version)
	}
	var setting orm.UserWorkflowSetting
	if err := db.Where("user_id=? AND plugin_ref=?", s.CreateUserID, resource.WorkflowRef).First(&setting).Error; err != nil {
		t.Fatal("missing ordinary workflow settings", err)
	}
}

func assertAdaptiveCanPublish(t *testing.T, session, version string, expected bool) {
	t.Helper()
	rec := adaptiveRequest(t, GetAdaptiveVersion, "GET", session, version, "user-a", "")
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var response struct{ Data struct{ CanPublish bool } }
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if response.Data.CanPublish != expected {
		t.Fatalf("canPublish=%v, want %v", response.Data.CanPublish, expected)
	}
}

func TestAdaptivePublishedNoOpAndRevertedEditsStayUnpublishable(t *testing.T) {
	db, s, version, files := adaptiveEditableFixture(t)
	rec := adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, version.ID, "user-a", `{"expectedVersion":1}`)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	req := adaptiveEditRequest{ExpectedVersion: 1, WorkflowYAML: files["workflow.yaml"], StateYAML: files["scenario/state.yml"] + "\n# formatting only\n", Scenario: files["scenario/scenario.md"], Scripts: "{}", Layout: `{"a":{"x":120}}`, Summary: "补充版本说明"}
	save := func(expected bool) {
		t.Helper()
		raw, _ := json.Marshal(req)
		rec := adaptiveRequest(t, SaveAdaptiveVersion, "PUT", s.ID, version.ID, "user-a", string(raw))
		if rec.Code != 200 {
			t.Fatal(rec.Body.String())
		}
		req.ExpectedVersion++
		assertAdaptiveCanPublish(t, s.ID, version.ID, expected)
	}
	save(false)
	req.StateYAML = strings.Replace(files["scenario/state.yml"], "Produce result.", "Return a short result.", 1)
	save(true)
	req.StateYAML = files["scenario/state.yml"]
	save(false)
	rec = adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, version.ID, "user-a", `{"expectedVersion":4}`)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var resource orm.WorkflowResource
	if err := db.Where(&orm.WorkflowResource{WorkflowRef: "user:user-a:adaptive-test"}).First(&resource).Error; err != nil {
		t.Fatal(err)
	}
	if resource.Version != 1 {
		t.Fatal("no-op created a release")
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
	db, s, v, files := adaptiveEditableFixture(t)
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
	db, s, v, _ := adaptiveEditableFixture(t)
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
	var initial orm.WorkflowConversationVersion
	db.Where("session_id=? AND ordinal=0", s.ID).First(&initial)
	initial.ID = "other-baseline"
	initial.SessionID = other.ID
	if err := db.Create(&initial).Error; err != nil {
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
	if err := db.Where("published_version <> ?", "").Order("published_version").Find(&rows).Error; err != nil {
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
	db, s, parent, files := adaptiveEditableFixture(t)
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
	if err := db.Model(&orm.WorkflowResource{}).Where("plugin_ref=?", "user:user-a:adaptive-test").Count(&count).Error; err != nil || count != 0 { // workflow-naming: persistence
		t.Fatalf("invalid publication allocated formal resource: %d %v", count, err)
	}
	if rec := adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, parent.ID, "user-b", `{"expectedVersion":2}`); rec.Code != 404 {
		t.Fatal("cross-owner publication was admitted")
	}
}

func adaptiveEditableFixture(t *testing.T) (*gorm.DB, orm.WorkflowSession, orm.WorkflowConversationVersion, map[string]string) {
	t.Helper()
	db, s, baseline, files := adaptiveFixture(t)
	proposal := updateProposal()
	next, affected, err := applyAdaptivePatch(files, proposal)
	if err != nil {
		t.Fatal(err)
	}
	if err := commitAdaptiveOptimization(t.Context(), db, s, baseline, next, affected, proposal); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	var candidate orm.WorkflowConversationVersion
	if err := db.First(&candidate, "id=?", s.AdaptiveVersionID).Error; err != nil {
		t.Fatal(err)
	}
	return db, s, candidate, next
}

func TestAdaptiveInitialVersionIsImmutableAndReturnsConversation(t *testing.T) {
	db, s, baseline, files := adaptiveFixture(t)
	req := adaptiveEditRequest{ExpectedVersion: 1, WorkflowYAML: files["workflow.yaml"], StateYAML: files["scenario/state.yml"], Scripts: "{}"}
	body, _ := json.Marshal(req)
	for _, response := range []*httptest.ResponseRecorder{
		adaptiveRequest(t, SaveAdaptiveVersion, "PUT", s.ID, baseline.ID, "user-a", string(body)),
		adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, baseline.ID, "user-a", `{"expectedVersion":1}`),
	} {
		if response.Code != 400 {
			t.Fatalf("baseline mutation accepted: %d %s", response.Code, response.Body.String())
		}
	}
	var current orm.WorkflowConversationVersion
	db.First(&current, "id=?", baseline.ID)
	if current.FilesJSON != baseline.FilesJSON || current.EditVersion != baseline.EditVersion || current.PublishedRevisionID != "" {
		t.Fatal("baseline mutated")
	}
	response := adaptiveRequest(t, GetAdaptiveVersion, "GET", s.ID, baseline.ID, "user-a", "")
	if response.Code != 200 || !strings.Contains(response.Body.String(), `"isBaseline":true`) || !strings.Contains(response.Body.String(), `"conversationId":"conversation"`) {
		t.Fatal(response.Body.String())
	}
}

func TestAdaptiveBaselineDiffUsesNetSnapshotIncludingManualEdits(t *testing.T) {
	base := map[string]string{"scenario/state.yml": "steps:\n a: {label: A, prompt: original}\n b: {label: B, prompt: keep}\n"}
	candidate := map[string]string{"scenario/state.yml": "steps:\n a: {label: A, prompt: revised}\n c: {label: C, prompt: new}\n"}
	changes := adaptiveBaselineChanges(base, candidate)
	if len(changes) != 3 || changes[0].Kind != "modified" || changes[1].Kind != "removed" || changes[2].Kind != "added" {
		t.Fatalf("unexpected net changes: %+v", changes)
	}
	if changes[0].StepID != "a" || len(changes[0].Fields) != 1 || changes[0].Fields[0] != "prompt" {
		t.Fatalf("missing precise changed fields: %+v", changes[0])
	}
	if len(adaptiveBaselineChanges(base, base)) != 0 {
		t.Fatal("reverted edits still reported")
	}
	candidate["scenario/state.yml"] = "steps: ["
	if changes := adaptiveBaselineChanges(base, candidate); len(changes) != 1 || changes[0].Kind != "file" {
		t.Fatalf("invalid draft not described: %+v", changes)
	}
}

func TestAdaptiveBaselineDiffHandlesEditorStepLists(t *testing.T) {
	base := map[string]string{"scenario/state.yml": "steps:\n a: {label: A, prompt: original}\n b: {label: B, prompt: keep}\n"}
	for _, tc := range []struct {
		name, state string
		kinds       []string
	}{
		{"format only", "steps:\n - {id: a, label: A, prompt: original}\n - {id: b, label: B, prompt: keep}\n", nil},
		{"edited nodes", "steps:\n - {id: a, label: Renamed, prompt: revised}\n - {id: c, label: C, prompt: new}\n", []string{"modified", "removed", "added"}},
		{"invalid list", "steps: [{label: Missing ID}]\n", []string{"file"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changes := adaptiveBaselineChanges(base, map[string]string{"scenario/state.yml": tc.state})
			if len(changes) != len(tc.kinds) {
				t.Fatalf("unexpected changes: %+v", changes)
			}
			for i, kind := range tc.kinds {
				if changes[i].Kind != kind {
					t.Fatalf("unexpected changes: %+v", changes)
				}
			}
			if tc.name == "edited nodes" && changes[0].Target != "Renamed (a)" {
				t.Fatalf("missing edited label: %+v", changes)
			}
		})
	}
}

func TestAdaptiveRoundSavesOneVersionForMultipleOperations(t *testing.T) {
	db, s, baseline, files := adaptiveFixture(t)
	proposal := updateProposal()
	proposal.Operations = append(proposal.Operations, insertProposal().Operations...)
	updated, affected, err := applyAdaptivePatch(files, proposal)
	if err != nil {
		t.Fatal(err)
	}
	if err := commitAdaptiveOptimization(t.Context(), db, s, baseline, updated, affected, proposal); err != nil {
		t.Fatal(err)
	}
	var versions []orm.WorkflowConversationVersion
	if err := db.Where("session_id=?", s.ID).Order("ordinal").Find(&versions).Error; err != nil {
		t.Fatal(err)
	}
	if len(versions) != 2 || versions[1].DisplayVersion != "v0.5.1" {
		t.Fatalf("one version per round expected: %+v", versions)
	}
	var operations []adaptiveOperation
	if err := json.Unmarshal([]byte(versions[1].ChangesJSON), &operations); err != nil || len(operations) != 2 {
		t.Fatal("round operations were split or lost", err)
	}
}

func TestAdaptiveVersionReportUsesPinnedBaselineAndRecordedFeedback(t *testing.T) {
	db, s, candidate, _ := adaptiveEditableFixture(t)
	var baseline orm.WorkflowConversationVersion
	if err := db.Where("session_id=? AND ordinal=0", s.ID).First(&baseline).Error; err != nil {
		t.Fatal(err)
	}
	original, err := adaptiveFiles(db, baseline.RevisionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&baseline).Update("files_json", `{"scenario/state.yml":"wrong baseline"}`).Error; err != nil {
		t.Fatal(err)
	}
	feedback := adaptiveFeedback{Gaps: []adaptiveGap{{ID: "gap", StepID: "first", Evidence: "Observed green pixels", ExpectedImprovement: "Blue background"}}}
	trial, _ := json.Marshal(adaptiveTrial{Feedback: feedback})
	if err := db.Model(&candidate).Update("trial_json", string(trial)).Error; err != nil {
		t.Fatal(err)
	}
	response := adaptiveRequest(t, GetAdaptiveVersion, "GET", s.ID, candidate.ID, "user-a", "")
	if response.Code != 200 {
		t.Fatal(response.Body.String())
	}
	var payload struct {
		Data struct {
			BaselineFiles map[string]string `json:"baselineFiles"`
			Feedback      adaptiveFeedback  `json:"adjustmentFeedback"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Data.BaselineFiles["scenario/state.yml"] != original["scenario/state.yml"] {
		t.Fatal("report did not use pinned baseline")
	}
	if len(payload.Data.Feedback.Gaps) != 1 || payload.Data.Feedback.Gaps[0].Evidence != "Observed green pixels" {
		t.Fatalf("feedback lost: %+v", payload.Data.Feedback)
	}
	if response := adaptiveRequest(t, GetAdaptiveVersion, "GET", s.ID, candidate.ID, "user-b", ""); response.Code != 404 {
		t.Fatal("cross-owner diff exposed")
	}
}

func TestAdaptivePublicationAppearsInSourceDraftWithoutConversationShadow(t *testing.T) {
	db, s, version, files := adaptiveEditableFixture(t)
	if err := db.AutoMigrate(&orm.WorkflowDraft{}, &orm.WorkflowRepairRun{}); err != nil {
		t.Fatal(err)
	}
	formal := orm.WorkflowResource{ID: "zz-formal", WorkflowID: s.WorkflowID, WorkflowRef: "user:" + s.CreateUserID + ":" + s.WorkflowID, OwnerUserID: s.CreateUserID, OwnerScope: ownerScope(s.CreateUserID), SourceType: "user", RelativeRoot: "workflows/formal", Status: "active"}
	if err := db.Create(&formal).Error; err != nil {
		t.Fatal(err)
	}
	var baseline orm.WorkflowRevision
	for range 2 {
		var err error
		baseline, err = saveAdaptiveRevision(db, &formal, files, "previous publication", s.CreateUserID)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.First(&formal, "id=?", formal.ID).Error; err != nil {
			t.Fatal(err)
		}
	}
	draft := adaptiveDraft(files, formal)
	draft.ID = "source-draft"
	draft.WorkflowID = s.WorkflowID
	draft.CreatedBy = s.CreateUserID
	draft.Name = "Source draft"
	draft.BaseRevisionID = baseline.ID
	draft.Version = 7
	draft.GenerateStatus = "done"
	draft.CreatedAt = time.Now().Add(-time.Hour)
	draft.UpdatedAt = draft.CreatedAt
	if err := db.Create(&draft).Error; err != nil {
		t.Fatal(err)
	}
	// This row sorts before the formal resource and shares both legacy lookup keys.
	shadow := formal
	shadow.ID = "00-conversation"
	shadow.WorkflowRef = "conversation:other"
	shadow.RelativeRoot = "workflows/conversation-other"
	shadow.Status = "conversation"
	shadow.Version = 1
	if err := db.Create(&shadow).Error; err != nil {
		t.Fatal(err)
	}
	rec := adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, version.ID, s.CreateUserID, `{"expectedVersion":1}`)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if err := db.First(&formal, "id=?", formal.ID).Error; err != nil {
		t.Fatal(err)
	}
	response := toEnrichedDraftResponse(db, draft)
	if !response.Published || response.PublishedWorkflowRef != formal.WorkflowRef || response.CurrentRevisionNo != 3 || response.CurrentRevisionID != formal.HeadRevisionID || response.UpdatedAt != formal.UpdatedAt.Format(time.RFC3339) {
		t.Fatalf("publication missing or shadowed in draft response: %+v", response)
	}
	if response.BaseRevisionID != baseline.ID || response.Version != 7 || response.StateYAMLContent != draft.StateYAMLContent {
		t.Fatal("publication overwrote source draft")
	}
	// A later local edit remains newer than the publication and is never hidden.
	draft.UpdatedAt = formal.UpdatedAt.Add(time.Hour)
	draft.StateYAMLContent += "\n# unsaved publication changes\n"
	response = toEnrichedDraftResponse(db, draft)
	if response.UpdatedAt != draft.UpdatedAt.Format(time.RFC3339) || !response.DraftDirty {
		t.Fatal("lost newer unpublished edit")
	}
	// Retrying publication is idempotent and does not create v4.
	rec = adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, version.ID, s.CreateUserID, `{"expectedVersion":1}`)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	response = toEnrichedDraftResponse(db, draft)
	if response.CurrentRevisionNo != 3 {
		t.Fatal("duplicate publication")
	}
	// If only a conversation snapshot exists, the draft is still unpublished.
	if err := db.Delete(&formal).Error; err != nil {
		t.Fatal(err)
	}
	response = toEnrichedDraftResponse(db, draft)
	if response.Published || response.CurrentRevisionID != "" {
		t.Fatal("conversation snapshot exposed as formal workflow")
	}
}

func TestAdaptiveVersionPayloadUsesPublishedRevisionNumber(t *testing.T) {
	db, s, candidate, _ := adaptiveEditableFixture(t)
	rec := adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, candidate.ID, "user-a", `{"expectedVersion":1}`)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var published orm.WorkflowConversationVersion
	if err := db.First(&published, "id=?", candidate.ID).Error; err != nil {
		t.Fatal(err)
	}
	var revision orm.WorkflowRevision
	if err := db.First(&revision, "id=?", published.PublishedRevisionID).Error; err != nil {
		t.Fatal(err)
	}
	// Later publications must not relabel this historical conversation version.
	if err := db.Model(&orm.WorkflowResource{}).Where("id=?", revision.WorkflowResourceID).Update("version", revision.RevisionNo+5).Error; err != nil {
		t.Fatal(err)
	}
	unpublished := candidate
	unpublished.PublishedRevisionID = ""
	items, err := adaptiveVersionPayloads(db, []orm.WorkflowConversationVersion{published, unpublished})
	if err != nil {
		t.Fatal(err)
	}
	if items[0]["publishedRevisionNo"] != revision.RevisionNo || items[0]["displayVersion"] != candidate.DisplayVersion {
		t.Fatalf("publication number confused with content label or latest head: %#v", items[0])
	}
	if _, ok := items[1]["publishedRevisionNo"]; ok {
		t.Fatal("unpublished version has publication number")
	}
	rec = adaptiveRequest(t, GetAdaptiveVersion, "GET", s.ID, candidate.ID, "user-a", "")
	var response struct {
		Data struct {
			PublishedRevisionNo int64 `json:"publishedRevisionNo"`
		} `json:"data"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &response) != nil || response.Data.PublishedRevisionNo != revision.RevisionNo {
		t.Fatal("detail missing formal revision", rec.Body.String())
	}
	state, err := adaptiveState(db, s)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range state["versions"].([]map[string]any) {
		if item["id"] == candidate.ID {
			found = item["publishedRevisionNo"] == revision.RevisionNo
		}
	}
	if !found {
		t.Fatal("list missing formal revision")
	}
}

func TestAdaptiveVersionPayloadPinsInitialRevision(t *testing.T) {
	db, session, _, _ := adaptiveEditableFixture(t)
	var baseline orm.WorkflowConversationVersion
	if err := db.First(&baseline, "session_id=? AND ordinal=0", session.ID).Error; err != nil {
		t.Fatal(err)
	}
	var initial orm.WorkflowRevision
	if err := db.First(&initial, "id=?", baseline.RevisionID).Error; err != nil {
		t.Fatal(err)
	}
	// Advancing the resource must not relabel the start of this run.
	if err := db.Model(&orm.WorkflowResource{}).Where("id=?", initial.WorkflowResourceID).Update("version", initial.RevisionNo+10).Error; err != nil {
		t.Fatal(err)
	}
	state, err := adaptiveState(db, session)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range state["versions"].([]map[string]any) {
		if item["id"] == baseline.ID {
			found = true
			if item["baselineRevisionNo"] != initial.RevisionNo || item["isBaseline"] != true {
				t.Fatalf("incorrect initial revision: %#v", item)
			}
			if _, ok := item["publishedRevisionNo"]; ok {
				t.Fatal("initial revision mislabeled as new publication")
			}
		}
	}
	if !found {
		t.Fatal("initial version missing")
	}
	rec := adaptiveRequest(t, GetAdaptiveVersion, "GET", session.ID, baseline.ID, "user-a", "")
	var response struct {
		Data struct {
			BaselineRevisionNo int64 `json:"baselineRevisionNo"`
		} `json:"data"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &response) != nil || response.Data.BaselineRevisionNo != initial.RevisionNo {
		t.Fatal("detail missing initial revision", rec.Body.String())
	}
	baseline.RevisionID = "missing-initial-revision"
	if _, err := adaptiveVersionPayloads(db, []orm.WorkflowConversationVersion{baseline}); err == nil {
		t.Fatal("missing initial revision should be an error")
	}
}
