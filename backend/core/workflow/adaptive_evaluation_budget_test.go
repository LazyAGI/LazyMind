package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"strings"
	"testing"
)

func expandAdaptiveEvaluationGraph(t *testing.T, db *gorm.DB, s *orm.WorkflowSession, count int) {
	t.Helper()
	files, err := adaptiveFiles(db, s.WorkflowRevisionID)
	if err != nil {
		t.Fatal(err)
	}
	var manifest, state strings.Builder
	manifest.WriteString("id: adaptive-test\nname: Test\nsteps:\n")
	state.WriteString("steps:\n")
	for i := 0; i < count; i++ {
		fmt.Fprintf(&manifest, " - {id: step%d, label: Step}\n", i)
		fmt.Fprintf(&state, " step%d: {mode: auto, prompt: Produce the requested output.}\n", i)
	}
	state.WriteString("transitions:\n __start__: [{to: step0}]\n")
	for i := 0; i < count; i++ {
		target := fmt.Sprintf("step%d", i+1)
		if i == count-1 {
			target = "__end__"
		}
		fmt.Fprintf(&state, " step%d: [{to: %s}]\n", i, target)
	}
	files["workflow.yaml"], files["scenario/state.yml"] = manifest.String(), state.String()
	var resource orm.WorkflowResource
	if err := db.First(&resource, "id=?", "resource").Error; err != nil {
		t.Fatal(err)
	}
	revision, err := saveAdaptiveRevision(db, &resource, files, "long workflow", s.CreateUserID)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(s).Updates(map[string]any{"plugin_revision_id": revision.ID, "graph_hash": revision.GraphHash}).Error; err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(adaptiveEditableFiles(files))
	if err := db.Model(&orm.WorkflowConversationVersion{}).Where("id=?", s.AdaptiveVersionID).Updates(map[string]any{"revision_id": revision.ID, "files_json": string(raw)}).Error; err != nil {
		t.Fatal(err)
	}
}

func TestAdaptiveLongWorkflowRetainsFinalAcceptanceAfterStepRechecksExhausted(t *testing.T) {
	db, s := adaptiveEvaluatorFixture(t)
	expandAdaptiveEvaluationGraph(t, db, &s, 16)
	calls := 0
	evaluate := func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		calls++
		return adaptiveProposal{Summary: "checked", Assessment: adaptiveVerdict{Verdict: "unknown", Checks: []adaptiveCheck{{ID: "user_goal", Status: "unknown", Evidence: "await final output"}}}}, nil
	}
	for i := 0; i < 15; i++ {
		if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, fmt.Sprintf("task%d", i), fmt.Sprintf("step%d", i), "succeeded", "done", evaluate); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 7; i++ {
		if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, fmt.Sprintf("retry%d", i), "step0", "succeeded", "done", evaluate); err != nil {
			t.Fatal(err)
		}
	}
	run := adaptiveResult(t, db, s)
	if calls != 21 || run.StepEvaluations != 15 || run.Reassessments != 6 || run.FinalEvaluations != 0 || run.FinalEvaluationLimit != 4 || run.StopReason != "evaluation_budget" {
		t.Fatalf("pooled counts: calls=%d run=%+v", calls, run)
	}
	if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "task15", "step15", "succeeded", "done", evaluate); err != nil {
		t.Fatal(err)
	}
	if calls != 22 {
		t.Fatal("rechecks stole the last step's baseline assessment")
	}
	if err := db.Model(&s).Update("status", SessionStatusCompleted).Error; err != nil {
		t.Fatal(err)
	}
	finalCalls := 0
	final := func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		finalCalls++
		return adaptiveProposal{Summary: "final pass", Assessment: adaptiveVerdict{Verdict: "passed", Checks: []adaptiveCheck{{ID: "user_goal", Status: "met", Evidence: "final output checked"}}}}, nil
	}
	for range 2 {
		if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "final-task", "step15", "succeeded", "done", final); err != nil {
			t.Fatal(err)
		}
	}
	if finalCalls != 1 {
		t.Fatalf("final callback calls=%d", finalCalls)
	}
	run = adaptiveResult(t, db, s)
	if run.StepEvaluations != 16 || run.Reassessments != 6 || run.FinalEvaluations != 1 || run.Evaluations != 23 || run.EvaluationLimit != 26 {
		t.Fatalf("final stole intermediate budget: %+v", run)
	}
	settled, err := adaptiveBoundaryShouldStop(t.Context(), db, s.ID, true, false)
	if err != nil || !settled || adaptiveResult(t, db, s).Result != "completed" {
		t.Fatalf("final acceptance not honored: %v", err)
	}
}

func TestAdaptiveEvaluationLimitsFollowInsertionAndFrozenSkipWithoutRefunds(t *testing.T) {
	db, s := adaptiveEvaluatorFixture(t)
	expandAdaptiveEvaluationGraph(t, db, &s, 12)
	run, err := ensureAdaptiveRun(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if run.StepEvaluationLimit != 12 || run.ReassessmentLimit != 6 || run.FinalEvaluationLimit != 4 {
		t.Fatalf("initial limits: %+v", run)
	}
	expandAdaptiveEvaluationGraph(t, db, &s, 13)
	if err := refreshAdaptiveEvaluationLimits(db, s, &run); err != nil {
		t.Fatal(err)
	}
	if run.StepEvaluationLimit != 13 || run.EvaluationLimit != 23 {
		t.Fatal("new step received no assessment")
	}
	route := orm.WorkflowRouteDecision{ID: "skip", SessionID: s.ID, FromStepID: "step0", ActivatedJSON: json.RawMessage(`["step2"]`), BypassedJSON: json.RawMessage(`["step1"]`), PrunedJSON: json.RawMessage(`[]`), WitnessJSON: json.RawMessage(`[]`), Validity: "effective"}
	if err := db.Create(&route).Error; err != nil {
		t.Fatal(err)
	}
	if err := refreshAdaptiveEvaluationLimits(db, s, &run); err != nil {
		t.Fatal(err)
	}
	if run.StepEvaluationLimit != 12 {
		t.Fatal("unexecuted skipped step still reserved a credit")
	}
	if err := db.Create(&orm.WorkflowSessionStep{ID: "old", SessionID: s.ID, StepID: "step1", TaskID: "old", Status: "succeeded", Validity: "stale"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := refreshAdaptiveEvaluationLimits(db, s, &run); err != nil {
		t.Fatal(err)
	}
	if run.StepEvaluationLimit != 13 {
		t.Fatal("historical execution disappeared from allowance")
	}
	if err := db.Model(&route).Updates(map[string]any{"activated_json": json.RawMessage(`["__end__"]`), "bypassed_json": json.RawMessage(`[]`)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := refreshAdaptiveEvaluationLimits(db, s, &run); err != nil {
		t.Fatal(err)
	}
	if run.StepEvaluationLimit != 2 || run.ReassessmentLimit != 2 {
		t.Fatalf("pruned branch inflated limits: %+v", run)
	}
}

func TestAdaptiveAmendmentNeedsRemainingFinalAssessment(t *testing.T) {
	db, s := adaptiveEvaluatorFixture(t)
	run, err := ensureAdaptiveRun(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&run).Update("final_evaluations", run.FinalEvaluationLimit).Error; err != nil {
		t.Fatal(err)
	}
	if err := reserveAdaptiveAdjustment(db, s, updateProposal()); !errors.Is(err, errAdaptiveBudget) || adaptiveBudgetReason(err) != "final_evaluation_budget" {
		t.Fatalf("unverifiable amendment admitted: %v", err)
	}
	if adaptiveResult(t, db, s).Adjustments != 0 {
		t.Fatal("rejected amendment consumed a round")
	}
	if err := db.Model(&s).Update("status", SessionStatusCompleted).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "no-final-left", "b", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		t.Fatal("inference beyond final limit")
		return adaptiveProposal{}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := adaptiveBoundaryShouldStop(t.Context(), db, s.ID, true, false); err != nil {
		t.Fatal(err)
	}
	if adaptiveResult(t, db, s).Result == "completed" {
		t.Fatal("completion claimed without a final pass")
	}
}

func TestAdaptiveFinalAssessmentRemainsAvailableAfterEarlyStopping(t *testing.T) {
	for _, reason := range []string{"no_improvement", "adjustment_budget", "execution_budget", "evaluation_budget"} {
		t.Run(reason, func(t *testing.T) {
			db, s := adaptiveEvaluatorFixture(t)
			run, err := ensureAdaptiveRun(db, s)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&run).Update("stop_reason", reason).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&s).Update("status", SessionStatusCompleted).Error; err != nil {
				t.Fatal(err)
			}
			calls := 0
			_, err = optimizeAdaptiveBoundary(t.Context(), db, s.ID, "final", "b", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
				calls++
				return adaptiveProposal{Summary: "unknown", Assessment: testAdaptiveVerdict("unknown", 0)}, nil
			})
			if err != nil || calls != 1 || adaptiveResult(t, db, s).FinalEvaluations != 1 {
				t.Fatalf("final blocked by %s: %v", reason, err)
			}
		})
	}
}

func TestAdaptiveSkipToEndReceivesFinalAssessmentForNewRevision(t *testing.T) {
	db, s := adaptiveEvaluatorFixture(t)
	files, err := adaptiveFiles(db, s.WorkflowRevisionID)
	if err != nil {
		t.Fatal(err)
	}
	files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "mode: human", "mode: auto", 1)
	var resource orm.WorkflowResource
	if err := db.First(&resource, "id=?", "resource").Error; err != nil {
		t.Fatal(err)
	}
	rev, err := saveAdaptiveRevision(db, &resource, files, "automatic final step", s.CreateUserID)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&s).Updates(map[string]any{"plugin_revision_id": rev.ID, "graph_hash": rev.GraphHash}).Error; err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(adaptiveEditableFiles(files))
	if err := db.Model(&orm.WorkflowConversationVersion{}).Where("id=?", s.AdaptiveVersionID).Updates(map[string]any{"revision_id": rev.ID, "files_json": string(raw)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSessionStep{ID: "a1", TaskID: "task-a", SessionID: s.ID, StepID: "a", Status: "succeeded", Validity: "effective"}).Error; err != nil {
		t.Fatal(err)
	}
	for _, route := range []orm.WorkflowRouteDecision{
		{ID: "start", SessionID: s.ID, FromStepID: "__start__", ActivatedJSON: json.RawMessage(`["a"]`), BypassedJSON: json.RawMessage(`[]`), PrunedJSON: json.RawMessage(`[]`), WitnessJSON: json.RawMessage(`[]`), Validity: "effective"},
		{ID: "next", SessionID: s.ID, FromStepID: "a", SourceAttemptID: "a1", ActivatedJSON: json.RawMessage(`["b"]`), BypassedJSON: json.RawMessage(`[]`), PrunedJSON: json.RawMessage(`[]`), WitnessJSON: json.RawMessage(`[]`), Validity: "effective"},
	} {
		if err := db.Create(&route).Error; err != nil {
			t.Fatal(err)
		}
	}
	adaptiveMaterial(t, db, s, "already supplied final result")
	calls := 0
	changed, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "task-a", "a", "succeeded", "done", func(_ context.Context, request adaptiveEvaluation) (adaptiveProposal, error) {
		calls++
		if calls == 1 {
			p := actionProposal("skip_step", "b")
			p.Assessment = testAdaptiveVerdict("needs_improvement", 0)
			return p, nil
		}
		if request.StepID != "__workflow__" {
			t.Fatal("new revision was not evaluated as a whole")
		}
		return adaptiveProposal{Summary: "final pass", Assessment: testAdaptiveVerdict("passed", 2)}, nil
	})
	if err != nil || !changed || calls != 2 {
		t.Fatalf("skip-to-end omitted final evaluation: changed=%v calls=%d err=%v", changed, calls, err)
	}
	run := adaptiveResult(t, db, s)
	if run.StepEvaluations != 1 || run.FinalEvaluations != 1 || run.Reassessments != 0 {
		t.Fatalf("wrong pools: %+v", run)
	}
	if _, err := adaptiveBoundaryShouldStop(t.Context(), db, s.ID, true, false); err != nil {
		t.Fatal(err)
	}
	if adaptiveResult(t, db, s).Result != "completed" {
		t.Fatal("new revision's final pass was not settled")
	}
	if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "task-a", "a", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		t.Fatal("replayed callback repeated final acceptance")
		return adaptiveProposal{}, nil
	}); err != nil {
		t.Fatal(err)
	}
}
