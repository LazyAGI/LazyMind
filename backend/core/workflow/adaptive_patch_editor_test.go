package workflow

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/graphengine"
)

func editorAdaptiveState(t *testing.T, files map[string]string) {
	t.Helper()
	var state map[string]any
	if err := yaml.Unmarshal([]byte(files["scenario/state.yml"]), &state); err != nil {
		t.Fatal(err)
	}
	steps := state["steps"].(map[string]any)
	list := []any{}
	for _, id := range []string{"a", "b"} {
		step := steps[id].(map[string]any)
		step["id"] = id
		list = append(list, step)
	}
	state["steps"] = list
	raw, err := yaml.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	files["scenario/state.yml"] = string(raw)
}

func TestAdaptivePatchEditorSequence(t *testing.T) {
	for _, kind := range []string{"update_step", "replace_step", "rerun_step", "skip_step", "request_help", "insert_step"} {
		t.Run(kind, func(t *testing.T) {
			files := map[string]string{
				"workflow.yaml":      "id: editor-test\nname: Editor test\nversion: '0.1'\nsteps: [{id: a}, {id: b}]\nslots: [{id: source, type: text}, {id: result, type: text}]\n",
				"scenario/state.yml": "transitions:\n  __start__: [{to: a}]\n  a: [{to: b}]\n  b: [{to: __end__}]\nsteps:\n  a: {label: A, mode: auto, prompt: Original task, outputs: [{material: source}], acceptance_criteria: Preserve evidence}\n  b: {label: B, mode: human, prompt: Produce report, inputs: [{material: source, required: true}], outputs: [{material: result}]}\n",
			}
			editorAdaptiveState(t, files)
			original := files["scenario/state.yml"]
			op := adaptiveOperation{Kind: kind, StepID: "a", StepLabel: "A", Description: "Correct arithmetic", Instruction: "Subtract outgoing stock.", Question: "Which source?"}
			if kind == "insert_step" {
				op.StepID, op.After, op.Before = "check", "a", "b"
			}
			out, _, err := applyAdaptivePatch(files, adaptiveProposal{Summary: "Correct arithmetic", Operations: []adaptiveOperation{op}})
			if err != nil {
				t.Fatal(err)
			}
			if files["scenario/state.yml"] != original {
				t.Fatal("source snapshot mutated")
			}
			var state map[string]any
			if err := yaml.Unmarshal([]byte(out["scenario/state.yml"]), &state); err != nil {
				t.Fatal(err)
			}
			list, ok := state["steps"].([]any)
			if !ok {
				t.Fatal("editor sequence was not preserved")
			}
			ids := []string{}
			for _, raw := range list {
				ids = append(ids, raw.(map[string]any)["id"].(string))
			}
			want := []string{"a", "b"}
			if kind == "insert_step" {
				want = []string{"a", "check", "b"}
			}
			if !reflect.DeepEqual(ids, want) {
				t.Fatalf("step order: %v", ids)
			}
			graph := graphengine.Compile(out["workflow.yaml"], out["scenario/state.yml"], "", graphengine.ProfilePublish)
			if !graph.Valid || graph.Graph.Nodes["b"].Mode != "human" || len(graph.Graph.Nodes["a"].Acceptance) != 1 {
				t.Fatalf("contracts changed: %+v", graph)
			}
			prompt := graph.Graph.Nodes["a"].Prompt
			switch kind {
			case "update_step", "rerun_step":
				if !strings.Contains(prompt, "Original task") || !strings.Contains(prompt, op.Instruction) {
					t.Fatalf("missing correction: %s", prompt)
				}
			case "replace_step":
				if prompt != op.Instruction {
					t.Fatalf("replacement not saved: %s", prompt)
				}
			case "insert_step":
				_, exists := graph.Graph.Nodes["check"]
				if !strings.Contains(out["scenario/state.yml"], "check_report") || !exists {
					t.Fatal("inserted report missing")
				}
			}
		})
	}
}

func TestAdaptiveEditorSequenceRejectsAmbiguousIdentity(t *testing.T) {
	for _, input := range []any{nil, "invalid", []any{"invalid"}, []any{map[string]any{}}, []any{map[string]any{"id": "a"}, map[string]any{"id": "a"}}} {
		if _, err := adaptiveStepIndex(input); err == nil {
			t.Fatalf("invalid steps accepted: %#v", input)
		}
	}
}

func TestAdaptiveCommitEditorSequence(t *testing.T) {
	for _, proposal := range []adaptiveProposal{updateProposal(), insertProposal()} {
		t.Run(proposal.Operations[0].Kind, func(t *testing.T) {
			db, session, parent, files := adaptiveFixture(t)
			editorAdaptiveState(t, files)
			out, affected, err := applyAdaptivePatch(files, proposal)
			if err != nil {
				t.Fatal(err)
			}
			if err := commitAdaptiveOptimization(context.Background(), db, session, parent, out, affected, proposal); err != nil {
				t.Fatal(err)
			}
			var updated orm.WorkflowSession
			if err := db.First(&updated, "id=?", session.ID).Error; err != nil {
				t.Fatal(err)
			}
			if updated.AdaptiveVersionID == parent.ID {
				t.Fatal("optimized version not saved")
			}
			if _, err := loadSessionGraph(context.Background(), db, &updated); err != nil {
				t.Fatalf("optimized editor workflow cannot be loaded: %v", err)
			}
		})
	}
}
