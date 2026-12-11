package chat

import (
	"encoding/json"
	"reflect"
)

// The marker is written only after native control admission, and survives failed
// model calls, reloads and regeneration of that exact input. Edited input remains
// genuine user guidance; identical text in a new user turn is also genuine input.
func adaptiveAnswerHistoryExt(raw json.RawMessage) (json.RawMessage, error) {
	ext := map[string]any{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &ext); err != nil {
			return nil, err
		}
	}
	ext["synthetic_source"] = "adaptive_answer"
	return json.Marshal(ext)
}

func isAdaptiveAnswerRegeneration(raw map[string]any, query string, target chatPersistTarget) bool {
	if !target.IsRegeneration || target.Existing == nil {
		return false
	}
	var prior struct {
		Source string `json:"synthetic_source"`
		Input  any    `json:"input"`
	}
	if json.Unmarshal(target.Existing.Ext, &prior) != nil || prior.Source != "adaptive_answer" || prior.Input == nil {
		return false
	}
	return reflect.DeepEqual(prior.Input, chatHistoryInput(raw, query))
}
