package workflow

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/displaystate"
	"lazymind/core/workflow/graphengine"
)

func actionProposal(kind, step string) adaptiveProposal {
	return adaptiveProposal{Summary: "调整执行计划", Operations: []adaptiveOperation{{Kind: kind, StepID: step, StepLabel: step, Description: "根据实际输入调整执行", Instruction: "Use the verified source and a different supported method.", Question: "应采用哪份数据？"}}}
}
func TestAdaptiveReplacePreservesStepContract(t *testing.T) {
	_, _, _, files := adaptiveFixture(t)
	out, affected, err := applyAdaptivePatch(files, actionProposal("replace_step", "a"))
	if err != nil {
		t.Fatal(err)
	}
	before := graphengine.Compile(files["workflow.yaml"], files["scenario/state.yml"], files["scenario/scenario.md"], graphengine.ProfilePublish).Graph.Nodes["a"]
	after := graphengine.Compile(out["workflow.yaml"], out["scenario/state.yml"], out["scenario/scenario.md"], graphengine.ProfilePublish).Graph.Nodes["a"]
	if after.Prompt == before.Prompt || len(affected) != 1 {
		t.Fatal("method not replaced")
	}
	before.Prompt = after.Prompt
	b, _ := json.Marshal(before)
	a, _ := json.Marshal(after)
	if string(a) != string(b) {
		t.Fatal("replacement changed material, approval or acceptance contract")
	}
}
func TestAdaptiveSkipPreservesReusableOutputsAndHistory(t *testing.T) {
	db, s, parent, files := adaptiveFixture(t)
	route := orm.WorkflowRouteDecision{ID: "start", SessionID: s.ID, FromStepID: "__start__", ActivatedJSON: json.RawMessage(`["a"]`), BypassedJSON: json.RawMessage(`[]`), PrunedJSON: json.RawMessage(`[]`), WitnessJSON: json.RawMessage(`[]`), Validity: "effective"}
	if err := db.Create(&route).Error; err != nil {
		t.Fatal(err)
	}
	proposal := actionProposal("skip_step", "a")
	changed, affected, err := applyAdaptivePatch(files, proposal)
	if err != nil {
		t.Fatal(err)
	}
	if err := commitAdaptiveOptimization(t.Context(), db, s, parent, changed, affected, proposal); err == nil {
		t.Fatal("missing required outputs were skipped")
	}
	material := orm.WorkflowSlotRevision{ID: "provided-source", SessionID: s.ID, SlotID: "source", Slot: "source", Revision: 1, Selected: true, Validity: "effective", ChangeSource: "human", ContentSnapshot: json.RawMessage(`"User provided, verified source"`)}
	if err := db.Create(&material).Error; err != nil {
		t.Fatal(err)
	}
	db.Model(&material).Update("change_source", "ai")
	if err := commitAdaptiveOptimization(t.Context(), db, s, parent, changed, affected, proposal); err == nil {
		t.Fatal("unverified generated output allowed a skip")
	}
	db.Model(&material).Update("change_source", "human")
	if err := commitAdaptiveOptimization(t.Context(), db, s, parent, changed, affected, proposal); err != nil {
		t.Fatal(err)
	}
	db.First(&s, "id=?", s.ID)
	view, err := projectSession(t.Context(), db, &s)
	if err != nil {
		t.Fatal(err)
	}
	if view.Projection.Nodes["a"].Branch != "bypassed" || view.Projection.Nodes["b"].Readiness != "ready" {
		t.Fatalf("skip did not advance: %+v", view.Projection)
	}
	db.First(&material, "id=?", material.ID)
	if !material.Selected || material.Validity != "effective" {
		t.Fatal("reusable output invalidated")
	}
	db.First(&route, "id=?", route.ID)
	if route.Validity != "stale" {
		t.Fatal("original routing history overwritten")
	}
	var attempts int64
	db.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND status='succeeded'", s.ID).Count(&attempts)
	if attempts != 0 {
		t.Fatal("skip fabricated a successful attempt")
	}
}
func TestAdaptiveRerunInvalidatesDependentAttemptsOnly(t *testing.T) {
	db, s, parent, files := adaptiveFixture(t)
	files["workflow.yaml"] = strings.Replace(files["workflow.yaml"], "{id: b, label: B}]", "{id: b, label: B}, {id: c, label: C}]", 1)
	files["workflow.yaml"] = strings.Replace(files["workflow.yaml"], "{id: result, type: text}]", "{id: result, type: text}, {id: side, type: text}]", 1)
	files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "__start__: [{to: a}]", "__start__: [{to: a}, {to: c}]", 1)
	files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "steps:\n", " c: [{to: __end__}]\nsteps:\n c: {label: C, mode: auto, outputs: [side]}\n", 1)
	var resource orm.WorkflowResource
	db.First(&resource, "id=?", parent.BaseResourceID)
	rev, err := saveAdaptiveRevision(db, &resource, files, "parallel fixture", s.CreateUserID)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&s).Updates(map[string]any{"plugin_revision_id": rev.ID, "graph_hash": rev.GraphHash, "graph_schema_version": rev.GraphSchemaVersion}).Error; err != nil {
		t.Fatal(err)
	}
	parent.RevisionID = rev.ID
	db.Model(&parent).Update("revision_id", rev.ID)

	for _, attempt := range []orm.WorkflowSessionStep{
		{ID: "a1", SessionID: s.ID, StepID: "a", Status: "succeeded", Validity: "effective"},
		{ID: "b1", SessionID: s.ID, StepID: "b", Status: "succeeded", Validity: "effective"},
		{ID: "other1", SessionID: s.ID, StepID: "c", Status: "succeeded", Validity: "effective"},
	} {
		if err := db.Create(&attempt).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&orm.WorkflowSlotRevision{ID: "source1", SessionID: s.ID, SlotID: "source", Slot: "source", StepID: "a", ProducerAttemptID: "a1", Revision: 1, Selected: true, Validity: "effective"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowAttemptInputBinding{AttemptID: "b1", MaterialID: "source", MaterialRevisionID: "source1"}).Error; err != nil {
		t.Fatal(err)
	}
	proposal := actionProposal("rerun_step", "a")
	out, affected, err := applyAdaptivePatch(files, proposal)
	if err != nil {
		t.Fatal(err)
	}
	if err := commitAdaptiveOptimization(t.Context(), db, s, parent, out, affected, proposal); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a1", "b1", "other1"} {
		var a orm.WorkflowSessionStep
		db.First(&a, "id=?", id)
		if (a.Validity == "stale") != (id != "other1") {
			t.Fatalf("wrong invalidation: %+v", a)
		}
	}
}
func TestAdaptiveHelpUsesDurableAnswerControlAndAutoNeverWaits(t *testing.T) {
	for _, mode := range []string{"dynamic", "auto"} {
		t.Run(mode, func(t *testing.T) {
			db, s, parent, files := adaptiveFixture(t)
			s.WorkflowMode = mode
			db.Model(&s).Update("workflow_mode", mode)
			proposal := resolveAdaptiveMode(mode, actionProposal("request_help", "a"))
			out, affected, err := applyAdaptivePatch(files, proposal)
			if err != nil {
				t.Fatal(err)
			}
			if err := commitAdaptiveOptimization(t.Context(), db, s, parent, out, affected, proposal); err != nil {
				t.Fatal(err)
			}
			db.First(&s, "id=?", s.ID)
			pending, err := displaystate.PendingInput(db, s)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "auto" {
				if pending != nil {
					t.Fatal("automatic mode paused for help")
				}
				graph, err := loadSessionGraph(t.Context(), db, &s)
				if err != nil || !strings.Contains(graph.Nodes["a"].Prompt, "Do not ask the user") {
					t.Fatalf("autonomous alternative missing: %v", err)
				}
				if err := validateAdaptiveRuntime(t.Context(), db, s, actionProposal("request_help", "a")); err == nil {
					t.Fatal("direct help bypassed auto policy")
				}
				return
			}
			if pending == nil || !pending.Adaptive {
				t.Fatal("question not durably pending")
			}
			if err := guardRunAdvance(db, s); err == nil {
				t.Fatal("execution bypassed question")
			}

			answer := "采用第二份材料"
			body := fmt.Sprintf(`{"expectedStateVersion":%d,"answer":%q}`, s.StateVersion, answer)
			if response := adaptiveRequest(t, AnswerAdaptiveQuestion, http.MethodPost, s.ID, pending.ArtifactID, "other-user", body); response.Code != 404 {
				t.Fatalf("other owner: %d", response.Code)
			}
			for range 2 {
				response := adaptiveRequest(t, AnswerAdaptiveQuestion, http.MethodPost, s.ID, pending.ArtifactID, s.CreateUserID, body)
				if response.Code != 200 {
					t.Fatalf("answer failed: %s", response.Body.String())
				}
			}

			db.First(&s, "id=?", s.ID)
			pending, err = displaystate.PendingInput(db, s)
			if err != nil || pending != nil {
				t.Fatalf("question remained after answer: %v", err)
			}
			graph, err := loadSessionGraph(t.Context(), db, &s)
			if err != nil || !strings.Contains(graph.Nodes["a"].Prompt, answer) {
				t.Fatalf("answer not in execution snapshot: %v", err)
			}
			var count int64
			db.Model(&orm.WorkflowConversationVersion{}).Where("session_id=?", s.ID).Count(&count)
			if count != 3 {
				t.Fatalf("answer retry created duplicate versions: %d", count)
			}
		})
	}
}
func TestAdaptiveHelpCannotRestartStoppedSession(t *testing.T) {
	db, s, parent, files := adaptiveFixture(t)
	s.WorkflowMode = "dynamic"
	db.Model(&s).Update("workflow_mode", "dynamic")
	p := actionProposal("request_help", "a")
	out, affected, _ := applyAdaptivePatch(files, p)
	if err := commitAdaptiveOptimization(t.Context(), db, s, parent, out, affected, p); err != nil {
		t.Fatal(err)
	}
	db.First(&s, "id=?", s.ID)
	db.Model(&s).Update("status", "stopped")
	request, err := displaystate.PendingInput(db, s)
	if err != nil || request == nil {
		t.Fatal(err)
	}
	err = db.Transaction(func(tx *gorm.DB) error { return answerAdaptiveInput(t.Context(), tx, &s, request, "answer") })
	if err == nil {
		t.Fatal("answer resumed stopped workflow")
	}
	var version orm.WorkflowConversationVersion
	db.First(&version, "id=?", request.ArtifactID)
	if version.Answer != "" {
		t.Fatal("rejected answer partially saved")
	}
}

func TestAdaptiveErrorCannotResumeAChangedRun(t *testing.T) {
	db, s, _, _ := adaptiveFixture(t)
	if err := db.Model(&orm.WorkflowSession{}).Where("id=?", s.ID).Update("state_version", gorm.Expr("state_version+1")).Error; err != nil {
		t.Fatal(err)
	}
	// Preserve the optimizer's original expected version, before the concurrent edit.
	if err := recordAdaptiveError(db, s, fmt.Errorf("optimizer unavailable")); !errors.Is(err, errAdaptiveConflict) {
		t.Fatalf("stale error was treated as recoverable: %v", err)
	}
}

func TestAdaptiveSkipLastStepFinalizesWithoutAnotherAttempt(t *testing.T) {
	db, s, parent, files := adaptiveFixture(t)
	if err := db.Create(&orm.WorkflowApprovalPreference{UserID: s.CreateUserID, WorkflowID: s.WorkflowID, StepID: "b", ApprovalRequired: false}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSessionStep{ID: "a1", SessionID: s.ID, StepID: "a", Attempt: 1, Status: "succeeded", Validity: "effective"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowRouteDecision{ID: "route", SessionID: s.ID, FromStepID: "a", SourceAttemptID: "a1", ActivatedJSON: json.RawMessage(`["b"]`), PrunedJSON: json.RawMessage(`[]`), BypassedJSON: json.RawMessage(`[]`), WitnessJSON: json.RawMessage(`[]`), Validity: "effective"}).Error; err != nil {
		t.Fatal(err)
	}
	for _, slot := range []string{"source", "result"} {
		if err := db.Create(&orm.WorkflowSlotRevision{ID: slot, SessionID: s.ID, SlotID: slot, Slot: slot, Revision: 1, Selected: true, Validity: "effective", ChangeSource: "human", ContentSnapshot: json.RawMessage(`"verified user material"`)}).Error; err != nil {
			t.Fatal(err)
		}
	}
	proposal := actionProposal("skip_step", "b")
	out, affected, err := applyAdaptivePatch(files, proposal)
	if err != nil {
		t.Fatal(err)
	}
	if err := commitAdaptiveOptimization(t.Context(), db, s, parent, out, affected, proposal); err != nil {
		t.Fatal(err)
	}
	db.First(&s, "id=?", s.ID)
	if s.Status != SessionStatusCompleted {
		t.Fatalf("skip left session hanging: %s", s.Status)
	}
	var version orm.WorkflowConversationVersion
	db.First(&version, "id=?", s.AdaptiveVersionID)
	if version.Outcome != "pending" {
		t.Fatalf("final assessment missing: %s", version.Outcome)
	}
}
