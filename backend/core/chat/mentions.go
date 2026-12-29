package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"gorm.io/gorm"

	"lazymind/core/acl"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/evolution"
	"lazymind/core/settings"
	skillruntimeidentity "lazymind/core/skillv2/runtimeidentity"
	"lazymind/core/systemdeps"
	"lazymind/core/workflow"
)

type chatMention struct {
	MentionID   string `json:"mention_id"`
	Type        string `json:"type"`
	ResourceID  string `json:"resource_id"`
	DisplayName string `json:"display_name"`
	Start       *int   `json:"start,omitempty"`
	End         *int   `json:"end,omitempty"`
}

type resolvedChatMentions struct {
	WorkflowRefs         []string
	SkillNames           []string
	KnowledgeBaseIDs     []string
	ToolNames            []string
	ExcludedToolNames    []string
	ExcludedWorkflowRefs []string
	ConversationContext  string
	ResourceMentions     []map[string]string
}

var mentionDenyWords = []string{
	"不要使用", "不要调用", "不要启用", "不要用", "不要", "别用", "别使用", "别调用",
	"不想使用", "不想调用", "不想用", "不使用", "不用", "无需", "不能调用", "不能启用",
	"不能用", "不能使用", "禁止使用", "禁止调用", "避免使用", "排除", "忽略", "跳过",
	"do not use", "don't use", "dont use", "never use", "without", "exclude", "ignore", "avoid",
	"取消使用", "取消调用", "取消", "停止使用", "停止调用", "停用", "禁用", "disable", "cancel", "stop using",
}

var mentionAllowWords = []string{
	"可以使用", "可以用", "可使用", "可用", "请使用", "请用", "优先使用", "允许使用",
	"使用", "调用", "启用", "can use", "may use", "please use", "use", "enable",
}

// mentionIsDenied only examines the local clause immediately before this mention.
// Comparing the nearest positive and negative cue prevents a denial for @x from
// leaking into a later "可以用 @y" clause.
func mentionIsDenied(query string, mention chatMention) bool {
	queryRunes := []rune(query)
	position := -1
	if mention.Start != nil && *mention.Start >= 0 && *mention.Start <= len(queryRunes) {
		position = *mention.Start
	}
	if position < 0 && strings.TrimSpace(mention.DisplayName) != "" {
		position = strings.Index(strings.ToLower(query), strings.ToLower(mention.DisplayName))
		if position >= 0 {
			position = len([]rune(query[:position]))
		}
	}
	if position < 0 {
		return false
	}
	start := position - 40
	if start < 0 {
		start = 0
	}
	prefix := strings.ToLower(string(queryRunes[start:position]))
	for _, separator := range []string{"，", ",", "。", "；", ";", "！", "!", "？", "?", "\n", "但是", "不过", "然而", "但"} {
		if index := strings.LastIndex(prefix, separator); index >= 0 {
			prefix = prefix[index+len(separator):]
		}
	}
	lastDeny, lastAllow := -1, -1
	for _, word := range mentionDenyWords {
		if index := strings.LastIndex(prefix, word); index >= 0 && index+len(word) > lastDeny {
			lastDeny = index + len(word)
		}
	}
	for _, word := range mentionAllowWords {
		if index := strings.LastIndex(prefix, word); index >= 0 && index+len(word) > lastAllow {
			lastAllow = index + len(word)
		}
	}
	return lastDeny >= 0 && lastDeny >= lastAllow
}

func parseChatMentions(raw map[string]any, query ...string) ([]chatMention, error) {
	value, ok := raw["mentions"]
	if !ok || value == nil {
		return nil, nil
	}
	b, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("invalid mentions")
	}
	var mentions []chatMention
	if err := json.Unmarshal(b, &mentions); err != nil {
		return nil, fmt.Errorf("invalid mentions")
	}
	seen := map[string]struct{}{}
	out := make([]chatMention, 0, len(mentions))
	for _, mention := range mentions {
		if len(query) > 0 {
			for _, offset := range []**int{&mention.Start, &mention.End} {
				if *offset == nil {
					continue
				}
				position, ok := browserOffsetToRuneIndex(query[0], **offset)
				if !ok {
					return nil, fmt.Errorf("invalid mention text offset")
				}
				*offset = &position
			}
		}
		mention.Type = strings.TrimSpace(mention.Type)
		mention.ResourceID = strings.TrimSpace(mention.ResourceID)
		if mention.ResourceID == "" {
			return nil, fmt.Errorf("mention resource_id required")
		}
		key := mention.Type + "\x00" + mention.ResourceID
		if _, exists := seen[key]; exists && mention.Type != "skill" {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, mention)
	}
	return out, nil
}

func applyChatMentions(ctx context.Context, db *gorm.DB, raw map[string]any, userID, convID, sessionID, query string, resources *evolution.ChatResourceContext, persistSkillSelection ...bool) (string, resolvedChatMentions, error) {
	mentions, err := parseChatMentions(raw, query)
	if err != nil {
		return query, resolvedChatMentions{}, err
	}
	controls, err := settings.LoadFeatureControls(ctx, db, userID)
	if err != nil {
		return query, resolvedChatMentions{}, err
	}
	resolved := resolvedChatMentions{}
	var datasetIDs, conversationIDs []string
	for _, mention := range mentions {
		if raw["agent_profile"] == topicExplainerProfile && !explainerSupportsMention(mention) {
			continue
		}
		denied := (mention.Type == "tool" || mention.Type == "workflow") && mentionIsDenied(query, mention)
		switch mention.Type {
		case "document_directory":
			// Old turns may still contain directory references when regenerated.
			// Keep their history readable without binding directory Q&A again.
			continue
		case "knowledge_base":
			if !systemdeps.PythonComponentActive("rag") {
				continue
			}
			if !acl.Can(userID, acl.ResourceTypeDB, mention.ResourceID, acl.PermRead) {
				return query, resolved, fmt.Errorf("knowledge base mention is not readable: %s", mention.ResourceID)
			}
			var count int64
			if err := db.WithContext(ctx).Model(&orm.Dataset{}).Where("id = ? AND deleted_at IS NULL", mention.ResourceID).Count(&count).Error; err != nil || count == 0 {
				return query, resolved, fmt.Errorf("knowledge base mention not found: %s", mention.ResourceID)
			}
			datasetIDs = append(datasetIDs, mention.ResourceID)
			resolved.KnowledgeBaseIDs = append(resolved.KnowledgeBaseIDs, mention.ResourceID)
			resolved.ResourceMentions = append(resolved.ResourceMentions, map[string]string{
				"resource_type": "knowledge_base", "resource_ref": mention.ResourceID,
				"display_name": mention.DisplayName,
			})
		case "skill":
			if !controls.SkillsEnabled {
				return query, resolved, errors.New("skills and plugins are paused in settings")
			}
			var skill orm.SkillV2Skill
			if err := db.WithContext(ctx).Where("id = ? AND owner_user_id = ? AND deleted_at IS NULL", mention.ResourceID, userID).Take(&skill).Error; err != nil || skill.HeadRevisionID == nil {
				return query, resolved, fmt.Errorf("skill mention is not accessible or unpublished: %s", mention.ResourceID)
			}
			resolved.SkillNames = append(
				resolved.SkillNames,
				fmt.Sprintf("%s/%s", strings.TrimSpace(skill.Category), strings.TrimSpace(skill.SkillName)),
			)
			resolved.ResourceMentions = append(resolved.ResourceMentions, map[string]string{
				"resource_type": "skill",
				"resource_ref":  resolved.SkillNames[len(resolved.SkillNames)-1],
				"display_name":  mention.DisplayName,
			})
		case "tool":
			tools, toolErr := fetchChatTools(ctx, db, userID, "")
			if toolErr != nil {
				return query, resolved, fmt.Errorf("validate tool mention: %w", toolErr)
			}
			if _, ok := findToolGroup(tools.ToolGroups, mention.ResourceID); !ok {
				return query, resolved, fmt.Errorf("tool mention is not accessible: %s", mention.ResourceID)
			}
			if denied {
				resolved.ExcludedToolNames = append(resolved.ExcludedToolNames, mention.ResourceID)
			} else {
				resolved.ToolNames = append(resolved.ToolNames, mention.ResourceID)
			}
		case "workflow":
			if !controls.WorkflowsEnabled && !denied {
				return query, resolved, errors.New("workflows are paused in settings")
			}
			if strings.HasPrefix(mention.ResourceID, "builtin:") {
				var count int64
				if err := db.WithContext(ctx).Model(&orm.WorkflowResource{}).Where("plugin_ref = ? AND source_type = 'builtin' AND owner_user_id = '' AND status = 'active'", mention.ResourceID).Count(&count).Error; err != nil || count == 0 { // workflow-naming: persistence
					return query, resolved, fmt.Errorf("workflow mention is not accessible: %s", mention.ResourceID)
				}
				if denied {
					resolved.ExcludedWorkflowRefs = append(resolved.ExcludedWorkflowRefs, mention.ResourceID)
					continue
				}
				resolved.WorkflowRefs = append(resolved.WorkflowRefs, mention.ResourceID)
				resolved.ResourceMentions = append(resolved.ResourceMentions, map[string]string{
					"resource_type": "workflow", "resource_ref": mention.ResourceID,
					"display_name": mention.DisplayName,
				})
				continue
			}
			var count int64
			if err := db.WithContext(ctx).Model(&orm.WorkflowResource{}).
				Where("plugin_ref = ? AND status = 'active' AND (owner_user_id = ? OR owner_user_id = '')", mention.ResourceID, userID).Count(&count).Error; err != nil || count == 0 { // workflow-naming: persistence
				return query, resolved, fmt.Errorf("workflow mention is not accessible: %s", mention.ResourceID)
			}
			if denied {
				resolved.ExcludedWorkflowRefs = append(resolved.ExcludedWorkflowRefs, mention.ResourceID)
				continue
			}
			resolved.WorkflowRefs = append(resolved.WorkflowRefs, mention.ResourceID)
			resolved.ResourceMentions = append(resolved.ResourceMentions, map[string]string{
				"resource_type": "workflow", "resource_ref": mention.ResourceID,
				"display_name": mention.DisplayName,
			})
		case "conversation":
			conversationIDs = append(conversationIDs, mention.ResourceID)
		default:
			return query, resolved, fmt.Errorf("unsupported mention type: %s", mention.Type)
		}
	}

	persist := len(persistSkillSelection) == 0 || persistSkillSelection[0]
	selectedSkills, err := applyConversationSkillPolicy(ctx, db, userID, convID, sessionID, query, mentions, resources, controls.SkillsEnabled, persist)
	if err != nil {
		return query, resolved, err
	}
	if resources != nil {
		resolved.SkillNames = selectedSkills
	}
	if len(datasetIDs) > 0 {
		mergeMentionedDatasets(raw, datasetIDs)
	}
	if len(conversationIDs) > 3 {
		return query, resolved, fmt.Errorf("at most 3 conversation mentions are allowed")
	}
	if len(conversationIDs) > 0 {
		contextText, err := mentionedConversationContext(ctx, db, userID, convID, conversationIDs)
		if err != nil {
			return query, resolved, err
		}
		resolved.ConversationContext = contextText
	}
	return query, resolved, nil
}

func applyExplicitResourceBindings(body map[string]any, mentions resolvedChatMentions) {
	if len(mentions.SkillNames) == 0 && len(mentions.KnowledgeBaseIDs) == 0 && len(mentions.WorkflowRefs) == 0 {
		return
	}
	body["explicit_resource_bindings"] = map[string]any{
		"skill_names":        mentions.SkillNames,
		"knowledge_base_ids": mentions.KnowledgeBaseIDs,
		"workflow_refs":      mentions.WorkflowRefs,
		"mentions":           mentions.ResourceMentions,
	}
}

// restoreWorkflowClarificationKnowledgeBaseMentions carries explicit knowledge
// bases across the startup AskCard boundary. The matching pending ask and
// workflow mention must originate from the same history entry, which prevents
// ordinary follow-up turns from inheriting historical resources.
func restoreWorkflowClarificationKnowledgeBaseMentions(raw map[string]any, histories []orm.ChatHistory) {
	submission := askAnswersStructuredFromRaw(raw)
	matched := submittedAskHistoryIndex(histories, submission)
	if matched < 0 {
		return
	}

	ext := map[string]any{}
	if json.Unmarshal(histories[matched].Ext, &ext) != nil {
		return
	}
	historical, err := parseChatMentions(ext)
	if err != nil {
		return
	}
	hasWorkflow := false
	for _, mention := range historical {
		if mention.Type == "workflow" {
			hasWorkflow = true
			break
		}
	}
	if !hasWorkflow {
		return
	}

	current, err := parseChatMentions(raw)
	if err != nil {
		return
	}
	for _, mention := range current {
		if mention.Type == "knowledge_base" {
			// A knowledge base explicitly supplied with the submission overrides
			// the startup selection instead of broadening it.
			return
		}
	}
	for _, mention := range historical {
		if mention.Type != "knowledge_base" {
			continue
		}
		// Text offsets are scoped to the original prompt and are invalid for the
		// clarification submission's query.
		mention.Start = nil
		mention.End = nil
		current = append(current, mention)
	}
	if len(current) > 0 {
		raw["mentions"] = current
	}
}

func resolveExplicitSkillBindings(raw map[string]any, availableSkills []string, skillAliases map[string][]string) ([]string, error) {
	bindings, ok := raw["explicit_resource_bindings"].(map[string]any)
	if !ok {
		return nil, nil
	}
	selected := stringSlice(bindings["skill_names"])
	if len(selected) == 0 {
		return nil, nil
	}

	exact := make(map[string]struct{}, len(availableSkills))
	byFullName := make(map[string][]string, len(availableSkills))
	byBareName := make(map[string][]string, len(availableSkills))
	for _, candidate := range uniqueStrings(availableSkills) {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		exact[candidate] = struct{}{}
		if normalized := skillruntimeidentity.NormalizeBindingName(candidate); normalized != "" {
			byFullName[normalized] = append(byFullName[normalized], candidate)
		}
		bareName := candidate
		if index := strings.LastIndex(candidate, "/"); index >= 0 {
			bareName = candidate[index+1:]
		}
		if normalized := skillruntimeidentity.NormalizeBindingName(bareName); normalized != "" {
			byBareName[normalized] = append(byBareName[normalized], candidate)
		}
		for _, alias := range skillAliases[candidate] {
			alias = strings.TrimSpace(alias)
			normalized := skillruntimeidentity.NormalizeBindingName(alias)
			if normalized == "" {
				continue
			}
			if strings.Contains(alias, "/") {
				byFullName[normalized] = append(byFullName[normalized], candidate)
			} else {
				byBareName[normalized] = append(byBareName[normalized], candidate)
			}
		}
	}

	resolved := make([]string, 0, len(selected))
	for _, requested := range selected {
		requested = strings.TrimSpace(requested)
		if _, ok := exact[requested]; ok {
			resolved = append(resolved, requested)
			continue
		}
		normalized := skillruntimeidentity.NormalizeBindingName(requested)
		var matches []string
		if strings.Contains(requested, "/") {
			matches = uniqueStrings(byFullName[normalized])
		} else {
			matches = uniqueStrings(byBareName[normalized])
		}
		switch len(matches) {
		case 0:
			return nil, common.ResolveAppError("skill binding not found", http.StatusBadRequest).WithDetail(map[string]any{
				"reason":         "skill_binding_not_found",
				"requested_name": requested,
			})
		case 1:
			resolved = append(resolved, matches[0])
		default:
			sort.Strings(matches)
			return nil, common.ResolveAppError("skill binding is ambiguous", http.StatusBadRequest).WithDetail(map[string]any{
				"reason":         "skill_binding_ambiguous",
				"requested_name": requested,
				"candidates":     matches,
			})
		}
	}
	return uniqueStrings(resolved), nil
}

func mergeMentionedDatasets(raw map[string]any, ids []string) {
	conversation, _ := raw["conversation"].(map[string]any)
	if conversation == nil {
		conversation = map[string]any{}
		raw["conversation"] = conversation
	}
	search, _ := conversation["search_config"].(map[string]any)
	if search == nil {
		search = map[string]any{}
		conversation["search_config"] = search
	}
	list, _ := search["dataset_list"].([]any)
	seen := map[string]bool{}
	for _, item := range list {
		if value, ok := item.(map[string]any); ok {
			seen[strings.TrimSpace(fmt.Sprint(value["id"]))] = true
		}
	}
	for _, id := range ids {
		if !seen[id] {
			list = append(list, map[string]any{"id": id})
		}
	}
	search["dataset_list"] = list
}

const recentMentionTurnLimit = 6
const recentMentionResourceLimit = 10

const conversationWorkflowBindingKey = "workflow_binding"

var errConversationWorkflowsDisabled = errors.New("workflow is paused: enable workflows in conversation settings before selecting")

func workflowSessionTerminal(session *orm.WorkflowSession) bool {
	return session == nil || session.Dismissed || session.Status == workflow.SessionStatusCompleted ||
		session.Status == workflow.SessionStatusFailed
}

var errPrivateWorkflow = errors.New("workflow mention is not accessible")

// Resolve the catalog policy through the immutable baseline, even after the
// conversation has adopted a different private revision.
func workflowBaseline(db *gorm.DB, sessionID string) (orm.WorkflowResource, error) {
	var base orm.WorkflowResource
	ids := db.Model(&orm.WorkflowConversationVersion{}).Select("base_resource_id").Where("session_id=? AND ordinal=0", sessionID)
	err := db.Where("id IN (?)", ids).Take(&base).Error
	return base, err
}

func ownsGeneratedWorkflowVersion(db *gorm.DB, userID string, session *orm.WorkflowSession, base orm.WorkflowResource) (bool, error) {
	if userID == "" || session.CreateUserID != userID || base.OwnerUserID != userID || base.SourceType != "generated" ||
		base.Status != "conversation" || base.SourceDraftID != session.ID || base.WorkflowID != session.WorkflowID ||
		session.WorkflowRef != "conversation:"+session.ID || base.WorkflowRef != session.WorkflowRef {
		return false, nil
	}
	var count int64
	err := db.Table("workflow_conversation_versions v").
		Joins("JOIN conversations c ON c.id=? AND c.create_user_id=? AND c.deleted_at IS NULL AND c.enable_plugin IS NOT FALSE", session.ConversationID, userID).
		Joins("JOIN plugin_revisions r ON r.plugin_resource_id=v.base_resource_id AND r.id=v.revision_id AND r.conversation_session_id=v.session_id").
		Joins("LEFT JOIN user_plugin_settings u ON u.plugin_ref=? AND u.user_id=?", base.WorkflowRef, userID).
		Where("v.id=? AND v.session_id=? AND v.base_resource_id=? AND v.revision_id=?", session.AdaptiveVersionID, session.ID, base.ID, session.WorkflowRevisionID).
		Where("u.user_id IS NULL OR (u.enabled=true AND u.call_mode<>?)", workflow.WorkflowCallModeDisabled).
		Count(&count).Error
	return count == 1, err
}

func resolveConversationWorkflowBinding(
	ctx context.Context,
	db *gorm.DB,
	userID, conversationID string,
	currentRefs, excludedRefs []string,
	enabled, persist bool,
) ([]string, error) {
	if !enabled && len(currentRefs) > 0 {
		return nil, errConversationWorkflowsDisabled
	}
	if conversationID == "" {
		return currentRefs, nil
	}
	// Only persist explicit selections after the conversation has enabled workflows.
	if len(currentRefs) > 0 {
		if persist {
			return currentRefs, writeConversationWorkflowBinding(
				ctx, db, conversationID, currentRefs[0],
			)
		}
		return currentRefs, nil
	}
	boundRef, err := readConversationWorkflowBinding(ctx, db, conversationID)
	if err != nil {
		return nil, err
	}
	for _, ref := range excludedRefs {
		if ref == boundRef {
			if persist {
				return nil, writeConversationWorkflowBinding(ctx, db, conversationID, "")
			}
			return nil, nil
		}
	}
	if !enabled {
		return nil, nil
	}

	var latest orm.WorkflowSession
	err = db.WithContext(ctx).Where("conversation_id = ?", conversationID).
		Order("created_at DESC").First(&latest).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if err == nil {
		if workflowSessionTerminal(&latest) {
			if persist && boundRef != "" {
				return nil, writeConversationWorkflowBinding(ctx, db, conversationID, "")
			}
			return nil, nil
		}
		if latest.WorkflowRef != "" {
			previous := boundRef
			boundRef = latest.WorkflowRef
			if boundRef == "conversation:"+latest.ID {
				base, err := workflowBaseline(db.WithContext(ctx), latest.ID)
				if err != nil {
					return nil, err
				}
				if base.WorkflowRef == latest.WorkflowRef {
					if latest.CreateUserID != userID || base.OwnerUserID != userID {
						return nil, errPrivateWorkflow
					}
					// The session supplies its pinned revision. Remove stale private
					// selections left behind by older versions on submission only.
					if persist && previous == latest.WorkflowRef {
						return nil, writeConversationWorkflowBinding(ctx, db, conversationID, "")
					}
					return nil, nil
				}
				boundRef = base.WorkflowRef
			}
			if persist {
				if err := writeConversationWorkflowBinding(ctx, db, conversationID, boundRef); err != nil {
					return nil, err
				}
			}
		}
	}
	if boundRef == "" {
		return nil, nil
	}
	return []string{boundRef}, nil
}

func readConversationWorkflowBinding(ctx context.Context, db *gorm.DB, conversationID string) (string, error) {
	var conversation orm.Conversation
	if err := db.WithContext(ctx).Select("ext").Where("id = ?", conversationID).First(&conversation).Error; err != nil {
		return "", err
	}
	var ext map[string]any
	if len(conversation.Ext) > 0 {
		if err := json.Unmarshal(conversation.Ext, &ext); err != nil {
			return "", fmt.Errorf("decode conversation ext: %w", err)
		}
	}
	binding, _ := ext[conversationWorkflowBindingKey].(map[string]any)
	if binding == nil {
		return "", nil
	}
	workflowRef, _ := binding["workflow_ref"].(string)
	return strings.TrimSpace(workflowRef), nil
}

func writeConversationWorkflowBinding(ctx context.Context, db *gorm.DB, conversationID, workflowRef string) error {
	var conversation orm.Conversation
	if err := db.WithContext(ctx).Select("ext").Where("id = ?", conversationID).First(&conversation).Error; err != nil {
		return err
	}
	ext := map[string]any{}
	if len(conversation.Ext) > 0 {
		if err := json.Unmarshal(conversation.Ext, &ext); err != nil {
			return fmt.Errorf("decode conversation ext: %w", err)
		}
	}
	if workflowRef == "" {
		delete(ext, conversationWorkflowBindingKey)
	} else {
		ext[conversationWorkflowBindingKey] = map[string]any{"workflow_ref": workflowRef}
	}
	payload, err := json.Marshal(ext)
	if err != nil {
		return err
	}
	return db.WithContext(ctx).Model(&orm.Conversation{}).Where("id = ?", conversationID).
		Update("ext", payload).Error
}

// buildMentionResourceContext gives the model an unambiguous display-name to
// resource-id mapping without persisting that internal context in chat history.
// Recent mentions are informational only: they never alter filters or enabled tools.
func buildMentionResourceContext(ctx context.Context, db *gorm.DB, userID string, histories []orm.ChatHistory, raw map[string]any) string {
	current, _ := parseChatMentions(raw)
	recent := recentHistoryMentions(histories, recentMentionTurnLimit)
	if raw["agent_profile"] == topicExplainerProfile {
		current = slices.DeleteFunc(current, func(m chatMention) bool { return !explainerSupportsMention(m) })
		recent = slices.DeleteFunc(recent, func(m chatMention) bool { return !explainerSupportsMention(m) })
	}
	if len(current) == 0 && len(recent) == 0 {
		return ""
	}

	toolIDs := map[string]bool{}
	needsTools := false
	for _, mention := range append(append([]chatMention{}, current...), recent...) {
		if mention.Type == "tool" {
			needsTools = true
			break
		}
	}
	if needsTools {
		if tools, err := fetchChatTools(ctx, db, userID, ""); err == nil {
			for _, group := range tools.ToolGroups {
				toolIDs[strings.TrimSpace(fmt.Sprint(group["name"]))] = true
			}
		}
	}
	isReadable := func(mention chatMention) bool {
		switch mention.Type {
		case "knowledge_base":
			if !systemdeps.PythonComponentActive("rag") {
				return false
			}
			if !acl.Can(userID, acl.ResourceTypeDB, mention.ResourceID, acl.PermRead) {
				return false
			}
			var count int64
			return db.WithContext(ctx).Model(&orm.Dataset{}).Where("id = ? AND deleted_at IS NULL", mention.ResourceID).Count(&count).Error == nil && count > 0
		case "skill":
			var count int64
			return db.WithContext(ctx).Model(&orm.SkillV2Skill{}).Where("id = ? AND owner_user_id = ? AND deleted_at IS NULL", mention.ResourceID, userID).Count(&count).Error == nil && count > 0
		case "workflow":
			if strings.HasPrefix(mention.ResourceID, "builtin:") {
				var count int64
				return db.WithContext(ctx).Model(&orm.WorkflowResource{}).Where("plugin_ref = ? AND source_type = 'builtin' AND owner_user_id = '' AND status = 'active'", mention.ResourceID).Count(&count).Error == nil && count > 0 // workflow-naming: persistence
			}
			var count int64
			return db.WithContext(ctx).Model(&orm.WorkflowResource{}).Where("plugin_ref = ? AND status = 'active' AND (owner_user_id = ? OR owner_user_id = '')", mention.ResourceID, userID).Count(&count).Error == nil && count > 0 // workflow-naming: persistence
		case "tool":
			return toolIDs[mention.ResourceID]
		case "conversation":
			var count int64
			return db.WithContext(ctx).Model(&orm.Conversation{}).Where("id = ? AND create_user_id = ? AND deleted_at IS NULL", mention.ResourceID, userID).Count(&count).Error == nil && count > 0
		default:
			return false
		}
	}

	seen := map[string]bool{}
	filter := func(items []chatMention, limit int) []chatMention {
		out := make([]chatMention, 0, len(items))
		for _, mention := range items {
			key := mention.Type + "\x00" + mention.ResourceID
			if seen[key] || !isReadable(mention) {
				continue
			}
			seen[key] = true
			out = append(out, mention)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
		return out
	}
	current = filter(current, 0)
	recent = filter(recent, recentMentionResourceLimit)
	if len(current) == 0 && len(recent) == 0 {
		return ""
	}

	var lines []string
	lines = append(lines, "<mentioned_resources>", "The following resources were explicitly referenced by the user. Use resource IDs for calls.")
	if len(current) > 0 {
		lines = append(lines, "Current-turn references (authorized for this turn):")
		for _, mention := range current {
			if mention.Type == "workflow" {
				lines = append(lines, fmt.Sprintf("- type=workflow, name=%q, id=%q, semantics=executable_procedure_selected_for_this_turn; invoke its bound trigger, do not search for it as content", mention.DisplayName, mention.ResourceID))
			} else {
				lines = append(lines, fmt.Sprintf("- type=%s, name=%q, id=%q", mention.Type, mention.DisplayName, mention.ResourceID))
			}
		}
	}
	if len(recent) > 0 {
		lines = append(lines, "Recent references (context only; do not use them to expand filters, permissions, or enabled tools):")
		for _, mention := range recent {
			lines = append(lines, fmt.Sprintf("- type=%s, name=%q, id=%q", mention.Type, mention.DisplayName, mention.ResourceID))
		}
	}
	lines = append(lines, "</mentioned_resources>")
	return strings.Join(lines, "\n")
}

func recentHistoryMentions(histories []orm.ChatHistory, turnLimit int) []chatMention {
	if turnLimit <= 0 || len(histories) == 0 {
		return nil
	}
	start := len(histories) - turnLimit
	if start < 0 {
		start = 0
	}
	var out []chatMention
	for i := len(histories) - 1; i >= start; i-- {
		if len(histories[i].Ext) == 0 {
			continue
		}
		var ext struct {
			Mentions []chatMention `json:"mentions"`
		}
		if json.Unmarshal(histories[i].Ext, &ext) == nil {
			out = append(out, ext.Mentions...)
		}
	}
	return out
}

func mentionedConversationContext(ctx context.Context, db *gorm.DB, userID, currentID string, ids []string) (string, error) {
	var chunks []string
	for _, id := range ids {
		var conversation orm.Conversation
		if err := db.WithContext(ctx).Where("id = ? AND create_user_id = ? AND deleted_at IS NULL", id, userID).Take(&conversation).Error; err != nil {
			return "", fmt.Errorf("conversation mention is not readable: %s", id)
		}
		if id == currentID {
			return "", fmt.Errorf("cannot mention the current conversation")
		}
		var histories []orm.ChatHistory
		if err := db.WithContext(ctx).Where("conversation_id = ?", id).Order("seq DESC").Limit(6).Find(&histories).Error; err != nil {
			return "", err
		}
		for left, right := 0, len(histories)-1; left < right; left, right = left+1, right-1 {
			histories[left], histories[right] = histories[right], histories[left]
		}
		var lines []string
		for _, history := range histories {
			lines = append(lines, "User: "+history.Content, "Assistant: "+history.Result)
		}
		chunks = append(chunks, "Conversation "+conversation.DisplayName+":\n"+strings.Join(lines, "\n"))
	}
	return strings.Join(chunks, "\n\n"), nil
}

func applyMentionedTools(disabled []string, enabled []string) []string {
	allow := map[string]bool{}
	for _, name := range enabled {
		allow[name] = true
	}
	out := disabled[:0]
	for _, name := range disabled {
		if !allow[name] {
			out = append(out, name)
		}
	}
	return out
}

func mergeMentionedWorkflows(ctx context.Context, db *gorm.DB, userID string, refs []string, catalog []map[string]any) ([]map[string]any, []string, error) {
	if len(refs) == 0 {
		return catalog, nil, nil
	}
	byRef := map[string]map[string]any{}
	for _, item := range catalog {
		byRef[fmt.Sprint(item["workflow_ref"])] = item
	}
	selected := make([]map[string]any, 0, len(refs))
	var forcedBuiltins []string
	for _, ref := range refs {
		callMode, err := workflow.UserWorkflowCallMode(db, userID, ref)
		if err != nil {
			return nil, nil, fmt.Errorf("load workflow call mode: %w", err)
		}
		if callMode == workflow.WorkflowCallModeDisabled {
			return nil, nil, fmt.Errorf("workflow is paused: %s", ref)
		}
		if strings.HasPrefix(ref, "builtin:") {
			forcedBuiltins = append(forcedBuiltins, strings.TrimPrefix(ref, "builtin:"))
		}
		if item, ok := byRef[ref]; ok {
			selected = append(selected, item)
			continue
		}
		var row struct {
			orm.WorkflowResource
			TreeHash string `gorm:"column:tree_hash"`
		}
		if err := db.WithContext(ctx).Table("plugins p").Select("p.*, pr.tree_hash").
			Joins("JOIN plugin_revisions pr ON pr.id=p.head_revision_id").
			Where("p.plugin_ref=? AND p.status='active' AND (p.owner_user_id=? OR p.owner_user_id='')", ref, userID).Take(&row).Error; err != nil { // workflow-naming: persistence
			return nil, nil, fmt.Errorf("workflow mention is not accessible: %s", ref)
		}
		item := map[string]any{"workflow_ref": row.WorkflowRef, "workflow_id": row.WorkflowID, "name": row.Name, "description": row.Description, "when_to_use": row.WhenToUse, "source_type": row.SourceType, "remote_root": "remote://" + row.RelativeRoot, "revision_id": row.HeadRevisionID, "revision_no": row.Version, "tree_hash": row.TreeHash}
		if policy, ok := workflow.RuntimePolicyForRevision(ctx, db, userID, ref, row.HeadRevisionID); ok {
			item["runtime"] = policy
		}
		selected = append(selected, item)
	}
	return selected, forcedBuiltins, nil
}

// Execution and preview bind the same server-owned snapshot after all feature,
// mention and catalog decisions. Never re-use execution fields from the client.
func bindWorkflowSessionContext(ctx context.Context, db *gorm.DB, userID, conversationID, query string, raw, body map[string]any, mentions resolvedChatMentions, refs []string) (*orm.WorkflowSession, error) {
	wc, _ := body["workflow_context"].(map[string]any)
	if wc == nil {
		wc = map[string]any{}
		body["workflow_context"] = wc
	}
	for _, key := range []string{"session_id", "workflow_id", "current_step", "workflow_ref", "revision_id", "revision_no", "tree_hash", "remote_root", "runtime", "user_authorized_retry"} {
		delete(wc, key)
	}
	if body["enable_workflow"] != true || conversationID == "" || userID == "" {
		return nil, nil
	}
	session, err := workflow.GetLatestSession(ctx, db, conversationID)
	if err != nil || session == nil || session.CreateUserID != userID {
		return nil, nil
	}
	if !workflowSessionAvailableForRequest(session, raw) && !workflowExplicitTaskContinuation(session, raw, query, userID, refs) {
		return nil, nil
	}
	ref := session.WorkflowRef
	if slices.Contains(mentions.ExcludedWorkflowRefs, ref) {
		return nil, nil
	}
	if strings.HasPrefix(ref, "conversation:") {
		if ref != "conversation:"+session.ID {
			return nil, errPrivateWorkflow
		}
		base, err := workflowBaseline(db.WithContext(ctx), session.ID)
		if err != nil {
			return nil, err
		}
		if base.WorkflowRef == ref {
			if len(mentions.WorkflowRefs) > 0 {
				return nil, nil
			}
			owned, err := ownsGeneratedWorkflowVersion(db.WithContext(ctx), userID, session, base)
			if err != nil {
				return nil, err
			}
			if !owned {
				return nil, errPrivateWorkflow
			}
			ref = ""
		} else {
			ref = base.WorkflowRef
		}
	}
	if slices.Contains(mentions.ExcludedWorkflowRefs, ref) || len(mentions.WorkflowRefs) > 0 && !slices.Contains(mentions.WorkflowRefs, ref) {
		return nil, nil
	}
	if ref != "" {
		mode, err := workflow.UserWorkflowCallMode(db, userID, ref)
		if err != nil {
			return nil, err
		}
		if mode == workflow.WorkflowCallModeDisabled {
			return nil, nil
		}
	}
	wc["session_id"], wc["workflow_id"], wc["current_step"] = session.ID, session.WorkflowID, session.CurrentStepID
	wc["workflow_ref"], wc["revision_id"], wc["revision_no"] = session.WorkflowRef, session.WorkflowRevisionID, session.WorkflowRevisionNo
	wc["tree_hash"], wc["remote_root"] = session.WorkflowTreeHash, session.WorkflowRemoteRoot
	wc["workflow_mode"] = "dynamic"
	if session.WorkflowMode == "auto" {
		wc["workflow_mode"] = "auto"
	}
	refOrID := session.WorkflowRef
	if refOrID == "" {
		refOrID = session.WorkflowID
	}
	if policy, ok := workflow.RuntimePolicyForRevision(ctx, db, userID, refOrID, session.WorkflowRevisionID); ok {
		wc["runtime"] = policy
	}
	return session, nil
}

// applyWorkflowSelection is the single catalog/allowlist assembly path used by
// both real chat execution and context preview/export.
func applyWorkflowSelection(
	ctx context.Context,
	db *gorm.DB,
	userID string,
	reqBody map[string]any,
	mentionedRefs []string,
	excludedRefs []string,
) error {
	controls, err := settings.LoadFeatureControls(ctx, db, userID)
	if err != nil {
		return err
	}
	if !controls.WorkflowsEnabled {
		// A master pause must also block workflow bindings restored from an
		// existing conversation. Keep the binding itself untouched so enabling
		// the feature later restores the user's prior choice.
		reqBody["enable_workflow"] = false
		reqBody["workflow_catalog"] = []map[string]any{}
		reqBody["disabled_builtin_workflows"] = []string{}
		delete(reqBody, "allowed_workflow_refs")
		delete(reqBody, "workflow_activations")
		return nil
	}
	if len(mentionedRefs) > 1 {
		return fmt.Errorf("at most one workflow mention is allowed per turn")
	}
	if len(mentionedRefs) > 0 {
		if enabled, _ := reqBody["enable_workflow"].(bool); !enabled {
			return errConversationWorkflowsDisabled
		}
		reqBody["allowed_workflow_refs"] = mentionedRefs
	}
	delete(reqBody, "workflow_activations")
	if enabled, _ := reqBody["enable_workflow"].(bool); !enabled {
		reqBody["workflow_catalog"] = []map[string]any{}
		reqBody["disabled_builtin_workflows"] = []string{}
		return nil
	}
	catalog, err := workflow.EnabledCatalog(db, userID)
	if err != nil {
		return fmt.Errorf("load workflow catalog: %w", err)
	}
	excluded := map[string]bool{}
	for _, ref := range excludedRefs {
		excluded[ref] = true
	}
	filteredCatalog := catalog[:0]
	for _, item := range catalog {
		if !excluded[fmt.Sprint(item["workflow_ref"])] {
			filteredCatalog = append(filteredCatalog, item)
		}
	}
	catalog = filteredCatalog
	catalog, forcedBuiltins, err := mergeMentionedWorkflows(
		ctx, db, userID, mentionedRefs, catalog,
	)
	if err != nil {
		return err
	}
	if len(mentionedRefs) == 1 {
		var selected map[string]any
		for _, item := range catalog {
			if fmt.Sprint(item["workflow_ref"]) != mentionedRefs[0] {
				continue
			}
			selected = item
			break
		}
		if selected == nil && strings.HasPrefix(mentionedRefs[0], "builtin:") {
			selected = map[string]any{
				"workflow_ref": mentionedRefs[0],
				"workflow_id":  strings.TrimPrefix(mentionedRefs[0], "builtin:"),
			}
			if runtimePolicy, ok := workflow.RuntimePolicyForRevision(
				ctx, db, userID, mentionedRefs[0], "",
			); ok {
				selected["runtime"] = runtimePolicy
			}
			catalog = append(catalog, selected)
		}
		if activation := buildWorkflowActivation(selected, mentionedRefs[0]); activation != nil {
			reqBody["workflow_activations"] = []map[string]any{activation}
		}
	}
	disabledBuiltins, err := workflow.DisabledBuiltinWorkflowIDs(db, userID)
	if err != nil {
		return fmt.Errorf("load builtin workflow settings: %w", err)
	}
	for _, ref := range excludedRefs {
		if strings.HasPrefix(ref, "builtin:") {
			disabledBuiltins = append(disabledBuiltins, strings.TrimPrefix(ref, "builtin:"))
		}
	}
	if workflowContext, ok := reqBody["workflow_context"].(map[string]any); ok {
		if excluded[fmt.Sprint(workflowContext["workflow_ref"])] {
			reqBody["workflow_context"] = map[string]any{}
		}
	}
	reqBody["workflow_catalog"] = catalog
	reqBody["disabled_builtin_workflows"] = applyMentionedTools(
		disabledBuiltins, forcedBuiltins,
	)
	return nil
}

func buildWorkflowActivation(item map[string]any, workflowRef string) map[string]any {
	if item == nil {
		return nil
	}
	workflowID := optionalActivationString(item["workflow_id"])
	if workflowID == "" {
		return nil
	}
	stem := strings.Trim(strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' {
			return r
		}
		return '_'
	}, strings.ToLower(workflowID)), "_")
	if stem == "" {
		stem = "workflow"
	}
	stem = strings.TrimSuffix(stem, "_workflow")
	name := optionalActivationString(item["name"])
	if name == "" {
		name = workflowID
	}
	activation := map[string]any{
		"workflow_ref": workflowRef,
		"workflow_id":  workflowID,
		"revision_id":  optionalActivationString(item["revision_id"]),
		"tool_name":    "trigger_" + stem + "_workflow",
		"tool_description": strings.TrimSpace(fmt.Sprintf(
			"Start the exact executable Workflow %q explicitly selected by the user and return its Ready frontier. This is execution, not resource lookup. %s %s",
			name, optionalActivationString(item["description"]), optionalActivationString(item["when_to_use"]),
		)),
		"prompt": "The user explicitly selected an executable Workflow with @workflow. Apply its declared Runtime startup clarification policy first; ask only for missing declared fields. When no declared field is missing, call its bound trigger directly. Do not search for the Workflow as an artifact, do not merely explain it, and do not call list_workflows or select another Workflow.",
	}
	if runtimePolicy, ok := item["runtime"]; ok && runtimePolicy != nil {
		activation["runtime"] = runtimePolicy
	}
	return activation
}

func optionalActivationString(value any) string {
	if value == nil {
		return ""
	}
	text := strings.TrimSpace(fmt.Sprint(value))
	if text == "<nil>" {
		return ""
	}
	return text
}

// Browser editors count UTF-16 code units; policy comparisons use Go runes.
// Convert external offsets exactly once, before combining inferred mentions.
func browserOffsetToRuneIndex(query string, offset int) (int, bool) {
	units, index := 0, 0
	for _, r := range query {
		if units == offset {
			return index, true
		}
		if units > offset {
			return 0, false
		}
		units++
		if r > 0xFFFF {
			units++
		}
		index++
	}
	return index, units == offset
}
