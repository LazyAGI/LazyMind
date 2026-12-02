package workflow

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"lazymind/core/common/orm"
	"lazymind/core/workflow/graphengine"
)

func TestAdaptiveInsertionOptionsExcludeMergeAndSkippablePredecessor(t *testing.T) {
	files := map[string]string{"scenario/state.yml": `transitions:
 __start__: [{to: prepare}]
 prepare: [{to: outline}, {to: write}]
 outline: [{to: write}]
 write: [{to: end}]
 end: [{to: __end__}]
steps:
 prepare: {outputs: [context]}
 outline: {outputs: [outline]}
 write: {outputs: [document], skip_if: {material: done}}
 end: {outputs: [summary]}
`}
	options, err := adaptiveInsertionOptions(files)
	if err != nil || !reflect.DeepEqual(options, []adaptiveInsertionOption{{After: "prepare", Before: "outline"}}) {
		t.Fatalf("options=%+v err=%v", options, err)
	}
}

func TestInsertedChoiceFreezesOriginalToolDestination(t *testing.T) {
	db, s, _, files := adaptiveFixture(t)
	// A tool continues to select b after a report is inserted before b.
	files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "a: [{to: b}]", "a: [{to: b, when: selected}]", 1)
	files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "a: {label: A,", "a: {route: choice, label: A,", 1)
	changed, _, err := applyAdaptivePatch(files, insertProposal())
	if err != nil {
		t.Fatal(err)
	}
	graph := graphengine.Compile(changed["workflow.yaml"], changed["scenario/state.yml"], "", graphengine.ProfilePublish).Graph
	if graph == nil {
		t.Fatal("missing compiled graph")
	}
	if err := db.Model(&orm.WorkflowRevision{}).Where("id=?", s.WorkflowRevisionID).Updates(map[string]any{"compiled_graph": graph.JSON(), "graph_hash": graph.GraphHash}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&s).Updates(map[string]any{"graph_hash": graph.GraphHash, "status": "active"}).Error; err != nil {
		t.Fatal(err)
	}
	step := orm.WorkflowSessionStep{ID: "route-source", SessionID: s.ID, StepID: "a", TaskID: "route-task", Attempt: 1, Status: "succeeded", Validity: "effective", ResultJSON: `{"control":{"next_step":"b"}}`}
	if err := db.Create(&step).Error; err != nil {
		t.Fatal(err)
	}
	if err := freezeRouteDecision(t.Context(), db, s.ID, "a", step.TaskID); err != nil {
		t.Fatal(err)
	}
	var route orm.WorkflowRouteDecision
	if err := db.Where("session_id=? AND from_step_id=? AND validity='effective'", s.ID, "a").First(&route).Error; err != nil {
		t.Fatal(err)
	}
	var targets []string
	if err := json.Unmarshal(route.ActivatedJSON, &targets); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(targets, []string{insertProposal().Operations[0].StepID}) {
		t.Fatalf("bypassed insertion: %v", targets)
	}
	// Further insertion on the same edge must retain both prior destinations.
	second := insertProposal()
	second.Operations[0].Before = second.Operations[0].StepID
	second.Operations[0].StepID = "second_check"
	twice, _, err := applyAdaptivePatch(changed, second)
	if err != nil {
		t.Fatal(err)
	}
	compiled := graphengine.Compile(twice["workflow.yaml"], twice["scenario/state.yml"], "", graphengine.ProfilePublish)
	if !compiled.Valid {
		t.Fatal(compiled.Diagnostics)
	}
	for _, destination := range []string{"b", second.Operations[0].Before} {
		entry, err := graphengine.ResolveRouteTarget(compiled.Graph, "a", destination)
		if err != nil || entry != "second_check" {
			t.Fatalf("%s resolved to %s: %v", destination, entry, err)
		}
	}
}

func TestUpstreamInsertionMustSupplyObservedConsumer(t *testing.T) {
	workflow := `id: upstream-insert
slots: [{id: seed}, {id: outline}, {id: result}]
steps: [{id: prepare}, {id: plan}, {id: write}, {id: unrelated}]
`
	state := `transitions:
 __start__: [{to: prepare}]
 prepare: [{to: plan}, {to: unrelated}]
 plan: [{to: write}]
 write: [{to: __end__}]
 unrelated: [{to: __end__}]
steps:
 prepare: {outputs: [seed]}
 plan: {inputs: [{material: seed, required: true}], outputs: [outline]}
 write: {inputs: [{material: outline, required: true}], outputs: [result]}
 unrelated: {}
`
	request := adaptiveEvaluation{WorkflowYAML: workflow, StateYAML: state}
	op := adaptiveOperation{Kind: "insert_step", StepID: "check", After: "prepare", Before: "plan"}
	if !adaptiveRepairsUpstreamInput(request, op, "write") {
		t.Fatal("safe upstream insertion rejected")
	}
	if adaptiveRepairsUpstreamInput(request, op, "unrelated") {
		t.Fatal("unrelated branch authorized")
	}
	request.StateYAML = strings.Replace(state, "__start__: [{to: prepare}]", "__start__: [{to: prepare}, {to: plan}]", 1)
	if adaptiveRepairsUpstreamInput(request, op, "write") {
		t.Fatal("multi-entry insertion authorized")
	}
}
