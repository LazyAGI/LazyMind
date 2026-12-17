package workflow

import (
	"encoding/json"
	"strings"
	"testing"

	"lazymind/core/common/orm"
)

func TestAdaptiveManualPublicationThenOptimizationSharesSequence(t *testing.T) {
	db, s, source, files := adaptiveEditableFixture(t)
	req := adaptiveEditRequest{ExpectedVersion: 1, WorkflowYAML: files["workflow.yaml"], StateYAML: strings.Replace(files["scenario/state.yml"], "Produce result.", "Verify and produce result.", 1), Scenario: files["scenario/scenario.md"], Scripts: "{}", Layout: "{}", Summary: "手动加强检查"}
	raw, _ := json.Marshal(req)
	if rec := adaptiveRequest(t, SaveAdaptiveVersion, "PUT", s.ID, source.ID, "user-a", string(raw)); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	rec := adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, source.ID, "user-a", `{"expectedVersion":2}`)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var manual orm.WorkflowConversationVersion
	if err := db.Where("source_version_id=?", source.ID).First(&manual).Error; err != nil {
		t.Fatal(err)
	}
	if manual.DisplayVersion != "v0.5.2" {
		t.Fatal("manual version reused an existing conversation label", manual.DisplayVersion)
	}
	// A subsequent automatic optimization shares the sequence but starts from
	// the running snapshot, never from an unexecuted manual publication.
	if err := db.First(&source, "id=?", source.ID).Error; err != nil {
		t.Fatal(err)
	}
	// Continue optimizing in the final delivery pool after the first process repair.
	if _, err := ensureAdaptiveRun(db, s); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.WorkflowAdaptiveRun{}).Where("session_id=?", s.ID).Update("final_evaluations", 1).Error; err != nil {
		t.Fatal(err)
	}
	proposal := updateProposal()
	proposal.Operations[0].Instruction = "Check every claim twice."
	updated, affected, err := applyAdaptivePatch(files, proposal)
	if err != nil {
		t.Fatal(err)
	}
	if err := commitAdaptiveOptimization(t.Context(), db, s, source, updated, affected, proposal); err != nil {
		t.Fatal(err)
	}
	var newest orm.WorkflowConversationVersion
	if err := db.Where("session_id=?", s.ID).Order("ordinal DESC").First(&newest).Error; err != nil {
		t.Fatal(err)
	}
	if newest.DisplayVersion != "v0.5.3" || newest.SourceVersionID != "" {
		t.Fatalf("automatic version did not follow manual publication: %+v", newest)
	}
	var formal orm.WorkflowResource
	if err := db.Where(&orm.WorkflowResource{WorkflowRef: "user:user-a:adaptive-test"}).First(&formal).Error; err != nil {
		t.Fatal(err)
	}
	if formal.HeadRevisionID != manual.PublishedRevisionID {
		t.Fatal("automatic adjustment changed the published workflow")
	}
}

func TestAdaptivePublicationComparisonAndNumericLabels(t *testing.T) {
	before := map[string]string{"workflow.yaml": "id: example\nversion: '0.5'", "scenario/state.yml": "steps:\n a: {prompt: Check, mode: auto}\ntransitions: {a: [{to: __end__}]}"}
	after := map[string]string{"workflow.yaml": "version: '0.5.10'\nid: example", "scenario/layout.json": `{"a":{"x":100}}`, "scenario/state.yml": "# editor serialization\nsteps:\n - {id: a, mode: auto, prompt: Check}\ntransitions: {a: [{to: __end__}]}"}
	if !sameAdaptivePublication(before, after) {
		t.Fatal("editor formatting, step representation or layout created a new release")
	}
	after["scenario/state.yml"] = strings.Replace(after["scenario/state.yml"], "prompt: Check", "prompt: Check twice", 1)
	if sameAdaptivePublication(before, after) {
		t.Fatal("real prompt edit was ignored")
	}
	if !adaptiveLabelAfter("v0.5.10", "v0.5.9") || !adaptiveLabelAfter("v0.6", "v0.5.99") || adaptiveLabelAfter("v0.5", "v0.5.0") {
		t.Fatal("labels are not ordered numerically")
	}
}

func TestAdaptiveManualLabelIncludesOrdinaryWorkflowHead(t *testing.T) {
	db, s, source, files := adaptiveEditableFixture(t)
	formal := orm.WorkflowResource{ID: "formal", WorkflowID: s.WorkflowID, WorkflowRef: "user:user-a:adaptive-test", OwnerUserID: s.CreateUserID, OwnerScope: ownerScope(s.CreateUserID), SourceType: "user", RelativeRoot: "workflows/formal", Status: "active"}
	if err := db.Create(&formal).Error; err != nil {
		t.Fatal(err)
	}
	formalFiles := map[string]string{}
	for path, content := range files {
		formalFiles[path] = content
	}
	formalFiles["workflow.yaml"] = strings.Replace(files["workflow.yaml"], `version: "0.5"`, `version: "0.5.9"`, 1)
	if _, err := saveAdaptiveRevision(db, &formal, formalFiles, "ordinary publication", s.CreateUserID); err != nil {
		t.Fatal(err)
	}
	req := adaptiveEditRequest{ExpectedVersion: 1, WorkflowYAML: files["workflow.yaml"], StateYAML: strings.Replace(files["scenario/state.yml"], "Produce result.", "Verify result.", 1), Scenario: files["scenario/scenario.md"], Scripts: "{}", Layout: "{}", Summary: "Manual check"}
	raw, _ := json.Marshal(req)
	if rec := adaptiveRequest(t, SaveAdaptiveVersion, "PUT", s.ID, source.ID, "user-a", string(raw)); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	if rec := adaptiveRequest(t, PublishAdaptiveVersion, "POST", s.ID, source.ID, "user-a", `{"expectedVersion":2}`); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var manual orm.WorkflowConversationVersion
	if err := db.Where("source_version_id=?", source.ID).First(&manual).Error; err != nil {
		t.Fatal(err)
	}
	if manual.DisplayVersion != "v0.5.10" {
		t.Fatal("ordinary published version was not included in the shared sequence", manual.DisplayVersion)
	}
}
