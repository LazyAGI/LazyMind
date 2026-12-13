package workflow

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/modelconfig"
	"lazymind/core/workflow/graphengine"
)

func evaluationWaitFixture(t *testing.T) (*gorm.DB, orm.WorkflowSession) {
	t.Helper()
	db, s, version, files := adaptiveFixture(t)
	files["workflow.yaml"] = strings.Replace(files["workflow.yaml"], "steps: [", "steps: [{id: c, label: C}, ", 1)
	files["workflow.yaml"] = strings.Replace(files["workflow.yaml"], "slots: [", "slots: [{id: report, type: text}, ", 1)
	files["scenario/state.yml"] = strings.ReplaceAll(files["scenario/state.yml"], "mode: human", "mode: auto")
	files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "b: [{to: __end__}]", "b: [{to: c}]\n c: [{to: __end__}]", 1)
	files["scenario/state.yml"] += " c: {mode: auto, prompt: 'Read authoritative evidence.', inputs: [{material: result, required: true}], outputs: [report]}\n"
	files["scenario/scenario.md"] += "\n### c\nRead authoritative evidence and verify outputs.\n"
	var resource orm.WorkflowResource
	if err := db.First(&resource, "id=?", version.BaseResourceID).Error; err != nil {
		t.Fatal(err)
	}
	revision, err := saveAdaptiveRevision(db, &resource, files, "evidence wait", s.CreateUserID)
	if err != nil {
		t.Fatal(err)
	}
	s.WorkflowRevisionID, s.GraphHash = revision.ID, revision.GraphHash
	if err := db.Save(&s).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&version).Update("revision_id", revision.ID).Error; err != nil {
		t.Fatal(err)
	}
	route := orm.WorkflowRouteDecision{ID: "start", SessionID: s.ID, FromStepID: "__start__", ActivatedJSON: json.RawMessage(`["a"]`), PrunedJSON: json.RawMessage(`[]`), BypassedJSON: json.RawMessage(`[]`), WitnessJSON: json.RawMessage(`[]`), Validity: "effective"}
	if err := db.Create(&route).Error; err != nil {
		t.Fatal(err)
	}
	modelconfig.SetConversationResolver(func(context.Context, *gorm.DB, string, string) (map[string]any, error) { return map[string]any{}, nil })
	t.Cleanup(func() { modelconfig.SetConversationResolver(nil) })
	completeEvaluationWaitStep(t, db, s, "a", "source", "b")
	return db, s
}

func completeEvaluationWaitStep(t *testing.T, db *gorm.DB, s orm.WorkflowSession, step, slot, next string) {
	t.Helper()
	attempt := orm.WorkflowSessionStep{ID: step + "1", TaskID: "task-" + step, SessionID: s.ID, StepID: step, Attempt: 1, Status: "succeeded", Validity: "effective"}
	if err := db.Create(&attempt).Error; err != nil {
		t.Fatal(err)
	}
	value := orm.WorkflowSlotRevision{ID: slot, SessionID: s.ID, StepID: step, SlotID: slot, Slot: slot, Revision: 1, Attempt: 1, ProducerAttemptID: attempt.ID, Selected: true, Validity: "effective", ChangeSource: "ai", ContentSnapshot: json.RawMessage(`"evidence"`)}
	if err := db.Create(&value).Error; err != nil {
		t.Fatal(err)
	}
	active, _ := json.Marshal([]string{next})
	route := orm.WorkflowRouteDecision{ID: "route-" + step, SessionID: s.ID, FromStepID: step, SourceAttemptID: attempt.ID, ActivatedJSON: active, PrunedJSON: json.RawMessage(`[]`), BypassedJSON: json.RawMessage(`[]`), WitnessJSON: json.RawMessage(`[]`), Validity: "effective"}
	if err := db.Create(&route).Error; err != nil {
		t.Fatal(err)
	}
}

func waitingProposal() adaptiveProposal {
	return adaptiveProposal{Summary: "等待权威证据", WaitForSteps: []string{"c"}, Assessment: testAdaptiveVerdict("unknown", 0),
		Feedback: &adaptiveFeedback{Requirements: []adaptiveRequirement{{ID: "r1", Kind: "constraint", Source: "intent", Quote: "facts", Meaning: "Ground facts"}}, Gaps: []adaptiveGap{}}, Operations: []adaptiveOperation{}}
}

func establishEvaluationWait(t *testing.T, db *gorm.DB, s *orm.WorkflowSession) {
	t.Helper()
	if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "task-a", "a", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) { return waitingProposal(), nil }); err != nil {
		t.Fatal(err)
	}
	if err := db.First(s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
}

func TestAdaptiveEvaluationWaitDefersOnlyIntermediateInference(t *testing.T) {
	db, s := evaluationWaitFixture(t)
	establishEvaluationWait(t, db, &s)
	completeEvaluationWaitStep(t, db, s, "b", "result", "c")
	if changed, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "task-b", "b", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		t.Fatal("repeated model call before evidence producer ran")
		return adaptiveProposal{}, nil
	}); err != nil || changed {
		t.Fatalf("wait changed runtime: %v", err)
	}
	run := adaptiveResult(t, db, s)
	if run.Evaluations != 1 || run.Acceptance != "unknown" {
		t.Fatalf("wait consumed budget or accepted: %+v", run)
	}
	completeEvaluationWaitStep(t, db, s, "c", "report", "__end__")
	if err := db.Model(&s).Update("status", SessionStatusCompleted).Error; err != nil {
		t.Fatal(err)
	}
	calls := 0
	if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "task-c", "c", "succeeded", "done", func(_ context.Context, request adaptiveEvaluation) (adaptiveProposal, error) {
		calls++
		if !strings.Contains(request.Artifacts, "report") {
			t.Fatal("final evaluation omitted new evidence")
		}
		p := waitingProposal()
		p.WaitForSteps = nil
		p.Assessment = testAdaptiveVerdict("passed", 2)
		return p, nil
	}); err != nil {
		t.Fatal(err)
	}
	run = adaptiveResult(t, db, s)
	if calls != 1 || run.Evaluations != 2 || run.FinalEvaluations != 1 {
		t.Fatalf("final independent assessment not admitted: %+v", run)
	}
}

func TestAdaptiveEvaluationWaitWakesOnChangedContextOrExecution(t *testing.T) {
	for _, scenario := range []string{"failure", "user_intent", "user_material", "order", "recovery", "unselected", "revision", "producer", "manual", "complete", "disabled"} {
		t.Run(scenario, func(t *testing.T) {
			db, s := evaluationWaitFixture(t)
			establishEvaluationWait(t, db, &s)
			status := "succeeded"
			switch scenario {
			case "failure":
				status = "failed"
			case "user_intent":
				s.IntentContext = `{"text":"changed requirements"}`
			case "user_material":
				if err := db.Create(&orm.WorkflowSlotRevision{ID: "human", SessionID: s.ID, SlotID: "extra", Slot: "extra", Revision: 1, Selected: true, Validity: "effective", ChangeSource: "human", ContentSnapshot: json.RawMessage(`"new"`)}).Error; err != nil {
					t.Fatal(err)
				}
			case "recovery":
				if err := db.Model(&orm.WorkflowAdaptiveRun{}).Where("session_id=?", s.ID).Update("user_recoveries", 1).Error; err != nil {
					t.Fatal(err)
				}
			case "order":
				if err := db.Create(&orm.WorkflowSlotOrder{SessionID: s.ID, SlotID: "source", OrderList: json.RawMessage(`[1,0]`)}).Error; err != nil {
					t.Fatal(err)
				}
			case "unselected":
				if err := db.Model(&orm.WorkflowSlotRevision{}).Where("id=?", "source").Update("selected", false).Error; err != nil {
					t.Fatal(err)
				}
			case "revision":
				s.WorkflowRevisionID = "different"
			case "producer":
				completeEvaluationWaitStep(t, db, s, "c", "report", "__end__")
			case "manual":
				s.WorkflowMode = "manual"
			case "complete":
				s.Status = SessionStatusCompleted
			case "disabled":
				s.AdaptiveEnabled = false
			}
			waiting, err := adaptiveEvaluationWaiting(t.Context(), db, s, "b", status)
			if err != nil || waiting {
				t.Fatalf("%s did not wake: %v", scenario, err)
			}
		})
	}
}

func TestAdaptiveEvaluationWaitHonorsRequiredCheckpoints(t *testing.T) {
	for _, boundary := range []string{"post_step", "next_check", "publication", "input_checkpoint", "approval"} {
		t.Run(boundary, func(t *testing.T) {
			db, s := evaluationWaitFixture(t)
			graph, err := loadSessionGraph(t.Context(), db, &s)
			if err != nil {
				t.Fatal(err)
			}
			switch boundary {
			case "post_step":
				graph.Runtime.PostStepChecks = []graphengine.PostStepCheck{{StepID: "a", Tool: "verify"}}
			case "next_check":
				graph.Runtime.PostStepChecks = []graphengine.PostStepCheck{{StepID: "b", Tool: "verify"}}
			case "publication":
				graph.Runtime.Publication = &graphengine.PublicationPolicy{Step: "b"}
			case "input_checkpoint":
				graph.Runtime.InputCheckpoint = &graphengine.InputCheckpoint{AfterStep: "a", Slot: "source", BeforeSteps: []string{"b"}}
			case "approval":
				node := graph.Nodes["b"]
				node.Mode = "human"
				graph.Nodes["b"] = node
			}
			if err := db.Model(&orm.WorkflowRevision{}).Where("id=?", s.WorkflowRevisionID).Update("compiled_graph", graph.JSON()).Error; err != nil {
				t.Fatal(err)
			}
			establishEvaluationWait(t, db, &s)
			waiting, err := adaptiveEvaluationWaiting(t.Context(), db, s, "a", "succeeded")
			if err != nil || waiting {
				t.Fatalf("%s checkpoint deferred: %v", boundary, err)
			}
		})
	}
}

func TestAdaptiveEvaluationWaitReassessesChangedFile(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LAZYMIND_UPLOAD_ROOT", root)
	path := filepath.Join(root, "evidence.txt")
	if err := os.WriteFile(path, []byte("original facts"), 0600); err != nil {
		t.Fatal(err)
	}
	db, s := evaluationWaitFixture(t)
	value, _ := json.Marshal(map[string]string{"path": path})
	if err := db.Model(&orm.WorkflowSlotRevision{}).Where("id=?", "source").Update("content_snapshot", json.RawMessage(value)).Error; err != nil {
		t.Fatal(err)
	}
	establishEvaluationWait(t, db, &s)
	before, err := adaptiveSnapshot(t.Context(), db, s)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("changed facts"), 0600); err != nil {
		t.Fatal(err)
	}
	completeEvaluationWaitStep(t, db, s, "b", "result", "c")
	calls := 0
	if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "task-b", "b", "succeeded", "done", func(_ context.Context, request adaptiveEvaluation) (adaptiveProposal, error) {
		calls++
		var previous, fresh []adaptiveArtifact
		if err := json.Unmarshal([]byte(before), &previous); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal([]byte(request.Artifacts), &fresh); err != nil {
			t.Fatal(err)
		}
		matched := false
		for _, artifact := range fresh {
			if artifact.ID == "source" {
				matched = artifact.Content != nil && artifact.Content.SHA256 != previous[0].Content.SHA256
			}
		}
		if !matched {
			t.Fatal("reassessment did not read changed file")
		}
		return waitingProposal(), nil
	}); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("file mutation did not wake the evaluator")
	}
}

func TestAdaptiveEvaluationWaitRejectsUnknownCompletedAndContradictoryTargets(t *testing.T) {
	for _, scenario := range []string{"unknown", "completed", "duplicate", "gap", "operation", "passed", "final"} {
		t.Run(scenario, func(t *testing.T) {
			db, s := evaluationWaitFixture(t)
			p := waitingProposal()
			a := orm.WorkflowAdaptiveAssessment{}
			switch scenario {
			case "unknown":
				p.WaitForSteps = []string{"missing"}
			case "completed":
				p.WaitForSteps = []string{"a"}
			case "duplicate":
				p.WaitForSteps = []string{"c", "c"}
			case "gap":
				p.Feedback.Gaps = []adaptiveGap{{ID: "g1"}}
			case "operation":
				p.Operations = []adaptiveOperation{{Kind: "rerun_step", StepID: "a"}}
			case "passed":
				p.Assessment = testAdaptiveVerdict("passed", 2)
			case "final":
				a.Complete = true
			}
			if _, err := captureAdaptiveEvaluationWait(t.Context(), db, s, a, p, orm.WorkflowAdaptiveRun{}); err == nil {
				t.Fatal("invalid wait accepted")
			}
		})
	}
}
