package workflow

import (
	"context"
	"strings"
	"testing"

	"lazymind/core/common/orm"
)

func TestAdaptiveOptionalIntermediateContract(t *testing.T) {
	for _, kind := range []string{"optional_hidden", "visible", "required", "consumed", "user_edited", "host_generated"} {
		t.Run(kind, func(t *testing.T) {
			db, session, parent, files := adaptiveFixture(t)
			files["workflow.yaml"] = strings.Replace(files["workflow.yaml"], "id: source, type: text", "id: source, type: text, user_visible: false", 1)
			files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "outputs: [source]", "outputs: [{material: source, required: false}]", 1)
			if kind != "consumed" {
				files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "inputs: [{material: source, required: true}], ", "", 1)
			}
			if kind == "visible" {
				files["workflow.yaml"] = strings.Replace(files["workflow.yaml"], "user_visible: false", "user_visible: true", 1)
			}
			if kind == "required" {
				files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "material: source, required: false", "material: source, required: true", 1)
			}
			var resource orm.WorkflowResource
			if err := db.First(&resource, "id=?", parent.BaseResourceID).Error; err != nil {
				t.Fatal(err)
			}
			revision, err := saveAdaptiveRevision(db, &resource, files, "optional", "user-a")
			if err != nil {
				t.Fatal(err)
			}
			if kind == "user_edited" || kind == "host_generated" {
				row := orm.WorkflowSlotRevision{ID: "source-edit", SessionID: session.ID, SlotID: "source", ChangeSource: "user"}
				if kind == "host_generated" {
					row.ChangeSource, row.ProducerAttemptID = "host", "attempt"
				}
				if err := db.Create(&row).Error; err != nil {
					t.Fatal(err)
				}
			}
			eligible, err := adaptiveOptionalIntermediates(context.Background(), db, session.ID, revision.ID)
			if err != nil {
				t.Fatal(err)
			}
			want := kind == "optional_hidden" || kind == "host_generated"
			if eligible["source"] != want {
				t.Fatalf("eligibility = %v, want %v", eligible, want)
			}
			before := `[{"slotId":"source","value":"working copy"},{"slotId":"result","value":"complete document"}]`
			after := `[{"slotId":"result","value":"improved document"}]`
			ok, err := adaptiveComparableArtifacts(before, after, eligible)
			if err != nil || ok != want {
				t.Fatalf("comparison = %v, %v; want %v", ok, err, want)
			}
			if ok, err := adaptiveComparableArtifacts(before, `[]`, eligible); err != nil || ok {
				t.Fatalf("missing final output accepted: %v, %v", ok, err)
			}
		})
	}
}
