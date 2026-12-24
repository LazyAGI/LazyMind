package workflow

import (
	"fmt"
	"gopkg.in/yaml.v3"
	"lazymind/core/workflow/graphengine"
	"regexp"
	"sort"
	"strings"
)

// Declarative changes retain material contracts, acceptance criteria and permissions.
// Execution-only operations are validated and applied against locked runtime facts.
type adaptiveOperation struct {
	GapID                string                     `json:"gapId,omitempty"`
	Kind                 string                     `json:"kind"`
	StepID               string                     `json:"stepId"`
	StepLabel            string                     `json:"stepLabel"`
	Description          string                     `json:"description"`
	Instruction          string                     `json:"instruction"`
	ExecutionInstruction string                     `json:"executionInstruction,omitempty"`
	After                string                     `json:"after,omitempty"`
	Before               string                     `json:"before,omitempty"`
	Question             string                     `json:"question,omitempty"`
	Outputs              []adaptiveInsertedOutput   `json:"outputs,omitempty"`
	AcceptanceCriteria   []string                   `json:"acceptanceCriteria,omitempty"`
	Edits                []adaptiveTextEdit         `json:"edits,omitempty"`
	RetainedArtifacts    []adaptiveRetainedArtifact `json:"retainedArtifacts,omitempty"`
	Consumers            []string                   `json:"consumers,omitempty"`
}

type adaptiveInsertedOutput struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Type        string `json:"type"`
	Cardinality string `json:"cardinality"`
}
type adaptiveProposal struct {
	WaitForSteps []string                `json:"waitForSteps,omitempty"`
	Reuse        []adaptiveReuseDecision `json:"reuse,omitempty"`
	Experiment   *adaptiveExperiment     `json:"experiment,omitempty"`
	Stop         *adaptivePlanningStop   `json:"stop,omitempty"`
	Feedback     *adaptiveFeedback       `json:"feedback,omitempty"`
	Comparison   *adaptiveComparison     `json:"comparison,omitempty"`
	Assessment   adaptiveVerdict         `json:"assessment"`
	Summary      string                  `json:"summary"`
	Operations   []adaptiveOperation     `json:"operations"`
}

var adaptiveIdentifier = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]{0,47}$`)

func adaptiveInsertionContract(op adaptiveOperation) ([]adaptiveInsertedOutput, []string, error) {
	// Existing report-only proposals retain their original explicit contract.
	if len(op.Outputs) == 0 && len(op.AcceptanceCriteria) == 0 {
		return []adaptiveInsertedOutput{{ID: op.StepID + "_report", Label: op.StepLabel, Type: "text", Cardinality: "single"}}, []string{"The report is saved and grounded in the provided materials."}, nil
	}
	if len(op.Outputs) == 0 || len(op.Outputs) > 8 || len(op.AcceptanceCriteria) == 0 || len(op.AcceptanceCriteria) > 8 {
		return nil, nil, fmt.Errorf("inserted deliverables require 1–8 outputs and acceptance criteria")
	}
	seen := map[string]bool{}
	for _, output := range op.Outputs {
		if !adaptiveIdentifier.MatchString(output.ID) || seen[output.ID] || strings.TrimSpace(output.Label) == "" || len(output.Label) > 360 {
			return nil, nil, fmt.Errorf("invalid or duplicate inserted output")
		}
		seen[output.ID] = true
		switch output.Type {
		case "text", "json", "image", "file":
		default:
			return nil, nil, fmt.Errorf("unsupported inserted output type %q", output.Type)
		}
		if output.Cardinality != "single" && output.Cardinality != "list" {
			return nil, nil, fmt.Errorf("invalid inserted output cardinality")
		}
	}
	for _, criterion := range op.AcceptanceCriteria {
		if strings.TrimSpace(criterion) == "" || len(criterion) > 2000 {
			return nil, nil, fmt.Errorf("invalid inserted acceptance criterion")
		}
		if err := validateAdaptivePortableInstruction(criterion); err != nil {
			return nil, nil, err
		}
	}
	return op.Outputs, op.AcceptanceCriteria, nil
}

func applyAdaptivePatch(files map[string]string, proposal adaptiveProposal) (map[string]string, []string, error) {
	if len(proposal.Operations) == 0 || len(proposal.Operations) > 3 || strings.TrimSpace(proposal.Summary) == "" {
		return nil, nil, fmt.Errorf("optimization requires a summary and 1–3 operations")
	}
	for _, op := range proposal.Operations {
		if op.Kind == "repair_artifacts" || op.Kind == "repair_inputs" {
			if len(proposal.Operations) != 1 || len(op.Edits) == 0 || len(op.Edits) > 32 || len(op.RetainedArtifacts) > 128 || !adaptiveIdentifier.MatchString(op.StepID) {
				return nil, nil, fmt.Errorf("artifact repair requires one bounded revision edit bundle")
			}
			if strings.TrimSpace(op.Description) == "" || strings.TrimSpace(op.Instruction) == "" || op.After != "" || op.Before != "" || op.Question != "" || len(op.Outputs) > 0 || len(op.AcceptanceCriteria) > 0 {
				return nil, nil, fmt.Errorf("artifact repair cannot alter the graph or output contract")
			}
			return files, nil, nil // No graph, prompt or permission change.
		}
		if len(op.Edits) > 0 || len(op.Consumers) > 0 || (len(op.RetainedArtifacts) > 0 && op.Kind != "update_step") {
			return nil, nil, fmt.Errorf("artifact edits require repair_artifacts")
		}
	}
	var workflow, state map[string]any
	if err := yaml.Unmarshal([]byte(files["workflow.yaml"]), &workflow); err != nil {
		return nil, nil, err
	}
	if err := yaml.Unmarshal([]byte(files["scenario/state.yml"]), &state); err != nil {
		return nil, nil, err
	}
	steps, err := adaptiveStepIndex(state["steps"])
	if err != nil {
		return nil, nil, err
	}
	edges, ok := state["transitions"].(map[string]any)
	if !ok {
		return nil, nil, fmt.Errorf("adaptive transitions must be a mapping")
	}
	affected := []string{}
	for _, op := range proposal.Operations {
		if !adaptiveIdentifier.MatchString(op.StepID) || strings.TrimSpace(op.Instruction) == "" || len(op.Instruction) > 8000 || strings.TrimSpace(op.Description) == "" {
			return nil, nil, fmt.Errorf("invalid optimization operation")
		}
		if err := validateAdaptivePortableInstruction(op.Instruction); err != nil {
			return nil, nil, err
		}
		if len(op.ExecutionInstruction) > 16000 {
			return nil, nil, fmt.Errorf("adaptive execution instruction is too long")
		}
		if op.Kind != "insert_step" && (len(op.Outputs) > 0 || len(op.AcceptanceCriteria) > 0) {
			return nil, nil, fmt.Errorf("only inserted steps may declare new output contracts")
		}
		switch op.Kind {
		case "skip_step", "request_help":
			if _, ok := steps[op.StepID].(map[string]any); !ok {
				return nil, nil, fmt.Errorf("unknown step %s", op.StepID)
			}
			if op.Kind == "request_help" {
				if len(proposal.Operations) != 1 || strings.TrimSpace(op.Question) == "" || len(op.Question) > 2000 {
					return nil, nil, fmt.Errorf("request_help must be a standalone operation with a question")
				}
				affected = append(affected, op.StepID)
			}
		case "replace_step":
			step, ok := steps[op.StepID].(map[string]any)
			if !ok {
				return nil, nil, fmt.Errorf("unknown step %s", op.StepID)
			}
			step["prompt"] = op.Instruction
			// Identity, outputs, inputs, acceptance, tool access and approvals remain unchanged.
			affected = append(affected, op.StepID)
		case "update_step", "rerun_step":
			step, ok := steps[op.StepID].(map[string]any)
			if !ok {
				return nil, nil, fmt.Errorf("unknown step %s", op.StepID)
			}
			// Append instead of replacing: original intent, constraints and acceptance remain.
			original, _ := step["prompt"].(string)
			step["prompt"] = original + "\n\nAdditional requirement for this conversation:\n" + op.Instruction
			affected = append(affected, op.StepID)
		case "insert_step":
			if _, exists := steps[op.StepID]; exists {
				return nil, nil, fmt.Errorf("step already exists: %s", op.StepID)
			}
			if err := adaptiveInsertionPointError(steps, edges, op.After, op.Before); err != nil {
				return nil, nil, err
			}
			from := steps[op.After].(map[string]any)
			to, _ := steps[op.Before].(map[string]any)
			outgoing, _ := edges[op.After].([]any)
			found := false
			for _, raw := range outgoing {
				edge, ok := raw.(map[string]any)
				if ok && edge["to"] == op.Before {
					aliases, _ := edge["target_aliases"].([]any)
					edge["target_aliases"] = append(aliases, op.Before)
					edge["to"] = op.StepID
					found = true
				}
			}
			if !found {
				return nil, nil, fmt.Errorf("insert requires an existing edge")
			}
			outputs, acceptance, err := adaptiveInsertionContract(op)
			if err != nil {
				return nil, nil, err
			}
			slots, _ := workflow["slots"].([]any)
			declaredOutputs, tabSlots := []any{}, []any{}
			instructions := []string{}
			for _, output := range outputs {
				for _, raw := range slots {
					if m, ok := raw.(map[string]any); ok && m["id"] == output.ID {
						return nil, nil, fmt.Errorf("material already exists: %s", output.ID)
					}
				}
				slots = append(slots, map[string]any{"id": output.ID, "label": output.Label, "type": output.Type, "cardinality": output.Cardinality, "user_visible": true})
				declaredOutputs = append(declaredOutputs, map[string]any{"material": output.ID, "required": true})
				tabSlots = append(tabSlots, map[string]any{"id": output.ID})
				instructions = append(instructions, fmt.Sprintf("Publish %s as %s (%s).", output.ID, output.Type, output.Cardinality))
			}
			inputs := adaptiveInsertionInputs(from)
			label := strings.TrimSpace(op.StepLabel)
			if label == "" {
				label = op.StepID
			}
			steps[op.StepID] = map[string]any{"label": label, "mode": "auto", "inputs": inputs, "outputs": declaredOutputs, "prompt": op.Instruction + "\n" + strings.Join(instructions, "\n") + "\nValidate actual artifacts; do not invent evidence.", "acceptance_criteria": acceptance}
			if list, ok := state["steps"].([]any); ok {
				step := steps[op.StepID].(map[string]any)
				step["id"] = op.StepID
				for i, item := range list {
					if item.(map[string]any)["id"] == op.After {
						list = append(list, nil)
						copy(list[i+2:], list[i+1:])
						list[i+1] = step
						break
					}
				}
				state["steps"] = list
			}
			edges[op.StepID] = []any{map[string]any{"to": op.Before}}
			// Preserve all existing input expressions while requiring the new outputs.
			for _, output := range outputs {
				if to == nil {
					break
				} // A terminal insertion has no consumer contract to change.
				slot := output.ID
				required := map[string]any{"material": slot, "required": true}
				if old, exists := to["inputs"]; exists {
					list, ok := old.([]any)
					if !ok {
						return nil, nil, fmt.Errorf("successor inputs must be a list")
					}
					to["inputs"] = append(list, required)
				} else if expr, exists := to["input_expression"]; exists {
					to["input_expression"] = map[string]any{"all": []any{expr, map[string]any{"material": slot}}}
				} else if _, legacy := to["optional_inputs"]; legacy {
					to["input_expression"] = map[string]any{"material": slot}
				} else {
					to["inputs"] = []any{required}
				}
				original, _ := to["prompt"].(string)
				to["prompt"] = original + "\nUse the verified output in {{" + slot + "}} to address the identified issues."
			}
			workflow["slots"] = slots
			declared, _ := workflow["steps"].([]any)
			workflow["steps"] = append(declared, map[string]any{"id": op.StepID, "label": label})
			if ui, ok := workflow["ui"].(map[string]any); ok {
				tabs, _ := ui["tabs"].([]any)
				tab := map[string]any{"id": op.StepID, "step_id": op.StepID, "label": label, "layout": "list", "slots": tabSlots}
				idx := len(tabs)
				for i, t := range tabs {
					if m, ok := t.(map[string]any); ok && (m["step_id"] == op.Before || m["id"] == op.Before) {
						idx = i
						break
					}
				}
				tabs = append(tabs, nil)
				copy(tabs[idx+1:], tabs[idx:])
				tabs[idx] = tab
				ui["tabs"] = tabs
			}
			if runtime, ok := workflow["runtime"].(map[string]any); ok {
				if execution, ok := runtime["execution"].(map[string]any); ok {
					policies, ok := execution["steps"].(map[string]any)
					if !ok {
						policies = map[string]any{}
						execution["steps"] = policies
					}
					policies[op.StepID] = map[string]any{}
				}
			}
			// The predecessor's contract and outputs have not changed. Rewire its
			// frozen edge at commit, without repeating already completed work.
			affected = append(affected, op.StepID)
			if to != nil {
				affected = append(affected, op.Before)
			}
		default:
			return nil, nil, fmt.Errorf("unsupported optimization kind %q", op.Kind)
		}
	}
	w, err := yaml.Marshal(workflow)
	if err != nil {
		return nil, nil, err
	}
	s, err := yaml.Marshal(state)
	if err != nil {
		return nil, nil, err
	}
	out := map[string]string{}
	for path, body := range files {
		out[path] = body
	}
	out["workflow.yaml"] = string(w)
	out["scenario/state.yml"] = string(s)
	for _, op := range proposal.Operations {
		if op.Kind == "insert_step" {
			out["scenario/scenario.md"] = documentAdaptiveInsertion(out["scenario/scenario.md"], op)
		}
	}
	compiled := graphengine.Compile(string(w), string(s), out["scenario/scenario.md"], graphengine.ProfilePublish)
	if !compiled.Valid {
		return nil, nil, fmt.Errorf("invalid optimized graph: %v", compiled.Diagnostics)
	}
	return out, affected, nil
}

// The editor emits a sequence; bundled workflows may use an ID-keyed mapping.
// Index the same step objects so edits preserve the source representation and fields.
func adaptiveStepIndex(raw any) (map[string]any, error) {
	if steps, ok := raw.(map[string]any); ok {
		return steps, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("adaptive steps must be a mapping or a list")
	}
	steps := make(map[string]any, len(list))
	for _, item := range list {
		step, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("adaptive step must be a mapping")
		}
		id, ok := step["id"].(string)
		if !ok || strings.TrimSpace(id) == "" {
			return nil, fmt.Errorf("adaptive step requires an id")
		}
		if _, exists := steps[id]; exists {
			return nil, fmt.Errorf("duplicate adaptive step %s", id)
		}
		steps[id] = step
	}
	return steps, nil
}

// The planner and mutation validator share the same structural eligibility rules.
type adaptiveInsertionOption struct {
	After  string `json:"after"`
	Before string `json:"before"`
}

func adaptiveInsertionInputs(from map[string]any) []any {
	inputs := []any{}
	if outputs, ok := from["outputs"].([]any); ok {
		for _, output := range outputs {
			switch value := output.(type) {
			case string:
				inputs = append(inputs, map[string]any{"material": value, "required": true})
			case map[string]any:
				if required, ok := value["required"].(bool); ok && !required {
					continue
				}
				if id, ok := value["material"].(string); ok {
					inputs = append(inputs, map[string]any{"material": id, "required": true})
				}
			}
		}
	}
	return inputs
}
func adaptiveInsertionPointError(steps, edges map[string]any, after, before string) error {
	from, fromOK := steps[after].(map[string]any)
	_, toOK := steps[before].(map[string]any)
	if !fromOK || (!toOK && before != "__end__") {
		return fmt.Errorf("insert requires an existing predecessor and a task or end successor")
	}
	found := false
	for source, raw := range edges {
		list, _ := raw.([]any)
		for _, item := range list {
			edge, ok := item.(map[string]any)
			if ok && edge["to"] == before {
				if source != after {
					if before == "__end__" {
						continue
					}
					return fmt.Errorf("insert requires a successor reached only through the selected predecessor")
				}
				found = true
			}
		}
	}
	if !found {
		return fmt.Errorf("insert requires an existing edge")
	}
	if _, skippable := from["skip_if"]; skippable {
		return fmt.Errorf("insert cannot depend on a skippable predecessor")
	}
	if len(adaptiveInsertionInputs(from)) == 0 {
		return fmt.Errorf("insert requires material outputs from predecessor")
	}
	return nil
}
func adaptiveInsertionOptions(files map[string]string) ([]adaptiveInsertionOption, error) {
	var state map[string]any
	if err := yaml.Unmarshal([]byte(files["scenario/state.yml"]), &state); err != nil {
		return nil, err
	}
	steps, err := adaptiveStepIndex(state["steps"])
	if err != nil {
		return nil, err
	}
	edges, ok := state["transitions"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("adaptive transitions must be a mapping")
	}
	options := []adaptiveInsertionOption{}
	for after, raw := range edges {
		list, _ := raw.([]any)
		for _, item := range list {
			edge, ok := item.(map[string]any)
			if !ok {
				continue
			}
			before, _ := edge["to"].(string)
			if adaptiveInsertionPointError(steps, edges, after, before) == nil {
				options = append(options, adaptiveInsertionOption{After: after, Before: before})
			}
		}
	}
	sort.Slice(options, func(i, j int) bool {
		if options[i].After == options[j].After {
			return options[i].Before < options[j].Before
		}
		return options[i].After < options[j].After
	})
	return options, nil
}
