package workflow

import (
	"encoding/json"
	"lazymind/core/common/orm"
	"lazymind/core/subagent"
	"lazymind/core/workflow/executor"
	"strings"
	"testing"
)

func TestAdaptiveSourcesStayBoundAfterInvalidationWithoutSelectingOldOutput(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	value := executor.AttemptContext{}
	step := orm.WorkflowSessionStep{SessionID: s.ID, StepID: "a"}
	if err := bindAdaptiveTrialSources(t.Context(), db, step, &value); err != nil {
		t.Fatal(err)
	}
	alias := "adaptive_source__source"
	binding, ok := value.Inputs[alias].(map[string]any)
	if !ok || binding["source_revision_id"] != "source-old" || value.PriorOutputs[alias] != "source" || binding["content_hash"] == "" {
		t.Fatalf("missing exact source: %+v", value)
	}
	var old orm.WorkflowSlotRevision
	if err := db.First(&old, "id=?", "source-old").Error; err != nil {
		t.Fatal(err)
	}
	if old.Selected || old.Validity == "effective" {
		t.Fatal("source was reselected as current output")
	}
	raw, _ := json.Marshal(value)
	var restored executor.AttemptContext
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.PriorOutputs[alias] != "source" {
		t.Fatal("checkpoint alias not durable")
	}
	other := executor.AttemptContext{}
	if err := bindAdaptiveTrialSources(t.Context(), db, orm.WorkflowSessionStep{SessionID: s.ID, StepID: "b"}, &other); err != nil {
		t.Fatal(err)
	}
	if len(other.Inputs) != 0 {
		t.Fatal("unrelated step gained historical sources")
	}
	value.Inputs = map[string]any{alias: "caller input"}
	if err := bindAdaptiveTrialSources(t.Context(), db, step, &value); err == nil {
		t.Fatal("input alias collision overwrote data")
	}
	if err := db.Model(&v).Update("selection", "adopted").Error; err != nil {
		t.Fatal(err)
	}
	value = executor.AttemptContext{}
	if err := bindAdaptiveTrialSources(t.Context(), db, step, &value); err != nil {
		t.Fatal(err)
	}
	if len(value.Inputs) != 0 {
		t.Fatal("normal execution received a trial checkpoint")
	}
}

func TestAdaptiveDependentRepairReceivesPurposeAndPublicationBoundary(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	trial, err := decodeAdaptiveTrial(v)
	if err != nil {
		t.Fatal(err)
	}
	trial.Targets = append(trial.Targets, "b")
	if err := db.Model(&v).Update("trial_json", string(mustJSON(trial))).Error; err != nil {
		t.Fatal(err)
	}
	var operations []adaptiveOperation
	if err := json.Unmarshal([]byte(v.ChangesJSON), &operations); err != nil {
		t.Fatal(err)
	}
	operations[0].ExecutionInstruction = "Correct the pending status in section B; publish with the producer's editor."
	if err := db.Model(&v).Update("changes_json", string(mustJSON(operations))).Error; err != nil {
		t.Fatal(err)
	}
	value := executor.AttemptContext{Objective: "Original acceptance. Earlier repair: edit section A only, preserve all other sections.", Instruction: "Caller constraints."}
	originalObjective := value.Objective
	task := orm.SubAgentTask{ID: "consumer-task", Objective: originalObjective, Params: json.RawMessage(`{}`), InputSlots: json.RawMessage(`[]`), OutputSlots: json.RawMessage(`["result"]`)}
	step := orm.WorkflowSessionStep{ID: "consumer-attempt", TaskID: task.ID, SessionID: s.ID, StepID: "b", Status: StepStatusPending, Attempt: 2, Validity: "effective"}
	if err := db.Create(&task).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&step).Error; err != nil {
		t.Fatal(err)
	}
	if err := enqueueCanonicalAttempt(t.Context(), db, subagent.RunRequest{TaskID: task.ID, Params: map[string]any{"retry_hint": value.Instruction}}); err != nil {
		t.Fatal(err)
	}
	var outbox orm.WorkflowOutbox
	if err := db.First(&outbox, "attempt_id=?", step.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(outbox.PayloadJSON, &value); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"Caller constraints.", operations[0].Description, operations[0].ExecutionInstruction,
		"producer context, not this step's tool instructions", "does not exclude content changed by this adjustment",
		"do not repeat a producer's work", "observed identifiers", "publish all required outputs", "current bound inputs"} {
		if !strings.Contains(value.Instruction, expected) {
			t.Fatalf("dependent repair lost %q: %s", expected, value.Instruction)
		}
	}
	if value.Objective != originalObjective {
		t.Fatal("propagating the current repair rewrote original acceptance or adopted methods")
	}
	if len(value.Inputs) != 0 || len(value.PriorOutputs) != 0 {
		t.Fatal("dependent step received another producer's old outputs")
	}
	if err := db.Model(&v).Update("selection", "adopted").Error; err != nil {
		t.Fatal(err)
	}
	normal := executor.AttemptContext{}
	if err := bindAdaptiveTrialSources(t.Context(), db, orm.WorkflowSessionStep{SessionID: s.ID, StepID: "b"}, &normal); err != nil || normal.Instruction != "" {
		t.Fatalf("repair context leaked beyond the trial: %v %+v", err, normal)
	}
}

func TestAdaptiveSourceContextDistinguishesRetainedOutputsFromReadOnlySources(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	trial, err := decodeAdaptiveTrial(v)
	if err != nil {
		t.Fatal(err)
	}
	index := 2
	trial.RetainedOutputs = map[string]*partialOutputSnapshot{"a": {Rows: []orm.WorkflowSlotRevision{
		{SlotID: "notes"}, {SlotID: "pages", ListIndex: &index},
	}}}
	if err := db.Model(&v).Update("trial_json", string(mustJSON(trial))).Error; err != nil {
		t.Fatal(err)
	}
	value := executor.AttemptContext{}
	if err := bindAdaptiveTrialSources(t.Context(), db, orm.WorkflowSessionStep{SessionID: s.ID, StepID: "a"}, &value); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"notes (single output)", "pages (list_index=2)", "They count toward its delivery", "editor that documents automatic publication"} {
		if !strings.Contains(value.Instruction, expected) {
			t.Fatalf("missing publication context %q: %s", expected, value.Instruction)
		}
	}
	if value.PriorOutputs["adaptive_source__source"] != "source" {
		t.Fatal("old source lost its read-only binding")
	}
}

func TestAdaptiveSourcesDoNotConfuseCorrectedInputsWithPublishedOutputs(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	trial, err := decodeAdaptiveTrial(v)
	if err != nil {
		t.Fatal(err)
	}
	var baseline orm.WorkflowAdaptiveAssessment
	if err := db.First(&baseline, "id=?", trial.BaselineID).Error; err != nil {
		t.Fatal(err)
	}
	var artifacts []adaptiveArtifact
	if err := json.Unmarshal([]byte(baseline.ArtifactsJSON), &artifacts); err != nil {
		t.Fatal(err)
	}
	revised := artifacts[0]
	revised.ID = "corrected-input"
	revised.InputFor = []string{"b"}
	row := orm.WorkflowSlotRevision{ID: revised.ID, SessionID: s.ID, SlotID: revised.SlotID, StepID: revised.StepID, Validity: "effective", ChangeSource: "adaptive_input", ContentSnapshot: json.RawMessage(`"corrected reader input"`)}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&row).Update("selected", false).Error; err != nil {
		t.Fatal(err)
	}
	artifacts = append([]adaptiveArtifact{revised}, artifacts...)
	if err := db.Model(&baseline).Update("artifacts_json", string(mustJSON(artifacts))).Error; err != nil {
		t.Fatal(err)
	}
	value := executor.AttemptContext{}
	if err := bindAdaptiveTrialSources(t.Context(), db, orm.WorkflowSessionStep{SessionID: s.ID, StepID: "a"}, &value); err != nil {
		t.Fatal(err)
	}
	source := value.Inputs["adaptive_source__source"].(map[string]any)
	if source["source_revision_id"] != "source-old" {
		t.Fatalf("reader input replaced published edit source: %+v", source)
	}
}
