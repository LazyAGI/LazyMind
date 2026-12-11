package workflow

import (
	"encoding/json"
	"gopkg.in/yaml.v3"
	"strings"
	"testing"

	"lazymind/core/common/orm"
	"lazymind/core/workflow/executor"
	"lazymind/core/workflow/graphengine"
)

func TestAdaptiveExecutionContextDoesNotEnterPublishedPackage(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	var ops []adaptiveOperation
	if err := json.Unmarshal([]byte(v.ChangesJSON), &ops); err != nil {
		t.Fatal(err)
	}
	ops[0].ExecutionInstruction = "Read adaptive_source__source; evidence 11111111-2222-3333-4444-555555555555; confirmed answer: East."
	raw, _ := json.Marshal(ops)
	if err := db.Model(&v).Update("changes_json", string(raw)).Error; err != nil {
		t.Fatal(err)
	}
	value := executor.AttemptContext{Instruction: "Keep caller instruction."}
	if err := bindAdaptiveTrialSources(t.Context(), db, orm.WorkflowSessionStep{SessionID: s.ID, StepID: "a"}, &value); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(value.Instruction, ops[0].ExecutionInstruction) || !strings.Contains(value.Instruction, "Keep caller") || value.Inputs["adaptive_source__source"] == nil {
		t.Fatalf("execution lost trial evidence: %+v", value)
	}
	if rec := adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, v.ID, s.CreateUserID, `{"expectedVersion":1}`); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	db.First(&v, "id=?", v.ID)
	files, err := adaptiveFiles(db, v.PublishedRevisionID)
	if err != nil || strings.Contains(files["scenario/state.yml"], "adaptive_source__") || strings.Contains(files["scenario/state.yml"], "confirmed answer") {
		t.Fatalf("trial evidence leaked into release: %v", err)
	}
	if err := db.Model(&v).Update("selection", "adopted").Error; err != nil {
		t.Fatal(err)
	}
	normal := executor.AttemptContext{}
	if err := bindAdaptiveTrialSources(t.Context(), db, orm.WorkflowSessionStep{SessionID: s.ID, StepID: "a"}, &normal); err != nil || normal.Instruction != "" {
		t.Fatalf("trial context leaked into normal execution: %+v %v", normal, err)
	}
}

func TestAdaptivePortableSkipReleaseAndIdempotence(t *testing.T) {
	db, s, v, files := adaptiveEditableFixture(t)
	// A is optional; B does not require A's output. The execution snapshot must
	// keep A, while a fresh published execution must go straight to B.
	var state map[string]any
	if err := yaml.Unmarshal([]byte(files["scenario/state.yml"]), &state); err != nil {
		t.Fatal(err)
	}
	steps, err := adaptiveStepIndex(state["steps"])
	if err != nil {
		t.Fatal(err)
	}
	steps["a"].(map[string]any)["outputs"] = []any{map[string]any{"material": "source", "required": false}}
	delete(steps["b"].(map[string]any), "inputs")
	encoded, err := yaml.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	files["scenario/state.yml"] = string(encoded)
	changes, _ := json.Marshal(actionProposal("skip_step", "a").Operations)
	body, _ := json.Marshal(adaptiveEditableFiles(files))
	if err := db.Model(&v).Updates(map[string]any{"changes_json": string(changes), "files_json": string(body)}).Error; err != nil {
		t.Fatal(err)
	}
	db.First(&v, "id=?", v.ID)
	portable, err := adaptivePortableFiles(db, v, files)
	if err != nil {
		t.Fatal(err)
	}
	graph := graphengine.Compile(portable["workflow.yaml"], portable["scenario/state.yml"], portable["scenario/scenario.md"], graphengine.ProfilePublish)
	if !graph.Valid || len(graph.Graph.Nodes) != 1 || graph.Graph.Nodes["b"].ID != "b" {
		t.Fatalf("release still executes skipped node: %+v", graph)
	}
	route := graphengine.DecideRoute(graph.Graph, "__start__", nil)
	if len(route.Activated) != 1 || route.Activated[0] != "b" || !strings.Contains(files["scenario/state.yml"], "a:") {
		t.Fatal("skip release broke routing or mutated historical snapshot")
	}
	for range 2 {
		if rec := adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, v.ID, s.CreateUserID, `{"expectedVersion":1}`); rec.Code != 200 {
			t.Fatal(rec.Body.String())
		}
	}
	var releases int64
	db.Model(&orm.WorkflowConversationVersion{}).Where("source_version_id=?", v.ID).Count(&releases)
	if releases != 1 { // This fixture intentionally has a manual edit as well.
		t.Fatalf("publication retry created %d manual versions", releases)
	}
}

func TestAdaptivePublicationRejectsSessionOnlyDependencies(t *testing.T) {
	for _, kind := range []string{"required_skip", "alias", "artifact_id"} {
		t.Run(kind, func(t *testing.T) {
			db, _, v, files := adaptiveEditableFixture(t)
			switch kind {
			case "required_skip":
				raw, _ := json.Marshal(actionProposal("skip_step", "a").Operations)
				v.ChangesJSON = string(raw)
			case "alias":
				files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "Produce result.", "Read adaptive_source__source.", 1)
			case "artifact_id":
				files["scenario/state.yml"] = strings.Replace(files["scenario/state.yml"], "Produce result.", "Read 11111111-2222-3333-4444-555555555555.", 1)
			}
			if _, err := adaptivePortableFiles(db, v, files); err == nil {
				t.Fatal("session-only package was accepted for publication")
			}
		})
	}
}

func TestAdaptivePatchRejectsMisplacedExecutionReferences(t *testing.T) {
	_, _, _, files := adaptiveFixture(t)
	p := updateProposal()
	p.Operations[0].Instruction = "Read adaptive_source__source."
	if _, _, err := applyAdaptivePatch(files, p); err == nil {
		t.Fatal("source alias persisted as reusable instruction")
	}
	p.Operations[0].ExecutionInstruction = p.Operations[0].Instruction
	p.Operations[0].Instruction = "Verify facts using this run's available inputs."
	changed, _, err := applyAdaptivePatch(files, p)
	if err != nil || strings.Contains(changed["scenario/state.yml"], "adaptive_source__") {
		t.Fatalf("scoped execution context was persisted: %v", err)
	}
}

func TestAdaptivePortableReleaseFollowsSelectedAncestry(t *testing.T) {
	db, s, parent, files := adaptiveEditableFixture(t)
	// A rejected chronological sibling must not affect the selected package.
	rejected := parent
	rejected.ID, rejected.Ordinal, rejected.Selection = "rejected-skip", parent.Ordinal+1, "rejected"
	raw, _ := json.Marshal(actionProposal("skip_step", "a").Operations)
	rejected.ChangesJSON = string(raw)
	if err := db.Create(&rejected).Error; err != nil {
		t.Fatal(err)
	}
	child := parent
	child.ID, child.Ordinal = "selected-child", parent.Ordinal+2
	trial, _ := json.Marshal(adaptiveTrial{Parent: orm.WorkflowSession{AdaptiveVersionID: parent.ID}})
	child.TrialJSON = string(trial)
	if err := db.Create(&child).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := adaptivePortableFiles(db, child, files); err != nil {
		t.Fatalf("rejected skip contaminated selected release: %v", err)
	}
	// Selecting that parent really does inherit its runtime-only skip, which
	// cannot be exported when the source material exists only in this session.
	trial, _ = json.Marshal(adaptiveTrial{Parent: orm.WorkflowSession{AdaptiveVersionID: rejected.ID}})
	child.TrialJSON = string(trial)
	if _, err := adaptivePortableFiles(db, child, files); err == nil {
		t.Fatal("inherited session-only dependency was ignored", s.ID)
	}
}
