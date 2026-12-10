package workflow

import (
	"encoding/json"
	"strings"
	"testing"

	"lazymind/core/common/orm"
)

// The sibling's successful attempt and selected output are not trial work.
// A shared downstream consumer must rerun without rerunning that sibling.
func TestAdaptiveAmendmentsPreserveUnaffectedBranch(t *testing.T) {
	for _, operation := range []string{"update_step", "replace_step", "rerun_step", "insert_step", "skip_step"} {
		t.Run(operation, func(t *testing.T) {
			db, s, parent, files := adaptiveFixture(t)
			files["workflow.yaml"] = strings.Replace(files["workflow.yaml"], "steps: [{id: a, label: A}, {id: b, label: B}]", "steps: [{id: a, label: A}, {id: b, label: B}, {id: c, label: C}]", 1)
			files["workflow.yaml"] = strings.Replace(files["workflow.yaml"], "slots: [{id: source, type: text}, {id: result, type: text}]", "slots: [{id: source, type: text}, {id: result, type: text}, {id: side, type: text}]", 1)
			files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "__start__: [{to: a}]", "__start__: [{to: a}, {to: c}]", 1)
			destination := "b"
			if operation == "insert_step" {
				destination = "__end__"
			} // Insertion before a shared merge is separately rejected.
			files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "steps:\n", " c: [{to: "+destination+"}]\nsteps:\n c: {label: C, mode: auto, outputs: [side], prompt: 'Independent work.'}\n", 1)
			if operation == "skip_step" {
				files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "outputs: [source]", "outputs: [{material: source, required: false}]", 1)
				files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "inputs: [{material: source, required: true}], ", "", 1)
			}
			var resource orm.WorkflowResource
			if err := db.First(&resource, "id=?", parent.BaseResourceID).Error; err != nil {
				t.Fatal(err)
			}
			rev, err := saveAdaptiveRevision(db, &resource, files, "parallel baseline", s.CreateUserID)
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&s).Updates(map[string]any{"plugin_revision_id": rev.ID, "graph_hash": rev.GraphHash}).Error; err != nil {
				t.Fatal(err)
			} // workflow-naming: persistence
			if err := db.Model(&parent).Update("revision_id", rev.ID).Error; err != nil {
				t.Fatal(err)
			}
			for _, id := range []string{"a", "c"} {
				status := "succeeded"
				if id == "a" && operation == "skip_step" {
					status = "failed"
				}
				step := orm.WorkflowSessionStep{ID: id, TaskID: id, SessionID: s.ID, StepID: id, Attempt: 1, Status: status, Validity: "effective"}
				if err := db.Create(&step).Error; err != nil {
					t.Fatal(err)
				}
			}
			slot := orm.WorkflowSlotRevision{ID: "side-output", SessionID: s.ID, SlotID: "side", Slot: "side", StepID: "c", Attempt: 1, Revision: 1, ProducerAttemptID: "c", Selected: true, Validity: "effective", ContentSnapshot: json.RawMessage(`"keep this output"`)}
			if err := db.Create(&slot).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&orm.WorkflowRouteDecision{ID: "start-route", SessionID: s.ID, FromStepID: "__start__", ActivatedJSON: json.RawMessage(`["a","c"]`), BypassedJSON: json.RawMessage(`[]`), PrunedJSON: json.RawMessage(`[]`), WitnessJSON: json.RawMessage(`[]`), Validity: "effective"}).Error; err != nil {
				t.Fatal(err)
			}
			p := updateProposal()
			p.Operations[0].Kind = operation
			if operation == "insert_step" {
				p = insertProposal()
				if err := db.Create(&orm.WorkflowSlotRevision{ID: "source-output", SessionID: s.ID, SlotID: "source", Slot: "source", StepID: "a", Attempt: 1, Revision: 1, ProducerAttemptID: "a", Selected: true, Validity: "effective", ContentSnapshot: json.RawMessage(`"original source"`)}).Error; err != nil {
					t.Fatal(err)
				}
			}
			changed, affected, err := applyAdaptivePatch(files, p)
			if err != nil {
				t.Fatal(err)
			}
			if err := commitAdaptiveOptimization(t.Context(), db, s, parent, changed, affected, p); err != nil {
				t.Fatal(err)
			}
			var sibling orm.WorkflowSessionStep
			if err := db.First(&sibling, "id=?", "c").Error; err != nil {
				t.Fatal(err)
			}
			if err := db.First(&slot, "id=?", slot.ID).Error; err != nil {
				t.Fatal(err)
			}
			if sibling.Validity != "effective" || sibling.Status != "succeeded" || !slot.Selected || slot.Validity != "effective" {
				t.Fatal("adjustment invalidated unrelated branch")
			}
			run := adaptiveResult(t, db, s)
			reserved, err := adaptiveReservedSteps(run)
			if err != nil {
				t.Fatal(err)
			}
			if reserved["c"] {
				t.Fatal("unrelated sibling admitted to rerun")
			}
		})
	}
}
