package workflow

import (
	"strings"
	"testing"

	"lazymind/core/workflow/graphengine"
)

func TestAdaptiveInsertionDocumentsNewStepAndPreservesAuthoredContent(t *testing.T) {
	_, _, _, files := adaptiveFixture(t)
	files["scenario/scenario.md"] += "\n## 注意事项\n\nNever invent source evidence.\n"
	original := files["scenario/scenario.md"]
	proposal := insertProposal()
	proposal.Operations[0].Instruction += "\n## Check details\nKeep exact source references."
	out, _, err := applyAdaptivePatch(files, proposal)
	if err != nil {
		t.Fatal(err)
	}
	doc := out["scenario/scenario.md"]
	if files["scenario/scenario.md"] != original {
		t.Fatal("initial version documentation was mutated")
	}
	for _, content := range []string{"Produce grounded outputs.", "Keep the user requirements and produce grounded source material.", "Never invent source evidence.", "### check（检查）", proposal.Operations[0].Description, "> ## Check details"} {
		if !strings.Contains(doc, content) {
			t.Fatalf("documentation missing %q: %s", content, doc)
		}
	}
	if strings.Index(doc, "### check") > strings.Index(doc, "### b（B）") {
		t.Fatal("inserted documentation must precede the successor")
	}
	compiled := graphengine.Compile(out["workflow.yaml"], out["scenario/state.yml"], doc, graphengine.ProfilePublish)
	if !compiled.Valid {
		t.Fatal(compiled.Diagnostics)
	}
	for _, d := range compiled.Diagnostics {
		if d.Code == "W_SCENARIO_STEP_MISSING" {
			t.Fatal(d)
		}
	}
	// Reapplying a different insertion must reuse the workflow section.
	next := insertProposal()
	next.Operations[0].StepID, next.Operations[0].Before = "second_check", "check"
	twice, _, err := applyAdaptivePatch(out, next)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(twice["scenario/scenario.md"], "## 工作流程") != 1 {
		t.Fatal("duplicated workflow documentation section")
	}
}

func TestAdaptiveInsertionPreservesFreeFormOverview(t *testing.T) {
	for _, scenario := range []string{"", "# Original\nCustom requirements and source attribution.", "## 场景描述\n\nCustom overview.\n\n## 注意事项\n\nKeep references."} {
		doc := documentAdaptiveInsertion(scenario, insertProposal().Operations[0])
		if !strings.Contains(doc, scenario) || !strings.Contains(doc, "## 工作流程\n\n### check（检查）") {
			t.Fatalf("lost original content or missing inserted step: %s", doc)
		}
		if strings.HasPrefix(scenario, "# Original") && !strings.HasPrefix(doc, "## 场景描述\n\n"+scenario) {
			t.Fatal("free-form overview would be lost by the editor")
		}
	}
}

func TestAdaptiveNonStructuralAdjustmentPreservesScenario(t *testing.T) {
	_, _, _, files := adaptiveFixture(t)
	for _, kind := range []string{"update_step", "replace_step", "rerun_step", "skip_step", "request_help"} {
		p := updateProposal()
		p.Operations[0].Kind, p.Operations[0].Question = kind, "Which source should be used?"
		out, _, err := applyAdaptivePatch(files, p)
		if err != nil {
			t.Fatal(err)
		}
		if out["scenario/scenario.md"] != files["scenario/scenario.md"] {
			t.Fatalf("%s unexpectedly rewrote authored documentation", kind)
		}
	}
}
