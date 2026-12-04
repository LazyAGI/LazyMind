package workflow

import (
	"encoding/json"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/graphengine"
)

// One batched read, not one history query per candidate. Missing evidence is a
// normal reason to rerun; a storage failure must still surface to the caller.
func loadAdaptiveReuseTraces(tx *gorm.DB, attempts []orm.WorkflowSessionStep) (map[string][]orm.SubAgentStep, error) {
	out := map[string][]orm.SubAgentStep{}
	for offset := 0; offset < len(attempts); offset += 200 {
		end := min(offset+200, len(attempts))
		ids := make([]string, 0, end-offset)
		for _, attempt := range attempts[offset:end] {
			ids = append(ids, attempt.TaskID)
		}
		var rows []orm.SubAgentStep
		if err := tx.Select("task_id,role,content").Where("task_id IN ? AND role IN ?", ids, []string{"assistant", "tool"}).Order("task_id,seq,id").Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			out[row.TaskID] = append(out[row.TaskID], row)
		}
	}
	return out, nil
}

// A closed scope requires both Host evidence of the injected context and the
// complete actual call/result history. Neither a prompt nor a declared list of
// dependencies proves what a worker really read. Opaque tools cannot be approved
// by the semantic evaluator, which has no snapshot of those external inputs.
func adaptiveReuseScopeClosed(rows []orm.SubAgentStep, inputs []graphengine.Witness, outputs []string) (bool, error) {
	type call struct {
		ID   string          `json:"id"`
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	}
	calls := map[string]call{}
	completed := map[string]bool{}
	reads, writes := map[string]bool{}, map[string]bool{}
	for _, input := range inputs {
		key := input.MaterialID
		if input.BindAs != "" {
			key = input.BindAs
		}
		reads[key] = true
	}
	for _, output := range outputs {
		reads[output], writes[output] = true, true
	}
	for _, row := range rows {
		if row.Role == "assistant" {
			var value struct {
				Calls []call `json:"tool_calls"`
			}
			if err := json.Unmarshal(row.Content, &value); err != nil {
				return false, err
			}
			for _, item := range value.Calls {
				if item.ID == "" || calls[item.ID].ID != "" || !closedReuseToolCall(item.Name, item.Args, reads, writes) {
					return false, nil
				}
				calls[item.ID] = item
			}
		}
		if row.Role != "tool" {
			continue
		}
		var value struct {
			Results []struct {
				ID    string `json:"tool_call_id"`
				Name  string `json:"name"`
				Scope *struct {
					Version int                   `json:"version"`
					Closed  bool                  `json:"closed"`
					Inputs  []graphengine.Witness `json:"inputs"`
				} `json:"workflow_input_scope"`
			} `json:"tool_results"`
		}
		if err := json.Unmarshal(row.Content, &value); err != nil {
			return false, err
		}
		for _, result := range value.Results {
			item, exists := calls[result.ID]
			if !exists || completed[result.ID] || result.Name != item.Name || result.Scope == nil || result.Scope.Version != 1 || !result.Scope.Closed || !sameReuseWitnesses(inputs, result.Scope.Inputs) {
				return false, nil
			}
			completed[result.ID] = true
		}
	}
	return len(calls) > 0 && len(completed) == len(calls), nil
}

func closedReuseToolCall(name string, raw json.RawMessage, reads, writes map[string]bool) bool {
	var args map[string]json.RawMessage
	if json.Unmarshal(adaptiveJSONValue(raw), &args) != nil || args == nil {
		return false
	}
	stringArg := func(key string) string { var value string; _ = json.Unmarshal(args[key], &value); return value }
	if value := args["task_ref"]; len(value) > 0 && string(value) != "null" && string(value) != `""` {
		return false
	}
	switch name {
	case "get_artifact":
		return reads[stringArg("key")]
	case "find_artifact":
		return reads[stringArg("slot")]
	case "list_artifacts":
		return true // This tool lists only this task's own outputs.
	case "patch_artifact", "discard_draft":
		return writes[stringArg("key")]
	case "save_artifacts":
		var items []struct {
			Key  string `json:"key"`
			Type string `json:"content_type"`
		}
		if json.Unmarshal(args["artifacts"], &items) != nil || len(items) == 0 {
			return false
		}
		for _, item := range items {
			if !writes[item.Key] || (item.Type != "text" && item.Type != "json") {
				return false
			}
		}
		return true
	default:
		return false
	}
}
