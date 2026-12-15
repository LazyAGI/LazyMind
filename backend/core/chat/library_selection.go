package chat

import (
	"context"
	"encoding/json"
	"slices"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
)

// Capture the authorized composer state before @ mentions expand the turn's
// effective filters. Uploads temporarily send [] and must not clear that state.
func explicitLibrarySelection(raw map[string]any, encoded json.RawMessage, c orm.Conversation) map[string]any {
	if c.SourceType != "" || c.IsTaskConv || c.IsEphemeral || raw["document_context"] != nil || raw["filters"] != nil || raw["workflow_context"] != nil {
		return nil
	}
	if files, _ := raw["files"].([]any); len(files) > 0 {
		return nil
	}
	input, _ := raw["input"].([]any)
	for _, part := range input {
		item, _ := part.(map[string]any)
		if item["input_type"] != "text" || item["uri"] != nil {
			return nil
		}
	}
	var sc map[string]any
	if json.Unmarshal(encoded, &sc) != nil {
		return nil
	}
	_, list := sc["dataset_list"].([]any)
	_, legacy := sc["dataset_ids"].([]any)
	if !list && !legacy {
		return nil
	}
	return sc
}

// Caller holds the conversation checkpoint. Only replace supplied selectors,
// preserving unrelated settings and distinguishing omitted fields from [].
func persistLibrarySelection(tx *gorm.DB, c orm.Conversation, selection map[string]any) error {
	if selection == nil {
		return nil
	}
	var current map[string]json.RawMessage
	if len(c.SearchConfig) > 0 {
		if err := json.Unmarshal(c.SearchConfig, &current); err != nil {
			return err
		}
	}
	if current == nil {
		current = map[string]json.RawMessage{}
	}
	delete(current, "dataset_ids")
	delete(current, "dataset_list")
	for _, key := range []string{"dataset_list", "dataset_ids", "creators", "tags", "database_ids"} {
		if values, ok := selection[key].([]any); ok {
			encoded, err := json.Marshal(values)
			if err != nil {
				return err
			}
			current[key] = encoded
		}
	}
	encoded, err := json.Marshal(current)
	if err != nil {
		return err
	}
	return tx.Model(&orm.Conversation{}).Where("id = ?", c.ID).UpdateColumn("search_config", encoded).Error
}

// Older chats kept the initial selection forever. Project a replacement on
// detail reads only when the initial and latest ordinary turns prove drift.
// A later settings PATCH or an explicit empty selection always wins.
func restoreLegacyLibrarySelection(ctx context.Context, db *gorm.DB, c orm.Conversation, config any) {
	sc, _ := config.(map[string]any)
	ids := datasetIDsFromSearchConfig(sc)
	if c.ChatTimes < 2 || c.RelationType != "" || c.SourceType != "" || c.IsTaskConv || c.IsEphemeral || len(ids) == 0 || sc["dataset_ids"] != nil {
		return
	}
	var h orm.ChatHistory
	if err := db.WithContext(ctx).Select("ext", "update_time", "run_status", "seq").Where("conversation_id = ?", c.ID).Order("seq DESC").Take(&h).Error; err != nil || !h.UpdateTime.Equal(c.UpdatedAt) || h.Seq < 2 {
		return
	}
	latest := plainTurnLibraryIDs(h)
	if len(latest) == 0 || slices.Equal(ids, latest) {
		return
	}
	var first orm.ChatHistory
	if err := db.WithContext(ctx).Select("ext", "run_status").Where("conversation_id = ? AND seq = 1", c.ID).Take(&first).Error; err != nil || !slices.Equal(ids, plainTurnLibraryIDs(first)) {
		return
	}
	selectors := make([]any, 0, len(latest))
	for _, id := range latest {
		if authorizeKnowledgeBaseID(ctx, db, c.CreateUserID, id) != nil {
			return
		}
		selectors = append(selectors, map[string]any{"id": id})
	}
	sc["dataset_list"] = selectors
}

func plainTurnLibraryIDs(h orm.ChatHistory) []string {
	var ext struct {
		Snapshot conversationConfigSnapshot `json:"conversation_config_snapshot"`
		Input    []struct {
			Type string `json:"input_type"`
		} `json:"input"`
		Mentions        []json.RawMessage `json:"mentions"`
		DocumentContext json.RawMessage   `json:"document_context"`
		SyntheticSource string            `json:"synthetic_source"`
	}
	if h.RunStatus != "completed" || json.Unmarshal(h.Ext, &ext) != nil || len(ext.Input) != 1 || ext.Input[0].Type != "text" || len(ext.Mentions) > 0 || len(ext.DocumentContext) > 0 || ext.SyntheticSource != "" {
		return nil
	}
	s := ext.Snapshot
	if s.Version != 1 || s.Completeness != "complete" || len(s.Filters) != 1 || (s.EnableWorkflow != nil && *s.EnableWorkflow) {
		return nil
	}
	return stringSliceFromAny(s.Filters["kb_id"])
}
