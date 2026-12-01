package workflow

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"lazymind/core/common/orm"
)

func TestAdaptiveToolReceiptsUseJoinedSuccessfulArguments(t *testing.T) {
	rows := []orm.SubAgentStep{
		{Role: "assistant", Content: json.RawMessage(`{"tool_calls":[{"id":"one","name":"render","args":"{\"prompt\":\"actual input\",\"key\":\"SECRET\"}"}],"assistant_message":"PRIVATE"}`)},
		{Role: "tool", Content: json.RawMessage(`{"tool_results":[{"tool_call_id":"one","name":"render","result":"{\"ok\":true,\"value\":\"PRIVATE_OUTPUT\"}"},{"tool_call_id":"unmatched","name":"render","result":"{\"ok\":false,\"code\":\"TOOL_NOT_FOUND\"}"}]}`)},
	}
	receipts, _, err := adaptiveToolReceipts(rows)
	if err != nil || len(receipts) != 2 || receipts[0].Status != "succeeded" || receipts[0].Arguments["prompt"] == "" || receipts[1].Arguments != nil || receipts[1].ErrorCode != "TOOL_NOT_FOUND" {
		t.Fatalf("bad receipts: %+v %v", receipts, err)
	}
	raw, _ := json.Marshal(receipts)
	for _, secret := range []string{"actual input", "SECRET", "PRIVATE"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("raw execution data leaked")
		}
	}
}
func testExperimentExecution(argument string) *adaptiveExecutionEvidence {
	return &adaptiveExecutionEvidence{Steps: []adaptiveExecutionStep{{StepID: "a", Status: "succeeded", Receipts: []adaptiveToolReceipt{{Tool: "render", Status: "succeeded", Arguments: map[string]string{"prompt": argument}}}}}}
}
func TestAdaptiveImplementationSeparatesConfigurationFromActualExecution(t *testing.T) {
	check := adaptiveExecutionCheck{Kind: "tool_input_changed", StepID: "a", Tool: "render", Argument: "prompt"}
	trial := adaptiveTrial{Execution: testExperimentExecution("same"), Experiment: &adaptiveExperiment{Hypothesis: "Correct input", Checks: []adaptiveExecutionCheck{check}}}
	for _, tc := range []struct{ name, input, want string }{{"reworded prompt only", "same", "not_applied"}, {"actual input changed", "different", "verified"}, {"missing call arguments", "", "unknown"}} {
		t.Run(tc.name, func(t *testing.T) {
			after := testExperimentExecution(tc.input)
			after.Steps[0].Method = "a completely new configured instruction"
			got, err := verifyAdaptiveImplementation(trial, after, "[]", "[]")
			if err != nil || got.Status != tc.want {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
	trial.Experiment.Checks = []adaptiveExecutionCheck{{Kind: "material_changed", StepID: "a", SlotID: "image"}}
	before := `[{"slotId":"image","value":"/before.png","content":{"sha256":"same-pixels"}}]`
	after := `[{"slotId":"image","value":"/after.png","content":{"sha256":"same-pixels"}}]`
	got, err := verifyAdaptiveImplementation(trial, nil, before, after)
	if err != nil || got.Status != "not_applied" {
		t.Fatal("new file path misreported as new content", got, err)
	}
	got, err = verifyAdaptiveImplementation(trial, nil, before, `[{"slotId":"image","value":"/after.png","content":{"error":"unreadable"}}]`)
	if err != nil || got.Status != "unknown" {
		t.Fatal("missing pixels misreported as implementation", got, err)
	}
}
func TestAdaptiveExperimentMemoryDoesNotConfuseUnexecutedWithIneffective(t *testing.T) {
	for _, tc := range []struct{ status, selection, preferred, want string }{{"verified", "rejected", "tie", "ineffective"}, {"not_applied", "unverified", "tie", "not_applied"}, {"unknown", "unverified", "uncertain", "unverified"}, {"verified", "adopted", "b", "improved"}} {
		trial := adaptiveTrial{Experiment: &adaptiveExperiment{Hypothesis: "test"}, Feedback: *groundedFeedback()}
		decision := adaptiveDecision{Implementation: &adaptiveImplementation{Status: tc.status}, Selection: tc.selection, Comparison: &adaptiveComparison{Preferred: tc.preferred}, Reason: "observed"}
		raw, _ := json.Marshal(trial)
		out, _ := json.Marshal(decision)
		memories, err := adaptiveExperiments([]orm.WorkflowConversationVersion{{ID: "trial", TrialJSON: string(raw), ComparisonJSON: string(out)}})
		if err != nil || len(memories) != 1 || memories[0].Outcome != tc.want || memories[0].RequirementIDs[0] != "r1" {
			t.Fatalf("%+v %v", memories, err)
		}
	}
}
func TestAdaptivePlanningStopRequiresRuntimeEvidence(t *testing.T) {
	p := adaptiveProposal{Feedback: groundedFeedback(), Stop: &adaptivePlanningStop{TestedTrialIDs: []string{"one", "two"}}}
	memory := []adaptiveExperimentMemory{{ContextKey: "context", TrialID: "one", RequirementIDs: []string{"r1"}, Outcome: "ineffective"}, {ContextKey: "context", TrialID: "two", RequirementIDs: []string{"r1"}, Outcome: "not_applied"}}
	if adaptiveNoCandidateReason(p, memory, nil, "context") != "planner_no_candidate" {
		t.Fatal("unexecuted trial counted as exhausted")
	}
	memory[1].Outcome = "ineffective"
	if adaptiveNoCandidateReason(p, memory, nil, "context") != "tested_candidates_exhausted" {
		t.Fatal("bounded executed search not recognized")
	}
	memory[1].RequirementIDs = []string{"different-demand"}
	if adaptiveNoCandidateReason(p, memory, nil, "context") != "planner_no_candidate" {
		t.Fatal("other demand exhausted this search")
	}
	p.Stop = &adaptivePlanningStop{UnavailableStepIDs: []string{"a"}}
	e := &adaptiveExecutionEvidence{Steps: []adaptiveExecutionStep{{StepID: "a", Status: "failed", DeclaredTools: []string{"render", "alternative"}, Receipts: []adaptiveToolReceipt{{Tool: "render", Status: "failed", ErrorCode: "TOOL_NOT_FOUND"}}}}}
	if adaptiveNoCandidateReason(p, nil, e, "context") != "planner_no_candidate" {
		t.Fatal("available alternative ignored")
	}
	e.Steps[0].Receipts = append(e.Steps[0].Receipts, adaptiveToolReceipt{Tool: "alternative", Status: "failed", ErrorCode: "CAPABILITY_UNAVAILABLE"})
	if adaptiveNoCandidateReason(p, nil, e, "context") != "capability_gap" {
		t.Fatal("runtime unavailability not recognized")
	}
}
func TestAdaptiveCandidateCannotBeAdoptedWithoutObservableImplementation(t *testing.T) {
	db, s, v := adaptiveTrialFixture(t)
	trial, err := decodeAdaptiveTrial(v)
	if err != nil {
		t.Fatal(err)
	}
	trial.Experiment.Checks = []adaptiveExecutionCheck{{Kind: "tool_input_changed", StepID: "a", Tool: "render", Argument: "prompt"}}
	trial.Execution = testExperimentExecution("original")
	raw, _ := json.Marshal(trial)
	if err := db.Model(&v).Update("trial_json", string(raw)).Error; err != nil {
		t.Fatal(err)
	}
	completeAdaptiveTrialStep(t, db, s)
	_, err = optimizeAdaptiveBoundary(t.Context(), db, s.ID, "candidate-task", "a", "succeeded", "done", func(_ context.Context, r adaptiveEvaluation) (adaptiveProposal, error) {
		side := "b"
		if strings.Contains(string(r.Comparison.A), "concise facts") {
			side = "a"
		}
		return adaptiveProposal{Comparison: &adaptiveComparison{Preferred: side, Reason: "better content", A: testAdaptiveVerdict("passed", 2), B: testAdaptiveVerdict("passed", 2), ImprovedGapIDs: []string{"g1"}}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	db.First(&v, "id=?", v.ID)
	var d adaptiveDecision
	if err := json.Unmarshal([]byte(v.ComparisonJSON), &d); err != nil {
		t.Fatal(err)
	}
	if v.Selection != "unverified" || d.Implementation == nil || d.Implementation.Status != "unknown" {
		t.Fatalf("unproven method adopted: %+v", d)
	}
	db.First(&s, "id=?", s.ID)
	if s.AdaptiveVersionID == v.ID {
		t.Fatal("candidate selection not restored")
	}
}

func TestAdaptiveExperimentContextUsesContentNotRevisionIdentity(t *testing.T) {
	requirements := groundedFeedback().Requirements
	before, err := adaptiveExperimentContext(requirements, `[{"id":"old","slotId":"image","value":"/a.png","content":{"sha256":"pixels"}}]`)
	if err != nil {
		t.Fatal(err)
	}
	same, err := adaptiveExperimentContext(requirements, `[{"id":"new","slotId":"image","value":"/b.png","content":{"sha256":"pixels"}}]`)
	if err != nil {
		t.Fatal(err)
	}
	changed, err := adaptiveExperimentContext(requirements, `[{"id":"new","slotId":"image","value":"/b.png","content":{"sha256":"other-pixels"}}]`)
	if err != nil {
		t.Fatal(err)
	}
	if before != same || before == changed {
		t.Fatal("experiment scope not bound to actual inputs")
	}
	p := adaptiveProposal{Feedback: groundedFeedback(), Stop: &adaptivePlanningStop{TestedTrialIDs: []string{"one", "two"}}}
	memory := []adaptiveExperimentMemory{{TrialID: "one", ContextKey: before, RequirementIDs: []string{"r1"}, Outcome: "ineffective"}, {TrialID: "two", ContextKey: before, RequirementIDs: []string{"r1"}, Outcome: "ineffective"}}
	if adaptiveNoCandidateReason(p, memory, nil, changed) != "planner_no_candidate" {
		t.Fatal("prior inputs exhausted a new context")
	}
}
func TestAdaptiveExperimentContractCannotUseUndeclaredToolsOrUnrelatedChecks(t *testing.T) {
	db, s, _, _ := adaptiveFixture(t)
	files, err := adaptiveFiles(db, s.WorkflowRevisionID)
	if err != nil {
		t.Fatal(err)
	}
	r := adaptiveEvaluation{MechanismVersion: 1, WorkflowYAML: files["workflow.yaml"], StateYAML: files["scenario/state.yml"]}
	p := updateProposal()
	if err := validateAdaptiveExperiment(r, p); err == nil {
		t.Fatal("missing execution contract accepted")
	}
	p.Stop = &adaptivePlanningStop{} // Empty optional evidence is not a contradictory stop claim.
	p.Experiment = &adaptiveExperiment{Hypothesis: "Repair text", Checks: []adaptiveExecutionCheck{{Kind: "material_changed", StepID: "a", SlotID: "source"}}}
	if err := validateAdaptiveExperiment(r, p); err != nil {
		t.Fatal(err)
	}
	for _, c := range []adaptiveExecutionCheck{{Kind: "tool_used", StepID: "a", Tool: "invented"}, {Kind: "material_changed", StepID: "b", SlotID: "source"}, {Kind: "material_changed", StepID: "a", SlotID: "invented"}, {Kind: "step_executed", StepID: "a"}} {
		p.Experiment.Checks = []adaptiveExecutionCheck{c}
		if err := validateAdaptiveExperiment(r, p); err == nil {
			t.Fatalf("invalid contract accepted: %+v", c)
		}
	}
}

func TestAdaptiveArgumentProofDistinguishesOmittedFromMissingEvidence(t *testing.T) {
	check := adaptiveExecutionCheck{Kind: "tool_input_changed", StepID: "a", Tool: "render", Argument: "prompt"}
	before := testExperimentExecution("unused")
	before.Steps[0].Receipts[0].Arguments = map[string]string{}
	raw, _ := json.Marshal(before)
	var restored adaptiveExecutionEvidence
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	trial := adaptiveTrial{Execution: &restored, Experiment: &adaptiveExperiment{Hypothesis: "Set an omitted argument", Checks: []adaptiveExecutionCheck{check}}}
	got, err := verifyAdaptiveImplementation(trial, testExperimentExecution("new-value"), "[]", "[]")
	if err != nil || got.Status != "verified" {
		t.Fatal("known omission was treated as missing evidence", got, err)
	}
	restored.Steps[0].Receipts[0].Arguments = nil
	got, err = verifyAdaptiveImplementation(trial, testExperimentExecution("new-value"), "[]", "[]")
	if err != nil || got.Status != "unknown" {
		t.Fatal("missing call invented an omission", got, err)
	}
	a, _ := adaptiveCanonicalJSON(json.RawMessage(`{"amount":9007199254740992}`))
	b, _ := adaptiveCanonicalJSON(json.RawMessage(`{"amount":9007199254740993}`))
	if string(a) == string(b) {
		t.Fatal("large numeric input change lost")
	}
}
