package workflow

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/graphengine"
)

func adaptiveCompletedChain(t *testing.T) (*gorm.DB, orm.WorkflowSession, orm.WorkflowConversationVersion, map[string]string) {
	t.Helper()
	db, s, parent, files := adaptiveFixture(t)
	for _, id := range []string{"a", "b"} {
		if err := db.Create(&orm.WorkflowSessionStep{ID: id + "1", TaskID: "task-" + id, SessionID: s.ID, StepID: id, Attempt: 1, Status: "succeeded", Validity: "effective"}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&orm.WorkflowSlotRevision{ID: "source", SessionID: s.ID, SlotID: "source", Slot: "source", StepID: "a", Attempt: 1, Revision: 1, ProducerAttemptID: "a1", Selected: true, Validity: "effective", ContentSnapshot: json.RawMessage(`"original source"`)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowAttemptInputBinding{ID: "binding", AttemptID: "b1", SessionID: s.ID, MaterialID: "source", MaterialRevisionID: "source"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowRouteDecision{ID: "route", SessionID: s.ID, FromStepID: "a", SourceAttemptID: "a1", ActivatedJSON: json.RawMessage(`["b"]`), PrunedJSON: json.RawMessage(`[]`), BypassedJSON: json.RawMessage(`[]`), WitnessJSON: json.RawMessage(`[]`), Validity: "effective"}).Error; err != nil {
		t.Fatal(err)
	}
	return db, s, parent, files
}

func TestAdaptivePlanRejectsUnaffordableInsertionAtomically(t *testing.T) {
	db, s, parent, files := adaptiveCompletedChain(t)
	run, err := ensureAdaptiveRun(db, s)
	if err != nil {
		t.Fatal(err)
	}
	// Only the insertion and its changed consumer need execution; the producer is retained.
	if err := db.Model(&run).Update("execution_limit", 1).Error; err != nil {
		t.Fatal(err)
	}
	proposal := insertProposal()
	changed, affected, err := applyAdaptivePatch(files, proposal)
	if err != nil {
		t.Fatal(err)
	}
	var before int64
	db.Model(&orm.WorkflowRevision{}).Count(&before)
	if err := commitAdaptiveOptimization(t.Context(), db, s, parent, changed, affected, proposal); !errors.Is(err, errAdaptiveBudget) {
		t.Fatalf("unaffordable plan accepted: %v", err)
	}
	var current orm.WorkflowSession
	db.First(&current, "id=?", s.ID)
	if current.WorkflowRevisionID != s.WorkflowRevisionID || current.AdaptiveVersionID != parent.ID || current.StateVersion != s.StateVersion {
		t.Fatal("failed preflight changed execution pin")
	}
	var material orm.WorkflowSlotRevision
	db.First(&material, "id=?", "source")
	if !material.Selected || material.Validity != "effective" {
		t.Fatal("failed preflight invalidated original artifacts")
	}
	var after, versions, stale int64
	db.Model(&orm.WorkflowRevision{}).Count(&after)
	db.Model(&orm.WorkflowConversationVersion{}).Count(&versions)
	db.Model(&orm.WorkflowSessionStep{}).Where("validity='stale'").Count(&stale)
	if before != after || versions != 1 || stale != 0 {
		t.Fatal("partial graph/version/attempt mutation escaped rollback")
	}
	run = adaptiveResult(t, db, s)
	if run.Adjustments != 0 || run.ReservedStepsJSON != "{}" {
		t.Fatal("rejected amendment consumed allowance")
	}
}

func TestAdaptiveCommittedPlanKeepsItsAllowanceAfterOptimizationStops(t *testing.T) {
	db, s, parent, files := adaptiveCompletedChain(t)
	run, err := ensureAdaptiveRun(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&run).Updates(map[string]any{"execution_limit": 2, "final_evaluations": 1}).Error; err != nil {
		t.Fatal(err)
	}
	proposal := insertProposal()
	changed, affected, err := applyAdaptivePatch(files, proposal)
	if err != nil {
		t.Fatal(err)
	}
	if err := commitAdaptiveOptimization(t.Context(), db, s, parent, changed, affected, proposal); err != nil {
		t.Fatal(err)
	}
	run = adaptiveResult(t, db, s)
	reserved, err := adaptiveReservedSteps(run)
	if err != nil {
		t.Fatal(err)
	}
	if len(reserved) != 2 || reserved["a"] || !reserved["b"] || !reserved["check"] {
		t.Fatalf("incomplete reservation: %v", reserved)
	}
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	// Unrelated retries cannot steal the slots promised to this accepted version.
	if err := reserveAdaptiveExecutions(db, s, []string{"unplanned"}); !errors.Is(err, errAdaptiveBudget) {
		t.Fatal("unplanned retry spent reserved allowance")
	}
	if err := db.Model(&run).Update("stop_reason", "no_improvement").Error; err != nil {
		t.Fatal(err)
	}
	if response := adaptiveRequest(t, SetAdaptiveEnabled, "PUT", s.ID, "", s.CreateUserID, `{"enabled":false}`); response.Code != 200 {
		t.Fatal(response.Body.String())
	}
	db.First(&s, "id=?", s.ID)
	for _, step := range []string{"check", "b"} {
		if err := reserveAdaptiveExecutions(db, s, []string{step}); err != nil {
			t.Fatalf("committed %s was blocked: %v", step, err)
		}
	}
	run = adaptiveResult(t, db, s)
	reserved, err = adaptiveReservedSteps(run)
	if err != nil {
		t.Fatal(err)
	}
	if run.ExtraExecutions != 2 || len(reserved) != 0 {
		t.Fatalf("reservation consumption: %+v", run)
	}
	if err := reserveAdaptiveExecutions(db, s, []string{"a"}); !errors.Is(err, errAdaptiveBudget) {
		t.Fatal("reservation permitted unlimited repeats")
	}
}

func TestAdaptivePlanChecksDownstreamAttemptLimitBeforeRewinding(t *testing.T) {
	db, s, parent, files := adaptiveCompletedChain(t)
	for _, id := range []string{"b1", "b2", "b3"} {
		if err := db.Create(&orm.WorkflowTransitionCommand{CommandID: id, SessionID: s.ID, TargetStepID: "b", Operation: "execute", RetryOrigin: "automatic", Status: "accepted", ResponseJSON: json.RawMessage(`{}`)}).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"b2", "b3"} {
		if err := db.Create(&orm.WorkflowSessionStep{ID: id, TaskID: id, SessionID: s.ID, StepID: "b", Attempt: int(id[1] - '0'), Status: "succeeded", Validity: "stale"}).Error; err != nil {
			t.Fatal(err)
		}
	}
	changed, affected, err := applyAdaptivePatch(files, updateProposal())
	if err != nil {
		t.Fatal(err)
	}
	if err := commitAdaptiveOptimization(t.Context(), db, s, parent, changed, affected, updateProposal()); err == nil || !strings.Contains(err.Error(), "步骤 b") {
		t.Fatalf("downstream cap missed: %v", err)
	}
	var first orm.WorkflowSessionStep
	db.First(&first, "id=?", "a1")
	if first.Validity != "effective" {
		t.Fatal("upstream invalidated before downstream admission")
	}
}

func TestAdaptivePlanRejectsMissingFutureInput(t *testing.T) {
	db, s, parent, files := adaptiveFixture(t)
	// The root is executable, but its successor needs unavailable external input.
	files["workflow.yaml"] += "\nruntime:\n execution_limits:\n  a: {rounds: 8, timeout: 90}\n"
	files["workflow.yaml"] = strings.Replace(files["workflow.yaml"], "slots: [", "slots: [{id: unavailable, type: text, external: true},", 1)
	files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "inputs: [{material: source, required: true}]", "inputs: [{material: source, required: true}, {material: unavailable, required: true}]", 1)
	changed, affected, err := applyAdaptivePatch(files, updateProposal())
	if err != nil {
		t.Fatal(err)
	}
	if err := commitAdaptiveOptimization(t.Context(), db, s, parent, changed, affected, updateProposal()); err == nil || !strings.Contains(err.Error(), "阻塞步骤 [b]") {
		t.Fatalf("only root readiness checked: %v", err)
	}
	var current orm.WorkflowSession
	db.First(&current, "id=?", s.ID)
	if current.AdaptiveVersionID != parent.ID {
		t.Fatal("blocked graph committed")
	}
}

func TestAdaptiveInsertionRejectsAlternateEntryAndPreservesTimeouts(t *testing.T) {
	_, _, _, files := adaptiveFixture(t)
	files["workflow.yaml"] += "\nruntime:\n execution_limits:\n  a: {rounds: 8, timeout: 90, tool_calls: {save: 2}}\n"
	for _, proposal := range []adaptiveProposal{insertProposal(), updateProposal(), actionProposal("replace_step", "a")} {
		changed, _, err := applyAdaptivePatch(files, proposal)
		if err != nil {
			t.Fatal(err)
		}
		graph := graphengine.Compile(changed["workflow.yaml"], changed["scenario/state.yml"], changed["scenario/scenario.md"], graphengine.ProfilePublish).Graph
		if limit := graph.Runtime.ExecutionLimits["a"]; limit.Timeout != 90 || limit.Rounds != 8 || limit.ToolCalls["save"] != 2 {
			t.Fatalf("existing single-step policy changed: %+v", limit)
		}
	}
	files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "__start__: [{to: a}]", "__start__: [{to: a}, {to: b}]", 1)
	if _, _, err := applyAdaptivePatch(files, insertProposal()); err == nil {
		t.Fatal("inserted a required report not supplied on every successor entry")
	}
}

func TestAdaptiveRejectedRewindDoesNotCancelAnApprovedContinuation(t *testing.T) {
	db, s, parent, files := adaptiveCompletedChain(t)
	run, err := ensureAdaptiveRun(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&run).Updates(map[string]any{"execution_limit": 2, "final_evaluations": 1}).Error; err != nil {
		t.Fatal(err)
	}
	changed, affected, err := applyAdaptivePatch(files, updateProposal())
	if err != nil {
		t.Fatal(err)
	}
	if err := commitAdaptiveOptimization(t.Context(), db, s, parent, changed, affected, updateProposal()); err != nil {
		t.Fatal(err)
	}
	db.First(&s, "id=?", s.ID)
	if err := reserveAdaptiveExecutions(db, s, []string{"a"}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSessionStep{ID: "a2", TaskID: "a2", SessionID: s.ID, StepID: "a", Attempt: 2, Status: "succeeded", Validity: "effective"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSlotRevision{ID: "source2", SessionID: s.ID, SlotID: "source", Slot: "source", StepID: "a", Attempt: 2, Revision: 2, ProducerAttemptID: "a2", Selected: true, Validity: "effective", ContentSnapshot: json.RawMessage(`"new source"`)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowRouteDecision{ID: "route2", SessionID: s.ID, FromStepID: "a", SourceAttemptID: "a2", ActivatedJSON: json.RawMessage(`["b"]`), PrunedJSON: json.RawMessage(`[]`), BypassedJSON: json.RawMessage(`[]`), WitnessJSON: json.RawMessage(`[]`), Validity: "effective"}).Error; err != nil {
		t.Fatal(err)
	}
	response, status := transitionWorkflowSession(t.Context(), db, s.ID, transitionCommandRequest{CommandID: "unexpected-rewind", TaskID: "unexpected", TargetStepID: "a", Operation: "rewind", ExpectedStateVersion: s.StateVersion, GraphHash: s.GraphHash})
	if status != 409 || response.Error == nil || response.Error.Code != "ADAPTIVE_BUDGET_EXHAUSTED" {
		t.Fatalf("unexpected rejection: %d %+v", status, response.Error)
	}
	run = adaptiveResult(t, db, s)
	reserved, err := adaptiveReservedSteps(run)
	if err != nil {
		t.Fatal(err)
	}
	if run.Result != "running" || !reserved["b"] {
		t.Fatalf("unplanned retry cancelled promised work: %+v", run)
	}
	var current orm.WorkflowSessionStep
	db.First(&current, "id=?", "a2")
	if current.Validity != "effective" {
		t.Fatal("rejected rewind damaged successful predecessor")
	}
	if err := reserveAdaptiveExecutions(db, s, []string{"b"}); err != nil {
		t.Fatal("approved flow cannot finish: " + err.Error())
	}
}

func TestAdaptivePlanPreservesExplicitHumanAnswerAttemptAuthorization(t *testing.T) {
	db, s, parent, files := adaptiveFixture(t)
	if err := db.Model(&s).Update("workflow_mode", "dynamic").Error; err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a1", "a2", "a3"} {
		if err := db.Create(&orm.WorkflowSessionStep{ID: id, TaskID: id, SessionID: s.ID, StepID: "a", Attempt: int(id[1] - '0'), Status: "failed", Validity: "stale"}).Error; err != nil {
			t.Fatal(err)
		}
	}
	proposal := actionProposal("request_help", "a")
	changed, affected, err := applyAdaptivePatch(files, proposal)
	if err != nil {
		t.Fatal(err)
	}
	if err := commitAdaptiveOptimization(t.Context(), db, s, parent, changed, affected, proposal); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"expectedStateVersion": s.StateVersion, "answer": "Use the verified source supplied by the user."})
	response := adaptiveRequest(t, AnswerAdaptiveQuestion, "POST", s.ID, s.AdaptiveVersionID, s.CreateUserID, string(body))
	if response.Code != 200 {
		t.Fatal("human-authorized answer was blocked: " + response.Body.String())
	}
}

func TestAdaptivePlanDoesNotCountUserAttemptsAsAutomaticRetries(t *testing.T) {
	db, s, parent, files := adaptiveCompletedChain(t)
	for _, id := range []string{"b2", "b3", "b4"} {
		if err := db.Create(&orm.WorkflowSessionStep{ID: id, TaskID: id, SessionID: s.ID, StepID: "b", Attempt: int(id[1] - '0'), Status: "failed", Validity: "stale"}).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Create(&orm.WorkflowTransitionCommand{CommandID: id, SessionID: s.ID, TargetStepID: "b", Operation: "retry", RetryOrigin: "user", Status: "accepted", ResponseJSON: json.RawMessage(`{}`)}).Error; err != nil {
			t.Fatal(err)
		}
	}
	// Test the automatic attempt cap with the full final repair pool available.
	if _, err := ensureAdaptiveRun(db, s); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.WorkflowAdaptiveRun{}).Where("session_id=?", s.ID).Update("final_evaluations", 1).Error; err != nil {
		t.Fatal(err)
	}
	proposal := updateProposal()
	changed, affected, err := applyAdaptivePatch(files, proposal)
	if err != nil {
		t.Fatal(err)
	}
	if err := commitAdaptiveOptimization(t.Context(), db, s, parent, changed, affected, proposal); err != nil {
		t.Fatalf("user attempts exhausted automatic retry cap: %v", err)
	}
}
