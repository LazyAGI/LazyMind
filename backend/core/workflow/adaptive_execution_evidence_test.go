package workflow

import (
	"encoding/json"
	"strings"
	"testing"

	"lazymind/core/common/orm"
)

func TestAdaptiveExecutionEvidenceIsFrozenAndBoundToAnonymousSide(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	trial, err := decodeAdaptiveTrial(v)
	if err != nil || trial.Execution == nil || len(trial.Execution.Steps) != 1 {
		t.Fatalf("missing durable baseline execution evidence: %+v %v", trial.Execution, err)
	}
	if err := db.Create(&orm.WorkflowReviewCheckpoint{ID: "review", SessionID: s.ID, AttemptID: "review-attempt", StepID: "a", Status: "pending"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&v).Update("question", "Need a decision").Error; err != nil {
		t.Fatal(err)
	}
	completeAdaptiveTrialStep(t, db, s)
	s.Status = "completed"
	evidence, err := captureAdaptiveExecutionEvidence(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if evidence.Steps[0].Method == trial.Execution.Steps[0].Method || !strings.Contains(evidence.Steps[0].Method, "Check the source evidence.") {
		t.Fatal("current method or frozen baseline method is missing")
	}
	if evidence.WorkflowRef != trial.Execution.WorkflowRef || strings.HasPrefix(evidence.WorkflowRef, "conversation:") {
		t.Fatal("private execution lost original workflow identity")
	}
	if evidence.HelpRequests != 1 || evidence.ReviewRequests != 1 || trial.Execution.HelpRequests != 0 || trial.Execution.ReviewRequests != 0 {
		t.Fatal("baseline evidence was overwritten or human interaction omitted")
	}
	if len(evidence.Steps) != 1 || evidence.Steps[0].Status != "succeeded" {
		t.Fatalf("stale attempts leaked: %+v", evidence.Steps)
	}
	base := `[{"id":"private-old","slotId":"notice","value":"old"}]`
	candidate := `[{"id":"private-new","slotId":"notice","value":"new"}]`
	for i := 0; i < 20; i++ {
		input, side, err := adaptiveComparisonRequest(trial, base, candidate, evidence)
		if err != nil {
			t.Fatal(err)
		}
		current, prior := input.ExecutionB, input.ExecutionA
		output := input.B
		if side == "a" {
			current, prior, output = input.ExecutionA, input.ExecutionB, input.A
		}
		if current.Status != "completed" || current.HelpRequests != 1 || prior.HelpRequests != 0 || !strings.Contains(string(output), "new") {
			t.Fatal("A/B randomization detached execution facts from artifacts")
		}
		raw, _ := json.Marshal(input)
		for _, secret := range []string{"private-old", "private-new", "source-attempt", "candidate-attempt", "Need a decision"} {
			if strings.Contains(string(raw), secret) {
				t.Fatalf("judge received private identity or prompt %s", secret)
			}
		}
	}
}

func TestAdaptiveMissingHistoricalExecutionRemainsMissing(t *testing.T) {
	input, _, err := adaptiveComparisonRequest(adaptiveTrial{}, "[]", "[]", nil)
	if err != nil || input.ExecutionA != nil || input.ExecutionB != nil {
		t.Fatal("invented missing execution evidence", err)
	}
}

func TestAdaptiveAdjustmentReceiptsUseBoundRevisionNotEditorDraft(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	trial, err := decodeAdaptiveTrial(v)
	if err != nil {
		t.Fatal(err)
	}
	if trial.Execution.Adjustment == nil || len(trial.Execution.Adjustment.Operations) != 0 {
		t.Fatal("frozen baseline acquired candidate operations")
	}
	// An unpublished editor change must not become evidence about the run.
	if err := db.Model(&v).Updates(map[string]any{"files_json": `{"scripts/fake.py":"EDITOR_ONLY_SECRET"}`, "summary": "PLANNER_CLAIM_SECRET"}).Error; err != nil {
		t.Fatal(err)
	}
	e, err := captureAdaptiveExecutionEvidence(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if e.Adjustment == nil || len(e.Adjustment.Operations) != 1 || e.Adjustment.Operations[0].Kind != "update_step" || e.Adjustment.Operations[0].StepID != "a" || !e.Adjustment.ScriptsUnchanged {
		t.Fatalf("missing committed configuration receipt: %+v", e.Adjustment)
	}
	raw, _ := json.Marshal(e)
	for _, secret := range []string{"EDITOR_ONLY_SECRET", "PLANNER_CLAIM_SECRET", v.ID, v.DisplayVersion} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("leaked candidate identity or draft: %s", secret)
		}
	}
	s.WorkflowRevisionID = "unrelated-revision"
	if _, err := captureAdaptiveExecutionEvidence(db, s); err == nil {
		t.Fatal("accepted mismatched revision evidence")
	}
}

func TestAdaptiveExecutionEvidenceIncludesOnlyEffectiveToolReceiptsAndRouting(t *testing.T) {
	db, s, _, _ := adaptiveFixture(t)
	if err := db.Create(&orm.SubAgentTask{ID: "live-task", AgentType: "workflow_step", ExecutionID: "live-exec", Status: "succeeded", InputSlots: json.RawMessage(`[]`), OutputSlots: json.RawMessage(`[]`)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSessionStep{ID: "live-attempt", SessionID: s.ID, StepID: "a", TaskID: "live-task", Status: "succeeded", Validity: "effective"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.SubAgentTask{ID: "old-task", AgentType: "workflow_step", Status: "succeeded", InputSlots: json.RawMessage(`[]`), OutputSlots: json.RawMessage(`[]`)}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSessionStep{ID: "old-attempt", SessionID: s.ID, StepID: "a", TaskID: "old-task", Status: "succeeded", Validity: "superseded"}).Error; err != nil {
		t.Fatal(err)
	}
	for _, record := range []orm.SubAgentStep{
		{ID: "live-receipt", TaskID: "live-task", Role: "tool", Content: json.RawMessage(`{"tool_results":[{"name":"select_route","result":"PRIVATE_RESPONSE"},{"name":"save_artifacts"},{"name":"save_artifacts"}]}`)},
		{ID: "old-receipt", TaskID: "old-task", Role: "tool", Content: json.RawMessage(`{"tool_results":[{"name":"stale_tool"}]}`)},
		{ID: "assistant-text", TaskID: "live-task", ExecutionID: "live-exec", Role: "assistant", Content: json.RawMessage(`{"tool_results":[{"name":"invented_tool"}]}`)},
	} {
		if err := db.Create(&record).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&orm.WorkflowRouteDecision{ID: "decision", SessionID: s.ID, FromStepID: "a", SourceAttemptID: "live-attempt", ActivatedJSON: json.RawMessage(`[]`), PrunedJSON: json.RawMessage(`[]`), BypassedJSON: json.RawMessage(`["b"]`), WitnessJSON: json.RawMessage(`[]`), Validity: "effective"}).Error; err != nil {
		t.Fatal(err)
	}
	evidence, err := captureAdaptiveExecutionEvidence(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if len(evidence.Steps) != 1 || strings.Join(evidence.Steps[0].RecordedTools, ",") != "save_artifacts,select_route" {
		t.Fatalf("wrong tool evidence: %+v", evidence)
	}
	if len(evidence.DecidedRoutes) != 1 || evidence.DecidedRoutes[0] != "a" || len(evidence.BypassedSteps) != 1 || evidence.BypassedSteps[0] != "b" || len(evidence.PrunedSteps) != 0 {
		t.Fatalf("missing runtime routing: %+v", evidence)
	}
	raw, _ := json.Marshal(evidence)
	for _, private := range []string{"PRIVATE_RESPONSE", "live-task", "live-exec", "stale_tool", "invented_tool"} {
		if strings.Contains(string(raw), private) {
			t.Fatalf("leaked %s", private)
		}
	}
}

func TestAdaptiveEvidencePreservesExecutionAndMaterialIdentity(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	trial, err := decodeAdaptiveTrial(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSlotRevision{ID: "retained-facts", SessionID: s.ID, SlotID: "facts", Slot: "facts", Selected: true, Validity: "effective", ChangeSource: "human", ContentSnapshot: json.RawMessage(`"fixed facts"`)}).Error; err != nil {
		t.Fatal(err)
	}
	before, err := captureAdaptiveExecutionEvidence(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if trial.Execution.History[0].Key != before.History[0].Key {
		t.Fatal("snapshot lost prior execution identity")
	}
	completeAdaptiveTrialStep(t, db, s)
	after, err := captureAdaptiveExecutionEvidence(db, s)
	if err != nil {
		t.Fatal(err)
	}
	if len(before.History) != 1 || len(after.History) != 2 {
		t.Fatalf("missing execution history: %+v %+v", before, after)
	}
	found := false
	for _, record := range after.History {
		if record.Key == before.History[0].Key {
			found = true
			if record.Effective {
				t.Fatal("retired attempt presented as effective")
			}
		}
	}
	if !found {
		t.Fatal("lost baseline attempt identity")
	}
	if len(before.Materials) != 1 || len(after.Materials) != 2 {
		t.Fatal("missing stored materials")
	}
	for _, material := range after.Materials {
		if material.SlotID == "facts" && material.Key != before.Materials[0].Key {
			t.Fatal("retained material lost identity")
		}
		if material.SlotID == "source" && material.Key == trial.Execution.Materials[0].Key {
			t.Fatal("regenerated material presented as retained")
		}
	}
	again, err := captureAdaptiveExecutionEvidence(db, s)
	if err != nil || again.Materials[0].Key != after.Materials[0].Key {
		t.Fatal("stable stored material lost identity", err)
	}
}
