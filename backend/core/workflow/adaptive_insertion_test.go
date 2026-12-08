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
	if err != nil || !reflect.DeepEqual(options, []adaptiveInsertionOption{{After: "end", Before: "__end__"}, {After: "prepare", Before: "outline"}}) {
		t.Fatalf("options=%+v err=%v", options, err)
	}
}

func TestAdaptiveInsertionPreservesCompletedProducerAndDeclaresDeliverables(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		t.Run(map[bool]string{false: "intermediate", true: "terminal"}[terminal], func(t *testing.T) {
			db, s, parent, files := adaptiveCompletedChain(t)
			if err := db.Create(&orm.WorkflowSlotRevision{ID: "result-original", SessionID: s.ID, SlotID: "result", Slot: "result", StepID: "b", Attempt: 1, Revision: 1, ProducerAttemptID: "b1", Selected: true, Validity: "effective", ContentSnapshot: json.RawMessage(`"original result"`)}).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&orm.WorkflowRouteDecision{ID: "end-route", SessionID: s.ID, FromStepID: "b", SourceAttemptID: "b1", ActivatedJSON: json.RawMessage(`["__end__"]`), PrunedJSON: json.RawMessage(`[]`), BypassedJSON: json.RawMessage(`[]`), WitnessJSON: json.RawMessage(`[]`), Validity: "effective"}).Error; err != nil {
				t.Fatal(err)
			}
			proposal := insertProposal()
			op := &proposal.Operations[0]
			op.Outputs = []adaptiveInsertedOutput{{ID: "preview", Label: "Preview", Type: "file", Cardinality: "single"}, {ID: "images", Label: "Images", Type: "image", Cardinality: "list"}}
			op.AcceptanceCriteria = []string{"Deliver actual files derived from the supplied material."}
			if terminal {
				op.After, op.Before = "b", "__end__"
			}
			changed, affected, err := applyAdaptivePatch(files, proposal)
			if err != nil {
				t.Fatal(err)
			}
			if containsString(affected, op.After) || containsString(affected, "__end__") {
				t.Fatalf("unexpected rerun: %v", affected)
			}
			if err := commitAdaptiveOptimization(t.Context(), db, s, parent, changed, affected, proposal); err != nil {
				t.Fatal(err)
			}
			if err := db.First(&s, "id=?", s.ID).Error; err != nil {
				t.Fatal(err)
			}
			graph, err := loadSessionGraph(t.Context(), db, &s)
			if err != nil {
				t.Fatal(err)
			}
			snapshot, err := loadRuntimeSnapshot(t.Context(), db, s.ID, graph)
			if err != nil {
				t.Fatal(err)
			}
			projection := graphengine.Project(graph, snapshot)
			if !reflect.DeepEqual(projection.Ready, []string{op.StepID}) || projection.Completed {
				t.Fatalf("inserted work is not the sole frontier: %+v", projection)
			}
			if graph.MaterialTypes["preview"] != "file" || graph.MaterialTypes["images"] != "image" || graph.MaterialCardinalities["images"] != "list" {
				t.Fatal("typed output contract lost")
			}
			var producer orm.WorkflowSessionStep
			if err := db.First(&producer, "id=?", op.After+"1").Error; err != nil {
				t.Fatal(err)
			}
			if producer.Status != "succeeded" || producer.Validity != "effective" {
				t.Fatal("completed predecessor was invalidated")
			}
			var output orm.WorkflowSlotRevision
			if err := db.Where("producer_attempt_id=?", producer.ID).First(&output).Error; err != nil {
				t.Fatal(err)
			}
			if !output.Selected || output.Validity != "effective" {
				t.Fatal("source artifact was discarded")
			}
			run := adaptiveResult(t, db, s)
			reserved, err := adaptiveReservedSteps(run)
			if err != nil {
				t.Fatal(err)
			}
			if reserved[op.After] || !reserved[op.StepID] {
				t.Fatalf("wrong execution reservation: %v", reserved)
			}
			if terminal && len(reserved) != 1 {
				t.Fatalf("terminal addition reruns existing steps: %v", reserved)
			}
			entry, err := graphengine.ResolveRouteTarget(graph, op.After, op.Before)
			if err != nil || entry != op.StepID {
				t.Fatalf("original destination bypasses insertion: %q %v", entry, err)
			}
		})
	}
}

func TestAdaptiveInsertedOutputContractsRejectInvalidDeclarations(t *testing.T) {
	_, _, _, files := adaptiveFixture(t)
	for _, kind := range []string{"unknown_type", "duplicate", "collision", "no_acceptance", "existing_step"} {
		t.Run(kind, func(t *testing.T) {
			p := insertProposal()
			op := &p.Operations[0]
			op.Outputs = []adaptiveInsertedOutput{{ID: "delivery", Label: "Delivery", Type: "file", Cardinality: "single"}}
			op.AcceptanceCriteria = []string{"Deliver the requested file."}
			switch kind {
			case "unknown_type":
				op.Outputs[0].Type = "executable"
			case "duplicate":
				op.Outputs = append(op.Outputs, op.Outputs[0])
			case "collision":
				op.Outputs[0].ID = "source"
			case "no_acceptance":
				op.AcceptanceCriteria = nil
			case "existing_step":
				op.Kind, op.StepID = "update_step", "a"
			}
			if _, _, err := applyAdaptivePatch(files, p); err == nil {
				t.Fatal("invalid contract accepted")
			}
		})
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
