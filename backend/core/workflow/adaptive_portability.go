package workflow

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/graphengine"
)

var adaptiveRuntimeReference = regexp.MustCompile(`(?i)adaptive_source__|[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

func validateAdaptivePortableInstruction(instruction string) error {
	if adaptiveRuntimeReference.MatchString(instruction) {
		return fmt.Errorf("workflow instruction contains a run-specific reference; move historical IDs and adaptive_source aliases to executionInstruction")
	}
	return nil
}

// Execution snapshots keep skipped nodes and their failed attempts. A release
// contains a reusable graph, not this session's routing decisions. Follow the
// actual parent chain rather than all chronological versions (some were rejected).
func adaptivePortableFiles(db *gorm.DB, version orm.WorkflowConversationVersion, files map[string]string) (map[string]string, error) {
	skips := map[string]bool{}
	seen := map[string]bool{}
	for v := version; v.Ordinal > 0; {
		if seen[v.ID] {
			return nil, fmt.Errorf("cyclic adaptive version ancestry")
		}
		seen[v.ID] = true
		var operations []adaptiveOperation
		if err := json.Unmarshal([]byte(v.ChangesJSON), &operations); err != nil {
			return nil, err
		}
		for _, op := range operations {
			if op.Kind == "skip_step" {
				skips[op.StepID] = true
			}
		}
		parent := v.SourceVersionID
		if parent == "" && v.TrialJSON != "" && v.TrialJSON != "{}" {
			var trial adaptiveTrial
			if err := json.Unmarshal([]byte(v.TrialJSON), &trial); err != nil {
				return nil, err
			}
			parent = trial.Parent.AdaptiveVersionID
		}
		if parent == "" {
			break
		}
		var next orm.WorkflowConversationVersion
		if err := db.Where("id=? AND session_id=?", parent, version.SessionID).First(&next).Error; err != nil {
			return nil, err
		}
		v = next
	}
	var manifest, state map[string]any
	if err := yaml.Unmarshal([]byte(files["workflow.yaml"]), &manifest); err != nil {
		return nil, err
	}
	if err := yaml.Unmarshal([]byte(files["scenario/state.yml"]), &state); err != nil {
		return nil, err
	}
	steps, err := adaptiveStepIndex(state["steps"])
	if err != nil {
		return nil, err
	}
	var baseline orm.WorkflowConversationVersion
	if err := db.Where("session_id=? AND ordinal=0", version.SessionID).First(&baseline).Error; err != nil {
		return nil, err
	}
	baselineFiles, err := adaptiveFiles(db, baseline.RevisionID)
	if err != nil {
		return nil, err
	}
	for id, raw := range steps {
		step, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("invalid step %s", id)
		}
		prompt, _ := step["prompt"].(string)
		for _, ref := range adaptiveRuntimeReference.FindAllString(prompt, -1) {
			// Preserve stable resource references already in the original package.
			// Newly introduced run IDs and reserved source aliases are not portable.
			if strings.EqualFold(ref, "adaptive_source__") || !strings.Contains(baselineFiles["scenario/state.yml"], ref) {
				return nil, fmt.Errorf("cannot publish step %s: run-specific reference %s belongs in executionInstruction", id, ref)
			}
		}
	}
	compiled := graphengine.Compile(files["workflow.yaml"], files["scenario/state.yml"], files["scenario/scenario.md"], graphengine.ProfilePublish)
	if !compiled.Valid {
		return nil, fmt.Errorf("invalid workflow before publication: %v", compiled.Diagnostics)
	}
	edges, ok := state["transitions"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("adaptive transitions must be a mapping")
	}
	for id := range skips {
		node, exists := compiled.Graph.Nodes[id]
		if !exists { // An explicit editor change has already removed the node.
			continue
		}
		if node.Mode == "human" {
			return nil, fmt.Errorf("cannot publish skip of approval step %s", id)
		}
		for _, check := range compiled.Graph.Runtime.PostStepChecks {
			if check.StepID == id {
				return nil, fmt.Errorf("cannot publish skip of required validation step %s", id)
			}
		}
		if len(node.RequiredOutputs) != 0 {
			return nil, fmt.Errorf("cannot publish skip of %s: it relies on this conversation's existing required outputs; edit the reusable workflow first", id)
		}
		outgoing, _ := edges[id].([]any)
		if len(outgoing) != 1 {
			return nil, fmt.Errorf("cannot publish skip of %s with conditional or multiple successors; edit its reusable routing first", id)
		}
		next, ok := outgoing[0].(map[string]any)
		if !ok || len(next) != 1 || next["to"] == nil {
			return nil, fmt.Errorf("cannot publish skip of %s with a conditional successor", id)
		}
		for _, raw := range edges {
			list, _ := raw.([]any)
			for _, rawEdge := range list {
				edge, ok := rawEdge.(map[string]any)
				if ok && edge["to"] == id {
					edge["to"] = next["to"]
				}
				if ok {
					if aliases, exists := edge["target_aliases"].([]any); exists {
						kept := []any{}
						for _, alias := range aliases {
							if alias != id {
								kept = append(kept, alias)
							}
						}
						edge["target_aliases"] = kept
					}
				}
			}
		}
		delete(edges, id)
		delete(steps, id)
		if list, ok := state["steps"].([]any); ok {
			state["steps"] = adaptiveWithoutStep(list, id)
		}
		if list, ok := manifest["steps"].([]any); ok {
			manifest["steps"] = adaptiveWithoutStep(list, id)
		}
		if slots, ok := manifest["slots"].([]any); ok {
			for _, output := range node.Outputs {
				slots = adaptiveWithoutStep(slots, output)
			}
			manifest["slots"] = slots
		}
		if ui, ok := manifest["ui"].(map[string]any); ok {
			if tabs, ok := ui["tabs"].([]any); ok {
				ui["tabs"] = adaptiveWithoutStep(tabs, id)
			}
		}
		if runtime, ok := manifest["runtime"].(map[string]any); ok {
			if execution, ok := runtime["execution"].(map[string]any); ok {
				if policies, ok := execution["steps"].(map[string]any); ok {
					delete(policies, id)
				}
			}
		}
	}
	out := make(map[string]string, len(files))
	for path, body := range files {
		out[path] = body
	}
	if len(skips) > 0 {
		w, err := yaml.Marshal(manifest)
		if err != nil {
			return nil, err
		}
		s, err := yaml.Marshal(state)
		if err != nil {
			return nil, err
		}
		out["workflow.yaml"], out["scenario/state.yml"] = string(w), string(s)
		check := graphengine.Compile(string(w), string(s), out["scenario/scenario.md"], graphengine.ProfilePublish)
		if !check.Valid {
			return nil, fmt.Errorf("skipped workflow is not independently executable: %v", check.Diagnostics)
		}
	}
	return out, nil
}

func adaptiveWithoutStep(items []any, id string) []any {
	result := make([]any, 0, len(items))
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if ok && (item["id"] == id || item["step_id"] == id) {
			continue
		}
		result = append(result, raw)
	}
	return result
}
