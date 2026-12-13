package chat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"gorm.io/gorm"

	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/doc"
)

const topicExplainerProfile = "topic_explainer"

func normalizeAgentProfile(profile string) string {
	if profile == "knowledge_explainer" {
		return topicExplainerProfile
	}
	return profile
}

func conversationAgentProfile(c orm.Conversation) string {
	var ext struct {
		Profile string `json:"agent_profile"`
	}
	if json.Unmarshal(c.Ext, &ext) == nil && normalizeAgentProfile(ext.Profile) == topicExplainerProfile {
		return topicExplainerProfile
	}
	return ""
}

func resolveAgentProfile(raw map[string]any, existing *orm.Conversation) (string, *common.AppError) {
	value, present := raw["agent_profile"]
	requested, ok := value.(string)
	requested = normalizeAgentProfile(requested)
	if present && (!ok || (requested != "" && requested != topicExplainerProfile)) {
		return "", common.ResolveAppError("unsupported agent_profile", http.StatusBadRequest)
	}
	if existing == nil {
		return requested, nil
	}
	saved := conversationAgentProfile(*existing)
	if present && requested != saved {
		return "", common.ResolveAppError("cannot change a conversation's agent_profile", http.StatusConflict)
	}
	return saved, nil
}

func explainerSupportsMention(mention chatMention) bool {
	return mention.Type == "knowledge_base" || mention.Type == "conversation"
}

func applyTopicExplainerPolicy(body map[string]any) {
	agentConfig, _ := body["agentic_config"].(map[string]any)
	if agentConfig == nil {
		agentConfig = map[string]any{}
		body["agentic_config"] = agentConfig
	}
	agentConfig["enable_workflow"] = false
	agentConfig["enable_subagent"] = false
	body["enable_workflow"] = false
	body["enable_subagent"] = false
	body["enable_tool_retrieval"] = false
	body["use_memory"] = false
	for _, key := range []string{
		"workflow_context", "workflow_catalog", "workflow_clarification", "has_subagents",
		"available_skills", "searchable_skills", "excluded_skills", "loaded_skills",
		"mcp_config", "mcp_capabilities", "system_mcp_config", "tool_config", "environment_context", "user_env_vars",
	} {
		delete(body, key)
	}
}

func validateTopicExplainerFiles(ctx context.Context, db *gorm.DB, r *http.Request, userID string, body map[string]any) *common.AppError {
	files, _ := body["files"].(map[string][]string)
	var refs []doc.ChatSourceAttachmentReference
	seen := make(map[string]bool)
	for _, paths := range files {
		for _, path := range paths {
			if !seen[path] {
				seen[path] = true
				refs = append(refs, doc.ChatSourceAttachmentReference{Path: path})
			}
		}
	}
	_, err := doc.ValidateChatSourceAttachments(ctx, db, sidechatDatasetCaller(r, userID), refs)
	switch {
	case errors.Is(err, doc.ErrChatSourceAttachmentForbidden), errors.Is(err, doc.ErrChatSourceAttachmentUnavailable):
		return common.ResolveAppError("topic explanation attachment is unavailable or access is denied", http.StatusForbidden)
	case err != nil:
		return common.ResolveAppError("validate topic explanation attachments failed", http.StatusInternalServerError)
	default:
		return nil
	}
}
