package workflow

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"lazymind/core/common/orm"
	"lazymind/core/workflow/graphengine"
)

// A hypothesis is not evidence. Each new trial declares observable obligations;
// the runtime verifies these separately from the independent content comparison.
type adaptiveExperiment struct {
	Hypothesis string                   `json:"hypothesis"`
	Checks     []adaptiveExecutionCheck `json:"checks"`
}
type adaptiveExecutionCheck struct {
	Kind     string `json:"kind"`
	StepID   string `json:"stepId"`
	Tool     string `json:"tool,omitempty"`
	Argument string `json:"argument,omitempty"`
	SlotID   string `json:"slotId,omitempty"`
}
type adaptiveImplementation struct {
	Status string                `json:"status"` // verified, not_applied, unknown
	Checks []adaptiveCheckResult `json:"checks"`
}
type adaptiveCheckResult struct {
	Check  adaptiveExecutionCheck `json:"check"`
	Status string                 `json:"status"`
}
type adaptiveExperimentMemory struct {
	ContextKey     string                     `json:"contextKey"`
	TrialID        string                     `json:"trialId"`
	RequirementIDs []string                   `json:"requirementIds"`
	Experiment     *adaptiveExperiment        `json:"experiment"`
	Implementation *adaptiveImplementation    `json:"implementation"`
	Outcome        string                     `json:"outcome"`
	Reason         string                     `json:"reason"`
	Execution      *adaptiveExecutionEvidence `json:"execution,omitempty"`
}
type adaptivePlanningRecord struct {
	Reason   string                `json:"reason"`
	Evidence *adaptivePlanningStop `json:"evidence,omitempty"`
}
type adaptivePlanningStop struct {
	// These are requested evidence references, never authoritative stop decisions.
	TestedTrialIDs     []string `json:"testedTrialIds,omitempty"`
	UnavailableStepIDs []string `json:"unavailableStepIds,omitempty"`
}

func validateAdaptiveExperiment(r adaptiveEvaluation, p adaptiveProposal) error {
	if r.MechanismVersion == 0 {
		return nil
	} // Historical/unversioned evaluations have no execution contract.
	if len(p.Operations) == 0 {
		if p.Experiment != nil {
			return fmt.Errorf("an experiment requires operations")
		}
		return nil
	}
	if p.Stop != nil && (len(p.Stop.TestedTrialIDs) > 0 || len(p.Stop.UnavailableStepIDs) > 0) {
		return fmt.Errorf("stop evidence cannot accompany an experiment")
	}
	if len(p.Operations) == 1 && p.Operations[0].Kind == "request_help" {
		return nil
	}
	if p.Experiment == nil || strings.TrimSpace(p.Experiment.Hypothesis) == "" || len(p.Experiment.Checks) == 0 || len(p.Experiment.Checks) > 6 {
		return fmt.Errorf("amendment requires a hypothesis and 1–6 observable execution checks")
	}
	compiled := graphengine.Compile(r.WorkflowYAML, r.StateYAML, "", graphengine.ProfileRuntimeLoad)
	if !compiled.Valid || compiled.Graph == nil {
		return fmt.Errorf("cannot verify experiment against workflow graph")
	}
	targets := map[string]adaptiveOperation{}
	for _, op := range p.Operations {
		targets[op.StepID] = op
	}
	covered := map[string]bool{}
	for _, c := range p.Experiment.Checks {
		op, exists := targets[c.StepID]
		if !exists {
			return fmt.Errorf("execution check must target an amended step")
		}
		if op.Kind == "skip_step" && c.Kind != "step_skipped" {
			return fmt.Errorf("skip requires runtime bypass evidence")
		}
		if (op.Kind == "repair_artifacts" || op.Kind == "repair_inputs") && c.Kind != "material_changed" {
			return fmt.Errorf("artifact repair requires changed material evidence, not new tool execution")
		}
		node := compiled.Graph.Nodes[c.StepID]
		switch c.Kind {
		case "tool_used", "tool_input_changed":
			granted := false
			for _, tool := range node.LegacyTools {
				granted = granted || tool == c.Tool
			}
			if node.Execution != nil {
				for _, tool := range node.Execution.Tools {
					granted = granted || tool.Name == c.Tool
				}
			}
			if !granted || c.Tool == "" || c.SlotID != "" || (c.Kind == "tool_input_changed" && c.Argument == "") || (c.Kind == "tool_used" && c.Argument != "") {
				return fmt.Errorf("execution check needs a declared tool and a valid argument selector")
			}
			if c.Kind == "tool_input_changed" && len(adaptiveArgumentSet(r.Execution, c)) == 0 {
				return fmt.Errorf("changed input requires a successful baseline argument receipt")
			}
			if c.Kind == "tool_used" && adaptiveToolSucceeded(r.Execution, c.StepID, c.Tool) {
				return fmt.Errorf("already used tool is not evidence of a changed method; check the changed input")
			}
		case "material_changed":
			if c.Tool != "" || c.Argument != "" || c.SlotID == "" || !containsString(node.Outputs, c.SlotID) {
				return fmt.Errorf("material check needs a declared output")
			}
		case "step_skipped":
			if op.Kind != "skip_step" || c.Tool != "" || c.Argument != "" || c.SlotID != "" {
				return fmt.Errorf("skip check requires skip operation")
			}
		case "step_executed":
			if (op.Kind != "insert_step" && op.Kind != "rerun_step") || c.Tool != "" || c.Argument != "" || c.SlotID != "" {
				return fmt.Errorf("execution-only check requires insertion or local rerun")
			}
		default:
			return fmt.Errorf("unknown execution check %s", c.Kind)
		}
		covered[c.StepID] = true
	}
	for id := range targets {
		if !covered[id] {
			return fmt.Errorf("amended step %s lacks execution check", id)
		}
	}
	return nil
}

func adaptiveToolSucceeded(e *adaptiveExecutionEvidence, step, tool string) bool {
	if e != nil {
		for _, s := range e.Steps {
			if s.StepID == step {
				for _, r := range s.Receipts {
					if r.Tool == tool && r.Status == "succeeded" {
						return true
					}
				}
			}
		}
	}
	return false
}
func adaptiveArgumentSet(e *adaptiveExecutionEvidence, c adaptiveExecutionCheck) []string {
	seen := map[string]bool{}
	if e != nil {
		for _, s := range e.Steps {
			if s.StepID == c.StepID {
				for _, r := range s.Receipts {
					if r.Tool == c.Tool && r.Status == "succeeded" && r.Arguments != nil {
						value, present := r.Arguments[c.Argument]
						if !present {
							value = adaptiveEvidenceKey("absent-argument", c.Argument)
						}
						if value != "" {
							seen[value] = true
						}
					}
				}
			}
		}
	}
	values := []string{}
	for value := range seen {
		values = append(values, value)
	}
	sort.Strings(values)
	return values
}
func adaptiveContentSet(raw string, slot string) ([]string, error) {
	var artifacts []adaptiveArtifact
	if err := json.Unmarshal([]byte(raw), &artifacts); err != nil {
		return nil, err
	}
	hashes := []string{}
	for _, a := range artifacts {
		if a.SlotID != slot {
			continue
		}
		if a.Content != nil {
			if a.Content.Error != "" || a.Content.SHA256 == "" {
				return nil, nil
			}
			hashes = append(hashes, a.Content.SHA256)
		} else {
			canonical, err := adaptiveCanonicalJSON(a.Value)
			if err != nil {
				return nil, err
			}
			hashes = append(hashes, adaptiveEvidenceKey("content", string(canonical)))
		}
	}
	sort.Strings(hashes)
	return hashes, nil
}
func verifyAdaptiveImplementation(t adaptiveTrial, after *adaptiveExecutionEvidence, beforeArtifacts, afterArtifacts string) (*adaptiveImplementation, error) {
	if t.Experiment == nil {
		return nil, nil
	} // Old stored trials explicitly have no implementation proof.
	result := &adaptiveImplementation{Status: "verified", Checks: []adaptiveCheckResult{}}
	for _, c := range t.Experiment.Checks {
		status := "unknown"
		switch c.Kind {
		case "tool_used":
			if adaptiveToolSucceeded(after, c.StepID, c.Tool) {
				status = "verified"
			}
		case "tool_input_changed":
			before, current := adaptiveArgumentSet(t.Execution, c), adaptiveArgumentSet(after, c)
			if len(before) > 0 && len(current) > 0 {
				status = "not_applied"
				for _, value := range current {
					if !containsString(before, value) {
						status = "verified"
					}
				}
			}
		case "material_changed":
			before, err := adaptiveContentSet(beforeArtifacts, c.SlotID)
			if err != nil {
				return nil, err
			}
			current, err := adaptiveContentSet(afterArtifacts, c.SlotID)
			if err != nil {
				return nil, err
			}
			if len(current) > 0 {
				status = "verified"
				if strings.Join(before, ":") == strings.Join(current, ":") {
					status = "not_applied"
				}
			}
		case "step_skipped":
			if after != nil && containsString(after.BypassedSteps, c.StepID) {
				status = "verified"
			}
		case "step_executed":
			if after != nil && t.Execution != nil {
				old := map[string]bool{}
				for _, a := range t.Execution.History {
					old[a.Key] = true
				}
				for _, a := range after.History {
					if a.StepID == c.StepID && a.Effective && a.Status == "succeeded" && !old[a.Key] {
						status = "verified"
					}
				}
			}
		}
		result.Checks = append(result.Checks, adaptiveCheckResult{Check: c, Status: status})
		if status == "not_applied" {
			result.Status = "not_applied"
		} else if status == "unknown" && result.Status == "verified" {
			result.Status = "unknown"
		}
	}
	return result, nil
}
func adaptiveExperiments(versions []orm.WorkflowConversationVersion) ([]adaptiveExperimentMemory, error) {
	result := []adaptiveExperimentMemory{}
	for _, v := range versions {
		if v.TrialJSON == "" || v.TrialJSON == "{}" || v.ComparisonJSON == "" || v.ComparisonJSON == "{}" {
			continue
		}
		var t adaptiveTrial
		var d adaptiveDecision
		if err := json.Unmarshal([]byte(v.TrialJSON), &t); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(v.ComparisonJSON), &d); err != nil {
			return nil, err
		}
		if t.Experiment == nil {
			continue
		}
		m := adaptiveExperimentMemory{ContextKey: t.ContextKey, TrialID: v.ID, Experiment: t.Experiment, Implementation: d.Implementation, Reason: d.Reason, Execution: d.Execution, Outcome: "unverified"}
		for _, g := range t.Feedback.Gaps {
			if !containsString(m.RequirementIDs, g.RequirementID) {
				m.RequirementIDs = append(m.RequirementIDs, g.RequirementID)
			}
		}
		if d.Implementation != nil {
			switch d.Implementation.Status {
			case "not_applied":
				m.Outcome = "not_applied"
			case "verified":
				if d.Selection == "adopted" {
					m.Outcome = "improved"
				} else if d.Selection == "rejected" && d.Comparison != nil && d.Comparison.Preferred != "uncertain" {
					m.Outcome = "ineffective"
				}
			}
		}
		result = append(result, m)
	}
	return result, nil
}

// A model cannot declare the entire search space exhausted. At most it can cite
// a bounded set of actually executed, ineffective trials for the SAME demand.
// Unknown/missing receipts and unexecuted plans never count as failed methods.
func adaptiveNoCandidateReason(p adaptiveProposal, memory []adaptiveExperimentMemory, e *adaptiveExecutionEvidence, contextKey string) string {
	if p.Stop == nil {
		return "planner_no_candidate"
	}
	wanted := map[string]bool{}
	if p.Feedback != nil {
		for _, g := range p.Feedback.Gaps {
			wanted[g.RequirementID] = true
		}
	}
	if len(p.Stop.TestedTrialIDs) >= 2 {
		valid := map[string]bool{}
		for _, m := range memory {
			if m.Outcome == "ineffective" && contextKey != "" && m.ContextKey == contextKey {
				for _, id := range m.RequirementIDs {
					if wanted[id] {
						valid[m.TrialID] = true
					}
				}
			}
		}
		unique := map[string]bool{}
		for _, id := range p.Stop.TestedTrialIDs {
			if !valid[id] {
				return "planner_no_candidate"
			}
			unique[id] = true
		}
		if len(unique) >= 2 {
			return "tested_candidates_exhausted"
		}
	}
	// Narrow, runtime-proven absence of ALL declared tools at a cited failed step.
	// Free-form provider errors or the planner's speculation cannot establish this.
	if len(p.Stop.UnavailableStepIDs) > 0 && e != nil {
		for _, id := range p.Stop.UnavailableStepIDs {
			affected := false
			if p.Feedback != nil {
				for _, gap := range p.Feedback.Gaps {
					affected = affected || gap.StepID == id
				}
			}
			if !affected {
				return "planner_no_candidate"
			}
			proven := false
			for _, step := range e.Steps {
				if step.StepID != id || step.Status != "failed" || len(step.DeclaredTools) == 0 {
					continue
				}
				unavailable := map[string]bool{}
				for _, r := range step.Receipts {
					if r.Status == "failed" && (r.ErrorCode == "TOOL_NOT_FOUND" || r.ErrorCode == "CAPABILITY_UNAVAILABLE") {
						unavailable[r.Tool] = true
					}
					if r.Status == "succeeded" {
						delete(unavailable, r.Tool)
					}
				}
				proven = true
				for _, tool := range step.DeclaredTools {
					proven = proven && unavailable[tool]
				}
			}
			if !proven {
				return "planner_no_candidate"
			}
		}
		return "capability_gap"
	}
	return "planner_no_candidate"
}

func containsString(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}

// Stable context excludes revision IDs and file paths; changing inputs resets the
// scope of a failed experiment rather than pretending an old failure still applies.
func adaptiveExperimentContext(requirements []adaptiveRequirement, artifacts string) (string, error) {
	var values []adaptiveArtifact
	if err := json.Unmarshal([]byte(artifacts), &values); err != nil {
		return "", err
	}
	slots := map[string]bool{}
	for _, a := range values {
		slots[a.SlotID] = true
	}
	keys := []string{}
	for slot := range slots {
		hashes, err := adaptiveContentSet(artifacts, slot)
		if err != nil {
			return "", err
		}
		if len(hashes) == 0 {
			return "", nil
		}
		keys = append(keys, slot+":"+strings.Join(hashes, ":"))
	}
	sort.Strings(keys)
	raw, err := json.Marshal([]any{requirements, keys})
	if err != nil {
		return "", err
	}
	return adaptiveEvidenceKey("experiment-context", string(raw)), nil
}
