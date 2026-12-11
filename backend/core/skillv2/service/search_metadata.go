package service

import (
	"encoding/json"
	"strings"
)

// ApplySearchMetadataPatch adds the normalized search fields of a skill patch.
func ApplySearchMetadataPatch(updates map[string]any, req PatchSkillRequest) {
	if req.Field != nil {
		updates["field"] = strings.TrimSpace(*req.Field)
	}
	if req.Tags != nil {
		raw, _ := json.Marshal(*req.Tags)
		updates["tags"] = raw
	}
	if req.Aliases != nil {
		raw, _ := json.Marshal(compactStrings(*req.Aliases))
		updates["aliases"] = raw
	}
	if req.Keywords != nil {
		raw, _ := json.Marshal(compactStrings(*req.Keywords))
		updates["keywords"] = raw
	}
}
