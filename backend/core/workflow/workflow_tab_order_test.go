package workflow

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/gorilla/mux"
	"gopkg.in/yaml.v3"

	"lazymind/core/algo"
	"lazymind/core/asyncjob"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/graphengine"
)

const orderedWorkflowState = `steps:
  compose_report:
    mode: human
    prompt: Read the copy and review and save the final report.
    inputs: [{material: copy, required: true}, {material: review_result, required: true}]
    outputs: [final_report]
  prepare:
    mode: human
    prompt: Prepare and save the brief.
    outputs: [brief]
  review:
    mode: human
    prompt: Read the copy and save the review result.
    inputs: [{material: copy, required: true}]
    outputs: [review_result]
  write:
    mode: human
    prompt: Read the brief and save the copy.
    inputs: [{material: brief, required: true}]
    outputs: [copy]
transitions:
  __start__: [{to: prepare}]
  prepare: [{to: write}]
  write: [{to: review}]
  review: [{to: compose_report}]
  compose_report: [{to: __end__}]
`

const unorderedWorkflowDeclarations = `id: tab-order-smoke
name: Tab order smoke
steps: [{id: compose_report}, {id: prepare}, {id: write}, {id: review}]
slots: [{id: brief, type: text}, {id: copy, type: text}, {id: review_result, type: text}, {id: final_report, type: text}]
`

func workflowTabStepIDs(t *testing.T, content string) []string {
	t.Helper()
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(content), &doc); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, tab := range listValue(mapValue(doc["ui"])["tabs"]) {
		ids = append(ids, scalarAny(mapValue(tab)["step_id"]))
	}
	return ids
}

func TestTabAlignmentSeparatesDeclarationsFlowAndPresentationOrder(t *testing.T) {
	for _, tc := range []struct {
		name, tabs string
		want       []string
	}{
		{"explicit flow order", `[{id: prepare, slots: [brief]}, {id: write, slots: [copy]}, {id: review, slots: [review_result]}, {id: compose_report, label: Results, slots: [final_report]}]`, []string{"prepare", "write", "review", "compose_report"}},
		{"missing added node", `[{id: prepare, slots: [brief]}, {id: write, slots: [copy]}, {id: compose_report, label: Results, slots: [final_report]}]`, []string{"prepare", "write", "review", "compose_report"}},
		{"result-only legacy UI", `[{id: results, label: Results, slots: [final_report]}]`, []string{"prepare", "write", "review", "compose_report"}},
		{"explicit independent title with matching ID", `[{id: compose_report, label_source: tab, label: Results, slots: [final_report]}]`, []string{"prepare", "write", "review", "compose_report"}},
		{"no UI", `[]`, []string{"prepare", "write", "review", "compose_report"}},
		{"explicit result-first UI", `[{id: compose_report, label: Results, slots: [final_report]}, {id: prepare, slots: [brief]}, {id: write, slots: [copy]}, {id: review, slots: [review_result]}]`, []string{"compose_report", "prepare", "write", "review"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := unorderedWorkflowDeclarations + "ui:\n  tabs: " + tc.tabs + "\n"
			aligned, _, err := alignWorkflowUITabsWithStateSteps(before, orderedWorkflowState)
			if err != nil {
				t.Fatal(err)
			}
			if got := workflowTabStepIDs(t, aligned); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("tabs=%v want=%v\n%s", got, tc.want, aligned)
			}
			original := graphengine.Compile(before, orderedWorkflowState, "", graphengine.ProfileEditor)
			result := graphengine.Compile(aligned, orderedWorkflowState, "", graphengine.ProfilePublish)
			if !result.Valid || original.Graph.GraphHash != result.Graph.GraphHash {
				t.Fatalf("alignment altered the runtime graph or failed validation: %+v", result.Diagnostics)
			}
			// Matching IDs denote a stage even at the end of the graph.
			// Output-only and independently titled pages keep their own title.
			wantTitle := "compose_report"
			if tc.name == "result-only legacy UI" || tc.name == "explicit independent title with matching ID" {
				wantTitle = "Results"
			}
			var doc struct {
				UI struct{ Tabs []struct{ ID, Label string } }
			}
			if err := yaml.Unmarshal([]byte(aligned), &doc); err != nil {
				t.Fatal(err)
			}
			for _, tab := range doc.UI.Tabs {
				if tab.ID == "compose_report" && tab.Label != wantTitle {
					t.Fatalf("terminal title=%q want %q", tab.Label, wantTitle)
				}
			}
			if again, changed, err := alignWorkflowUITabsWithStateSteps(aligned, orderedWorkflowState); err != nil || changed || again != aligned {
				t.Fatalf("alignment is not idempotent: changed=%v err=%v", changed, err)
			}
		})
	}
}

func TestSkillGenerationPersistsStepNamesInsteadOfOutputTitles(t *testing.T) {
	db := newRepairTestDB(t)
	seedSkillForWorkflowConversion(t, db, "owner", "sample", "# Sample\nPrepare a report.")
	draft := orm.WorkflowDraft{ID: uuid.NewString(), Name: "Sample", CreatedBy: "owner", GenerateStatus: "queued",
		SourceType: "skill", SourceSkillID: "sample", SourceSkillRevisionID: "sample-rev", SourceSkillTreeHash: "tree-sample"}
	if err := db.Create(&draft).Error; err != nil {
		t.Fatal(err)
	}
	// Only the model response is synthetic. Exercise the staged job and
	// read its saved draft before the editor has performed any autosave.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"output": map[string]string{
			"design_brief": "Prepare the brief, then assemble the report.",
			"workflow_yaml": `id: sample
name: Sample
steps: [{id: prepare}, {id: assemble_report, label: Assemble Report}]
slots: [{id: notes, type: text}, {id: report, label: Final output, type: text}]
ui:
  tabs: [{id: result, label: Final output, slots: [report]}]
`,
			"state_yaml": `steps:
  prepare: {mode: human, prompt: Write the notes, outputs: [notes]}
  assemble_report: {mode: human, prompt: Assemble the report, inputs: [notes], outputs: [report]}
transitions:
  __start__: [{to: prepare}]
  prepare: [{to: assemble_report}]
  assemble_report: [{to: __end__}]
`,
			"scenario_md": "### prepare\nWrite notes for the report.\n### assemble_report\nUse the notes to save the final report.",
		}})
	}))
	defer server.Close()
	t.Setenv("LAZYMIND_CHAT_SERVICE_URL", server.URL)
	payload, _ := json.Marshal(workflowDraftGeneratePayload{DraftID: draft.ID, UserID: "owner", SkillContent: "# Sample\nPrepare a report."})
	if _, err := handleWorkflowDraftGenerateJob(t.Context(), asyncjob.Job{PayloadJSON: payload}, nil); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&draft, "id = ?", draft.ID).Error; err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(draft.WorkflowYAMLContent), &doc); err != nil {
		t.Fatal(err)
	}
	tabs := listValue(mapValue(doc["ui"])["tabs"])
	if len(tabs) != 2 || mapValue(tabs[1])["label"] != "assemble_report" || mapValue(tabs[1])["label_source"] != nil ||
		mapValue(listValue(doc["steps"])[1])["label"] != "assemble_report" || mapValue(listValue(doc["slots"])[1])["label"] != "Final output" {
		t.Fatalf("stored workflow: %s", draft.WorkflowYAMLContent)
	}
}

func TestGeneratedStepTabOwnership(t *testing.T) {
	const source = unorderedWorkflowDeclarations + `ui:
  tabs: [{id: results, label: Generated result, slots: [final_report]}]
`
	aligned, changed, err := alignGeneratedWorkflowTabs(source, orderedWorkflowState)
	if err != nil || !changed {
		t.Fatalf("generate: %v, changed=%v", err, changed)
	}
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(aligned), &doc); err != nil {
		t.Fatal(err)
	}
	tabs := listValue(mapValue(doc["ui"])["tabs"])
	last := mapValue(tabs[len(tabs)-1])
	if last["step_id"] != "compose_report" || last["label"] != "compose_report" || last["label_source"] != nil {
		t.Fatalf("generated result should follow the unlabelled terminal node: %+v", last)
	}
	if again, changed, err := alignWorkflowUITabsWithStateSteps(aligned, orderedWorkflowState); err != nil || changed || again != aligned {
		t.Fatalf("publishing changed the generated tabs: %v %s", err, again)
	}
	_, revision := publishTabTestRevision(t, aligned)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-User-Id", "owner")
	req.Header.Set("Accept-Language", "zh-CN")
	w := httptest.NewRecorder()
	GetWorkflowInfo(w, mux.SetURLVars(req, map[string]string{"workflow_id": "tab-order-smoke", "revision_id": revision.ID}))
	var pinned struct {
		UI struct{ Tabs []struct{ Label string } }
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &pinned) != nil || len(pinned.UI.Tabs) != 4 || pinned.UI.Tabs[3].Label != "compose_report" {
		t.Fatalf("pinned catalog: %s", w.Body.String())
	}
}

func TestAddedNodeRepairBindsNewPagesWithoutClaimingExistingResults(t *testing.T) {
	state := strings.Replace(orderedWorkflowState, "  review:\n", "  review:\n    label: 检查\n", 1)
	base := workflowRepairSnapshot{StateYAML: state, WorkflowYAML: unorderedWorkflowDeclarations + `ui:
  tabs: [{id: results, label: Results, slots: [final_report]}]
`}
	candidate := unorderedWorkflowDeclarations + `ui:
  tabs:
    - {id: prepare, label: Prepare, slots: [brief]}
    - {id: copy_page, step_id: write, label: Copy, slots: [copy]}
    - {id: chart, label: Review output, slots: [review_result]}
    - {id: results, label: Results, slots: [final_report]}
`
	repaired := mergeWorkflowRepairResponse(base, &algo.RepairStateMachineResponse{WorkflowYAML: candidate})
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(repaired.WorkflowYAML), &doc); err != nil {
		t.Fatal(err)
	}
	tabs := listValue(mapValue(doc["ui"])["tabs"])
	if len(tabs) != 4 || mapValue(tabs[0])["label"] != "prepare" || mapValue(tabs[1])["label"] != "write" ||
		mapValue(tabs[2])["label"] != "检查" || mapValue(tabs[2])["step_id"] != "review" ||
		mapValue(tabs[3])["label"] != "Results" || mapValue(tabs[3])["step_id"] != nil {
		t.Fatalf("repaired pages: %+v", tabs)
	}
}

func TestGeneratedSingleStepDoesNotTakeOverIndependentPages(t *testing.T) {
	const state = "steps: {write: {label: Draft, outputs: [report]}}\n"
	for _, tc := range []struct{ binding, want string }{
		{"", "Draft"}, {"label_source: tab,", "Report"}, {"slot_scope: selected,", "Report"},
		{"status_step_ids: [write, review],", "Report"},
	} {
		before := "steps: [{id: write}]\nui:\n  tabs: [{id: result, " + tc.binding + " label: Report, slots: [report]}]\n"
		got, _, err := alignGeneratedWorkflowTabs(before, state)
		if err != nil || !strings.Contains(got, "label: "+tc.want) {
			t.Errorf("%s: %v %s", tc.binding, err, got)
		}
	}
}

func TestGeneratedTabsKeepSharedLayoutAndDistinctMaterialNames(t *testing.T) {
	const source = unorderedWorkflowDeclarations + `ui:
  tabs:
    - {id: board, label: Shared results, slot_scope: selected, status_step_ids: [prepare, write], slots: [brief, copy]}
    - {id: summary, label: Output title, slots: [final_report]}
`
	aligned, _, err := alignGeneratedWorkflowTabs(source, orderedWorkflowState)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal([]byte(aligned), &doc); err != nil {
		t.Fatal(err)
	}
	tabs := listValue(mapValue(doc["ui"])["tabs"])
	if len(tabs) != 2 || mapValue(tabs[0])["id"] != "board" || mapValue(tabs[0])["label"] != "Shared results" ||
		!reflect.DeepEqual(materialIDsFromList(mapValue(tabs[0])["slots"]), []string{"brief", "copy"}) ||
		mapValue(tabs[1])["step_id"] != "compose_report" || mapValue(tabs[1])["label"] != "compose_report" {
		t.Fatalf("unexpected shared layout: %+v", tabs)
	}
	if again, changed, err := alignWorkflowUITabsWithStateSteps(aligned, orderedWorkflowState); err != nil || changed || again != aligned {
		t.Fatalf("publishing changed shared layout: %v %s", err, again)
	}
}

func TestGeneratedTabsRequireOneExactProducer(t *testing.T) {
	const source = `steps: [{id: first, label: Old}, {id: second}]
slots: [{id: notes, label: Notes}, {id: report, label: Report}]
ui:
  tabs: [{id: page, label: Output, slots: [notes, report]}]
`
	for _, tc := range []struct{ state, want string }{
		{"first: {label: Draft, outputs: [report, notes]}, second: {outputs: [other]}", "Draft"},
		{"first: {label: Draft, outputs: [report, notes]}, second: {outputs: [notes, report]}", "Output"},
		{"first: {label: Draft, outputs: [report]}, second: {outputs: [notes]}", "Output"},
	} {
		resp := &algo.RepairStateMachineResponse{WorkflowYAML: source, StateYAML: "steps: {" + tc.state + "}"}
		result := mergeWorkflowRepairResponse(workflowRepairSnapshot{}, resp)
		var doc map[string]any
		if err := yaml.Unmarshal([]byte(result.WorkflowYAML), &doc); err != nil {
			t.Fatal(err)
		}
		tab := mapValue(listValue(mapValue(doc["ui"])["tabs"])[0])
		if tab["label"] != tc.want || mapValue(listValue(doc["steps"])[0])["label"] != "Draft" ||
			mapValue(listValue(doc["slots"])[0])["label"] != "Notes" || mapValue(listValue(doc["slots"])[1])["label"] != "Report" {
			t.Fatalf("generation confused steps and slots: %+v", doc)
		}
	}
}

func TestTabAlignmentPreservesParallelBranchDisplayOrder(t *testing.T) {
	state := strings.ReplaceAll(orderedWorkflowState, "prepare: [{to: write}]", "prepare: [{to: write}, {to: review}]")
	state = strings.ReplaceAll(state, "write: [{to: review}]", "write: [{to: compose_report}]")
	before := unorderedWorkflowDeclarations + `ui:
  tabs: [{id: review, label: Review branch first, slots: [review_result]}, {id: write, slots: [copy]}, {id: compose_report, slots: [final_report]}]
`
	aligned, _, err := alignWorkflowUITabsWithStateSteps(before, state)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"prepare", "review", "write", "compose_report"}
	if got := workflowTabStepIDs(t, aligned); !reflect.DeepEqual(got, want) {
		t.Fatalf("branch display order=%v want=%v", got, want)
	}
}

func publishTabTestRevision(t *testing.T, workflow string) (*orm.DB, orm.WorkflowRevision) {
	t.Helper()
	db := newHandlerTestDB(t)
	draft := orm.WorkflowDraft{ID: uuid.NewString(), Name: "Tab order smoke", CreatedBy: "owner", SourceType: "ai", GenerateStatus: "done", Version: 1,
		WorkflowYAMLContent: workflow, StateYAMLContent: orderedWorkflowState, ScriptsContent: "{}",
		ScenarioContent: "### prepare\nPrepare the brief output.\n\n### write\nRead the brief and save the copy output.\n\n### review\nRead the copy input and save review_result.\n\n### compose_report\nRead copy and review_result and save final_report.",
	}
	if err := db.Create(&draft).Error; err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.Header.Set("X-User-Id", "owner")
	req = mux.SetURLVars(req, map[string]string{"draft_id": draft.ID})
	rec := httptest.NewRecorder()
	PublishWorkflowDraft(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("publish=%d %s", rec.Code, rec.Body)
	}
	var revision orm.WorkflowRevision
	if err := db.First(&revision).Error; err != nil {
		t.Fatal(err)
	}
	return db, revision
}

func TestPublishKeepsRepairedTabOrderInImmutableRevision(t *testing.T) {
	db, revision := publishTabTestRevision(t, unorderedWorkflowDeclarations+`ui:
  tabs: [{id: prepare, slots: [brief]}, {id: write, slots: [copy]}, {id: review, slots: [review_result]}, {id: compose_report, label: Results, slots: [final_report]}]
`)
	var entry orm.WorkflowRevisionEntry
	if err := db.First(&entry, "revision_id=? AND path=?", revision.ID, "workflow.yaml").Error; err != nil {
		t.Fatal(err)
	}
	var blob orm.WorkflowBlob
	if err := db.First(&blob, "hash=?", entry.BlobHash).Error; err != nil {
		t.Fatal(err)
	}
	want := []string{"prepare", "write", "review", "compose_report"}
	if got := workflowTabStepIDs(t, string(blob.Content)); !reflect.DeepEqual(got, want) {
		t.Fatalf("published tabs=%v want=%v", got, want)
	}
}

func TestAlignSingleTerminalIDOnlyTab(t *testing.T) {
	const graph = "steps:\n  publish_risk_register: {outputs: [register]}\ntransitions:\n  __start__: [{to: publish_risk_register}]\n  publish_risk_register: [{to: __end__}]\n"
	before := "steps: [{id: publish_risk_register}]\nui:\n  tabs: [{id: publish_risk_register, label: 风险登记册, slots: [register]}]\n"
	aligned, changed, err := alignWorkflowUITabsWithStateSteps(before, graph)
	if err != nil || !changed || !strings.Contains(aligned, "label: publish_risk_register") {
		t.Fatalf("single terminal: %v %s", err, aligned)
	}
	if _, changed, err := alignWorkflowUITabsWithStateSteps(aligned, graph); err != nil || changed {
		t.Fatalf("second pass: %v changed=%v", err, changed)
	}
}

func TestPublishTerminalIDOnlyTab(t *testing.T) {
	// A label on the tab does not set the graph node label. Neither file
	// supplies an explicit node label or step_id for the final stage.
	db, revision := publishTabTestRevision(t, unorderedWorkflowDeclarations+`ui:
  tabs: [{id: compose_report, label: 风险登记册, slots: [final_report]}]
`)
	var blob orm.WorkflowBlob
	if err := db.First(&blob, "hash = (?)", db.Model(&orm.WorkflowRevisionEntry{}).Select("blob_hash").Where("revision_id=? AND path=?", revision.ID, "workflow.yaml")).Error; err != nil {
		t.Fatal(err)
	}
	var doc struct {
		UI struct{ Tabs []struct{ ID, Label string } }
	}
	if err := yaml.Unmarshal(blob.Content, &doc); err != nil || len(doc.UI.Tabs) != 4 || doc.UI.Tabs[3].Label != "compose_report" {
		t.Fatalf("stored terminal tab: %+v %v", doc, err)
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-User-Id", "owner")
	spec, err := loadWorkflowCatalogSpec(req, "tab-order-smoke", revision.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	tabs := listValue(catalogStringMap(spec["ui"])["tabs"])
	if len(tabs) != 4 || catalogStringMap(tabs[3])["label"] != "compose_report" {
		t.Fatalf("pinned terminal tab: %+v", tabs)
	}
}

func TestPublishUnlabelledStagesSurvivePinnedReload(t *testing.T) {
	// No graph node or step declaration in this fixture has a label.
	_, revision := publishTabTestRevision(t, unorderedWorkflowDeclarations+`ui:
  tabs:
    - {id: prepare, step_id: prepare, label: 旧标题, slots: [brief]}
    - {id: write, step_id: write, label: 共享页, status_step_ids: [write, review], slots: [copy]}
    - {id: review, step_id: review, label: 旧审核, slots: [review_result]}
    - {id: independent, label: 独立结果页, slots: [final_report]}
i18n:
  zh-CN:
    steps:
      prepare: {label: 旧译名}
    tabs:
      prepare: {label: 旧页签}
`)
	for _, lang := range []string{"en-US", "zh-CN"} {
		req := httptest.NewRequest(http.MethodGet, "/workflows/tab-order-smoke?revision_id="+revision.ID, nil)
		req.Header.Set("X-User-Id", "owner")
		req.Header.Set("Accept-Language", lang)
		rec := httptest.NewRecorder()
		GetWorkflowInfo(rec, mux.SetURLVars(req, map[string]string{"workflow_id": "tab-order-smoke"}))
		var spec struct {
			Steps []struct{ ID, Label string }
			UI    struct{ Tabs []struct{ ID, Label string } }
			State string `json:"state_yaml_raw"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &spec) != nil || len(spec.Steps) != 4 || len(spec.UI.Tabs) != 4 {
			t.Fatalf("read pinned revision: %d %s", rec.Code, rec.Body)
		}
		if strings.Contains(spec.State, "label:") {
			t.Fatal("fixture no longer exercises the ID fallback")
		}
		for _, step := range spec.Steps {
			if step.ID != step.Label {
				t.Errorf("wrong step name %s %+v", lang, step)
			}
		}
		want := map[string]string{"prepare": "prepare", "write": "共享页", "review": "review", "compose_report": "独立结果页"}
		for _, tab := range spec.UI.Tabs {
			if tab.Label != want[tab.ID] {
				t.Errorf("wrong tab %s %+v", lang, tab)
			}
		}
	}
}
