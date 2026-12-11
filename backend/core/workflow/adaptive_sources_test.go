package workflow

import (
	"encoding/json"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/executor"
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
