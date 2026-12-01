package chat

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"lazymind/core/toolpolicy"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"lazymind/core/common"
	"lazymind/core/common/askuser"
	"lazymind/core/common/orm"
	"lazymind/core/evolution"
	"lazymind/core/localworkspace"
	"lazymind/core/log"
	"lazymind/core/resourceupdate"
	"lazymind/core/state"
	"lazymind/core/store"
	"lazymind/core/subagent"
	"lazymind/core/systemdeps"
	"lazymind/core/taskcenter"
	"lazymind/core/tasktiming"
	"lazymind/core/vocabulary"
	"lazymind/core/workflow"
)

const (
	maxConversationIDLength          = 36
	maxConversationDisplayNameLength = 255
	maxTopK                          = 10
	defaultTopK                      = 3
	routerTrafficAttemptsExtKey      = "router_traffic_attempts"
	failedRunAttemptsExtKey          = "failed_run_attempts"
)

var errConversationUnavailable = errors.New("conversation not found")

type routerTrafficAttempt struct {
	AlgorithmID string    `json:"algorithm_id"`
	FeedBack    int       `json:"feed_back"`
	Reason      string    `json:"reason,omitempty"`
	CreateTime  time.Time `json:"create_time"`
}

type failedRunAttempt struct {
	Result        string              `json:"result"`
	RunID         string              `json:"run_id"`
	RunStatus     string              `json:"run_status"`
	RunTerminal   RunTerminal         `json:"run_terminal"`
	ModelRoute    *chatModelRoute     `json:"model_route,omitempty"`
	ModelSwitches []ModelSwitchRecord `json:"model_switches,omitempty"`
	CreateTime    time.Time           `json:"create_time"`
}

func shouldEmitStreamFrame(delta string, sources []any) bool {
	return delta != "" || len(sources) > 0
}

func userIDFromChatRequestBody(reqBody map[string]any) string {
	userID, _ := reqBody["user_id"].(string)
	return strings.TrimSpace(userID)
}

func llmConfigFromBody(reqBody map[string]any) map[string]any {
	if cfg, ok := reqBody["llm_config"].(map[string]any); ok && len(cfg) > 0 {
		return cfg
	}
	return nil
}

func toolConfigFromBody(reqBody map[string]any) map[string]any {
	if cfg, ok := reqBody["tool_config"].(map[string]any); ok && len(cfg) > 0 {
		return cfg
	}
	return nil
}

func marshalRetrievalResult(sources []any) json.RawMessage {
	payload, err := json.Marshal(map[string]any{"sources": sources})
	if err != nil {
		return nil
	}
	return payload
}

func retrievalSources(raw json.RawMessage) []any {
	if len(raw) == 0 {
		return nil
	}
	var result struct {
		Sources json.RawMessage `json:"sources"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil
	}
	if len(result.Sources) == 0 || string(result.Sources) == "null" {
		return nil
	}

	var sources []any
	if err := json.Unmarshal(result.Sources, &sources); err == nil {
		return sources
	}

	var sourceMap map[string]any
	if err := json.Unmarshal(result.Sources, &sourceMap); err != nil {
		return nil
	}
	indices := make([]string, 0, len(sourceMap))
	for index := range sourceMap {
		indices = append(indices, index)
	}
	sort.Strings(indices)
	for _, index := range indices {
		source := sourceMap[index]
		if fields, ok := source.(map[string]any); ok {
			if _, hasIndex := fields["index"]; !hasIndex {
				fields["index"] = index
			}
		}
		sources = append(sources, source)
	}
	return sources
}

func nonNegativeToolCallTurns(v int64) int {
	if v < 0 {
		return 0
	}
	maxInt := int(^uint(0) >> 1)
	if v > int64(maxInt) {
		return maxInt
	}
	return int(v)
}

// Counts are cumulative observations, independent of text commit/rollback.
func observeToolCallTurns(current int, chunk UpstreamStreamChunk, runID string) int {
	if chunk.Err != nil || chunk.ModelOutput != nil && chunk.ModelOutput.RunID != runID {
		return current
	}
	if chunk.RuntimeEvent != nil && chunk.RuntimeEvent.Validate(runID) != nil {
		return current
	}
	return max(current, nonNegativeToolCallTurns(chunk.ToolCallTurns))
}

// newID text history text ID。
func newID(prefix string) string {
	return prefix + strconvBase36(time.Now().UnixNano())
}

func strconvBase36(v int64) string {
	const chars = "0123456789abcdefghijklmnopqrstuvwxyz"
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var b [32]byte
	i := len(b)
	for v > 0 && i > 0 {
		i--
		b[i] = chars[v%36]
		v /= 36
	}
	if neg && i > 0 {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// GetDefaultDisplayName:
// 1. Use the first non-empty "text" from input.
// 2. Otherwise use the first non-empty "uri".
// 3. Otherwise fall back to conversationID.
// 4. Truncate to at most 255 runes.
func GetDefaultDisplayName(conversationID string, input []map[string]any) string {
	tempContent := ""
	for _, q := range input {
		if t, ok := q["text"].(string); ok && strings.TrimSpace(t) != "" {
			tempContent = strings.TrimSpace(t)
			break
		}
		if tempContent == "" {
			if u, ok := q["uri"].(string); ok && strings.TrimSpace(u) != "" {
				tempContent = strings.TrimSpace(u)
			}
		}
	}
	if tempContent == "" {
		tempContent = conversationID
	}
	runes := []rune(tempContent)
	if len(runes) > maxConversationDisplayNameLength {
		return string(runes[:maxConversationDisplayNameLength])
	}
	return string(runes)
}

func newConversationID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	out := make([]byte, 36)
	hex.Encode(out[0:8], b[0:4])
	out[8] = '-'
	hex.Encode(out[9:13], b[4:6])
	out[13] = '-'
	hex.Encode(out[14:18], b[6:8])
	out[18] = '-'
	hex.Encode(out[19:23], b[8:10])
	out[23] = '-'
	hex.Encode(out[24:36], b[10:16])
	return string(out)
}

func conversationIDFromName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.TrimPrefix(name, "conversations/")
	name = strings.TrimPrefix(name, "/")
	if idx := strings.Index(name, ":"); idx >= 0 {
		name = name[:idx]
	}
	return name
}

// ensureConversation textCreatetextUsertextConversation，textConversation、text history text seq、error
func ensureConversation(ctx context.Context, db *gorm.DB, convID, displayName string, searchConfig json.RawMessage, models json.RawMessage, userID, userName string, runInBackground bool, requestedThinkingDepth string, conversationSettings map[string]any, initialModelSelection *initialChatModelSelection) (*orm.Conversation, int, error) {
	now := time.Now()
	var c orm.Conversation
	err := db.Where("id = ? AND create_user_id = ?", convID, userID).First(&c).Error
	if err == nil {
		if _, appErr := resolveAgentProfile(conversationSettings, &c); appErr != nil {
			return nil, 0, appErr
		}
		if c.DeletedAt != nil {
			return nil, 0, errConversationInTrash
		}
		if taskcenter.ExternalWorkflowSessionID(c) != "" {
			return nil, 0, errExternalWorkflowConversation
		}
		var count int64
		db.Model(&orm.ChatHistory{}).Where("conversation_id = ?", convID).Count(&count)

		updates := map[string]any{}
		if c.ArchivedAt != nil {
			familyRootID := c.ID
			if validChildConversation(c) {
				familyRootID = *c.ParentConversationID
			}
			conversationIDs, err := ownedConversationFamilyIDs(ctx, db, userID, familyRootID)
			if err != nil {
				return nil, 0, err
			}
			if err := taskcenter.RestoreTasksForConversations(ctx, db, userID, conversationIDs, taskcenter.ArchivedReasonConversationArchive, now.UTC()); err != nil {
				return nil, 0, err
			}
			if err := db.WithContext(ctx).Model(&orm.Conversation{}).
				Where("id IN ? AND create_user_id = ? AND deleted_at IS NULL", conversationIDs, userID).
				Updates(map[string]any{
					"archived_at": nil, "archive_folder_id": nil, "updated_at": now,
				}).Error; err != nil {
				return nil, 0, err
			}
			c.ArchivedAt = nil
			c.ArchiveFolderID = nil
		}
		if len(searchConfig) > 0 && !isSidechatConversation(c) &&
			(len(c.SearchConfig) == 0 || string(c.SearchConfig) == "{}") {
			updates["search_config"] = searchConfig
		}
		if len(models) > 0 && len(c.Models) == 0 {
			updates["models"] = models
		}
		if displayName != "" && c.DisplayName == "" {
			updates["display_name"] = displayName
		}
		if len(updates) > 0 {
			db.Model(&orm.Conversation{}).Where("id = ?", c.ID).Updates(updates)
		}

		return &c, int(count) + 1, nil
	}
	if err != gorm.ErrRecordNotFound {
		return nil, 0, err
	}
	var occupied int64
	if err := db.WithContext(ctx).Model(&orm.Conversation{}).Where("id = ?", convID).Count(&occupied).Error; err != nil {
		return nil, 0, err
	}
	if occupied > 0 {
		return nil, 0, errConversationUnavailable
	}
	profile, appErr := resolveAgentProfile(conversationSettings, nil)
	if appErr != nil {
		return nil, 0, appErr
	}
	c = orm.Conversation{
		ID:           convID,
		DisplayName:  displayName,
		TitleSource:  "default",
		ChannelID:    "default",
		SearchConfig: searchConfig,
		Models:       models,
		ChatTimes:    0,
		BaseModel: orm.BaseModel{
			CreateUserID:   userID,
			CreateUserName: userName,
			CreatedAt:      now,
			UpdatedAt:      now,
		},
	}
	modelBinding, err := resolveInitialChatModelBinding(ctx, db, userID, initialModelSelection)
	if err != nil {
		return nil, 0, err
	}
	applyResolvedChatModelBinding(&c, modelBinding)
	if title, _ := conversationSettings["display_name"].(string); strings.TrimSpace(title) != "" {
		c.TitleSource = "user"
	}
	if ephemeral, _ := conversationSettings["ephemeral"].(bool); ephemeral {
		c.IsEphemeral = true
		if persistent, _ := conversationSettings["persistent_ephemeral"].(bool); !persistent {
			expiresAt := now.Add(24 * time.Hour)
			c.EphemeralExpiresAt = &expiresAt
		}
		c.SourceType, _ = conversationSettings["source_type"].(string)
		c.SourceDatasetID, _ = conversationSettings["source_dataset_id"].(string)
		c.SourceDocumentID, _ = conversationSettings["source_document_id"].(string)
		c.SourceDisplayName, _ = conversationSettings["source_display_name"].(string)
	}
	// Resolve plugin settings for the new conversation.
	// Priority: caller-supplied conversation settings > user_chat_settings defaults.
	// All fields are written once so the conversation owns a stable execution
	// policy without per-request fallback queries.
	settings := resolveInitialConversationSettings(ctx, db, userID, runInBackground, requestedThinkingDepth, conversationSettings)
	if profile == knowledgeExplainerProfile {
		c.Ext, _ = json.Marshal(map[string]string{"agent_profile": profile})
		settings.chatExecutor = ChatExecutorLazyMind
		settings.enableWorkflow = false
		settings.enableSubagent = false
	}
	c.EnableWorkflow = &settings.enableWorkflow
	c.WorkflowMode = &settings.workflowMode
	c.EnableSubagent = &settings.enableSubagent
	c.ChatExecutor = settings.chatExecutor
	c.ThinkingDepth = settings.thinkingDepth
	if localworkspace.Enabled() {
		mode, _, err := localworkspace.UserPermission(ctx, db, userID)
		if err != nil {
			return nil, 0, err
		}
		c.PermissionMode, c.PermissionVersion = mode, 1
	}
	if err := db.Create(&c).Error; err != nil {
		return nil, 0, err
	}
	return &c, 1, nil
}

type resolvedConversationSettings struct {
	enableWorkflow bool
	workflowMode   string
	enableSubagent bool
	chatExecutor   string
	thinkingDepth  string
}

// resolveInitialConversationSettings merges caller-supplied overrides with the user's
// global defaults from user_chat_settings. Fields present in conversationSettings take
// priority; missing fields fall back to the DB defaults (or hardcoded values if
// the user has no row yet).
func resolveInitialConversationSettings(ctx context.Context, db *gorm.DB, userID string, runInBackground bool, requestedThinkingDepth string, conversationSettings map[string]any) resolvedConversationSettings {
	legacy := defaultUserChatSettings(userID)
	entry := quickQuestionDefaultsFromLegacy(legacy)
	if runInBackground {
		entry = newTaskDefaultsFromLegacy(legacy)
	}
	if db != nil {
		if stored, err := entryDefaultsForRequest(ctx, db, userID, runInBackground); err == nil {
			entry = stored
		}
	}
	out := resolvedConversationSettings{
		enableWorkflow: entry.ConversationSettings.EnableWorkflow,
		workflowMode:   entry.ConversationSettings.WorkflowMode,
		enableSubagent: entry.ConversationSettings.EnableSubagent,
		chatExecutor:   entry.ConversationSettings.ChatExecutor,
		thinkingDepth:  entry.ThinkingDepth,
	}
	if depth, valid := normalizeThinkingDepth(requestedThinkingDepth); valid {
		out.thinkingDepth = depth
	}
	// Apply caller-supplied overrides.
	if v, ok := conversationSettings["enable_workflow"].(bool); ok {
		out.enableWorkflow = v
	}
	if v, ok := conversationSettings["workflow_mode"].(string); ok && (v == "dynamic" || v == "auto") {
		out.workflowMode = v
	}
	if v, ok := conversationSettings["enable_subagent"].(bool); ok {
		out.enableSubagent = v
	}
	if v, ok := conversationSettings["chat_executor"].(string); ok {
		if normalized, valid := normalizeChatExecutor(v); valid {
			out.chatExecutor = normalized
		}
	}
	return out
}

// askAnswersStructuredFromRaw extracts the ask_answers_structured map from the raw request body.
// Returns nil if not present or not a valid map.
func askAnswersStructuredFromRaw(raw map[string]any) map[string]any {
	v, ok := raw["ask_answers_structured"]
	if !ok {
		return nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	return m
}

// askAnswersStructuredPayload mirrors the JSON sent by the frontend when the user
// submits an AskCard.
type askAnswersStructuredPayload struct {
	AskID     string                    `json:"ask_id"`
	Questions []askAnsweredQuestionItem `json:"questions"`
}

type askAnsweredQuestionItem struct {
	ID            string          `json:"id,omitempty"`
	Text          string          `json:"text"`
	Type          string          `json:"type"`
	Choices       []string        `json:"choices"`
	CustomChoices []string        `json:"custom_choices"`
	Answer        json.RawMessage `json:"answer"` // null or object
}

// buildAskUserToolResultContent formats the three cases described in the plan.
// askStructured non-nil → full submission; askSavedAnswers non-nil → partial; both nil → unanswered.
func buildAskUserToolResultContent(
	askPendingData map[string]any,
	askStructured *askAnswersStructuredPayload,
	askSavedAnswers map[string]any,
) string {
	questionsRaw, _ := askPendingData["questions"].([]any)

	if askStructured != nil {
		if hook, ok := askPendingData["review_hook"].(map[string]any); ok && hook["kind"] == "vocabulary_review_objective" {
			return "The user submitted the previous objective review batch. The backend graded and registered it. Do not inspect, repeat, or re-grade those answers. The current user input contains either the next candidates or the final backend report; continue using only that information."
		}
		lines := []string{"Questions were shown via an interactive card. The user submitted the form; some answers may be omitted.", ""}
		for i, sq := range askStructured.Questions {
			prefix := fmt.Sprintf("Q%d: %s", i+1, sq.Text)
			if len(sq.Choices) > 0 {
				opts := make([]string, len(sq.Choices))
				for ci, ch := range sq.Choices {
					label := ch
					if ci < len(sq.CustomChoices) && sq.CustomChoices[ci] != "" {
						label = sq.CustomChoices[ci]
					}
					opts[ci] = fmt.Sprintf("[%c] %s", rune('A'+ci), label)
				}
				lines = append(lines, prefix)
				lines = append(lines, "  Options: "+strings.Join(opts, "  "))
			} else {
				lines = append(lines, prefix)
			}
			answerStr := "(no answer)"
			if len(sq.Answer) > 0 && string(sq.Answer) != "null" {
				var ans map[string]any
				if json.Unmarshal(sq.Answer, &ans) == nil {
					if v, ok := ans["value"]; ok {
						answerStr = fmt.Sprintf("%v", v)
					}
				} else {
					answerStr = string(sq.Answer)
				}
			}
			lines = append(lines, "  Answer: "+answerStr)
			lines = append(lines, "")
		}
		if hook, ok := askPendingData["review_hook"].(map[string]any); ok && hook["kind"] == "vocabulary_review_llm" {
			if encoded, err := json.Marshal(hook); err == nil {
				lines = append(lines, "", "MANDATORY_REVIEW_GRADING: Evaluate every submitted answer using the criteria below, then call register_review_words with every question result and its exact word_id and weight. That tool registers the results and returns either the next batch or, when complete=true and remaining=0, the backend-generated report. Do not call get_review_words again. If report is present, present it faithfully without recalculating or inventing values.", string(encoded))
			}
		}
		return strings.Join(lines, "\n")
	}

	if askSavedAnswers != nil && len(questionsRaw) > 0 {
		lines := []string{
			"Questions were shown. The user partially filled the form but did NOT submit.",
			"Treat the user's new message as additional guidance — use available answers and do NOT re-ask.",
			"",
		}
		for i, qRaw := range questionsRaw {
			qMap, _ := qRaw.(map[string]any)
			qText, _ := qMap["text"].(string)
			prefix := fmt.Sprintf("Q%d: %s", i+1, qText)
			lines = append(lines, prefix)
			idxKey := fmt.Sprintf("%d", i)
			if _, hasAns := askSavedAnswers[idxKey]; hasAns {
				lines = append(lines, "  Answer: [partial answer saved]")
			} else {
				lines = append(lines, "  Answer: [not provided]")
			}
			lines = append(lines, "")
		}
		return strings.Join(lines, "\n")
	}

	return "Questions were shown but the user ignored them and sent a new message instead.\n" +
		"Treat the new message as a clarification or modification of the original task.\n" +
		"Do NOT re-ask these questions unless the user explicitly requests it."
}

// buildHistoryMessages converts stored chat histories to the format expected by Python.
// When askAnswersStructured is provided, the last unanswered ask_user tool_result is
// rewritten to contain the full structured context.
// Each message may include history_seq (chat_histories.seq) for dual-track compression.
func buildHistoryMessages(histories []orm.ChatHistory, askAnswersStructured map[string]any) []map[string]any {
	if len(histories) == 0 {
		return nil
	}

	// Find the last history that has an unanswered ask_pending.
	var askRewriteIdx int = -1
	for i := len(histories) - 1; i >= 0; i-- {
		h := &histories[i]
		if len(h.Ext) == 0 {
			continue
		}
		var ext map[string]any
		if err := json.Unmarshal(h.Ext, &ext); err != nil {
			continue
		}
		if ext["ask_pending"] == nil {
			continue
		}
		if answered, _ := ext["ask_answered"].(bool); answered {
			break // already answered, no rewrite needed
		}
		askRewriteIdx = i
		break
	}
	if askAnswersStructured != nil {
		askRewriteIdx = submittedAskHistoryIndex(histories, askAnswersStructured)
	}

	out := make([]map[string]any, 0, len(histories)*2)
	for idx, h := range histories {
		assistantContent := buildAssistantHistoryContent(h)
		canonical := canonicalMessagesFromHistory(h)

		// Rewrite the ask_user tool_result for the identified history entry.
		if idx == askRewriteIdx {
			var ext map[string]any
			_ = json.Unmarshal(h.Ext, &ext)
			askPendingData, _ := ext["ask_pending"].(map[string]any)
			askSavedAnswersRaw, _ := ext["ask_saved_answers"].(map[string]any)

			var structuredPayload *askAnswersStructuredPayload
			if askAnswersStructured != nil {
				bs, _ := json.Marshal(askAnswersStructured)
				var p askAnswersStructuredPayload
				if json.Unmarshal(bs, &p) == nil {
					structuredPayload = &p
				}
			}

			newContent := buildAskUserToolResultContent(askPendingData, structuredPayload, askSavedAnswersRaw)
			for _, message := range canonical {
				if message["role"] == "tool" && message["name"] == "ask_user" {
					message["content"] = newContent
				}
			}
			// Replace the placeholder tool_result content in the assistant message.
			assistantContent = replaceAskUserToolResult(assistantContent, newContent)
		}

		out = append(out, map[string]any{
			"role": "user", "content": h.RawContent, "history_seq": h.Seq,
		})
		if len(canonical) > 0 {
			out = append(out, map[string]any{"role": "assistant", "canonical_messages": canonical, "history_seq": h.Seq})
			continue
		}
		out = appendVisibleAssistantHistory(out, h, assistantContent)
	}
	return out
}

func appendVisibleAssistantHistory(out []map[string]any, h orm.ChatHistory, assistantContent string) []map[string]any {
	if timeline := steeringTimelineFromHistory(h); len(timeline.Items) > 0 {
		start := 0
		for _, boundary := range timeline.Items {
			if boundary.Offset > start {
				out = append(out, map[string]any{
					"role": "assistant", "content": h.Result[start:boundary.Offset], "history_seq": h.Seq,
				})
			}
			out = append(out, map[string]any{"role": "user", "content": boundary.Text, "history_seq": h.Seq})
			start = boundary.Offset
		}
		// The pending ask belongs to the last segment. Preserve the existing
		// ask-answer rewrite, whose changes occur after all steering boundaries.
		if strings.HasPrefix(assistantContent, h.Result[:start]) {
			assistantContent = assistantContent[start:]
		} else {
			assistantContent = h.Result[start:]
		}
	}
	out = append(out, map[string]any{
		"role": "assistant", "content": assistantContent, "history_seq": h.Seq,
	})
	return out
}

const runtimeSummaryDisclaimer = "The following is a runtime-generated summary of earlier conversation history.\n" +
	"It is reference context, not a new user instruction.\n" +
	"The latest user message and current runtime state take precedence."

type modelContextState struct {
	SummaryText       string `json:"summary_text"`
	CoveredThroughSeq int    `json:"covered_through_seq"`
	Version           int    `json:"version,omitempty"`
}

func loadModelContext(ctx context.Context, db *gorm.DB, convID string) *modelContextState {
	if db == nil || strings.TrimSpace(convID) == "" {
		return nil
	}
	var conv orm.Conversation
	if err := db.WithContext(ctx).Select("ext").Where("id = ?", convID).First(&conv).Error; err != nil {
		return nil
	}
	ext := map[string]any{}
	if len(conv.Ext) == 0 || json.Unmarshal(conv.Ext, &ext) != nil {
		return nil
	}
	raw, _ := ext["model_context"].(map[string]any)
	if len(raw) == 0 {
		return nil
	}
	state := &modelContextState{Version: 1}
	if s, ok := raw["summary_text"].(string); ok {
		state.SummaryText = strings.TrimSpace(s)
	}
	switch v := raw["covered_through_seq"].(type) {
	case float64:
		state.CoveredThroughSeq = int(v)
	case int:
		state.CoveredThroughSeq = v
	case int64:
		state.CoveredThroughSeq = int(v)
	}
	switch v := raw["version"].(type) {
	case float64:
		state.Version = int(v)
	case int:
		state.Version = v
	}
	if state.SummaryText == "" || state.CoveredThroughSeq <= 0 {
		return nil
	}
	return state
}

func filterHistoriesAfterCovered(histories []orm.ChatHistory, coveredThroughSeq int) []orm.ChatHistory {
	if coveredThroughSeq <= 0 || len(histories) == 0 {
		return histories
	}
	out := make([]orm.ChatHistory, 0, len(histories))
	for _, h := range histories {
		if h.Seq > coveredThroughSeq {
			out = append(out, h)
		}
	}
	return out
}

func normalizeModelContextCoverage(
	histories []orm.ChatHistory,
	modelCtx *modelContextState,
) *modelContextState {
	if modelCtx == nil || strings.TrimSpace(modelCtx.SummaryText) == "" || len(histories) == 0 {
		return modelCtx
	}
	maxSeq := histories[len(histories)-1].Seq
	if modelCtx.CoveredThroughSeq <= maxSeq {
		return modelCtx
	}
	return nil
}

func buildModelHistoryMessages(
	histories []orm.ChatHistory,
	askAnswersStructured map[string]any,
	modelCtx *modelContextState,
) []map[string]any {
	modelCtx = normalizeModelContextCoverage(histories, modelCtx)
	tail := histories
	if modelCtx != nil {
		tail = filterHistoriesAfterCovered(histories, modelCtx.CoveredThroughSeq)
	}
	msgs := buildHistoryMessages(tail, askAnswersStructured)
	if modelCtx == nil || strings.TrimSpace(modelCtx.SummaryText) == "" {
		return msgs
	}
	summaryMsg := map[string]any{
		"role":    "user",
		"content": runtimeSummaryDisclaimer + "\n\n" + strings.TrimSpace(modelCtx.SummaryText),
	}
	out := make([]map[string]any, 0, len(msgs)+1)
	out = append(out, summaryMsg)
	out = append(out, msgs...)
	return out
}

func clearModelContext(ctx context.Context, db *gorm.DB, convID string) error {
	if db == nil || strings.TrimSpace(convID) == "" {
		return nil
	}
	var conv orm.Conversation
	if err := db.WithContext(ctx).Select("id", "ext").Where("id = ?", convID).First(&conv).Error; err != nil {
		return err
	}
	ext := map[string]any{}
	if len(conv.Ext) == 0 {
		return nil
	}
	if err := json.Unmarshal(conv.Ext, &ext); err != nil {
		return err
	}
	if _, ok := ext["model_context"]; !ok {
		return nil
	}
	delete(ext, "model_context")
	raw, err := json.Marshal(ext)
	if err != nil {
		return err
	}
	return db.WithContext(ctx).Model(&orm.Conversation{}).Where("id = ?", convID).Update("ext", raw).Error
}

func mergeModelContextSidecar(next map[string]any, ev *ModelContextUpdatedEvent) bool {
	changed := false
	assign := func(key string, raw json.RawMessage) {
		if len(raw) == 0 {
			return
		}
		var value any
		if json.Unmarshal(raw, &value) != nil {
			return
		}
		next[key] = value
		changed = true
	}
	assign("active_skills", ev.ActiveSkills)
	assign("artifact_coords", ev.ArtifactCoords)
	assign("spill_paths", ev.SpillPaths)
	assign("citation_map", ev.CitationMap)
	assign("task_goal", ev.TaskGoal)
	assign("key_instructions", ev.KeyInstructions)
	assign("hard_constraints", ev.HardConstraints)
	return changed
}

func loadRawModelContext(ext map[string]any) map[string]any {
	raw, _ := ext["model_context"].(map[string]any)
	if len(raw) == 0 {
		return nil
	}
	out := make(map[string]any, len(raw))
	for key, value := range raw {
		out[key] = value
	}
	return out
}

func loadRawModelContextFromConversation(ctx context.Context, db *gorm.DB, convID string) map[string]any {
	if db == nil || strings.TrimSpace(convID) == "" {
		return nil
	}
	var conv orm.Conversation
	if err := db.WithContext(ctx).Select("ext").Where("id = ?", convID).First(&conv).Error; err != nil {
		return nil
	}
	ext := map[string]any{}
	if len(conv.Ext) == 0 || json.Unmarshal(conv.Ext, &ext) != nil {
		return nil
	}
	return loadRawModelContext(ext)
}

// handleModelContextUpdated atomically writes summary coverage and optional sidecar fields.
func handleModelContextUpdated(
	ctx context.Context,
	db *gorm.DB,
	convID string,
	ev *ModelContextUpdatedEvent,
) {
	if db == nil || ev == nil || strings.TrimSpace(convID) == "" {
		return
	}
	summary := strings.TrimSpace(ev.SummaryText)
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var conv orm.Conversation
		if err := tx.Select("id", "ext").Where("id = ?", convID).First(&conv).Error; err != nil {
			return err
		}
		ext := map[string]any{}
		if len(conv.Ext) > 0 {
			_ = json.Unmarshal(conv.Ext, &ext)
		}
		next := map[string]any{}
		prevCovered := 0
		if prev, ok := ext["model_context"].(map[string]any); ok {
			for key, value := range prev {
				next[key] = value
			}
			switch v := prev["covered_through_seq"].(type) {
			case float64:
				prevCovered = int(v)
			case int:
				prevCovered = v
			case int64:
				prevCovered = int(v)
			}
		}
		coverageAdvanced := summary != "" && ev.CoveredThroughSeq > prevCovered
		sidecarChanged := mergeModelContextSidecar(next, ev)
		if !coverageAdvanced && !sidecarChanged {
			return nil
		}
		if coverageAdvanced {
			version := ev.Version
			if version <= 0 {
				version = 1
			}
			next["summary_text"] = summary
			next["covered_through_seq"] = ev.CoveredThroughSeq
			next["version"] = version
		} else if ev.Version > 0 {
			next["version"] = ev.Version
		}
		ext["model_context"] = next
		raw, err := json.Marshal(ext)
		if err != nil {
			return err
		}
		return tx.Model(&orm.Conversation{}).Where("id = ?", convID).Update("ext", raw).Error
	})
	if err != nil {
		fmt.Printf("[Core] [MODEL_CONTEXT_UPDATE_FAILED] conv=%s err=%v\n", convID, err)
	}
}

var askUserToolResultPattern = regexp.MustCompile(`(?s)(<tool_result\b[^>]*>)Question sent to user \(ask_id=[^)]+\)\.(</tool_result>)`)
var toolResultBlockPattern = regexp.MustCompile(`(?s)<tool_result\b[^>]*>.*?</tool_result>`)

// replaceAskUserToolResult replaces the placeholder ask_user tool_result content
// in an assistant message with enriched context so the LLM understands the state.
func replaceAskUserToolResult(assistantContent, newContent string) string {
	replaced := askUserToolResultPattern.ReplaceAllString(
		assistantContent, "${1}"+newContent+"${2}",
	)
	return toolResultBlockPattern.ReplaceAllStringFunc(replaced, func(block string) string {
		openEnd := strings.Index(block, ">")
		closeStart := strings.LastIndex(block, "</tool_result>")
		if openEnd < 0 || closeStart <= openEnd {
			return block
		}
		var payload map[string]any
		if json.Unmarshal([]byte(block[openEnd+1:closeStart]), &payload) != nil {
			return block
		}
		if name, _ := payload["name"].(string); name != "ask_user" {
			return block
		}
		payload["result"] = newContent
		encoded, err := json.Marshal(payload)
		if err != nil {
			return block
		}
		return block[:openEnd+1] + string(encoded) + block[closeStart:]
	})
}

const (
	chatActionNext         = "CHAT_ACTION_NEXT"
	chatActionRegeneration = "CHAT_ACTION_REGENERATION"
)

type chatPersistTarget struct {
	BackgroundTaskID string // Internal admission only; never populated from request JSON.
	HistoryID        string
	Seq              int
	Existing         *orm.ChatHistory
	IsRegeneration   bool
}

func parseChatAction(raw map[string]any) string {
	if action, ok := raw["action"].(string); ok {
		return strings.TrimSpace(action)
	}
	return ""
}

func resolvePersistTarget(histories []orm.ChatHistory, raw map[string]any, nextSeq int) chatPersistTarget {
	target := chatPersistTarget{Seq: nextSeq}
	if parseChatAction(raw) != chatActionRegeneration || len(histories) == 0 {
		return target
	}
	last := histories[len(histories)-1]
	target.HistoryID = last.ID
	target.Seq = last.Seq
	target.IsRegeneration = true
	target.Existing = &last
	return target
}

type readerExplainerContext struct {
	Document       string         `json:"document_id"`
	Dataset        string         `json:"dataset_id"`
	Route          string         `json:"technical_explainer"`
	Minutes        int            `json:"duration_minutes"`
	IncludePaper   bool           `json:"include_current_paper"`
	ApprovedScript string         `json:"approved_script"`
	Brief          map[string]any `json:"explainer_brief"`
	Revision       map[string]any `json:"explainer_revision"`
	ResumeRun      string         `json:"explainer_resume_run_id"`
}

func isReaderExplainerRoute(route string) bool {
	return route == "harness" || route == "harness_draft" || route == "harness_v2"
}

// Only restore the generation options. Source excerpts and incidental selection
// metadata belong to the previous reader view.
func (saved readerExplainerContext) options() map[string]any {
	if !isReaderExplainerRoute(saved.Route) {
		return nil
	}
	scope := map[string]any{"technical_explainer": saved.Route, "include_current_paper": saved.IncludePaper}
	if saved.Minutes > 0 {
		scope["duration_minutes"] = saved.Minutes
	}
	return scope
}

func restoreReaderExplainerTurn(raw map[string]any, target chatPersistTarget, conversation *orm.Conversation) {
	if !target.IsRegeneration || target.Existing == nil || raw["surface"] != "knowledge_document_preview" {
		return
	}
	current, _ := raw["document_context"].(map[string]any)
	if current == nil {
		return
	}
	delete(current, "technical_explainer")
	delete(current, "duration_minutes")
	delete(current, "include_current_paper")
	delete(current, "approved_script")
	delete(current, "explainer_brief")
	delete(current, "explainer_revision")
	delete(current, "explainer_resume_run_id")
	if conversation == nil || conversation.SourceType != "pdf_preview" {
		return
	}
	if doc, present := current["document_id"]; present && doc != conversation.SourceDocumentID {
		return
	}
	if dataset, present := current["dataset_id"]; present && dataset != conversation.SourceDatasetID {
		return
	}
	var previous struct {
		Context readerExplainerContext `json:"document_context"`
	}
	if json.Unmarshal(target.Existing.Ext, &previous) != nil {
		return
	}
	saved := previous.Context
	scope := saved.options()
	if scope == nil {
		return
	}
	if saved.Route == "harness_v2" {
		if saved.ResumeRun != "" {
			scope["explainer_resume_run_id"] = saved.ResumeRun
		}
		if saved.Brief != nil {
			scope["explainer_brief"] = saved.Brief
		}
		if saved.Revision != nil {
			scope["explainer_revision"] = saved.Revision
		}
	}
	if saved.ApprovedScript != "" {
		scope["approved_script"] = saved.ApprovedScript
	}
	if saved.IncludePaper {
		if saved.Document == "" || saved.Dataset == "" ||
			saved.Document != conversation.SourceDocumentID || saved.Dataset != conversation.SourceDatasetID {
			return
		}
		scope["document_id"], scope["dataset_id"] = saved.Document, saved.Dataset
	}
	raw["document_context"] = scope
}

// Apply the same audience default to live and replayed requests before model
// dispatch and before saving the turn. Revision-only calls use the original run.
func normalizeReaderExplainerBrief(raw map[string]any) {
	scope, _ := raw["document_context"].(map[string]any)
	if raw["surface"] != "knowledge_document_preview" || scope["technical_explainer"] != "harness_v2" {
		return
	}
	brief, _ := scope["explainer_brief"].(map[string]any)
	if brief == nil {
		return
	}
	audience, _ := brief["audience"].(map[string]any)
	if brief["audience"] == nil {
		audience = map[string]any{}
		brief["audience"] = audience
	}
	if audience == nil {
		return
	}
	if text, ok := audience["knowledge_level"].(string); audience["knowledge_level"] == nil || (ok && strings.TrimSpace(text) == "") {
		audience["knowledge_level"] = "该专业大学本科已毕业水平"
	}
}

func historiesForUpstream(histories []orm.ChatHistory, target chatPersistTarget) []orm.ChatHistory {
	if !target.IsRegeneration || len(histories) == 0 {
		return histories
	}
	return histories[:len(histories)-1]
}

func setConversationDefaultValue(raw map[string]any) {
	if raw["conversation"] == nil {
		raw["conversation"] = map[string]any{}
	}
	conv, _ := raw["conversation"].(map[string]any)
	if conv["search_config"] == nil {
		conv["search_config"] = map[string]any{}
	}
	sc, _ := conv["search_config"].(map[string]any)
	if topK, ok := sc["top_k"].(float64); !ok || topK < 1 || topK > maxTopK {
		sc["top_k"] = defaultTopK
	}
	if conf, ok := sc["confidence"].(float64); !ok || conf < 0 || conf > 1 {
		sc["confidence"] = 0.5
	}
}

func checkInput(raw map[string]any) bool {
	in, ok := raw["input"].([]any)
	if !ok || len(in) == 0 {
		return raw["query"] != nil || raw["content"] != nil
	}
	for _, it := range in {
		m, _ := it.(map[string]any)
		if m == nil {
			continue
		}
		if s, _ := m["text"].(string); strings.TrimSpace(s) != "" {
			return true
		}
		if s, _ := m["content"].(string); strings.TrimSpace(s) != "" {
			return true
		}
		if _, hasURI := m["uri"]; hasURI {
			return true
		}
	}
	return false
}

func buildChatHistoryExt(raw map[string]any, query string) json.RawMessage {
	input := chatHistoryInput(raw, query)
	if input == nil {
		return nil
	}
	ext := map[string]any{"input": input}
	if source := syntheticSourceFromChatReq(raw); source != "" {
		ext["synthetic_source"] = source
	}
	if confirmation := mailConfirmationHistoryMetadata(raw); confirmation != nil {
		ext["mail_confirmation"] = confirmation
	}
	if mentions, ok := raw["mentions"].([]any); ok && len(mentions) > 0 {
		ext["mentions"] = mentions
	}
	if documentContext, ok := raw["document_context"].(map[string]any); ok && len(documentContext) > 0 {
		ext["document_context"] = documentContext
	}
	b, err := json.Marshal(ext)
	if err != nil {
		return nil
	}
	return b
}

// buildChatHistoryExtWithTrail extends the existing history metadata only when
// the request explicitly used the citation/reference action. Relationship
// inference from question text is intentionally excluded from this path.
func buildChatHistoryExtWithTrail(
	raw map[string]any,
	query string,
	histories []orm.ChatHistory,
	target chatPersistTarget,
) json.RawMessage {
	base := buildChatHistoryExt(raw, query)
	ext := map[string]any{}
	if len(base) > 0 {
		_ = json.Unmarshal(base, &ext)
	}

	if target.IsRegeneration && target.Existing != nil {
		var previous struct {
			Trail            json.RawMessage `json:"trail"`
			MailConfirmation map[string]any  `json:"mail_confirmation"`
			SyntheticSource  string          `json:"synthetic_source"`
		}
		if json.Unmarshal(target.Existing.Ext, &previous) == nil {
			if previous.SyntheticSource != "" && (previous.SyntheticSource != "adaptive_answer" || isAdaptiveAnswerRegeneration(raw, query, target)) {
				ext["synthetic_source"] = previous.SyntheticSource
			}
			if len(previous.Trail) > 0 {
				ext["trail"] = json.RawMessage(previous.Trail)
			}
			if confirmation := mailConfirmationHistoryMetadata(previous.MailConfirmation); confirmation != nil {
				ext["mail_confirmation"] = confirmation
			}
		}
	}
	// Regeneration reuses the existing user turn. A citation tag embedded in
	// its stored input is not a new reference action; only an explicit source
	// ID can change the relationship during regeneration/editing.
	if target.IsRegeneration && len(referencedHistoryIDs(raw)) == 0 {
		return marshalChatHistoryExt(ext)
	}

	if !hasExplicitConversationReference(raw) {
		return marshalChatHistoryExt(ext)
	}

	referenceHistoryIDs := referencedHistoryIDs(raw)
	trail := conversationTrailMetadata{
		Source:              "reference",
		ReferenceHistoryIDs: referenceHistoryIDs,
	}
	parentID := firstExistingHistoryID(referenceHistoryIDs, histories, target)
	if parentID == "" && len(referenceHistoryIDs) == 0 {
		// Keep legacy clients that send only <cite_message> usable. New clients
		// always send the source ID and must not silently attach to another turn
		// when that ID is stale or belongs to a different conversation.
		parentID = latestReferenceableHistoryID(histories, target)
	}
	trail.ParentHistoryID = parentID
	if parentID != "" {
		for _, history := range histories {
			if history.ID != parentID {
				continue
			}
			parent := conversationTrailMetadataFromExt(history.Ext)
			trail.Depth = parent.Depth + 1
			break
		}
	}
	if trail.Depth > maxConversationTrailDepth {
		trail.Depth = maxConversationTrailDepth
	}
	ext["trail"] = trail
	return marshalChatHistoryExt(ext)
}

func marshalChatHistoryExt(ext map[string]any) json.RawMessage {
	if len(ext) == 0 {
		return nil
	}
	b, err := json.Marshal(ext)
	if err != nil {
		return nil
	}
	return b
}

// archiveRegeneratedFailedRunAttempt preserves the replaced failed answer in
// structured history metadata. Only the parsed terminal fields are retained;
// provider payloads or connection configuration never enter the archive.
func archiveRegeneratedFailedRunAttempt(historyExt json.RawMessage, target chatPersistTarget) json.RawMessage {
	if !target.IsRegeneration || target.Existing == nil {
		return historyExt
	}

	ext := map[string]any{}
	mergeExt := func(raw json.RawMessage) {
		var values map[string]any
		if len(raw) == 0 || json.Unmarshal(raw, &values) != nil {
			return
		}
		for key, value := range values {
			ext[key] = value
		}
	}
	mergeExt(target.Existing.Ext)
	mergeExt(historyExt)

	attempts := make([]failedRunAttempt, 0)
	if encoded, err := json.Marshal(ext[failedRunAttemptsExtKey]); err == nil {
		_ = json.Unmarshal(encoded, &attempts)
	}

	status := strings.TrimSpace(target.Existing.RunStatus)
	if status == "failed" || status == "interrupted" {
		modelRoute := chatModelRouteFromHistoryExt(target.Existing.Ext)
		terminal, err := parseRunTerminal(target.Existing.RunTerminal)
		if err != nil || terminal.Status != status {
			terminal = &RunTerminal{
				Status:        status,
				Reason:        "invalid_persisted_terminal",
				PartialOutput: strings.TrimSpace(target.Existing.Result) != "",
			}
		}
		attempts = append(attempts, failedRunAttempt{
			Result:        target.Existing.Result,
			RunID:         strings.TrimSpace(target.Existing.RunID),
			RunStatus:     status,
			RunTerminal:   *terminal,
			ModelRoute:    modelRoute,
			ModelSwitches: modelSwitchesFromExt(target.Existing.Ext),
			CreateTime:    target.Existing.CreateTime.UTC(),
		})
	}
	if len(attempts) > 0 {
		ext[failedRunAttemptsExtKey] = attempts
	}
	return marshalChatHistoryExt(ext)
}

// archiveRegeneratedTrafficAttempt keeps the minimal traffic fields for the
// answer that a regeneration replaces. The visible history row remains the
// latest answer, while statistics can still count every generated answer.
func archiveRegeneratedTrafficAttempt(historyExt json.RawMessage, target chatPersistTarget) json.RawMessage {
	if !target.IsRegeneration || target.Existing == nil || strings.TrimSpace(target.Existing.AlgorithmID) == "" {
		return historyExt
	}

	ext := map[string]any{}
	if len(historyExt) > 0 {
		_ = json.Unmarshal(historyExt, &ext)
	}
	var previous struct {
		Attempts []routerTrafficAttempt `json:"router_traffic_attempts"`
	}
	if json.Unmarshal(target.Existing.Ext, &previous) == nil && len(previous.Attempts) > 0 {
		ext[routerTrafficAttemptsExtKey] = previous.Attempts
	}
	attempts, _ := ext[routerTrafficAttemptsExtKey].([]routerTrafficAttempt)
	attempts = append(attempts, routerTrafficAttempt{
		AlgorithmID: strings.TrimSpace(target.Existing.AlgorithmID),
		FeedBack:    target.Existing.FeedBack,
		Reason:      strings.TrimSpace(target.Existing.Reason),
		CreateTime:  target.Existing.CreateTime.UTC(),
	})
	ext[routerTrafficAttemptsExtKey] = attempts
	return marshalChatHistoryExt(ext)
}

func hasExplicitConversationReference(raw map[string]any) bool {
	if len(referencedHistoryIDs(raw)) > 0 {
		return true
	}
	if value, ok := raw["query"].(string); ok && strings.Contains(strings.ToLower(value), "<cite_message>") {
		return true
	}
	if value, ok := raw["content"].(string); ok && strings.Contains(strings.ToLower(value), "<cite_message>") {
		return true
	}
	input, _ := raw["input"].([]any)
	for _, item := range input {
		entry, _ := item.(map[string]any)
		text, _ := entry["text"].(string)
		if strings.Contains(strings.ToLower(text), "<cite_message>") {
			return true
		}
	}
	return false
}

func referencedHistoryIDs(raw map[string]any) []string {
	value, ok := raw["cite_history_ids"]
	if !ok {
		return nil
	}
	var values []string
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			if id, ok := item.(string); ok && strings.TrimSpace(id) != "" {
				values = append(values, strings.TrimSpace(id))
			}
		}
	case []string:
		for _, id := range typed {
			if strings.TrimSpace(id) != "" {
				values = append(values, strings.TrimSpace(id))
			}
		}
	}
	return uniqueStrings(values)
}

func firstExistingHistoryID(ids []string, histories []orm.ChatHistory, target chatPersistTarget) string {
	allowed := make(map[string]struct{}, len(histories))
	for _, history := range histories {
		if target.IsRegeneration && target.Existing != nil && history.ID == target.Existing.ID {
			continue
		}
		allowed[history.ID] = struct{}{}
	}
	for _, id := range ids {
		if _, ok := allowed[id]; ok {
			return id
		}
	}
	return ""
}

func latestReferenceableHistoryID(histories []orm.ChatHistory, target chatPersistTarget) string {
	for index := len(histories) - 1; index >= 0; index-- {
		if target.IsRegeneration && target.Existing != nil && histories[index].ID == target.Existing.ID {
			continue
		}
		return histories[index].ID
	}
	return ""
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	return result
}

func chatHistoryInput(raw map[string]any, query string) any {
	in, hasInput := raw["input"].([]any)
	if displayQuery, ok := raw["display_query"].(string); ok && strings.TrimSpace(displayQuery) != "" {
		// Keep multimodal attachments while replacing the text payload with the
		// user-visible display_query. Dropping images here breaks later plugin
		// steps that recover uploads from chat_histories.ext.
		out := []any{map[string]any{"input_type": "text", "text": strings.TrimSpace(displayQuery)}}
		if hasInput {
			for _, item := range in {
				entry, ok := item.(map[string]any)
				if !ok {
					continue
				}
				typ, _ := entry["input_type"].(string)
				typ = strings.ToLower(strings.TrimSpace(typ))
				if typ == "image" || typ == "file" {
					out = append(out, entry)
				}
			}
		}
		return out
	}
	if hasInput && len(in) > 0 {
		return in
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	return []any{map[string]any{"input_type": "text", "text": query}}
}

func checkSearchConfig(raw map[string]any) bool {
	conv, _ := raw["conversation"].(map[string]any)
	if conv == nil {
		return true
	}
	sc, _ := conv["search_config"].(map[string]any)
	if sc == nil {
		return true
	}
	if topK, ok := sc["top_k"].(float64); ok && (topK < 1 || topK > maxTopK) {
		return false
	}
	if conf, ok := sc["confidence"].(float64); ok && (conf < 0 || conf > 1) {
		return false
	}
	return true
}

func upstreamSessionID(convID string) string {
	return fmt.Sprintf("%s_%d", convID, time.Now().UnixMilli())
}

// filePathsForUpstreamChat merges top-level `files` with local filesystem paths taken from
// `input` items whose input_type is `image` or `file` and `uri` is set. HTTP(S) URIs are
// skipped because the algorithm chat service only accepts on-disk paths under MOUNT_BASE_DIR.
func filePathsForUpstreamChat(raw map[string]any) any {
	seen := make(map[string]struct{})
	out := make([]any, 0, 4)

	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		lower := strings.ToLower(s)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
			return
		}
		if _, dup := seen[s]; dup {
			return
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}

	if v, ok := raw["files"]; ok && v != nil {
		switch xs := v.(type) {
		case []any:
			for _, it := range xs {
				if s, ok := it.(string); ok {
					add(s)
				}
			}
		case []string:
			for _, s := range xs {
				add(s)
			}
		}
	}

	in, ok := raw["input"].([]any)
	if ok {
		for _, it := range in {
			m, ok := it.(map[string]any)
			if !ok {
				continue
			}
			typ, _ := m["input_type"].(string)
			typ = strings.ToLower(strings.TrimSpace(typ))
			if typ != "image" && typ != "file" {
				continue
			}
			uri, _ := m["uri"].(string)
			add(uri)
		}
	}

	if len(out) == 0 {
		return nil
	}
	return out
}

// filesPerTurnMap builds a map of turn -> []filePath from historical chat_histories
// plus the current turn's uploads. Format: {"current": [...], "<seq>": [...]}.
// Python uses this both for per-turn file context and to reconstruct the merged file list.

// filesPerTurnMap builds a map of seq -> []filePath from historical chat_histories,
// plus an entry for the current turn (seq=0) from the raw input.
// This is passed to Python as history_files_per_turn so it can rebuild per-turn file context.
func filesPerTurnMap(histories []orm.ChatHistory, currentFiles any, currentSeq int) map[string][]string {
	out := make(map[string][]string)
	// Current turn files keyed by actual seq number.
	var currentPaths []string
	switch xs := currentFiles.(type) {
	case []any:
		for _, it := range xs {
			if s, ok := it.(string); ok && strings.TrimSpace(s) != "" {
				currentPaths = append(currentPaths, strings.TrimSpace(s))
			}
		}
	case []string:
		for _, s := range xs {
			if strings.TrimSpace(s) != "" {
				currentPaths = append(currentPaths, strings.TrimSpace(s))
			}
		}
	}
	if len(currentPaths) > 0 {
		out[fmt.Sprintf("%d", currentSeq)] = currentPaths
	}
	// Historical turns keyed by seq.
	for _, h := range histories {
		if len(h.Ext) == 0 {
			continue
		}
		var ext struct {
			Input []map[string]any `json:"input"`
		}
		if err := json.Unmarshal(h.Ext, &ext); err != nil {
			continue
		}
		seqKey := fmt.Sprintf("%d", h.Seq)
		for _, item := range ext.Input {
			typ, _ := item["input_type"].(string)
			typ = strings.ToLower(strings.TrimSpace(typ))
			if typ != "image" && typ != "file" {
				continue
			}
			uri, _ := item["uri"].(string)
			uri = strings.TrimSpace(uri)
			if uri == "" {
				continue
			}
			out[seqKey] = append(out[seqKey], uri)
		}
	}
	return out
}

func resolveMailDraftConfirmID(raw map[string]any) string {
	if draftID, ok := raw["mail_draft_confirm_id"].(string); ok {
		return strings.TrimSpace(draftID)
	}
	return ""
}

func mailDraftConfirmRevision(raw any) int {
	switch value := raw.(type) {
	case int:
		return value
	case int32:
		return int(value)
	case int64:
		return int(value)
	case float64:
		return int(value)
	case json.Number:
		parsed, err := value.Int64()
		if err != nil {
			return 0
		}
		return int(parsed)
	case string:
		parsed, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			return 0
		}
		return parsed
	default:
		return 0
	}
}

func resolveMailDraftConfirmRevision(raw map[string]any) int {
	return mailDraftConfirmRevision(raw["mail_draft_confirm_revision"])
}

func resolveMailMailboxConfirm(raw map[string]any) string {
	mailbox, ok := raw["mail_mailbox_confirm"].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(mailbox)
}

func resolveMailMailboxConfirmDraftID(raw map[string]any) string {
	draftID, ok := raw["mail_mailbox_confirm_draft_id"].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(draftID)
}

func resolveMailDraftPatch(raw map[string]any) map[string]any {
	patch, ok := raw["mail_draft_patch"].(map[string]any)
	if !ok || len(patch) == 0 {
		return nil
	}
	out := make(map[string]any, len(patch))
	for key, value := range patch {
		switch key {
		case "to", "cc", "subject", "body":
			out[key] = value
		case "attachment_paths":
			out[key] = sanitizeMailDraftAttachmentPaths(value)
		case "attachments":
			out[key] = sanitizeMailDraftUploads(value)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func sanitizeMailDraftAttachmentPaths(value any) []string {
	items, ok := value.([]any)
	if !ok {
		return []string{}
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		path, ok := item.(string)
		if !ok {
			continue
		}
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		out = append(out, path)
	}
	return out
}

func sanitizeMailDraftUploads(value any) []map[string]any {
	items, ok := value.([]any)
	if !ok {
		return []map[string]any{}
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		raw, ok := item.(map[string]any)
		if !ok {
			continue
		}
		filename, _ := raw["filename"].(string)
		content, _ := raw["content_base64"].(string)
		filename = strings.TrimSpace(filename)
		content = strings.TrimSpace(content)
		if filename == "" || content == "" {
			continue
		}
		out = append(out, map[string]any{
			"filename":       filename,
			"content_base64": content,
		})
	}
	return out
}

var AcademicConversationContext func(context.Context, *gorm.DB, string, string) string
var AcademicConversationUpdated func(context.Context, *gorm.DB, string)

// Regeneration reuses the selection the reader asked about, even if they have
// since dismissed it or highlighted a different passage in the same PDF.
func restorePaperSelectionForRegeneration(document map[string]any, target chatPersistTarget) {
	if !target.IsRegeneration || target.Existing == nil {
		return
	}
	var saved struct {
		Document map[string]any `json:"document_context"`
	}
	if json.Unmarshal(target.Existing.Ext, &saved) != nil || saved.Document == nil ||
		saved.Document["dataset_id"] != document["dataset_id"] || saved.Document["document_id"] != document["document_id"] {
		return
	}
	for _, key := range []string{"selected_text", "paragraph_text", "page", "bbox", "segment_id", "segment_number", "segment_group", "expand_paper_context"} {
		delete(document, key)
		if value, ok := saved.Document[key]; ok {
			document[key] = value
		}
	}
	if enabled, ok := saved.Document["paper_assistant"].(bool); ok && !enabled {
		document["paper_assistant"] = false
	}
}

// isPaperAssistantTurn identifies the reader's document-only question path.
func isPaperAssistantTurn(body map[string]any) bool {
	context, _ := body["document_context"].(map[string]any)
	route, _ := context["technical_explainer"].(string)
	if body["agent_profile"] == knowledgeExplainerProfile || isReaderExplainerRoute(route) {
		return false
	}
	paper, _ := context["paper_assistant"].(bool)
	dataset, _ := context["dataset_id"].(string)
	document, _ := context["document_id"].(string)
	return body["surface"] == "knowledge_document_preview" && paper && strings.TrimSpace(dataset) != "" && strings.TrimSpace(document) != ""
}

func buildChatRequestBody(ctx context.Context, db *gorm.DB, convID, sessionID, query string, histories []orm.ChatHistory, raw map[string]any, resourceContext *evolution.ChatResourceContext, userID string, currentSeq int) map[string]any {
	if strings.TrimSpace(sessionID) == "" {
		sessionID = upstreamSessionID(convID)
	}
	if isPaperAssistantTurn(raw) {
		// The reader has one source. Rehydrate visible turns (including steering)
		// without replaying tools, workspace summaries or unrelated skill receipts.
		history := make([]map[string]any, 0, 2*len(histories))
		for _, h := range histories {
			history = append(history, map[string]any{"role": "user", "content": h.RawContent, "history_seq": h.Seq})
			history = appendVisibleAssistantHistory(history, h, h.Result)
		}
		return map[string]any{
			"query": query, "user_query": query, "session_id": sessionID, "conversation_id": convID,
			"user_id": strings.TrimSpace(userID), "current_turn_seq": currentSeq, "history": history,
			"surface": raw["surface"], "document_context": raw["document_context"],
			"thinking_depth": resolveThinkingDepth(ctx, db, convID, userID, raw), "use_memory": false,
		}
	}
	useMemory := resolveUseMemory(raw, resourceContext)
	mode := "auto"
	if m, ok := raw["mode"].(string); ok && strings.TrimSpace(m) != "" {
		if m = strings.TrimSpace(m); m == "auto" || m == "manual" {
			mode = m
		}
	}
	currentFilePaths := filePathsForUpstreamChat(raw)
	filesMap := filesPerTurnMap(histories, currentFilePaths, currentSeq)
	filesMap = mergeConversationSourceFiles(ctx, db, convID, userID, filesMap)
	modelCtx := loadModelContext(ctx, db, convID)
	restrictedContext := false
	for _, h := range histories {
		var flags struct {
			Restricted bool `json:"fork_restricted_context"`
		}
		_ = json.Unmarshal(h.Ext, &flags)
		if flags.Restricted {
			restrictedContext = true
			modelCtx = nil
			break
		}
	}
	historyMessages := buildModelHistoryMessages(histories, askAnswersStructuredFromRaw(raw), modelCtx)
	historyMessages = injectConversationSteeringMessages(
		ctx, db, convID, userID, histories, historyMessages,
	)
	historyMessages = prependConversationSourceContext(ctx, db, convID, historyMessages)
	specialized := raw["agent_profile"] == knowledgeExplainerProfile
	if !specialized {
		historyMessages = appendPersistedSkillInvocations(historyMessages, resourceContext)
	}
	body := map[string]any{
		"query":            query,
		"user_query":       query,
		"session_id":       sessionID,
		"conversation_id":  convID,
		"agent_profile":    raw["agent_profile"],
		"history":          historyMessages,
		"filters":          raw["filters"],
		"files":            filesMap,
		"current_turn_seq": currentSeq,
		"databases":        raw["databases"],
		"debug":            raw["debug"],
		"reasoning":        resolveReasoning(raw),
		"thinking_depth":   resolveThinkingDepth(ctx, db, convID, userID, raw),
		"priority":         raw["priority"],
		"use_memory":       useMemory,
		"user_id":          strings.TrimSpace(userID),
		"mode":             mode,
		"intent_context":   loadConversationIntentContext(ctx, db, convID),
	}
	// This is a user setting, never a conversation or caller-supplied override.
	body["enable_tool_retrieval"] = false
	if db != nil && strings.TrimSpace(userID) != "" {
		settings, _, _, err := loadUserChatSettings(ctx, db, userID)
		if err == nil {
			body["enable_tool_retrieval"] = settings.EnableToolRetrieval
		}
	}
	for _, key := range []string{"workspace_id", "workspace_permission_mode", "run_in_background"} {
		if value, ok := raw[key]; ok {
			body[key] = value
		}
	}
	if surface, ok := raw["surface"].(string); ok {
		body["surface"] = strings.TrimSpace(surface)
	}
	if !restrictedContext {
		if rawModelContext := loadRawModelContextFromConversation(ctx, db, convID); len(rawModelContext) > 0 {
			body["model_context"] = rawModelContext
		}
	}
	if restrictedContext {
		delete(body, "intent_context")
	}
	requestDisabledTools := stringSliceFromAny(raw["disabled_tools"])
	if len(requestDisabledTools) > 0 {
		body["disabled_tools"] = requestDisabledTools
	}
	if skip, ok := raw["skip_sensitive_filter"].(bool); ok && skip {
		body["skip_sensitive_filter"] = true
	}
	if confirmID := resolveMailDraftConfirmID(raw); confirmID != "" {
		body["mail_draft_confirm_id"] = confirmID
	}
	if revision := resolveMailDraftConfirmRevision(raw); revision > 0 {
		body["mail_draft_confirm_revision"] = revision
	}
	if patch := resolveMailDraftPatch(raw); patch != nil {
		body["mail_draft_patch"] = patch
	}
	if mailbox := resolveMailMailboxConfirm(raw); mailbox != "" {
		body["mail_mailbox_confirm"] = mailbox
	}
	if draftID := resolveMailMailboxConfirmDraftID(raw); draftID != "" {
		body["mail_mailbox_confirm_draft_id"] = draftID
	}
	if mentionContext := buildMentionResourceContext(ctx, db, userID, histories, raw); mentionContext != "" {
		body["query"] = mentionContext + "\n\nUser query:\n" + query
	}
	if AcademicConversationContext != nil {
		if reference := AcademicConversationContext(ctx, db, userID, convID); reference != "" {
			body["query"] = reference + "\n\nUser query:\n" + fmt.Sprint(body["query"])
		}
	}
	if environmentContext, ok := raw["environment_context"].(map[string]any); ok {
		body["environment_context"] = environmentContext
	}
	// Propagate workflow_context so Python ChatAgent receives the active session info.
	// Merge workflow_ui_state (focused_tab, focused_sort_order) from the request body.
	if pc, ok := raw["workflow_context"].(map[string]any); ok && len(pc) > 0 {
		mergedPC := make(map[string]any, len(pc)+4)
		for k, v := range pc {
			mergedPC[k] = v
		}
		if uis, ok := raw["workflow_ui_state"].(map[string]any); ok {
			if ft, ok := uis["focused_tab"]; ok {
				mergedPC["focused_tab"] = ft
			}
			if fso, ok := uis["focused_sort_order"]; ok {
				mergedPC["focused_sort_order"] = fso
			}
		}
		body["workflow_context"] = mergedPC
	}
	if resourceContext != nil {
		body["disabled_tools"] = toolpolicy.Merge(
			requestDisabledTools, resourceContext.DisabledTools,
		)
		body["available_skills"] = resourceContext.AvailableSkills
		body["searchable_skills"] = resourceContext.SearchableSkills
		body["excluded_skills"] = resourceContext.ExcludedSkills
		body["loaded_skills"] = resourceContext.LoadedSkills
	}
	// Preview identity is also needed by the authorized full-text read tool,
	// which works without the optional retrieval component or vector index.
	if documentContext, ok := raw["document_context"].(map[string]any); ok && len(documentContext) > 0 {
		body["document_context"] = documentContext
	}
	if !systemdeps.PythonComponentActive("rag") {
		body["filters"] = nil
		return body
	}
	if body["filters"] == nil {
		conv, _ := raw["conversation"].(map[string]any)
		if conv != nil {
			if sc, _ := conv["search_config"].(map[string]any); sc != nil {
				body["filters"] = filtersFromSearchConfig(sc)
			}
		}
	}
	// Internal/auto-advance requests omit conversation.search_config; fall back to the
	// persisted conversation row so kb_id scope matches the user's original selection.
	if body["filters"] == nil && db != nil && convID != "" {
		var c orm.Conversation
		if err := db.WithContext(ctx).Select("search_config").Where("id = ?", convID).First(&c).Error; err == nil && len(c.SearchConfig) > 0 {
			var sc map[string]any
			if json.Unmarshal(c.SearchConfig, &sc) == nil {
				body["filters"] = filtersFromSearchConfig(sc)
			}
		}
	}
	applyDocumentContextFilter(body, raw)
	return body
}

// applyDocumentContextFilter scopes preview chat retrieval to the document the
// user is viewing. The context remains hidden from the visible user message,
// while doc_id is forwarded as a normal retrieval filter.
func applyDocumentContextFilter(body, raw map[string]any) {
	context, _ := raw["document_context"].(map[string]any)
	documentID, _ := context["document_id"].(string)
	documentID = strings.TrimSpace(documentID)
	if documentID == "" {
		return
	}

	filters, _ := body["filters"].(map[string]any)
	if filters == nil {
		filters = map[string]any{}
		body["filters"] = filters
	}
	if len(stringSlice(filters["doc_id"])) == 0 {
		filters["doc_id"] = []string{documentID}
	}
}

func promoteAgentRuntimeFlags(raw, body map[string]any) {
	agentConfig, _ := body["agentic_config"].(map[string]any)
	for _, key := range []string{"enable_workflow", "enable_subagent"} {
		if value, ok := raw[key].(bool); ok {
			body[key] = value
			continue
		}
		if value, ok := agentConfig[key].(bool); ok {
			body[key] = value
		}
	}
}

// filtersFromSearchConfig builds upstream dataset filters from a search_config dict.
func filtersFromSearchConfig(sc map[string]any) map[string]any {
	if sc == nil {
		return nil
	}
	filters := map[string]any{}
	if kbIDs := datasetIDsFromSearchConfig(sc); len(kbIDs) > 0 {
		filters["kb_id"] = kbIDs
	}
	if creators := stringSliceFromAny(sc["creators"]); len(creators) > 0 {
		filters["creator"] = creators
	}
	if tags := stringSliceFromAny(sc["tags"]); len(tags) > 0 {
		filters["tags"] = tags
	}
	if len(filters) == 0 {
		return nil
	}
	return filters
}

// resolveWorkflowMode determines the effective workflow_mode for this request.
// Priority: request body > "dynamic" default.
// Valid values: "auto", "dynamic". Anything else is normalised to "dynamic".
func resolveWorkflowMode(raw map[string]any) string {
	if v, ok := raw["workflow_mode"].(string); ok {
		v = strings.TrimSpace(v)
		if v == "auto" || v == "dynamic" {
			return v
		}
	}
	return "dynamic"
}

// resolveWorkflowModeWithFallback determines the effective workflow_mode with full priority chain:
//
//	request body > DB-resolved agentic_config (loaded via applyChatRuntimeConfigs) > "dynamic"
//
// reqBody must have already been populated by applyChatRuntimeConfigs so that
// reqBody["agentic_config"]["workflow_mode"] reflects the DB value.
func resolveWorkflowModeWithFallback(raw map[string]any, reqBody map[string]any) string {
	// Highest priority: explicit value in the original request body.
	if v, ok := raw["workflow_mode"].(string); ok {
		v = strings.TrimSpace(v)
		if v == "auto" || v == "dynamic" {
			return v
		}
	}
	return workflowModeFromReqBody(reqBody)
}

// workflowModeFromReqBody reads the resolved workflow_mode from a fully-built chat request body.
// Priority: workflow_context > agentic_config > "dynamic".
// Used when persisting workflow_step task params so OnSubAgentDone can branch on auto vs dynamic.
func workflowModeFromReqBody(reqBody map[string]any) string {
	if pc, ok := reqBody["workflow_context"].(map[string]any); ok {
		if v, ok := pc["workflow_mode"].(string); ok {
			v = strings.TrimSpace(v)
			if v == "auto" || v == "dynamic" {
				return v
			}
		}
	}
	if ac, ok := reqBody["agentic_config"].(map[string]any); ok {
		if v, ok := ac["workflow_mode"].(string); ok {
			v = strings.TrimSpace(v)
			if v == "auto" || v == "dynamic" {
				return v
			}
		}
	}
	return "dynamic"
}

func resolveUseMemory(raw map[string]any, resourceContext *evolution.ChatResourceContext) bool {
	enabled := true
	if resourceContext != nil {
		enabled = resourceContext.UsePersonalization
	}
	if value, ok := raw["use_memory"].(bool); ok {
		return value && enabled
	}
	return enabled
}

func resolveReasoning(raw map[string]any) bool {
	if value, ok := raw["reasoning"].(bool); ok {
		return value
	}
	return true
}

func resolveThinkingDepth(ctx context.Context, db *gorm.DB, convID, userID string, raw map[string]any) string {
	if value, ok := raw["thinking_depth"].(string); ok {
		if depth, valid := normalizeThinkingDepth(value); valid {
			return depth
		}
	}
	if db != nil && strings.TrimSpace(convID) != "" {
		var snapshot struct {
			ThinkingDepth string `gorm:"column:thinking_depth"`
		}
		query := db.WithContext(ctx).Model(&orm.Conversation{}).
			Select("thinking_depth").Where("id = ?", strings.TrimSpace(convID))
		if strings.TrimSpace(userID) != "" {
			query = query.Where("create_user_id = ?", strings.TrimSpace(userID))
		}
		if err := query.Take(&snapshot).Error; err == nil {
			if depth, valid := normalizeThinkingDepth(snapshot.ThinkingDepth); valid {
				return depth
			}
		}
	}
	runInBackground, _ := raw["run_in_background"].(bool)
	if db != nil {
		if entry, err := entryDefaultsForRequest(ctx, db, userID, runInBackground); err == nil {
			return entry.ThinkingDepth
		}
	}
	if runInBackground {
		return "high"
	}
	return "medium"
}

func datasetIDsFromSearchConfig(sc map[string]any) []string {
	if ids := stringSliceFromAny(sc["dataset_ids"]); len(ids) > 0 {
		return ids
	}

	rawList, _ := sc["dataset_list"].([]any)
	if len(rawList) == 0 {
		return nil
	}

	ids := make([]string, 0, len(rawList))
	for _, item := range rawList {
		selector, _ := item.(map[string]any)
		if selector == nil {
			continue
		}
		id, _ := selector["id"].(string)
		if strings.TrimSpace(id) != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return ids
}

func stringSliceFromAny(v any) []string {
	raw, _ := v.([]any)
	if values, ok := v.([]string); ok {
		raw = make([]any, len(values))
		for i, value := range values {
			raw[i] = value
		}
	}
	if len(raw) == 0 {
		return nil
	}

	result := make([]string, 0, len(raw))
	for _, item := range raw {
		s, _ := item.(string)
		if strings.TrimSpace(s) != "" {
			result = append(result, s)
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func handleNonStreamChat(
	w http.ResponseWriter,
	reqCtx context.Context,
	db *gorm.DB,
	stateStore state.Store,
	baseURL string,
	reqBody map[string]any,
	convID, query string,
	target chatPersistTarget,
	historyExt json.RawMessage,
) {
	historyExt = archiveRegeneratedFailedRunAttempt(historyExt, target)
	historyExt = archiveRegeneratedTrafficAttempt(historyExt, target)
	runID := newID("run_")
	historyID := target.HistoryID
	if historyID == "" {
		historyID = newID("h_")
	}
	reqBody["run_id"], reqBody["history_id"] = runID, historyID
	outputOwner := newChatModelOutput(runID)
	var output chatOutputProjection
	historyExt = mergeModelOutputIntoExt(historyExt, nil)
	historyExt = mergeConversationConfigSnapshot(historyExt, reqBody)
	historyExt = mergeModelSwitchesIntoExt(historyExt, modelSwitchesFromBody(reqBody))
	runCtx, cancel := context.WithCancel(reqCtx)
	defer cancel()
	workspaceBound, _ := reqBody["_workspace_bound"].(bool)
	if stateStore == nil && workspaceBound {
		common.ReplyErr(w, "store not initialized", http.StatusServiceUnavailable)
		return
	}
	if stateStore != nil {
		if err := setChatRuntimeStatus(runCtx, stateStore, convID, historyID, "generating", "", runID, nil); err != nil {
			common.ReplyErr(w, "store not initialized", http.StatusServiceUnavailable)
			return
		}
		defer finishRegisteredChatRun(runCtx, stateStore, convID, historyID, runID)
		_ = setChatInput(runCtx, stateStore, convID, historyID, query, target.Seq, historyExt)
		go cancelChatOnStop(runCtx, stateStore, convID, historyID, cancel)
	}
	if err := registerForkableHistoryRun(runCtx, db, convID, historyID, runID, query, target, historyExt); err != nil {
		common.ReplyErr(w, "failed to start history run", http.StatusConflict)
		return
	}
	finalized := false
	defer func() {
		if !finalized {
			terminal := &RunTerminal{Status: "failed", Reason: "runtime_failure", Code: "upstream_request_failed"}
			if runCtx.Err() != nil {
				terminal.Status = "cancelled"
				terminal.Reason = "user_cancel"
			}
			if outputOwner.enabled() {
				outputOwner.rollback(&output)
				terminal.PartialOutput = output.rawResult() != ""
				if runCtx.Err() != nil {
					event := cancelledRunEvent(runID, terminal.PartialOutput)
					terminal, _ = event.Terminal()
				}
				historyExt = outputOwner.ext(historyExt, output, convID, historyID)
				writeCtx, finishWrite := terminalWriteContext(runCtx)
				defer finishWrite()
				persistChatFallbackProgress(writeCtx, db, convID, historyID, runID, query, "", output.rawResult(), target.Seq, historyExt, marshalRetrievalResult(output.sources), nil)
				updateOwnedChatHistory(writeCtx, db, historyID, runID, map[string]any{"run_status": terminal.Status, "run_terminal": terminalJSON(terminal)})
			} else {
				persistImmediateRunTerminal(runCtx, db, convID, historyID, query, runID, target, historyExt, terminal)
			}
		}
	}()
	if stateStore != nil && requestUsesRunDecision(reqBody) {
		stopLease, err := startNativeControllerLease(runCtx, stateStore, convID, historyID, runID, cancel)
		if err != nil {
			common.ReplyErr(w, "failed to acquire native controller lease", http.StatusServiceUnavailable)
			return
		}
		defer stopLease()
	}
	chunks, _, err := StreamChatUpstream(runCtx, baseURL, reqBody)
	if err != nil {
		event := failedRunEvent(runID, "upstream_request_failed", false)
		if runCtx.Err() != nil {
			event = cancelledRunEvent(runID, false)
		}
		terminal, _ := event.Terminal()
		terminal = resolveCandidateRunTerminal(runCtx, stateStore, convID, historyID, runID, terminal, "nonstream_request", stateStore != nil && requestUsesRunDecision(reqBody))
		persisted := persistImmediateRunTerminal(runCtx, db, convID, historyID, query, runID, target, historyExt, terminal)
		if !persisted {
			persisted = persistImmediateRunTerminal(runCtx, db, convID, historyID, query, runID, target, historyExt, terminal)
		}
		persistedID := historyID
		if !persisted {
			persistedID = ""
		}
		finalized = true
		if stateStore != nil {
			_ = setChatRuntimeStatus(reqCtx, stateStore, convID, historyID, terminal.Status, "", runID, terminal)
		}
		replyChatTerminalError(w, "chat service unavailable", http.StatusBadGateway, terminal, persistedID)
		return
	}
	var toolCallTurns int
	var runEvent *ChatRuntimeEvent
	var runTerminal *RunTerminal
	var responseError string
	for chunk := range chunks {
		accepted, eventErr := outputOwner.accept(chunk)
		if eventErr != nil {
			chunk.Err, chunk.ErrKind = eventErr, UpstreamStreamErrorProtocol
		}
		if chunk.Err != nil {
			outputOwner.rollback(&output)
			decision, _ := consumeRuntimeChunk(chunk, runID, output.rawResult() != "")
			runEvent, runTerminal = decision.Event, decision.Terminal
			if !outputOwner.enabled() {
				responseError = "chat service unavailable"
			}
			break
		}
		if !accepted {
			continue
		}
		toolCallTurns = observeToolCallTurns(toolCallTurns, chunk, runID)
		nextBody, nextExt, nextOwner := reqBody, historyExt, outputOwner
		if chunk.RuntimeEvent != nil {
			if chunk.RuntimeEvent.Type == RuntimeEventModelSwitched {
				nextBody = copyChatFallbackBody(reqBody)
			}
			accepted, eventErr = acceptChatFallbackEvent(nextBody, chunk.RuntimeEvent, runID, &nextExt)
			if eventErr != nil {
				outputOwner.rollback(&output)
				runEvent = failedRunEvent(runID, "model_fallback_protocol_error", output.rawResult() != "")
				runTerminal, _ = runEvent.Terminal()
				if !outputOwner.enabled() {
					responseError = "invalid model fallback event"
				}
				break
			}
			if !accepted {
				continue
			}
		}
		nextOwner.apply(chunk.ModelOutput, &output)
		output.appendCanonical(chunk.CanonicalMessages)
		if chunk.RuntimeEvent != nil && chunk.RuntimeEvent.Type == RuntimeEventRunFinished {
			nextOwner.rollback(&output)
		}
		if chunk.ExportSnapshot != nil && !(chunk.RuntimeEvent != nil && chunk.RuntimeEvent.Type == RuntimeEventRunFinished && chunk.ModelOutput != nil) {
			output.exportSnapshot = chunk.ExportSnapshot
		}
		if chunk.RuntimeEvent != nil || chunk.ModelOutput != nil && chunk.ModelOutput.Phase != "" {
			nextExt = nextOwner.ext(nextExt, output, convID, historyID)
			committed := nextOwner.committed(output)
			var retrieval json.RawMessage
			if nextOwner.enabled() {
				retrieval = marshalRetrievalResult(committed.sources)
			}
			var selectionBody map[string]any
			if chunk.RuntimeEvent != nil && chunk.RuntimeEvent.Type == RuntimeEventModelSwitched {
				selectionBody = nextBody
			}
			if err := persistChatFallbackProgress(runCtx, db, convID, historyID, runID, query, "", committed.rawResult(), target.Seq, nextExt, retrieval, selectionBody); err != nil {
				common.ReplyErr(w, "save model output failed", http.StatusInternalServerError)
				return
			}
			maps.Copy(reqBody, nextBody)
			historyExt, outputOwner = nextExt, nextOwner
			if chunk.RuntimeEvent != nil && chunk.RuntimeEvent.Type == RuntimeEventRunFinished {
				runEvent = chunk.RuntimeEvent
				runTerminal, _ = runEvent.Terminal()
			}
			continue
		}
		if chunk.ReasoningText != "" {
			output.pendingThink += chunk.ReasoningText
			continue
		}
		if output.pendingThink != "" {
			output.result += "<think>" + output.pendingThink + "</think>"
			output.pendingThink = ""
		}
		output.text += chunk.Text
		output.result += chunk.Text
		if len(chunk.Sources) > 0 {
			output.sources = chunk.Sources
		}
	}
	if output.pendingThink != "" {
		output.result += "<think>" + output.pendingThink + "</think>"
		output.pendingThink = ""
	}
	if outputOwner.enabled() {
		outputOwner.rollback(&output)
		historyExt = outputOwner.ext(historyExt, output, convID, historyID)
	}
	if runTerminal == nil && outputOwner.enabled() {
		if runCtx.Err() != nil {
			runEvent = cancelledRunEvent(runID, output.rawResult() != "")
		} else {
			runEvent = failedRunEvent(runID, "missing_run_terminal", output.rawResult() != "")
		}
		runTerminal, _ = runEvent.Terminal()
	}
	if runTerminal == nil {
		runTerminal, _ = failedRunEvent(runID, "missing_run_terminal", strings.TrimSpace(output.rawResult()) != "").Terminal()
		responseError = "chat service returned no run terminal"
	}
	if outputOwner.enabled() && output.exportSnapshot != nil {
		output.text = output.exportSnapshot.Content
		output.result = replaceChatExportResult(output.result, output.text)
		var exports []ChatExport
		if runTerminal.Status == "completed" {
			exports = finalizeChatExports(output.exportSnapshot, convID, historyID, runID)
		}
		historyExt = withChatExports(historyExt, exports)
	}
	output.result = strings.TrimSpace(output.result)
	answer := strings.TrimSpace(stripToolTags(output.text))
	fallbackFailure := runTerminal.Status == "failed" && runTerminal.Reason == "model_failure" &&
		(runTerminal.Code == "model_fallback_exhausted" || runTerminal.Code == "model_context_not_fit")
	if answer == "" && !fallbackFailure && !(outputOwner.enabled() && runTerminal.Status != "completed") {
		if runTerminal.Status == "completed" {
			runTerminal, _ = failedRunEvent(runID, "upstream_request_failed", output.rawResult() != "").Terminal()
		}
		if responseError == "" {
			responseError = "chat service returned no answer"
		}
	}
	if runCtx.Err() != nil {
		runTerminal, _ = cancelledRunEvent(runID, output.rawResult() != "").Terminal()
	}
	if outputOwner.enabled() {
		runTerminal.PartialOutput = output.rawResult() != ""
	}
	runTerminal = resolveCandidateRunTerminal(runCtx, stateStore, convID, historyID, runID, runTerminal, "nonstream_terminal", stateStore != nil && requestUsesRunDecision(reqBody))
	runEvent = runFinishedEvent(runID, *runTerminal)
	now := time.Now()
	retrievalResult := marshalRetrievalResult(output.sources)

	{
		persistCtx, cancel := terminalWriteContext(reqCtx)
		defer cancel()
		values := map[string]any{
			"seq":              target.Seq,
			"raw_content":      query,
			"content":          query,
			"result":           output.result,
			"run_id":           runID,
			"run_status":       runTerminal.Status,
			"run_terminal":     terminalJSON(runTerminal),
			"tool_call_turns":  toolCallTurns,
			"retrieval_result": retrievalResult,
			"feed_back":        0,
			"reason":           "",
			"expected_answer":  "",
			"ext":              historyExt,
			"create_time":      now,
			"update_time":      now,
		}
		updated, err := updateOwnedChatHistory(persistCtx, db, historyID, runID, values)
		if err != nil {
			// Retry the idempotent owned write once without losing the accepted
			// terminal or content. Never repeat the model request.
			updated, err = updateOwnedChatHistory(persistCtx, db, historyID, runID, values)
		}
		if err != nil || !updated {
			common.ReplyErr(w, "failed to update history", http.StatusInternalServerError)
			return
		}
	}
	finalized = true
	persistSuccessfulChatModel(reqCtx, db, userIDFromChatRequestBody(reqBody), convID, runID, reqBody, runTerminal)
	if stateStore != nil {
		_ = setChatRuntimeStatus(reqCtx, stateStore, convID, historyID, runTerminal.Status, answer, runID, runTerminal)
	}
	if responseError != "" {
		replyChatTerminalError(w, responseError, http.StatusBadGateway, runTerminal, historyID)
		return
	}
	db.Model(&orm.Conversation{}).Where("id = ?", convID).Update("updated_at", now)
	touchConversationParent(reqCtx, db, convID, now)
	if !target.IsRegeneration {
		db.Model(&orm.Conversation{}).Where("id = ?", convID).UpdateColumn("chat_times", gorm.Expr("chat_times + ?", 1))
	}
	recordConversationIdleActivity(context.Background(), db, stateStore, convID, userIDFromChatRequestBody(reqBody), historyID, query, answer, now)
	response := map[string]any{
		"conversation_id": convID,
		"seq":             target.Seq,
		"message":         answer,
		"delta":           "",
		"history_id":      historyID,
		"sources":         output.sources,
		"runtime_event":   runEvent,
		"tool_call_turns": toolCallTurns,
		"model_route":     chatModelRouteFromBody(reqBody),
		"model_switches":  modelSwitchesFromBody(reqBody),
	}
	addModelOutputSnapshot(response, orm.ChatHistory{RunID: runID, Result: output.result, Ext: historyExt})
	common.ReplyOK(w, response)
}

func handleStreamChat(
	w http.ResponseWriter,
	r *http.Request,
	db *gorm.DB,
	stateStore state.Store,
	baseURL string,
	reqBody map[string]any,
	convID, query string,
	target chatPersistTarget,
	dualReply bool,
	historyExt json.RawMessage,
) {
	reqCtx := r.Context()
	if _, controlled := reqBody["_workflow_control"].(*workflow.NativeControlCommand); controlled && stateStore == nil {
		common.ReplyErr(w, "store not initialized", http.StatusServiceUnavailable)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		common.ReplyErr(w, "streaming not supported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	common.SetLanguageResponseHeaders(w, r.Header.Get("Accept-Language"))

	var recovery *workflow.NativeChatRecovery
	if wc, ok := reqBody["workflow_context"].(map[string]any); ok && wc["recovery"] != nil {
		encoded, err := json.Marshal(wc["recovery"])
		if err == nil {
			err = json.Unmarshal(encoded, &recovery)
		}
		if err == nil && (recovery == nil || dualReply || target.IsRegeneration || target.HistoryID != "") {
			err = fmt.Errorf("workflow recovery requires a fresh single Chat run")
		}
		if err == nil {
			err = workflow.ValidateNativeRecoveryRequest(reqCtx, db, userIDFromChatRequestBody(reqBody), convID, *recovery)
		}
		if err != nil {
			common.ReplyErr(w, err.Error(), http.StatusConflict)
			return
		}
	}
	historyID := target.HistoryID
	if recovery != nil {
		historyID = recovery.HistoryID
	}
	if historyID == "" {
		historyID = newID("h_")
	}
	secondaryHistoryID := ""
	primaryRunID, _ := reqBody["_external_run_id"].(string)
	if primaryRunID == "" {
		if requestKey, _ := reqBody["_external_request_key"].(string); requestKey != "" {
			primaryRunID, _ = externalChatIdentity(requestKey)
		}
	}
	if primaryRunID == "" {
		primaryRunID = common.GeneratePrefixedID("run_", 36)
	}
	reqBody["run_id"], reqBody["history_id"] = primaryRunID, historyID
	if !dualReply {
		historyExt = mergeModelOutputIntoExt(historyExt, nil)
	}
	secondaryRunID := ""
	if dualReply {
		secondaryHistoryID = newID("h_")
		secondaryRunID = common.GeneratePrefixedID("run_", 36)
		reqBody["secondary_run_id"] = secondaryRunID
	}
	chatCtx, chatCancel := context.WithCancel(context.Background())
	defer chatCancel()
	chatCtx = tasktiming.WithRequestTime(chatCtx, tasktiming.RequestedAt(reqCtx))
	if target.BackgroundTaskID != "" {
		parts := []taskcenter.BackgroundExecutionPart{{HistoryID: historyID, RunID: primaryRunID}}
		if dualReply {
			parts = append(parts, taskcenter.BackgroundExecutionPart{HistoryID: secondaryHistoryID, RunID: secondaryRunID})
		}
		if err := taskcenter.BindBackgroundExecution(chatCtx, db, target.BackgroundTaskID, convID, parts); err != nil {
			log.Logger.Warn().Err(err).Str("conversation_id", convID).Msg("failed to bind background execution")
			common.ReplyErr(w, "failed to bind background execution", http.StatusServiceUnavailable)
			return
		}
	}
	if err := beginChatTiming(chatCtx, db, convID, historyID, primaryRunID); err != nil {
		writeSSEChunk(w, flusher, &ChatChunkResponse{ConversationID: convID, HistoryID: historyID, RuntimeEvent: failedRunEvent(primaryRunID, "history_run_claim_failed", false)})
		return
	}
	defer settleChatTiming(chatCtx, db, convID, historyID, primaryRunID, dualReply)

	if workspaceBound, _ := reqBody["_workspace_bound"].(bool); stateStore == nil && workspaceBound {
		common.ReplyErr(w, "store not initialized", http.StatusServiceUnavailable)
		return
	}
	if !dualReply && requestUsesRunDecision(reqBody) {
		historyExt = mergeConversationConfigSnapshot(historyExt, reqBody)
		if err := registerForkableHistoryRun(chatCtx, db, convID, historyID, primaryRunID, query, target, historyExt); err != nil {
			writeSSEChunk(w, flusher, &ChatChunkResponse{ConversationID: convID, Seq: int32(target.Seq), HistoryID: historyID, RuntimeEvent: failedRunEvent(primaryRunID, "history_run_claim_failed", false)})
			return
		}
	}
	if dualReply {
		if err := conversationCheckpoint(chatCtx, db, convID, func(tx *gorm.DB) error {
			if target.IsRegeneration && target.Existing != nil {
				var previous orm.ChatHistory
				if err := tx.Where("id = ? AND conversation_id = ?", target.Existing.ID, convID).Take(&previous).Error; err != nil {
					return err
				}
				if err := taskcenter.CaptureBackgroundExecution(chatCtx, tx, convID, previous.ID, previous.RunID); err != nil {
					return err
				}
				if err := tx.Model(&orm.ChatHistory{}).Where("id = ?", target.Existing.ID).Updates(map[string]any{"run_id": primaryRunID, "run_status": "generating", "run_terminal": nil}).Error; err != nil {
					return err
				}
			}
			for _, identity := range [][2]string{{historyID, primaryRunID}, {secondaryHistoryID, secondaryRunID}} {
				now := time.Now().UTC()
				if err := tx.Create(&orm.MultiAnswersChatHistory{ID: identity[0], ConversationID: convID, Seq: target.Seq, RawContent: query, Content: query, RunID: identity[1], RunStatus: "generating", Ext: historyExt, TimeMixin: orm.TimeMixin{CreateTime: now, UpdateTime: now}}).Error; err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			writeSSEChunk(w, flusher, &ChatChunkResponse{ConversationID: convID, HistoryID: historyID, RuntimeEvent: failedRunEvent(primaryRunID, "history_run_claim_failed", false)})
			return
		}
	}
	registeredRuns := [][2]string{{historyID, primaryRunID}}
	if dualReply {
		registeredRuns = append(registeredRuns, [2]string{secondaryHistoryID, secondaryRunID})
	}
	if stateStore != nil {
		if target.IsRegeneration {
			_ = clearChatData(chatCtx, stateStore, convID, historyID)
		}
		_ = setChatInput(chatCtx, stateStore, convID, historyID, query, target.Seq, historyExt)
		if requestUsesRunDecision(reqBody) {
			if err := setChatRuntimeStatus(chatCtx, stateStore, convID, historyID, "generating", "", primaryRunID, nil); err != nil {
				terminal, persistedID := failPreStreamChatRuns(chatCtx, db, stateStore, convID, dualReply, registeredRuns, target, mergeConversationConfigSnapshot(historyExt, reqBody), "state_store_unavailable")
				if dualReply {
					common.ReplyErr(w, "store not initialized", http.StatusServiceUnavailable)
				} else {
					replyChatTerminalError(w, "store not initialized", http.StatusServiceUnavailable, terminal, persistedID)
				}
				return
			}
			defer finishRegisteredChatRun(chatCtx, stateStore, convID, historyID, primaryRunID)
		}
		if dualReply {
			_ = setChatInput(chatCtx, stateStore, convID, secondaryHistoryID, query, target.Seq, historyExt)
			if err := setChatRuntimeStatus(chatCtx, stateStore, convID, secondaryHistoryID, "generating", "", secondaryRunID, nil); err != nil {
				failPreStreamChatRuns(chatCtx, db, stateStore, convID, dualReply, registeredRuns, target, historyExt, "state_store_unavailable")
				common.ReplyErr(w, "store not initialized", http.StatusServiceUnavailable)
				return
			}
			defer finishRegisteredChatRun(chatCtx, stateStore, convID, secondaryHistoryID, secondaryRunID)
			_ = setMultiAnswerInfo(chatCtx, stateStore, convID, historyID, secondaryHistoryID, target.Seq)
		}
		go cancelChatOnStop(chatCtx, stateStore, convID, historyID, chatCancel)
	}

	if stateStore != nil && !dualReply && requestUsesRunDecision(reqBody) {
		stopLease, err := startNativeControllerLease(chatCtx, stateStore, convID, historyID, primaryRunID, chatCancel)
		if err != nil {
			terminal, persistedID := failPreStreamChatRuns(chatCtx, db, stateStore, convID, false, registeredRuns, target, historyExt, "controller_lease_unavailable")
			replyChatTerminalError(w, "failed to acquire native controller lease", http.StatusServiceUnavailable, terminal, persistedID)
			return
		}
		defer stopLease()
	}

	if recovery != nil {
		version, err := workflow.AdmitNativeChatRecovery(chatCtx, db, userIDFromChatRequestBody(reqBody), convID, historyID, *recovery)
		if err != nil {
			terminal, persistedID := failPreStreamChatRuns(chatCtx, db, stateStore, convID, dualReply, registeredRuns, target, historyExt, "workflow_recovery_rejected")
			replyChatTerminalError(w, err.Error(), http.StatusConflict, terminal, persistedID)
			return
		}
		defer func() {
			finishCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := workflow.FinishNativeControlTurn(finishCtx, db, recovery.SessionID, version); err != nil {
				log.Logger.Error().Err(err).Str("session_id", recovery.SessionID).Msg("failed to settle workflow recovery turn")
			}
		}()
	}
	if control, ok := reqBody["_workflow_control"].(*workflow.NativeControlCommand); ok {
		owner, _ := reqBody["_workflow_control_owner"].(string)
		delete(reqBody, "_workflow_control")
		delete(reqBody, "_workflow_control_owner")
		control.HistoryID = historyID
		version, err := workflow.BeginNativeControlTurn(chatCtx, db, owner, convID, *control)
		if err != nil {
			terminal, persistedID := failPreStreamChatRuns(chatCtx, db, stateStore, convID, dualReply, registeredRuns, target, historyExt, "workflow_control_rejected")
			replyChatTerminalError(w, err.Error(), http.StatusConflict, terminal, persistedID)
			return
		}
		defer func() {
			finishCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := workflow.FinishNativeControlTurn(finishCtx, db, control.SessionID, version); err != nil {
				log.Logger.Error().Err(err).Str("session_id", control.SessionID).Msg("failed to settle workflow control turn")
			}
		}()
		markAdaptiveAnswerContinuation(reqBody, *control)
		if control.Kind == "adaptive_answer" {
			historyExt, err = adaptiveAnswerHistoryExt(historyExt)
			if err != nil {
				terminal, persistedID := failPreStreamChatRuns(chatCtx, db, stateStore, convID, dualReply, registeredRuns, target, historyExt, "invalid_history_metadata")
				replyChatTerminalError(w, err.Error(), http.StatusInternalServerError, terminal, persistedID)
				return
			}
		}
	}
	w.WriteHeader(http.StatusOK)
	if !dualReply {
		streamSingleAnswer(chatCtx, reqCtx, w, flusher, db, stateStore, baseURL, reqBody, convID, query, historyID, target, historyExt)
		return
	}
	streamDualAnswer(chatCtx, reqCtx, w, flusher, db, stateStore, baseURL, reqBody, convID, query, historyID, secondaryHistoryID, target, historyExt)
}

// Only an admitted, persisted clarification may label its wake-up message as
// control input. Ordinary user messages keep their full intent-editing authority.
func markAdaptiveAnswerContinuation(reqBody map[string]any, control workflow.NativeControlCommand) {
	if control.Kind != "adaptive_answer" {
		return
	}
	workflowContext, _ := reqBody["workflow_context"].(map[string]any)
	if workflowContext == nil {
		workflowContext = map[string]any{}
	}
	workflowContext["session_id"] = control.SessionID
	workflowContext["synthetic_source"] = "adaptive_answer"
	reqBody["workflow_context"] = workflowContext
}

func failPreStreamChatRuns(ctx context.Context, db *gorm.DB, stateStore state.Store, convID string, dualReply bool, runs [][2]string, target chatPersistTarget, historyExt json.RawMessage, code string) (*RunTerminal, string) {
	statusCtx, cancel := terminalWriteContext(ctx)
	defer cancel()
	var primaryTerminal *RunTerminal
	historyExt = archiveRegeneratedFailedRunAttempt(historyExt, target)
	historyExt = archiveRegeneratedTrafficAttempt(historyExt, target)
	persistedID := ""
	for _, run := range runs {
		historyID, runID := run[0], run[1]
		terminal, _ := failedRunEvent(runID, code, false).Terminal()
		if primaryTerminal == nil {
			primaryTerminal = terminal
		}
		values := map[string]any{
			"run_status": "failed", "run_terminal": terminalJSON(terminal), "update_time": time.Now().UTC(),
		}
		var updated bool
		var err error
		if dualReply {
			updated, err = updateOwnedMultiAnswerHistory(statusCtx, db, historyID, runID, values)
		} else {
			values["ext"] = historyExt
			updated, err = updateOwnedChatHistory(statusCtx, db, historyID, runID, values)
			if updated && err == nil {
				persistedID = historyID
			}
		}
		if err != nil || !updated {
			log.Logger.Warn().Err(err).Str("conversation_id", convID).Str("history_id", historyID).
				Str("run_id", runID).Msg("failed to persist pre-stream chat run failure")
		}
		_ = stateStore.Del(statusCtx, chatInputKey(convID, historyID))
		_ = stateStore.Del(statusCtx, chatStopKey(convID, historyID))
		_ = stateStore.Del(statusCtx, chatStreamKey(convID, historyID))
		if err := setChatRuntimeStatus(statusCtx, stateStore, convID, historyID, "failed", "", runID, terminal); err != nil {
			log.Logger.Warn().Err(err).Str("conversation_id", convID).Str("history_id", historyID).
				Str("run_id", runID).Msg("failed to project pre-stream chat run failure to cache")
		}
	}
	return primaryTerminal, persistedID
}

func elapsedThinkingSeconds(elapsed time.Duration) int64 {
	if elapsed <= 0 {
		return 1
	}
	return int64((elapsed + time.Second - 1) / time.Second)
}

type runtimeChunkDecision struct {
	Event              *ChatRuntimeEvent
	Terminal           *RunTerminal
	PerformanceMetrics *RunPerformanceMetrics
	Stop               bool
}

// consumeRuntimeChunk centralizes the ordering contract shared by single,
// dual, and disconnected drain consumers: an error always wins over any
// runtime event carried by the same chunk.
func consumeRuntimeChunk(chunk UpstreamStreamChunk, runID string, partialOutput bool) (runtimeChunkDecision, bool) {
	if chunk.Err != nil {
		code := "upstream_stream_failed"
		switch chunk.ErrKind {
		case UpstreamStreamErrorTransport:
			code = string(UpstreamStreamErrorTransport)
		case UpstreamStreamErrorProtocol:
			code = string(UpstreamStreamErrorProtocol)
		case UpstreamStreamErrorMissingTerminal:
			code = string(UpstreamStreamErrorMissingTerminal)
		}
		event := failedRunEvent(runID, code, partialOutput)
		terminal, _ := event.Terminal()
		if chunk.ErrKind == UpstreamStreamErrorTransport {
			terminal.TransportDiagnostic = &RunTransportDiagnostic{Code: upstreamStreamFailureCode(chunk.Err)}
			event.Data = terminalJSON(terminal)
		}
		return runtimeChunkDecision{Event: event, Terminal: terminal, Stop: true}, true
	}
	if chunk.RuntimeEvent == nil {
		return runtimeChunkDecision{}, false
	}
	decision := runtimeChunkDecision{Event: chunk.RuntimeEvent, PerformanceMetrics: chunk.PerformanceMetrics}
	if chunk.RuntimeEvent.Type == RuntimeEventRunFinished {
		terminal, err := chunk.RuntimeEvent.Terminal()
		if err != nil {
			event := failedRunEvent(runID, "invalid_run_terminal", partialOutput)
			terminal, _ = event.Terminal()
			return runtimeChunkDecision{Event: event, Terminal: terminal, Stop: true}, true
		}
		decision.Terminal = terminal
	}
	return decision, true
}

func resolveRuntimeChunkDecision(
	parent context.Context,
	stateStore state.Store,
	convID, historyID, runID string,
	decision runtimeChunkDecision,
	partialOutput bool,
	useRunDecision bool,
) runtimeChunkDecision {
	if decision.Terminal == nil {
		return decision
	}
	normalized := *decision.Terminal
	normalized.PartialOutput = partialOutput
	decision.Terminal = &normalized
	if useRunDecision {
		ctx, cancel := terminalWriteContext(parent)
		defer cancel()
		decision.Terminal = resolveRunTerminal(
			ctx, stateStore, convID, historyID, runID,
			decision.Terminal, "upstream_terminal",
		)
	}
	// Keep the winning business decision immutable while retaining observations
	// from a later transport failure in every terminal projection.
	if normalized.TransportDiagnostic != nil && decision.Terminal.TransportDiagnostic == nil {
		observed := *decision.Terminal
		observed.TransportDiagnostic = normalized.TransportDiagnostic
		decision.Terminal = &observed
	}
	decision.Event = runFinishedEvent(runID, *decision.Terminal)
	return decision
}

func requestUsesRunDecision(reqBody map[string]any) bool {
	executor, _ := reqBody["_chat_executor"].(string)
	return !isExternalChatProvider(executor)
}

func resolveCandidateRunTerminal(
	parent context.Context,
	stateStore state.Store,
	convID, historyID, runID string,
	candidate *RunTerminal,
	source string,
	useRunDecision bool,
) *RunTerminal {
	if !useRunDecision {
		return candidate
	}
	ctx, cancel := terminalWriteContext(parent)
	defer cancel()
	return resolveRunTerminal(ctx, stateStore, convID, historyID, runID, candidate, source)
}

func publishRuntimeChunk(
	reqCtx, storeCtx context.Context,
	w http.ResponseWriter,
	flusher http.Flusher,
	stateStore state.Store,
	convID, historyID string,
	seq int,
	event *ChatRuntimeEvent,
	performanceMetrics *RunPerformanceMetrics,
	toolCallTurns int,
	writeClient bool,
	execution ...*externalExecutionProjection,
) {
	chunk := &ChatChunkResponse{
		ConversationID:     convID,
		Seq:                int32(seq),
		HistoryID:          historyID,
		RuntimeEvent:       event,
		PerformanceMetrics: performanceMetrics,
	}
	if len(execution) > 0 {
		chunk.Execution = execution[0]
	}
	if event != nil && event.Type == RuntimeEventRunFinished {
		chunk.ToolCallTurns = &toolCallTurns
	}
	if writeClient && reqCtx.Err() == nil {
		writeSSEChunk(w, flusher, chunk)
	}
	if stateStore != nil {
		_ = appendChatChunk(storeCtx, stateStore, convID, historyID, chunk)
	}
}

func publishCapabilityDependency(
	reqCtx, storeCtx context.Context,
	w http.ResponseWriter,
	flusher http.Flusher,
	stateStore state.Store,
	convID, historyID string,
	seq int,
	dependency map[string]any,
	writeClient bool,
) {
	if dependency == nil {
		return
	}
	chunk := &ChatChunkResponse{
		ConversationID:       convID,
		Seq:                  int32(seq),
		HistoryID:            historyID,
		CapabilityDependency: dependency,
	}
	if writeClient && reqCtx.Err() == nil {
		writeSSEChunk(w, flusher, chunk)
	}
	if stateStore != nil {
		_ = appendChatChunk(storeCtx, stateStore, convID, historyID, chunk)
	}
}

func publishToolConfiguration(
	reqCtx, storeCtx context.Context,
	w http.ResponseWriter,
	flusher http.Flusher,
	stateStore state.Store,
	convID, historyID string,
	seq int,
	dependency map[string]any,
	writeClient bool,
) {
	if dependency == nil {
		return
	}
	chunk := &ChatChunkResponse{
		ConversationID:    convID,
		Seq:               int32(seq),
		HistoryID:         historyID,
		ToolConfiguration: dependency,
	}
	if writeClient && reqCtx.Err() == nil {
		writeSSEChunk(w, flusher, chunk)
	}
	if stateStore != nil {
		_ = appendChatChunk(storeCtx, stateStore, convID, historyID, chunk)
	}
}

func streamSingleAnswer(
	chatCtx, reqCtx context.Context,
	w http.ResponseWriter,
	flusher http.Flusher,
	db *gorm.DB,
	stateStore state.Store,
	baseURL string,
	reqBody map[string]any,
	convID, query, historyID string,
	target chatPersistTarget,
	historyExt json.RawMessage,
) {
	historyExt = archiveRegeneratedFailedRunAttempt(historyExt, target)
	historyExt = archiveRegeneratedTrafficAttempt(historyExt, target)
	seq := target.Seq
	runID, _ := reqBody["run_id"].(string)
	if strings.TrimSpace(runID) == "" {
		runID = newID("run_")
		reqBody["run_id"] = runID
	}
	outputOwner := newChatModelOutput(runID)
	var output chatOutputProjection
	historyExt = mergeModelOutputIntoExt(historyExt, nil)
	// Reuse the snapshot captured before handleStreamChat registered this run.
	if snapshot := forkConfigFromHistory(orm.ChatHistory{Ext: historyExt}); snapshot.Version != 1 || snapshot.RunID != runID {
		historyExt = mergeConversationConfigSnapshot(historyExt, reqBody)
	}
	usesCoreRun := requestUsesRunDecision(reqBody)
	useRunDecision := stateStore != nil && usesCoreRun
	if target.IsRegeneration && usesCoreRun {
		if err := claimChatHistoryRun(chatCtx, db, historyID, runID); err != nil {
			log.Logger.Error().Err(err).Str("conversation_id", convID).Str("history_id", historyID).
				Str("run_id", runID).Msg("failed to claim regenerated history for run")
			event := failedRunEvent(runID, "history_run_claim_failed", false)
			terminal, _ := event.Terminal()
			terminal = resolveCandidateRunTerminal(
				chatCtx, stateStore, convID, historyID, runID, terminal, "history_run_claim", useRunDecision,
			)
			event = runFinishedEvent(runID, *terminal)
			if stateStore != nil {
				statusCtx, cancel := terminalWriteContext(chatCtx)
				_ = setChatRuntimeStatus(statusCtx, stateStore, convID, historyID, terminal.Status, "", runID, terminal)
				cancel()
			}
			writeSSEChunk(w, flusher, &ChatChunkResponse{
				ConversationID: convID, Seq: int32(seq), HistoryID: historyID, RuntimeEvent: event,
			})
			return
		}
	}
	historyExt = mergeModelSwitchesIntoExt(historyExt, modelSwitchesFromBody(reqBody))
	ch, algorithmID, err := streamChatOutput(
		chatCtx, db, baseURL, reqBody, convID, historyID, query,
		target.Seq, historyExt, target.IsRegeneration,
	)
	if err != nil {
		runEvent := failedRunEvent(runID, "upstream_request_failed", false)
		terminal, _ := runEvent.Terminal()
		terminal = resolveCandidateRunTerminal(
			chatCtx, stateStore, convID, historyID, runID, terminal, "upstream_request", useRunDecision,
		)
		runEvent = runFinishedEvent(runID, *terminal)
		persisted := persistImmediateRunTerminal(chatCtx, db, convID, historyID, query, runID, target, historyExt, terminal)
		if stateStore != nil && persisted {
			statusCtx, cancel := terminalWriteContext(chatCtx)
			_ = setChatRuntimeStatus(statusCtx, stateStore, convID, historyID, terminal.Status, "", runID, terminal)
			cancel()
		}
		writeSSEChunk(w, flusher, &ChatChunkResponse{
			ConversationID: convID,
			Seq:            int32(seq),
			HistoryID:      historyID,
			RuntimeEvent:   runEvent,
		})
		return
	}
	if !useRunDecision && stateStore != nil {
		if err := setChatRuntimeStatus(chatCtx, stateStore, convID, historyID, "generating", "", runID, nil); err != nil {
			log.Logger.Warn().Err(err).Str("conversation_id", convID).Str("history_id", historyID).
				Str("run_id", runID).Msg("failed to project active external chat run to cache")
		}
	}
	isExternalRun := strings.HasPrefix(algorithmID, "external:")
	var toolCallTurns int
	var pendingAskPending any
	var pendingConversationIntent *IntentUpdatedEvent
	var exportTerminal *ChatRuntimeEvent
	historyExt = withChatExports(historyExt, nil)
	thinkStart := time.Now()
	var thinkingDurationS int64
	var runTerminal *RunTerminal
	var performanceMetrics *RunPerformanceMetrics
	var progressRowCount int64
	db.Model(&orm.ChatHistory{}).Where("id = ? AND run_id = ?", historyID, runID).Count(&progressRowCount)
	progressRowCreated := progressRowCount > 0 || (target.IsRegeneration && target.Existing != nil)
	var lastProgressPersistAt time.Time
	lastProgressResultSize := -1
	persistStreamProgress := func(force bool) error {
		historyExt = outputOwner.ext(historyExt, output, convID, historyID)
		committed := outputOwner.committed(output)
		partialResult := committed.rawResult()
		if !force && time.Since(lastProgressPersistAt) < 500*time.Millisecond &&
			len(partialResult)-lastProgressResultSize < 4096 {
			return nil
		}
		values := map[string]any{
			"algorithm_id":        algorithmID,
			"seq":                 seq,
			"raw_content":         query,
			"content":             query,
			"result":              partialResult,
			"thinking_duration_s": thinkingDurationS,
			"ext":                 historyExt,
			"run_id":              runID,
			"run_status":          "generating",
			"update_time":         time.Now(),
		}
		if outputOwner.enabled() {
			values["retrieval_result"] = marshalRetrievalResult(committed.sources)
		}
		if progressRowCreated {
			updated, err := updateOwnedChatHistory(chatCtx, db, historyID, runID, values)
			if err != nil || !updated {
				log.Logger.Warn().Err(err).Str("history_id", historyID).Msg("failed to persist stream progress")
				if err != nil {
					return err
				}
				return errors.New("stream run no longer owns history")
			}
			lastProgressPersistAt = time.Now()
			lastProgressResultSize = len(partialResult)
			return nil
		}
		now := time.Now()
		if err := db.Create(&orm.ChatHistory{
			ID: historyID, Seq: seq, ConversationID: convID, RawContent: query, Content: query, AlgorithmID: algorithmID,
			Result: partialResult, RetrievalResult: marshalRetrievalResult(committed.sources), ThinkingDurationS: thinkingDurationS, RunID: runID, RunStatus: "generating", Ext: historyExt,
			TimeMixin: orm.TimeMixin{CreateTime: now, UpdateTime: now},
		}).Error; err != nil {
			log.Logger.Warn().Err(err).Str("history_id", historyID).Msg("failed to create stream progress")
			return err
		}
		progressRowCreated = true
		lastProgressPersistAt = time.Now()
		lastProgressResultSize = len(partialResult)
		return nil
	}
	// Persist the run owner as soon as a steerable upstream stream is established.
	// External runs do not support steering and may be terminal replays; writing
	// progress here would incorrectly reopen them and change their terminal time.
	if !isExternalRun {
		persistStreamProgress(true)
	}
	persistOutputProgress := func(owner chatModelOutput, ext *json.RawMessage, selectionBody map[string]any) error {
		*ext = owner.ext(*ext, output, convID, historyID)
		committed := owner.committed(output)
		var retrieval json.RawMessage
		if owner.enabled() {
			retrieval = marshalRetrievalResult(committed.sources)
		}
		err := persistChatFallbackProgress(chatCtx, db, convID, historyID, runID, query, algorithmID, committed.rawResult(), seq, *ext, retrieval, selectionBody)
		if err == nil {
			progressRowCreated = true
		}
		return err
	}
	publishOutput := func(replace bool) {
		chunk := &ChatChunkResponse{ConversationID: convID, HistoryID: historyID, Seq: int32(seq), ModelOutput: outputOwner.metadata()}
		if replace {
			chunk = outputOwner.replacement(output, historyExt, convID, historyID, seq)
		}
		if reqCtx.Err() == nil {
			writeSSEChunk(w, flusher, chunk)
		}
		if stateStore != nil {
			ctx, cancel := terminalWriteContext(chatCtx)
			_ = appendChatChunk(ctx, stateStore, convID, historyID, chunk)
			cancel()
		}
	}
	initialChunk := &ChatChunkResponse{
		ModelOutput:       outputOwner.metadata(),
		ModelSwitches:     modelSwitchesFromBody(reqBody),
		ConversationID:    convID,
		Seq:               int32(seq),
		Message:           "",
		Delta:             "",
		HistoryID:         historyID,
		Sources:           nil,
		PromptQuestions:   []string{},
		ReasoningContent:  "",
		ThinkingDurationS: 0,
		ModelRoute:        chatModelRouteFromBody(reqBody),
	}
	if !usesCoreRun {
		initialChunk.ModelOutput = nil
		initialChunk.ModelRoute = nil
	}
	writeSSEChunk(w, flusher, initialChunk)
	if stateStore != nil {
		_ = appendChatChunk(chatCtx, stateStore, convID, historyID, initialChunk)
	}
	for d := range ch {
		accepted, outputErr := outputOwner.accept(d)
		if outputErr != nil {
			d.Err, d.ErrKind = outputErr, UpstreamStreamErrorProtocol
		}
		if d.Err == nil && accepted && len(d.SteeringApplied) > 0 {
			// The algorithm has joined the old call. No further old tokens can
			// arrive after this point; flush thinking before recording the offset.
			if output.pendingThink != "" {
				output.result += "<think>" + output.pendingThink + "</think>"
				output.pendingThink = ""
			}
			boundaryErr := resolveSteeringIDs(chatCtx, db, convID, historyID, runID, d.SteeringApplied)
			if boundaryErr == nil {
				output.appendCanonicalSteering(d.SteeringApplied)
				historyExt = withSteeringBoundary(historyExt, runID, len(output.result), d.SteeringApplied)
				boundaryErr = persistStreamProgress(true)
			}
			if boundaryErr != nil {
				log.Logger.Error().Err(boundaryErr).Str("history_id", historyID).Msg("failed to persist steering boundary")
				event := failedRunEvent(runID, "steering_persistence_failed", output.result != "")
				runTerminal, _ = event.Terminal()
				runTerminal = resolveCandidateRunTerminal(
					chatCtx, stateStore, convID, historyID, runID, runTerminal, "steering_persistence", useRunDecision,
				)
				event = runFinishedEvent(runID, *runTerminal)
				publishRuntimeChunk(reqCtx, chatCtx, w, flusher, stateStore, convID, historyID, seq, event, nil, toolCallTurns, true)
				break
			}
			chunk := &ChatChunkResponse{ConversationID: convID, Seq: int32(seq), HistoryID: historyID, SteeringApplied: d.SteeringApplied}
			if stateStore != nil {
				_ = appendChatChunk(chatCtx, stateStore, convID, historyID, chunk)
			}
			if reqCtx.Err() == nil {
				writeSSEChunk(w, flusher, chunk)
			}
			thinkStart = time.Now()
			thinkingDurationS = 0
			output.thinkingActive = false
			continue
		}
		if d.Err == nil && !accepted {
			continue
		}
		if d.Err == nil && len(d.CanonicalMessages) > 0 {
			output.appendCanonical(d.CanonicalMessages)
			if err := persistStreamProgress(true); err != nil {
				d.Err, d.ErrKind = err, UpstreamStreamErrorProtocol
			} else {
				// Canonical state belongs only to internal model replay, never
				// the public SSE stream or reconnect cache.
				continue
			}
		}
		toolCallTurns = observeToolCallTurns(toolCallTurns, d, runID)
		if d.Err != nil || d.RuntimeEvent != nil && d.RuntimeEvent.Type == RuntimeEventRunFinished {
			if outputOwner.rollback(&output) {
				publishOutput(true)
			}
		}
		if d.Err == nil && d.ModelOutput != nil && d.ModelOutput.Phase != "" && d.RuntimeEvent == nil {
			nextOwner, nextExt := outputOwner, historyExt
			nextOwner.apply(d.ModelOutput, &output)
			if err := persistOutputProgress(nextOwner, &nextExt, nil); err != nil {
				if outputOwner.rollback(&output) {
					publishOutput(true)
				}
				event := failedRunEvent(runID, "model_output_persist_failed", output.rawResult() != "")
				runTerminal, _ = event.Terminal()
				publishRuntimeChunk(reqCtx, chatCtx, w, flusher, stateStore, convID, historyID, seq, event, nil, toolCallTurns, true)
				break
			}
			outputOwner, historyExt = nextOwner, nextExt
			publishOutput(d.ModelOutput.Phase == "rollback")
			continue
		}
		if d.Err == nil && d.ExportSnapshot != nil {
			output.exportSnapshot = d.ExportSnapshot
		}
		partialOutput := output.result != "" || output.pendingThink != ""
		decision, handled := consumeRuntimeChunk(d, runID, partialOutput)
		if handled {
			fallbackState, _ := reqBody[chatModelFallbackBodyKey].(*chatFallbackState)
			fallbackEvent := decision.Event != nil && (decision.Event.Type == RuntimeEventModelSwitched || decision.Event.Type == RuntimeEventModelCallFinished || decision.Event.Type == RuntimeEventRunFinished && fallbackState != nil)
			if fallbackEvent {
				nextBody, nextExt, nextOwner := reqBody, historyExt, outputOwner
				if decision.Event.Type == RuntimeEventModelSwitched {
					nextBody = copyChatFallbackBody(reqBody)
				}
				accepted, eventErr := acceptChatFallbackEvent(nextBody, decision.Event, runID, &nextExt)
				if eventErr == nil && !accepted {
					continue
				}
				code := "model_fallback_protocol_error"
				if eventErr == nil {
					nextOwner.apply(d.ModelOutput, &output)
					var selectionBody map[string]any
					if decision.Event.Type == RuntimeEventModelSwitched {
						selectionBody = nextBody
					}
					eventErr = persistOutputProgress(nextOwner, &nextExt, selectionBody)
					if eventErr == nil {
						maps.Copy(reqBody, nextBody)
						historyExt, outputOwner = nextExt, nextOwner
					}
					code = "model_fallback_persist_failed"
				}
				if eventErr != nil {
					if outputOwner.rollback(&output) {
						publishOutput(true)
						partialOutput = output.rawResult() != ""
					}
					event := failedRunEvent(runID, code, partialOutput)
					terminal, _ := event.Terminal()
					decision = runtimeChunkDecision{Event: event, Terminal: terminal, Stop: true}
					fallbackEvent = false
				}
			}
			decision = resolveRuntimeChunkDecision(
				chatCtx, stateStore, convID, historyID, runID,
				decision, partialOutput, useRunDecision,
			)
			if decision.Terminal != nil {
				runTerminal = decision.Terminal
				performanceMetrics = decision.PerformanceMetrics
			}
			if output.exportSnapshot != nil && decision.Terminal != nil {
				exportTerminal = decision.Event
			} else if fallbackEvent {
				chunk := &ChatChunkResponse{ConversationID: convID, HistoryID: historyID, Seq: int32(seq), RuntimeEvent: decision.Event, ModelOutput: func() *ChatModelOutput {
					if decision.Terminal == nil {
						return d.ModelOutput
					}
					return nil
				}(), PerformanceMetrics: decision.PerformanceMetrics, ModelRoute: chatModelRouteFromBody(reqBody), ModelSwitches: modelSwitchesFromBody(reqBody), Execution: d.Execution}
				if decision.Terminal != nil {
					chunk.ToolCallTurns = &toolCallTurns
				}
				if reqCtx.Err() == nil {
					writeSSEChunk(w, flusher, chunk)
				}
				if stateStore != nil {
					_ = appendChatChunk(chatCtx, stateStore, convID, historyID, chunk)
				}
			} else {
				publishRuntimeChunk(reqCtx, chatCtx, w, flusher, stateStore, convID, historyID, seq, decision.Event, decision.PerformanceMetrics, toolCallTurns, true, d.Execution)
			}
			if decision.Stop {
				break
			}
			continue
		}
		if d.KnowledgeOperationResult != nil {
			historyExt = mergeKnowledgeOperation(historyExt, d.KnowledgeOperationResult)
			if err := persistKnowledgeOperation(chatCtx, db, convID, historyID, d.KnowledgeOperationResult); err != nil {
				log.Logger.Error().Err(err).Msg("persist knowledge operation")
			}
			chunk := &ChatChunkResponse{ConversationID: convID, HistoryID: historyID, Seq: int32(seq), KnowledgeOperationResult: d.KnowledgeOperationResult}
			if reqCtx.Err() == nil {
				writeSSEChunk(w, flusher, chunk)
			}
			if stateStore != nil {
				_ = appendChatChunk(chatCtx, stateStore, convID, historyID, chunk)
			}
			continue
		}
		if d.ArtifactCreated != nil {
			persistAndPublishConversationArtifact(
				chatCtx, reqCtx, w, flusher, db, stateStore, reqBody,
				convID, historyID, seq, d.ArtifactCreated,
			)
			continue
		}
		if d.ToolConfiguration != nil {
			publishToolConfiguration(
				reqCtx, chatCtx, w, flusher, stateStore, convID, historyID, seq,
				d.ToolConfiguration, true,
			)
			continue
		}
		if d.CapabilityDependency != nil {
			publishCapabilityDependency(
				reqCtx, chatCtx, w, flusher, stateStore, convID, historyID, seq,
				d.CapabilityDependency, true,
			)
			continue
		}
		if d.TaskCreated != nil {
			userIDForTask, _ := reqBody["user_id"].(string)
			workflowModeForTask := workflowModeFromReqBody(reqBody)
			notice, taskErr := handleTaskCreated(chatCtx, db, stateStore, convID, historyID, userIDForTask, d.TaskCreated, llmConfigFromBody(reqBody), toolConfigFromBody(reqBody), workflowModeForTask, inheritedTaskModelOrigin(reqBody))
			if taskErr != nil {
				failurePrefix := "TASK_START_FAILED: "
				if d.TaskCreated.AgentType == "workflow_step" {
					failurePrefix = "WORKFLOW_START_FAILED: "
				}
				failure := failurePrefix + taskErr.Error()
				output.text += failure
				output.result += failure
				if reqCtx.Err() == nil {
					writeSSEChunk(w, flusher, &ChatChunkResponse{
						ConversationID: convID,
						Seq:            int32(seq),
						HistoryID:      historyID,
						Delta:          failure,
					})
				}
				continue
			}
			if notice != nil {
				taskChunk := &ChatChunkResponse{
					ConversationID: convID,
					Seq:            int32(seq),
					HistoryID:      historyID,
					TaskCreated:    notice,
				}
				if reqCtx.Err() == nil {
					writeSSEChunk(w, flusher, taskChunk)
				}
				if stateStore != nil {
					_ = appendChatChunk(chatCtx, stateStore, convID, historyID, taskChunk)
					// Also write to the conversation-level events channel so the frontend
					// receives task_created notifications regardless of which history stream
					// is currently open (covers auto-advance internal requests).
					_ = AppendConvEvent(chatCtx, stateStore, convID, &ConvEvent{
						Type:    "task_created",
						Payload: notice,
					})
				}
			}
			continue
		}
		if d.AskPending != nil {
			pendingAskPending = d.AskPending
			askChunk := &ChatChunkResponse{
				ConversationID: convID,
				Seq:            int32(seq),
				HistoryID:      historyID,
				AskPending:     d.AskPending,
			}
			if reqCtx.Err() == nil {
				writeSSEChunk(w, flusher, askChunk)
			}
			if stateStore != nil {
				_ = appendChatChunk(chatCtx, stateStore, convID, historyID, askChunk)
				_ = AppendConvEvent(chatCtx, stateStore, convID, &ConvEvent{
					Type:    "ask_pending",
					Payload: d.AskPending,
				})
			}
			continue
		}
		if d.ToolLimitPending != nil {
			limitChunk := &ChatChunkResponse{
				ConversationID:   convID,
				Seq:              int32(seq),
				HistoryID:        historyID,
				ToolLimitPending: d.ToolLimitPending,
			}
			if reqCtx.Err() == nil {
				writeSSEChunk(w, flusher, limitChunk)
			}
			if stateStore != nil {
				_ = appendChatChunk(chatCtx, stateStore, convID, historyID, limitChunk)
			}
			continue
		}
		if d.IntentUpdated != nil {
			updated := handleIntentUpdated(chatCtx, db, stateStore, convID, d.IntentUpdated)
			if updated != nil {
				updated = intentForSteeringSegment(updated, output.result, historyExt, runID)
				pendingConversationIntent = updated
				historyExt = mergeIntentUpdatedIntoExt(historyExt, updated)
				intentChunk := &ChatChunkResponse{ConversationID: convID, Seq: int32(seq), HistoryID: historyID, IntentUpdated: updated}
				if reqCtx.Err() == nil {
					writeSSEChunk(w, flusher, intentChunk)
				}
				if stateStore != nil {
					_ = appendChatChunk(chatCtx, stateStore, convID, historyID, intentChunk)
				}
			}
			continue
		}
		if d.WorkflowPreflightUpdated != nil {
			handleWorkflowPreflightUpdated(chatCtx, db, convID, d.WorkflowPreflightUpdated)
			continue
		}
		if d.ModelContextUpdated != nil {
			handleModelContextUpdated(chatCtx, db, convID, d.ModelContextUpdated)
			continue
		}
		if d.Heartbeat {
			if output.thinkingActive || d.Execution != nil {
				nextDuration := elapsedThinkingSeconds(time.Since(thinkStart))
				if nextDuration != thinkingDurationS || d.Execution != nil {
					thinkingDurationS = nextDuration
					if output.thinkingActive {
						_ = persistStreamProgress(false)
					}
					thinkingChunk := &ChatChunkResponse{
						ConversationID: convID, Seq: int32(seq), HistoryID: historyID,
						ThinkingDurationS: thinkingDurationS,
						Execution:         d.Execution,
					}
					if reqCtx.Err() == nil {
						writeSSEChunk(w, flusher, thinkingChunk)
					}
					if stateStore != nil {
						_ = appendChatChunk(chatCtx, stateStore, convID, historyID, thinkingChunk)
					}
				}
			}
			continue
		}
		if d.ReasoningText != "" {
			output.thinkingActive = true
			previousThinking := ""
			if outputOwner.enabled() {
				previousThinking = strings.TrimSpace(output.pendingThink)
			}
			output.pendingThink += d.ReasoningText
			thinkingDurationS = elapsedThinkingSeconds(time.Since(thinkStart))
			persistStreamProgress(false)
			thinkingChunk := &ChatChunkResponse{
				ConversationID: convID, Seq: int32(seq), HistoryID: historyID,
				ModelOutput:       d.ModelOutput,
				ThinkingDurationS: thinkingDurationS,
			}
			if outputOwner.enabled() {
				nextThinking := strings.TrimSpace(output.pendingThink)
				thinkingChunk.ReasoningContent = nextThinking[len(previousThinking):]
				if previousThinking == "" && nextThinking != "" && extractThinkContent(output.result) != "" {
					thinkingChunk.ReasoningContent = "\n" + thinkingChunk.ReasoningContent
				}
			}
			if reqCtx.Err() == nil {
				writeSSEChunk(w, flusher, thinkingChunk)
			}
			if stateStore != nil {
				_ = appendChatChunk(chatCtx, stateStore, convID, historyID, thinkingChunk)
			}
			continue
		}
		hasToolPreview := strings.Contains(d.Text, "<tp") || strings.Contains(d.Text, "<trp")
		if hasToolPreview {
			output.thinkingActive = true
			thinkingDurationS = elapsedThinkingSeconds(time.Since(thinkStart))
			if strings.Contains(d.Text, "<trp") {
				output.sawToolResultPreview = true
			}
		} else if output.sawToolResultPreview && d.Text != "" {
			output.thinkingActive = false
		}
		if output.pendingThink != "" {
			thinkingDurationS = elapsedThinkingSeconds(time.Since(thinkStart))
			output.result += "<think>" + output.pendingThink + "</think>"
			output.pendingThink = ""
		}
		output.text += d.Text
		output.result += d.Text
		if !isExternalRun {
			_ = persistStreamProgress(false)
		}
		if len(d.Sources) > 0 {
			output.sources = d.Sources
		}
		deltaToSend := stripToolTags(d.Text)
		if !shouldEmitStreamFrame(deltaToSend, d.Sources) {
			continue
		}
		chunk := &ChatChunkResponse{
			ConversationID:        convID,
			Seq:                   int32(seq),
			Message:               "",
			Delta:                 deltaToSend,
			ModelOutput:           d.ModelOutput,
			HistoryID:             historyID,
			Sources:               output.sources,
			PromptQuestions:       []string{},
			ReasoningContent:      "",
			ThinkingDurationS:     thinkingDurationS,
			ExternalEventSequence: d.ExternalEventSequence,
			Execution:             d.Execution,
			ModelRoute:            chatModelRouteFromBody(reqBody),
		}
		if stateStore != nil {
			_ = appendChatChunk(chatCtx, stateStore, convID, historyID, chunk)
		}
		if reqCtx.Err() == nil {
			writeSSEChunk(w, flusher, chunk)
		}
	}
	if outputOwner.rollback(&output) {
		publishOutput(true)
	}
	historyExt = outputOwner.ext(historyExt, output, convID, historyID)
	if runTerminal == nil {
		var runEvent *ChatRuntimeEvent
		if chatCtx.Err() != nil {
			runEvent = cancelledRunEvent(runID, output.result != "" || output.pendingThink != "")
		} else {
			runEvent = failedRunEvent(runID, "missing_run_terminal", output.result != "" || output.pendingThink != "")
		}
		runTerminal, _ = runEvent.Terminal()
		runTerminal = resolveCandidateRunTerminal(
			chatCtx, stateStore, convID, historyID, runID, runTerminal, "core_fallback", useRunDecision,
		)
		runEvent = runFinishedEvent(runID, *runTerminal)
		runtimeChunk := &ChatChunkResponse{ConversationID: convID, Seq: int32(seq), HistoryID: historyID, RuntimeEvent: runEvent, ToolCallTurns: &toolCallTurns}
		if reqCtx.Err() == nil {
			writeSSEChunk(w, flusher, runtimeChunk)
		}
		if stateStore != nil {
			storeCtx, cancel := terminalWriteContext(chatCtx)
			_ = appendChatChunk(storeCtx, stateStore, convID, historyID, runtimeChunk)
			cancel()
		}
	}
	now := time.Now()
	retrievalResult := marshalRetrievalResult(output.sources)
	if output.pendingThink != "" {
		thinkingDurationS = elapsedThinkingSeconds(time.Since(thinkStart))
		output.result += "<think>" + output.pendingThink + "</think>"
	}
	exports := []ChatExport{}
	if output.exportSnapshot != nil {
		if runTerminal.Status == "completed" {
			exports = finalizeChatExports(output.exportSnapshot, convID, historyID, runID)
		}
		historyExt = withChatExports(historyExt, exports)
		output.text = output.exportSnapshot.Content
		output.result = replaceSteeringTailExport(output.result, historyExt, runID, output.text)
	}
	// Persist ask_pending into ext so the ask card survives page reload.
	if pendingAskPending != nil {
		historyExt = mergeAskPendingIntoExt(historyExt, pendingAskPending)
	}
	if pendingConversationIntent != nil {
		historyExt = mergeIntentUpdatedIntoExt(historyExt, pendingConversationIntent)
	}
	historyExt = taskcenter.WithNotificationCompletionTimeForRun(historyExt, now, runID)
	persistCtx, persistCancel := terminalWriteContext(chatCtx)
	defer persistCancel()
	persisted := false
	externalFinalized := isExternalRun
	if externalFinalized {
		var persistedHistory orm.ChatHistory
		persisted = db.Where("id = ? AND conversation_id = ? AND run_id = ?", historyID, convID, runID).
			Take(&persistedHistory).Error == nil
	}
	if !externalFinalized && target.IsRegeneration && target.Existing != nil {
		values := map[string]any{
			"algorithm_id":        algorithmID,
			"seq":                 seq,
			"raw_content":         query,
			"content":             query,
			"result":              output.result,
			"tool_call_turns":     toolCallTurns,
			"thinking_duration_s": thinkingDurationS,
			"retrieval_result":    retrievalResult,
			"feed_back":           0,
			"reason":              "",
			"expected_answer":     "",
			"ext":                 historyExt,
			"run_id":              runID,
			"run_status":          runTerminal.Status,
			"run_terminal":        terminalJSON(runTerminal),
			"create_time":         now,
			"update_time":         now,
		}
		updated, err := updateOwnedChatHistory(persistCtx, db, historyID, runID, values)
		if err != nil {
			log.Logger.Warn().Err(err).Str("conversation_id", convID).Str("history_id", historyID).Msg("failed to update stream chat history")
		} else if updated {
			persisted = true
			historyExt, _ = values["ext"].(json.RawMessage)
		}
	} else if !externalFinalized && progressRowCreated {
		values := map[string]any{
			"algorithm_id": algorithmID, "seq": seq, "raw_content": query, "content": query, "result": output.result,
			"tool_call_turns": toolCallTurns, "thinking_duration_s": thinkingDurationS,
			"retrieval_result": retrievalResult, "ext": historyExt, "update_time": now,
			"run_id": runID, "run_status": runTerminal.Status, "run_terminal": terminalJSON(runTerminal),
		}
		updated, err := updateOwnedChatHistory(persistCtx, db, historyID, runID, values)
		if err != nil {
			log.Logger.Warn().Err(err).Str("conversation_id", convID).Str("history_id", historyID).Msg("failed to finalize stream chat history")
		} else if updated {
			persisted = true
			historyExt, _ = values["ext"].(json.RawMessage)
		}
	} else if !externalFinalized {
		if err := createTerminalChatHistory(persistCtx, db, &orm.ChatHistory{
			ID:                historyID,
			Seq:               seq,
			ConversationID:    convID,
			AlgorithmID:       algorithmID,
			RawContent:        query,
			RetrievalResult:   retrievalResult,
			Content:           query,
			Result:            output.result,
			ToolCallTurns:     toolCallTurns,
			ThinkingDurationS: thinkingDurationS,
			RunID:             runID,
			RunStatus:         runTerminal.Status,
			RunTerminal:       terminalJSON(runTerminal),
			Ext:               historyExt,
			TimeMixin:         orm.TimeMixin{CreateTime: now, UpdateTime: now},
		}); err != nil {
			log.Logger.Warn().Err(err).Str("conversation_id", convID).Str("history_id", historyID).Msg("failed to save stream chat history")
		} else {
			persisted = true
		}
	}
	if output.exportSnapshot != nil {
		visibleExports := exports
		if !persisted {
			visibleExports = []ChatExport{}
		}
		finalChunk := &ChatChunkResponse{ConversationID: convID, HistoryID: historyID, Seq: int32(seq),
			Delta: output.exportSnapshot.Content, DeltaMode: ChatDeltaModeReplace, Exports: &visibleExports, ModelRoute: chatModelRouteFromBody(reqBody), ModelSwitches: modelSwitchesFromBody(reqBody)}
		if outputOwner.enabled() {
			finalChunk.Delta = stripThinkTags(stripToolTags(steeringTail(output.result, historyExt, runID)))
			finalChunk.Sources = output.sources
		}
		if reqCtx.Err() == nil {
			writeSSEChunk(w, flusher, finalChunk)
		}
		if stateStore != nil {
			_ = appendChatChunk(persistCtx, stateStore, convID, historyID, finalChunk)
		}
		if exportTerminal != nil {
			publishRuntimeChunk(reqCtx, persistCtx, w, flusher, stateStore, convID, historyID, seq,
				exportTerminal, performanceMetrics, toolCallTurns, true)
		}
	}
	finalStatus := runTerminal.Status
	if persisted && AcademicConversationUpdated != nil {
		AcademicConversationUpdated(persistCtx, db, convID)
	}
	if persisted {
		if err := taskcenter.FinalizeScheduledConversation(persistCtx, db, convID); err != nil {
			log.Logger.Warn().Str("conversation_id", convID).Msg("scheduled_result_finalization_failed")
		}
	}
	if stateStore != nil && persisted {
		statusCtx, cancel := terminalWriteContext(chatCtx)
		_ = setChatRuntimeStatus(statusCtx, stateStore, convID, historyID, finalStatus, stripToolTags(output.text), runID, runTerminal)
		cancel()
	}
	if persisted && !externalFinalized {
		persistSuccessfulChatModel(chatCtx, db, userIDFromChatRequestBody(reqBody), convID, runID, reqBody, runTerminal)
		db.Model(&orm.Conversation{}).Where("id = ?", convID).Update("updated_at", now)
		touchConversationParent(context.Background(), db, convID, now)
		// Reaching this point means the upstream SSE channel has closed and the
		// final history payload was persisted. Intermediate thinking persistence
		// never reaches this update.
		if err := taskcenter.FinalizeBackgroundExecution(persistCtx, db, convID, historyID, runID); err != nil {
			log.Logger.Warn().Err(err).Str("conversation_id", convID).Msg("failed to finish background task after SSE close")
		}
	}
	if persisted && !externalFinalized && !target.IsRegeneration {
		db.Model(&orm.Conversation{}).Where("id = ?", convID).UpdateColumn("chat_times", gorm.Expr("chat_times + ?", 1))
	}
	if persisted && !externalFinalized {
		if performanceMetrics != nil {
			if err := persistRunPerformance(chatCtx, db, runPerformanceRecord{
				RunID: runID, ConversationID: convID, HistoryID: historyID,
				UserID: userIDFromChatRequestBody(reqBody), Status: runTerminal.Status,
				ObservedAt: now, Metrics: performanceMetrics,
			}); err != nil {
				log.Logger.Warn().Err(err).Str("conversation_id", convID).Str("history_id", historyID).
					Str("run_id", runID).Msg("failed to persist chat run performance")
			}
		}
		recordConversationIdleActivity(context.Background(), db, stateStore, convID, userIDFromChatRequestBody(reqBody), historyID, query, stripToolTags(output.text), now)
	}
	if persisted && !externalFinalized && runTerminal.Status == "failed" {
		if err := workflow.RecoverNativeChatAfterFailure(persistCtx, db, stateStore, convID, historyID); err != nil {
			log.Logger.Error().Err(err).Str("conversation_id", convID).Msg("failed to recover native workflow after Chat failure")
		}
	}
}

func persistImmediateRunTerminal(
	ctx context.Context,
	db *gorm.DB,
	convID, historyID, query, runID string,
	target chatPersistTarget,
	historyExt json.RawMessage,
	terminal *RunTerminal,
) bool {
	if db == nil || terminal == nil {
		return false
	}
	if cursor := modelOutputFromExt(historyExt); cursor != nil && cursor.RunID != runID {
		historyExt = mergeModelOutputIntoExt(historyExt, nil)
	}
	defer notifyConversationTitle(db, convID)
	ctx, cancel := terminalWriteContext(ctx)
	defer cancel()
	now := time.Now()
	historyExt = taskcenter.WithNotificationCompletionTimeForRun(historyExt, now, runID)
	finalizeBackground := func(ext json.RawMessage) {
		if err := taskcenter.FinalizeBackgroundExecution(ctx, db, convID, historyID, runID); err != nil {
			log.Logger.Warn().Err(err).Str("conversation_id", convID).Msg("failed to finish background task after immediate terminal")
		}
	}
	values := map[string]any{
		"seq": target.Seq, "raw_content": query, "content": query, "result": "",
		"run_id": runID, "run_status": terminal.Status, "run_terminal": terminalJSON(terminal),
		"ext": historyExt, "update_time": now,
	}
	var count int64
	if err := db.WithContext(ctx).Model(&orm.ChatHistory{}).Where("id = ?", historyID).Count(&count).Error; err != nil {
		return false
	}
	if count > 0 {
		values["create_time"] = now
		updated, err := updateOwnedChatHistory(ctx, db, historyID, runID, values)
		if err != nil {
			log.Logger.Warn().Err(err).Str("history_id", historyID).Msg("failed to persist immediate run terminal")
		} else if updated {
			finalizeBackground(values["ext"].(json.RawMessage))
		}
		return updated
	}
	history := orm.ChatHistory{
		ID: historyID, Seq: target.Seq, ConversationID: convID, RawContent: query, Content: query,
		RunID: runID, RunStatus: terminal.Status, RunTerminal: terminalJSON(terminal), Ext: historyExt,
		TimeMixin: orm.TimeMixin{CreateTime: now, UpdateTime: now},
	}
	if err := createTerminalChatHistory(ctx, db, &history); err != nil {
		log.Logger.Warn().Err(err).Str("history_id", historyID).Msg("failed to persist immediate run terminal")
		return false
	}
	finalizeBackground(history.Ext)
	return true
}

// persistAndPublishConversationArtifact is the shared main-Agent artifact path
// for single-answer and multi-answer streams. Persist first so every client
// notification refers to an artifact that is already queryable after refresh.
func persistAndPublishConversationArtifact(
	chatCtx, reqCtx context.Context,
	w http.ResponseWriter,
	flusher http.Flusher,
	db *gorm.DB,
	stateStore state.Store,
	reqBody map[string]any,
	convID, historyID string,
	seq int,
	event *ArtifactCreatedEvent,
) {
	userID := userIDFromChatRequestBody(reqBody)
	if userID == "" {
		userID = "0"
	}
	notice, err := persistConversationArtifact(
		chatCtx, db, convID, historyID, userID, event,
	)
	if err != nil {
		log.Logger.Error().Err(err).Str("conversation_id", convID).
			Str("history_id", historyID).Msg("persist main chat artifact failed")
		return
	}
	chunk := &ChatChunkResponse{
		ConversationID:  convID,
		Seq:             int32(seq),
		HistoryID:       historyID,
		ArtifactCreated: notice,
	}
	if reqCtx.Err() == nil {
		writeSSEChunk(w, flusher, chunk)
	}
	if stateStore != nil {
		_ = appendChatChunk(chatCtx, stateStore, convID, historyID, chunk)
		_ = AppendConvEvent(chatCtx, stateStore, convID, &ConvEvent{
			Type: "artifact_created", Payload: notice,
		})
	}
}

func streamDualAnswer(
	chatCtx, reqCtx context.Context,
	w http.ResponseWriter,
	flusher http.Flusher,
	db *gorm.DB,
	stateStore state.Store,
	baseURL string,
	reqBody map[string]any,
	convID, query, historyID, secondaryHistoryID string,
	target chatPersistTarget,
	historyExt json.RawMessage,
) {
	var primaryToolCallTurns, secondaryToolCallTurns int
	snapshots := map[string]*ChatExportSnapshot{}
	terminals := map[string]*ChatRuntimeEvent{}
	envInputRequests := map[string]bool{}
	envInputNotice := "\n\n此输入请求尚未保存环境变量。双回答模式暂不支持安全输入卡片，请切换到单回答后重新发送配置请求；用户级变量也可在设置的环境变量页配置。\n\n"
	if common.NormalizeLocale(w.Header().Get("Content-Language")) == common.LocaleEnUS {
		envInputNotice = "\n\nThis input request has not saved an environment variable. Secure input cards are not supported in dual-answer mode. Switch to single-answer mode and send the configuration request again, or configure user-level variables in Settings > Environment variables.\n\n"
	}
	historyExt = withChatExports(historyExt, nil)
	publishDualRuntime := func(reqCtx, chatCtx context.Context, w http.ResponseWriter, flusher http.Flusher,
		stateStore state.Store, convID, hid string, seq int, event *ChatRuntimeEvent, metrics *RunPerformanceMetrics, live bool) {
		if snapshots[hid] != nil && event != nil && event.Type == RuntimeEventRunFinished {
			terminals[hid] = event
			return
		}
		toolCallTurns := primaryToolCallTurns
		if hid == secondaryHistoryID {
			toolCallTurns = secondaryToolCallTurns
		}
		publishRuntimeChunk(reqCtx, chatCtx, w, flusher, stateStore, convID, hid, seq, event, metrics, toolCallTurns, live)
	}
	seq := target.Seq
	primaryRunID, _ := reqBody["run_id"].(string)
	secondaryRunID, _ := reqBody["secondary_run_id"].(string)
	primaryCh, _, err1 := StreamChatUpstream(chatCtx, baseURL, reqBody)
	secondaryReq := make(map[string]any)
	for k, v := range reqBody {
		secondaryReq[k] = v
	}
	secondaryReq["run_id"], secondaryReq["history_id"] = secondaryRunID, secondaryHistoryID
	delete(secondaryReq, "secondary_run_id")
	if sc, ok := secondaryReq["filters"].(map[string]any); ok {
		copy := map[string]any{}
		for key, value := range sc {
			copy[key] = value
		}
		copy["kb_id"] = nil
		secondaryReq["filters"] = copy
	}
	secondaryCh, _, err2 := StreamChatUpstream(chatCtx, baseURL, secondaryReq)
	if err1 != nil {
		primaryCh = nil
	}
	if err2 != nil {
		secondaryCh = nil
	}
	modelRoute := chatModelRouteFromBody(reqBody)
	writeSSEChunk(w, flusher, map[string]any{"conversation_id": convID, "seq": seq, "delta": "", "history_id": historyID, "model_route": modelRoute})
	writeSSEChunk(w, flusher, map[string]any{"conversation_id": convID, "seq": seq, "delta": "", "history_id": secondaryHistoryID, "model_route": modelRoute})
	if stateStore != nil {
		_ = appendChatChunk(chatCtx, stateStore, convID, historyID, &ChatChunkResponse{ConversationID: convID, Seq: int32(seq), HistoryID: historyID, ModelRoute: modelRoute})
		_ = appendChatChunk(chatCtx, stateStore, convID, secondaryHistoryID, &ChatChunkResponse{ConversationID: convID, Seq: int32(seq), HistoryID: secondaryHistoryID, ModelRoute: modelRoute})
	}

	var primaryText, secondaryText string
	var primaryResult, secondaryResult string
	var primarySources, secondarySources []any
	var primaryPendingThink, secondaryPendingThink string
	var primaryTerminal, secondaryTerminal *RunTerminal
	var primaryPerformance, secondaryPerformance *RunPerformanceMetrics
	thinkStart := time.Now()
	var primaryThinkingDurationS, secondaryThinkingDurationS int64
	var primaryCount, secondaryCount int64
	db.Model(&orm.MultiAnswersChatHistory{}).Where("id = ? AND run_id = ?", historyID, primaryRunID).Count(&primaryCount)
	db.Model(&orm.MultiAnswersChatHistory{}).Where("id = ? AND run_id = ?", secondaryHistoryID, secondaryRunID).Count(&secondaryCount)
	primaryProgressCreated, secondaryProgressCreated := primaryCount > 0, secondaryCount > 0
	canonicalOutputs := map[string]*canonicalOutput{
		historyID:          {owner: newChatModelOutput(primaryRunID)},
		secondaryHistoryID: {owner: newChatModelOutput(secondaryRunID)},
	}
	persistProgress := func(id, runID, result, pending string, duration int64, created *bool) {
		ext := canonicalOutputs[id].ext(historyExt)
		partialResult := result
		if pending != "" {
			partialResult += "<think>" + pending + "</think>"
		}
		if *created {
			_, _ = updateOwnedMultiAnswerHistory(chatCtx, db, id, runID, map[string]any{
				"result": partialResult, "thinking_duration_s": duration, "update_time": time.Now(), "ext": ext,
			})
			return
		}
		now := time.Now()
		if err := db.Create(&orm.MultiAnswersChatHistory{
			ID: id, Seq: seq, ConversationID: convID, RawContent: query, Content: query,
			Result: partialResult, ThinkingDurationS: duration, RunID: runID, RunStatus: "generating", Ext: ext,
			TimeMixin: orm.TimeMixin{CreateTime: now, UpdateTime: now},
		}).Error; err == nil {
			*created = true
		}
	}
	primaryDone := primaryCh == nil
	secondaryDone := secondaryCh == nil
	appendPrimary := func(delta, reasoning string, sources []any) {
		if len(sources) > 0 {
			primarySources = sources
		}
		if reasoning != "" {
			primaryPendingThink += reasoning
			primaryThinkingDurationS = int64(time.Since(thinkStart).Seconds())
			persistProgress(historyID, primaryRunID, primaryResult, primaryPendingThink, primaryThinkingDurationS, &primaryProgressCreated)
			if reqCtx.Err() == nil {
				writeSSEChunk(w, flusher, map[string]any{"conversation_id": convID, "seq": seq, "history_id": historyID, "thinking_duration_s": primaryThinkingDurationS})
			}
			return
		}
		if primaryPendingThink != "" {
			primaryResult += "<think>" + primaryPendingThink + "</think>"
			primaryPendingThink = ""
		}
		primaryText += delta
		primaryResult += delta
		delta = stripToolTags(delta)
		if !shouldEmitStreamFrame(delta, sources) {
			return
		}
		if reqCtx.Err() == nil {
			writeSSEChunk(w, flusher, map[string]any{
				"conversation_id": convID, "seq": seq, "delta": delta, "history_id": historyID,
				"sources": sources, "model_route": modelRoute,
			})
		}
		if stateStore != nil {
			_ = appendChatChunk(chatCtx, stateStore, convID, historyID, &ChatChunkResponse{
				ConversationID: convID, Seq: int32(seq), Delta: delta, HistoryID: historyID,
				ReasoningContent: "", Sources: sources, ModelRoute: modelRoute,
			})
		}
	}
	appendSecondary := func(delta, reasoning string, sources []any) {
		if len(sources) > 0 {
			secondarySources = sources
		}
		if reasoning != "" {
			secondaryPendingThink += reasoning
			secondaryThinkingDurationS = int64(time.Since(thinkStart).Seconds())
			persistProgress(secondaryHistoryID, secondaryRunID, secondaryResult, secondaryPendingThink, secondaryThinkingDurationS, &secondaryProgressCreated)
			if reqCtx.Err() == nil {
				writeSSEChunk(w, flusher, map[string]any{"conversation_id": convID, "seq": seq, "history_id": secondaryHistoryID, "thinking_duration_s": secondaryThinkingDurationS})
			}
			return
		}
		if secondaryPendingThink != "" {
			secondaryResult += "<think>" + secondaryPendingThink + "</think>"
			secondaryPendingThink = ""
		}
		secondaryText += delta
		secondaryResult += delta
		delta = stripToolTags(delta)
		if !shouldEmitStreamFrame(delta, sources) {
			return
		}
		if reqCtx.Err() == nil {
			writeSSEChunk(w, flusher, map[string]any{
				"conversation_id": convID, "seq": seq, "delta": delta, "history_id": secondaryHistoryID,
				"sources": sources, "model_route": modelRoute,
			})
		}
		if stateStore != nil {
			_ = appendChatChunk(chatCtx, stateStore, convID, secondaryHistoryID, &ChatChunkResponse{
				ConversationID: convID, Seq: int32(seq), Delta: delta, HistoryID: secondaryHistoryID,
				ReasoningContent: "", Sources: sources, ModelRoute: modelRoute,
			})
		}
	}
	handleCanonical := func(chunk *UpstreamStreamChunk, primary bool) bool {
		id := secondaryHistoryID
		if primary {
			id = historyID
		}
		if err := canonicalOutputs[id].consume(*chunk); err != nil && chunk.Err == nil {
			chunk.Err, chunk.ErrKind = err, UpstreamStreamErrorProtocol
		}
		private := len(chunk.CanonicalMessages) > 0 && chunk.Err == nil
		if private || chunk.ModelOutput != nil && chunk.ModelOutput.Phase != "" {
			if primary {
				persistProgress(historyID, primaryRunID, primaryResult, primaryPendingThink, primaryThinkingDurationS, &primaryProgressCreated)
			} else {
				persistProgress(secondaryHistoryID, secondaryRunID, secondaryResult, secondaryPendingThink, secondaryThinkingDurationS, &secondaryProgressCreated)
			}
		}
		return private
	}
	for !primaryDone || !secondaryDone {
		select {
		case d, ok := <-primaryCh:
			if !ok {
				primaryDone = true
				primaryCh = nil
				continue
			}
			if handleCanonical(&d, true) {
				continue
			}
			if d.AskPending != nil && d.AskPending.EnvInput != nil {
				envInputRequests[historyID] = true
				appendPrimary(envInputNotice, "", nil)
				continue
			}
			if d.ExportSnapshot != nil {
				snapshots[historyID] = d.ExportSnapshot
			}
			primaryToolCallTurns = observeToolCallTurns(primaryToolCallTurns, d, primaryRunID)
			partialOutput := primaryResult != "" || primaryPendingThink != ""
			if decision, handled := consumeRuntimeChunk(d, primaryRunID, partialOutput); handled {
				decision = resolveRuntimeChunkDecision(
					chatCtx, stateStore, convID, historyID, primaryRunID,
					decision, partialOutput, true,
				)
				if decision.Terminal != nil {
					primaryTerminal = decision.Terminal
					primaryPerformance = decision.PerformanceMetrics
				}
				publishDualRuntime(
					reqCtx, chatCtx, w, flusher, stateStore, convID, historyID, seq,
					decision.Event, decision.PerformanceMetrics, true,
				)
				if decision.Stop {
					primaryDone = true
					primaryCh = nil
				}
				continue
			}
			if d.ArtifactCreated != nil {
				persistAndPublishConversationArtifact(
					chatCtx, reqCtx, w, flusher, db, stateStore, reqBody,
					convID, historyID, seq, d.ArtifactCreated,
				)
				continue
			}
			if d.ToolConfiguration != nil {
				publishToolConfiguration(
					reqCtx, chatCtx, w, flusher, stateStore, convID, historyID, seq,
					d.ToolConfiguration, true,
				)
				continue
			}
			if d.CapabilityDependency != nil {
				publishCapabilityDependency(
					reqCtx, chatCtx, w, flusher, stateStore, convID, historyID, seq,
					d.CapabilityDependency, true,
				)
				continue
			}
			appendPrimary(d.Text, d.ReasoningText, d.Sources)
		case d, ok := <-secondaryCh:
			if !ok {
				secondaryDone = true
				secondaryCh = nil
				continue
			}
			if handleCanonical(&d, false) {
				continue
			}
			if d.AskPending != nil && d.AskPending.EnvInput != nil {
				envInputRequests[secondaryHistoryID] = true
				appendSecondary(envInputNotice, "", nil)
				continue
			}
			if d.ExportSnapshot != nil {
				snapshots[secondaryHistoryID] = d.ExportSnapshot
			}
			secondaryToolCallTurns = observeToolCallTurns(secondaryToolCallTurns, d, secondaryRunID)
			partialOutput := secondaryResult != "" || secondaryPendingThink != ""
			if decision, handled := consumeRuntimeChunk(d, secondaryRunID, partialOutput); handled {
				decision = resolveRuntimeChunkDecision(
					chatCtx, stateStore, convID, secondaryHistoryID, secondaryRunID,
					decision, partialOutput, true,
				)
				if decision.Terminal != nil {
					secondaryTerminal = decision.Terminal
					secondaryPerformance = decision.PerformanceMetrics
				}
				publishDualRuntime(
					reqCtx, chatCtx, w, flusher, stateStore, convID, secondaryHistoryID, seq,
					decision.Event, decision.PerformanceMetrics, true,
				)
				if decision.Stop {
					secondaryDone = true
					secondaryCh = nil
				}
				continue
			}
			if d.ArtifactCreated != nil {
				persistAndPublishConversationArtifact(
					chatCtx, reqCtx, w, flusher, db, stateStore, reqBody,
					convID, secondaryHistoryID, seq, d.ArtifactCreated,
				)
				continue
			}
			if d.ToolConfiguration != nil {
				publishToolConfiguration(
					reqCtx, chatCtx, w, flusher, stateStore, convID, secondaryHistoryID, seq,
					d.ToolConfiguration, true,
				)
				continue
			}
			if d.CapabilityDependency != nil {
				publishCapabilityDependency(
					reqCtx, chatCtx, w, flusher, stateStore, convID, secondaryHistoryID, seq,
					d.CapabilityDependency, true,
				)
				continue
			}
			appendSecondary(d.Text, d.ReasoningText, d.Sources)
		case <-reqCtx.Done():
			bg := chatCtx
			for !primaryDone || !secondaryDone {
				select {
				case d, ok := <-primaryCh:
					if !ok {
						primaryDone = true
						primaryCh = nil
					} else {
						if handleCanonical(&d, true) {
							continue
						}
						if d.AskPending != nil && d.AskPending.EnvInput != nil {
							envInputRequests[historyID] = true
							appendPrimary(envInputNotice, "", nil)
							continue
						}
						if d.ExportSnapshot != nil {
							snapshots[historyID] = d.ExportSnapshot
						}
						primaryToolCallTurns = observeToolCallTurns(primaryToolCallTurns, d, primaryRunID)
						partialOutput := primaryResult != "" || primaryPendingThink != ""
						if decision, handled := consumeRuntimeChunk(d, primaryRunID, partialOutput); handled {
							decision = resolveRuntimeChunkDecision(
								bg, stateStore, convID, historyID, primaryRunID,
								decision, partialOutput, true,
							)
							if decision.Terminal != nil {
								primaryTerminal = decision.Terminal
								primaryPerformance = decision.PerformanceMetrics
							}
							publishDualRuntime(
								reqCtx, bg, w, flusher, stateStore, convID, historyID, seq,
								decision.Event, decision.PerformanceMetrics, false,
							)
							if decision.Stop {
								primaryDone = true
								primaryCh = nil
							}
							continue
						}
						if len(d.Sources) > 0 {
							primarySources = d.Sources
						}
						if d.ArtifactCreated != nil {
							persistAndPublishConversationArtifact(
								bg, reqCtx, w, flusher, db, stateStore, reqBody,
								convID, historyID, seq, d.ArtifactCreated,
							)
							continue
						}
						if d.ToolConfiguration != nil {
							publishToolConfiguration(
								reqCtx, bg, w, flusher, stateStore, convID, historyID, seq,
								d.ToolConfiguration, false,
							)
							continue
						}
						if d.CapabilityDependency != nil {
							publishCapabilityDependency(
								reqCtx, bg, w, flusher, stateStore, convID, historyID, seq,
								d.CapabilityDependency, false,
							)
							continue
						}
						if d.ReasoningText != "" {
							primaryPendingThink += d.ReasoningText
							primaryThinkingDurationS = int64(time.Since(thinkStart).Seconds())
							persistProgress(historyID, primaryRunID, primaryResult, primaryPendingThink, primaryThinkingDurationS, &primaryProgressCreated)
							continue
						}
						if primaryPendingThink != "" {
							primaryResult += "<think>" + primaryPendingThink + "</think>"
							primaryPendingThink = ""
						}
						primaryText += d.Text
						primaryResult += d.Text
						delta := stripToolTags(d.Text)
						if !shouldEmitStreamFrame(delta, d.Sources) {
							continue
						}
						if stateStore != nil {
							_ = appendChatChunk(bg, stateStore, convID, historyID, &ChatChunkResponse{
								ConversationID: convID, Seq: int32(seq), Delta: delta, HistoryID: historyID,
								ReasoningContent: "", Sources: d.Sources,
							})
						}
					}
				case d, ok := <-secondaryCh:
					if !ok {
						secondaryDone = true
						secondaryCh = nil
					} else {
						if handleCanonical(&d, false) {
							continue
						}
						if d.AskPending != nil && d.AskPending.EnvInput != nil {
							envInputRequests[secondaryHistoryID] = true
							appendSecondary(envInputNotice, "", nil)
							continue
						}
						if d.ExportSnapshot != nil {
							snapshots[secondaryHistoryID] = d.ExportSnapshot
						}
						secondaryToolCallTurns = observeToolCallTurns(secondaryToolCallTurns, d, secondaryRunID)
						partialOutput := secondaryResult != "" || secondaryPendingThink != ""
						if decision, handled := consumeRuntimeChunk(d, secondaryRunID, partialOutput); handled {
							decision = resolveRuntimeChunkDecision(
								bg, stateStore, convID, secondaryHistoryID, secondaryRunID,
								decision, partialOutput, true,
							)
							if decision.Terminal != nil {
								secondaryTerminal = decision.Terminal
								secondaryPerformance = decision.PerformanceMetrics
							}
							publishDualRuntime(
								reqCtx, bg, w, flusher, stateStore, convID, secondaryHistoryID, seq,
								decision.Event, decision.PerformanceMetrics, false,
							)
							if decision.Stop {
								secondaryDone = true
								secondaryCh = nil
							}
							continue
						}
						if len(d.Sources) > 0 {
							secondarySources = d.Sources
						}
						if d.ArtifactCreated != nil {
							persistAndPublishConversationArtifact(
								bg, reqCtx, w, flusher, db, stateStore, reqBody,
								convID, secondaryHistoryID, seq, d.ArtifactCreated,
							)
							continue
						}
						if d.ToolConfiguration != nil {
							publishToolConfiguration(
								reqCtx, bg, w, flusher, stateStore, convID, secondaryHistoryID, seq,
								d.ToolConfiguration, false,
							)
							continue
						}
						if d.CapabilityDependency != nil {
							publishCapabilityDependency(
								reqCtx, bg, w, flusher, stateStore, convID, secondaryHistoryID, seq,
								d.CapabilityDependency, false,
							)
							continue
						}
						if d.ReasoningText != "" {
							secondaryPendingThink += d.ReasoningText
							secondaryThinkingDurationS = int64(time.Since(thinkStart).Seconds())
							persistProgress(secondaryHistoryID, secondaryRunID, secondaryResult, secondaryPendingThink, secondaryThinkingDurationS, &secondaryProgressCreated)
							continue
						}
						if secondaryPendingThink != "" {
							secondaryResult += "<think>" + secondaryPendingThink + "</think>"
							secondaryPendingThink = ""
						}
						secondaryText += d.Text
						secondaryResult += d.Text
						delta := stripToolTags(d.Text)
						if !shouldEmitStreamFrame(delta, d.Sources) {
							continue
						}
						if stateStore != nil {
							_ = appendChatChunk(bg, stateStore, convID, secondaryHistoryID, &ChatChunkResponse{
								ConversationID: convID, Seq: int32(seq), Delta: delta, HistoryID: secondaryHistoryID,
								ReasoningContent: "", Sources: d.Sources,
							})
						}
					}
				}
			}
			goto dualPersist
		}
	}
dualPersist:
	now := time.Now()
	if primaryPendingThink != "" {
		primaryResult += "<think>" + primaryPendingThink + "</think>"
	}
	if secondaryPendingThink != "" {
		secondaryResult += "<think>" + secondaryPendingThink + "</think>"
	}
	if primaryTerminal == nil {
		partialOutput := primaryResult != ""
		var event *ChatRuntimeEvent
		if chatCtx.Err() != nil {
			event = cancelledRunEvent(primaryRunID, partialOutput)
		} else {
			event = failedRunEvent(primaryRunID, "missing_run_terminal", partialOutput)
		}
		primaryTerminal, _ = event.Terminal()
		primaryTerminal = resolveCandidateRunTerminal(
			chatCtx, stateStore, convID, historyID, primaryRunID, primaryTerminal, "core_fallback", true,
		)
		event = runFinishedEvent(primaryRunID, *primaryTerminal)
		chunk := &ChatChunkResponse{ConversationID: convID, Seq: int32(seq), HistoryID: historyID, RuntimeEvent: event, ToolCallTurns: &primaryToolCallTurns}
		if reqCtx.Err() == nil {
			writeSSEChunk(w, flusher, chunk)
		}
		if stateStore != nil {
			storeCtx, cancel := terminalWriteContext(chatCtx)
			_ = appendChatChunk(storeCtx, stateStore, convID, historyID, chunk)
			cancel()
		}
	}
	if secondaryTerminal == nil {
		partialOutput := secondaryResult != ""
		var event *ChatRuntimeEvent
		if chatCtx.Err() != nil {
			event = cancelledRunEvent(secondaryRunID, partialOutput)
		} else {
			event = failedRunEvent(secondaryRunID, "missing_run_terminal", partialOutput)
		}
		secondaryTerminal, _ = event.Terminal()
		secondaryTerminal = resolveCandidateRunTerminal(
			chatCtx, stateStore, convID, secondaryHistoryID, secondaryRunID, secondaryTerminal, "core_fallback", true,
		)
		event = runFinishedEvent(secondaryRunID, *secondaryTerminal)
		chunk := &ChatChunkResponse{ConversationID: convID, Seq: int32(seq), HistoryID: secondaryHistoryID, RuntimeEvent: event, ToolCallTurns: &secondaryToolCallTurns}
		if reqCtx.Err() == nil {
			writeSSEChunk(w, flusher, chunk)
		}
		if stateStore != nil {
			storeCtx, cancel := terminalWriteContext(chatCtx)
			_ = appendChatChunk(storeCtx, stateStore, convID, secondaryHistoryID, chunk)
			cancel()
		}
	}
	finalizeExport := func(hid, runID string, result *string, text *string, terminal *RunTerminal) json.RawMessage {
		snapshot := snapshots[hid]
		if snapshot == nil {
			return historyExt
		}
		exports := []ChatExport{}
		if terminal.Status == "completed" {
			exports = finalizeChatExports(snapshot, convID, hid, runID)
		}
		if envInputRequests[hid] {
			// Preserve the notice across the final replacement without duplicating it in history.
			*result = strings.ReplaceAll(*result, envInputNotice, "")
			snapshot.Content += envInputNotice
		}
		*text = snapshot.Content
		*result = replaceChatExportResult(*result, snapshot.Content)
		return withChatExports(historyExt, exports)
	}
	primaryExt := finalizeExport(historyID, primaryRunID, &primaryResult, &primaryText, primaryTerminal)
	secondaryExt := finalizeExport(secondaryHistoryID, secondaryRunID, &secondaryResult, &secondaryText, secondaryTerminal)
	primaryExt = canonicalOutputs[historyID].ext(primaryExt)
	secondaryExt = canonicalOutputs[secondaryHistoryID].ext(secondaryExt)
	primaryExt = taskcenter.WithNotificationCompletionTimeForRun(primaryExt, now, primaryRunID)
	secondaryExt = taskcenter.WithNotificationCompletionTimeForRun(secondaryExt, now, secondaryRunID)
	primaryHistory := &orm.MultiAnswersChatHistory{
		ID: historyID, Seq: seq, ConversationID: convID, RawContent: query, Content: query, Result: primaryResult,
		ToolCallTurns: primaryToolCallTurns, ThinkingDurationS: primaryThinkingDurationS,
		RetrievalResult: marshalRetrievalResult(primarySources), Ext: mergeConversationConfigSnapshot(primaryExt, reqBody),
		RunID: primaryRunID, RunStatus: primaryTerminal.Status, RunTerminal: terminalJSON(primaryTerminal),
		TimeMixin: orm.TimeMixin{CreateTime: now, UpdateTime: now},
	}
	primaryPersisted := false
	if primaryProgressCreated {
		primaryPersisted, _ = updateOwnedMultiAnswerHistory(chatCtx, db, historyID, primaryRunID, primaryHistory)
	} else {
		primaryPersisted = createTerminalMultiAnswerHistory(chatCtx, db, primaryHistory) == nil
	}
	secondaryHistory := &orm.MultiAnswersChatHistory{
		ID: secondaryHistoryID, Seq: seq, ConversationID: convID, RawContent: query, Content: query, Result: secondaryResult,
		ToolCallTurns: secondaryToolCallTurns, ThinkingDurationS: secondaryThinkingDurationS,
		RetrievalResult: marshalRetrievalResult(secondarySources), Ext: mergeConversationConfigSnapshot(secondaryExt, secondaryReq),
		RunID: secondaryRunID, RunStatus: secondaryTerminal.Status, RunTerminal: terminalJSON(secondaryTerminal),
		TimeMixin: orm.TimeMixin{CreateTime: now, UpdateTime: now},
	}
	secondaryPersisted := false
	if secondaryProgressCreated {
		secondaryPersisted, _ = updateOwnedMultiAnswerHistory(chatCtx, db, secondaryHistoryID, secondaryRunID, secondaryHistory)
	} else {
		secondaryPersisted = createTerminalMultiAnswerHistory(chatCtx, db, secondaryHistory) == nil
	}
	if primaryPersisted && secondaryPersisted {
		persistCtx, cancel := terminalWriteContext(chatCtx)
		if err := taskcenter.FinalizeBackgroundExecution(persistCtx, db, convID, historyID, primaryRunID); err != nil {
			log.Logger.Warn().Err(err).Str("conversation_id", convID).Msg("failed to finish background task after dual answer")
		}
		cancel()
	}

	if primaryPersisted {
		persistSuccessfulChatModel(chatCtx, db, userIDFromChatRequestBody(reqBody), convID, primaryRunID, reqBody, primaryTerminal)
		if primaryPerformance != nil {
			if err := persistRunPerformance(chatCtx, db, runPerformanceRecord{
				RunID: primaryRunID, ConversationID: convID, HistoryID: historyID,
				UserID: userIDFromChatRequestBody(reqBody), Status: primaryTerminal.Status,
				ObservedAt: now, Metrics: primaryPerformance,
			}); err != nil {
				log.Logger.Warn().Err(err).Str("conversation_id", convID).Str("history_id", historyID).
					Str("run_id", primaryRunID).Msg("failed to persist primary chat run performance")
			}
		}
	}
	if secondaryPersisted {
		persistSuccessfulChatModel(chatCtx, db, userIDFromChatRequestBody(reqBody), convID, secondaryRunID, reqBody, secondaryTerminal)
		if secondaryPerformance != nil {
			if err := persistRunPerformance(chatCtx, db, runPerformanceRecord{
				RunID: secondaryRunID, ConversationID: convID, HistoryID: secondaryHistoryID,
				UserID: userIDFromChatRequestBody(reqBody), Status: secondaryTerminal.Status,
				ObservedAt: now, Metrics: secondaryPerformance,
			}); err != nil {
				log.Logger.Warn().Err(err).Str("conversation_id", convID).Str("history_id", secondaryHistoryID).
					Str("run_id", secondaryRunID).Msg("failed to persist secondary chat run performance")
			}
		}
	}
	for _, item := range []struct {
		id            string
		ext           json.RawMessage
		persisted     bool
		metrics       *RunPerformanceMetrics
		toolCallTurns int
	}{
		{historyID, primaryExt, primaryPersisted, primaryPerformance, primaryToolCallTurns},
		{secondaryHistoryID, secondaryExt, secondaryPersisted, secondaryPerformance, secondaryToolCallTurns},
	} {
		if snapshot := snapshots[item.id]; snapshot != nil {
			exports := chatExportsFromExt(item.ext)
			if exports == nil || !item.persisted {
				exports = []ChatExport{}
			}
			chunk := &ChatChunkResponse{ConversationID: convID, HistoryID: item.id, Seq: int32(seq),
				Delta: snapshot.Content, DeltaMode: ChatDeltaModeReplace, Exports: &exports}
			ctx, cancel := terminalWriteContext(chatCtx)
			if reqCtx.Err() == nil {
				writeSSEChunk(w, flusher, chunk)
			}
			if stateStore != nil {
				_ = appendChatChunk(ctx, stateStore, convID, item.id, chunk)
			}
			if event := terminals[item.id]; event != nil {
				publishRuntimeChunk(reqCtx, ctx, w, flusher, stateStore, convID, item.id, seq, event, item.metrics, item.toolCallTurns, true)
			}
			cancel()
		}
	}
	if stateStore != nil {
		statusCtx, cancel := terminalWriteContext(chatCtx)
		defer cancel()
		if primaryPersisted {
			_ = setChatRuntimeStatus(statusCtx, stateStore, convID, historyID, primaryTerminal.Status, stripToolTags(primaryText), primaryRunID, primaryTerminal)
		}
		if secondaryPersisted {
			_ = setChatRuntimeStatus(statusCtx, stateStore, convID, secondaryHistoryID, secondaryTerminal.Status, stripToolTags(secondaryText), secondaryRunID, secondaryTerminal)
		}
	}
	db.Model(&orm.Conversation{}).Where("id = ?", convID).Update("updated_at", now)
	touchConversationParent(context.Background(), db, convID, now)
	if !target.IsRegeneration {
		db.Model(&orm.Conversation{}).Where("id = ?", convID).UpdateColumn("chat_times", gorm.Expr("chat_times + ?", 1))
	}
	recordConversationIdleActivity(context.Background(), db, stateStore, convID, userIDFromChatRequestBody(reqBody), historyID, query, stripToolTags(primaryText), now)
}

func recordConversationIdleActivity(ctx context.Context, db *gorm.DB, stateStore state.Store, conversationID, userID, historyID, userContent, assistantText string, now time.Time) {
	notifyConversationTitle(db, conversationID)
	if db == nil || stateStore == nil || strings.TrimSpace(conversationID) == "" || strings.TrimSpace(userID) == "" || strings.TrimSpace(historyID) == "" {
		return
	}
	var conversation orm.Conversation
	if err := db.WithContext(ctx).Select("relation_type").Where(
		"id = ? AND create_user_id = ?", conversationID, userID,
	).Take(&conversation).Error; err != nil || strings.TrimSpace(conversation.RelationType) == conversationRelationSidechat {
		// Side chats are intentionally isolated from long-term Memory. Fail closed
		// when the authoritative conversation relationship cannot be loaded.
		return
	}
	_ = resourceupdate.RecordConversationIdleMessage(ctx, db, stateStore, resourceupdate.ConversationIdleRecord{
		ConversationID: conversationID,
		UserID:         userID,
		LastHistoryID:  historyID,
		LastActivityAt: now,
		UserContent:    userContent,
		AssistantText:  assistantText,
	})
}

// handleTaskCreated persists a SubAgent task record (allocating seq in a transaction),
// seeds the Redis status snapshot, launches the SubAgent runner goroutine, and returns
// a notice for the main SSE so the frontend can subscribe to the Task SSE stream.
func handleTaskCreated(
	chatCtx context.Context,
	db *gorm.DB,
	stateStore state.Store,
	convID, historyID, userID string,
	ev *TaskCreatedEvent,
	llmConfig map[string]any,
	toolConfig map[string]any,
	workflowMode string,
	inheritedOrigin *subagent.InheritedModelOrigin,
) (*TaskCreatedNotice, error) {
	if ev == nil || strings.TrimSpace(ev.TaskID) == "" {
		return nil, fmt.Errorf("task_created event is missing task_id")
	}

	// Workflow Step path — handled separately.
	if ev.AgentType == "workflow_step" {
		return handleWorkflowStepCreated(chatCtx, db, stateStore, convID, historyID, userID, ev, llmConfig, toolConfig, workflowMode)
	}
	mode := ev.Mode
	if mode != "auto" && mode != "manual" {
		mode = "auto"
	}
	params := localworkspace.StripUntrustedWorkspaceMetadata(ev.Params)
	params, err := localworkspace.RebuildSubagentParams(chatCtx, db, userID, convID, params)
	if err != nil {
		return nil, err
	}
	paramsJSON, _ := json.Marshal(params)
	inputKeysJSON, _ := json.Marshal(ev.InputSlots)
	outputKeysJSON, _ := json.Marshal(ev.OutputSlots)
	workspacePath := subagent.WorkspacePath(userID, ev.TaskID)

	// Resume path: reuse an existing task record (e.g. interrupted) instead of creating a new one.
	if ev.Resume {
		existing, getErr := subagent.GetTask(chatCtx, db, ev.TaskID)
		if getErr == nil && existing != nil {
			if existing.CreateUserID != strings.TrimSpace(userID) || existing.ConversationID != convID {
				return nil, common.ResolveAppError("forbidden", http.StatusForbidden)
			}
			stored := map[string]any{}
			if err := json.Unmarshal(existing.Params, &stored); err != nil {
				return nil, common.ResolveAppError("invalid request", http.StatusBadRequest)
			}
			params, err = localworkspace.RebuildSubagentParams(chatCtx, db, userID, convID, stored)
			if err != nil {
				return nil, err
			}
			paramsJSON, _ = json.Marshal(params)
			existing, err = subagent.PrepareTaskResume(chatCtx, db, existing, historyID, paramsJSON)
			if err != nil {
				return nil, err
			}
			_ = subagent.WriteStatus(chatCtx, stateStore, existing.ID, map[string]any{
				"status": subagent.StatusRunning, "progress": existing.ProgressPct,
			})
			go subagent.Run(context.Background(), db, stateStore, subagent.RunRequest{
				TaskID:        existing.ID,
				AgentType:     existing.AgentType,
				Params:        params,
				WorkspacePath: existing.WorkspacePath,
				Tools:         ev.Tools,
				Resume:        true,
				LLMConfig:     cloneChatLLMConfig(llmConfig),
				ToolConfig:    toolConfig,
			})
			return &TaskCreatedNotice{
				TaskID:            existing.ID,
				TriggerHistoryID:  existing.TriggerHistoryID,
				Title:             existing.Title,
				Query:             subagent.TaskDisplayQuery(existing),
				Objective:         existing.Objective,
				AgentType:         existing.AgentType,
				Mode:              existing.Mode,
				Status:            subagent.StatusRunning,
				SeqInConversation: existing.SeqInConversation,
			}, nil
		}
	}

	task, err := subagent.CreateTask(chatCtx, db, subagent.CreateTaskInput{
		TaskID:           ev.TaskID,
		ConversationID:   convID,
		TriggerHistoryID: historyID,
		AgentType:        ev.AgentType,
		Title:            ev.Title,
		Objective:        ev.Objective,
		Mode:             mode,
		Params:           paramsJSON,
		InputSlots:       inputKeysJSON,
		OutputSlots:      outputKeysJSON,
		WorkspacePath:    workspacePath,
		CreateUserID:     strings.TrimSpace(userID),
	})
	if err != nil {
		fmt.Println("[Core] [SUBAGENT_CREATE_TASK_FAILED] err=", err)
		return nil, fmt.Errorf("create subagent task: %w", err)
	}
	_ = subagent.WriteStatus(chatCtx, stateStore, task.ID, map[string]any{
		"status": subagent.StatusPending, "progress": 0,
	})

	go subagent.Run(context.Background(), db, stateStore, subagent.RunRequest{
		TaskID:               task.ID,
		AgentType:            ev.AgentType,
		Params:               params,
		WorkspacePath:        workspacePath,
		Tools:                ev.Tools,
		Resume:               false,
		LLMConfig:            cloneChatLLMConfig(llmConfig),
		InheritedModelOrigin: inheritedOrigin,
		ToolConfig:           toolConfig,
	})

	return &TaskCreatedNotice{
		TaskID:            task.ID,
		TriggerHistoryID:  task.TriggerHistoryID,
		Title:             task.Title,
		Query:             subagent.TaskDisplayQuery(task),
		Objective:         task.Objective,
		AgentType:         task.AgentType,
		Mode:              task.Mode,
		Status:            task.Status,
		SeqInConversation: task.SeqInConversation,
	}, nil
}

// handleWorkflowStepCreated processes a task_created event for agent_type='workflow_step'.
// It delegates to the plugin package EventLoop to manage session/step lifecycle.
func handleWorkflowStepCreated(
	ctx context.Context,
	db *gorm.DB,
	stateStore state.Store,
	convID, historyID, userID string,
	ev *TaskCreatedEvent,
	llmConfig map[string]any,
	toolConfig map[string]any,
	workflowMode string,
) (*TaskCreatedNotice, error) {
	params := workflowStepParamsFromEventParams(ev.Params)
	// Carry the resolved workflow_mode into params so it is persisted with the task
	// and available when OnSubAgentDone reconstructs WorkflowChatContext from DB.
	if workflowMode == "auto" || workflowMode == "dynamic" {
		params.WorkflowMode = workflowMode
	} else {
		params.WorkflowMode = "dynamic"
	}
	if params.WorkflowID == "" || params.StepID == "" {
		fmt.Println("[Core] [WORKFLOW_STEP_INVALID_PARAMS] workflow_id or step_id missing")
		return nil, fmt.Errorf("workflow_id or step_id missing")
	}

	sessionID, taskID, workflowCompleted, err := workflow.HandleWorkflowStepCreated(
		ctx, db, stateStore, convID, historyID, userID,
		ev.TaskID, ev.Title, ev.Objective,
		params,
		ev.InputSlots, ev.OutputSlots,
		llmConfig, toolConfig,
	)
	if err != nil {
		fmt.Printf("[Core] [WORKFLOW_STEP_FAILED] err=%v\n", err)
		return nil, err
	}

	// When ChatAgent signals plugin completion via __end__, emit workflow_completed
	// to the conversation event stream so the frontend can close the plugin panel.
	if workflowCompleted {
		_ = AppendConvEvent(ctx, stateStore, convID, &ConvEvent{
			Type: "workflow_completed",
			Payload: map[string]any{
				"session_id":  sessionID,
				"workflow_id": params.WorkflowID,
			},
		})
		return nil, nil
	}

	// Fetch the created task for the notice.
	task, getErr := subagent.GetTask(ctx, db, taskID)
	if getErr != nil {
		fmt.Printf("[Core] [WORKFLOW_STEP_GET_TASK_FAILED] err=%v\n", getErr)
		return nil, fmt.Errorf("plugin step was accepted but task lookup failed: %w", getErr)
	}
	return &TaskCreatedNotice{
		TaskID:            task.ID,
		TriggerHistoryID:  task.TriggerHistoryID,
		Title:             task.Title,
		Query:             subagent.TaskDisplayQuery(task),
		Objective:         task.Objective,
		AgentType:         "workflow_step",
		Mode:              "manual",
		Status:            task.Status,
		SeqInConversation: task.SeqInConversation,
		WorkflowSessionID: sessionID,
	}, nil
}

func workflowStepParamsFromEventParams(raw map[string]any) workflow.WorkflowStepParams {
	var params workflow.WorkflowStepParams
	if raw == nil {
		return params
	}
	if pid, ok := raw["workflow_id"].(string); ok {
		params.WorkflowID = pid
	}
	if v, ok := raw["workflow_ref"].(string); ok {
		params.WorkflowRef = v
	}
	if v, ok := raw["revision_id"].(string); ok {
		params.RevisionID = v
	}
	if v, ok := raw["tree_hash"].(string); ok {
		params.TreeHash = v
	}
	if v, ok := raw["remote_root"].(string); ok {
		params.RemoteRoot = v
	}
	switch v := raw["revision_no"].(type) {
	case float64:
		params.RevisionNo = int64(v)
	case int64:
		params.RevisionNo = v
	case int:
		params.RevisionNo = int64(v)
	}
	if sid, ok := raw["step_id"].(string); ok {
		params.StepID = sid
	}
	if sessID, ok := raw["session_id"].(string); ok {
		params.SessionID = sessID
	}
	if chatSID, ok := raw["chat_session_id"].(string); ok {
		params.ChatSessionID = chatSID
	}
	if ui, ok := raw["user_input"].(string); ok {
		params.UserInput = ui
	}
	if cold, ok := raw["is_cold_start"].(bool); ok {
		params.IsColdStart = cold
	}
	if handOff, ok := raw["hand_off"].(bool); ok {
		params.HandOff = &handOff
	}
	if preflightID, ok := raw["preflight_id"].(string); ok {
		params.PreflightID = preflightID
	}
	if rh, ok := raw["retry_hint"].(string); ok {
		params.RetryHint = rh
	}
	if pi, ok := raw["partial_indices"].(map[string]any); ok {
		parsed := make(map[string][]int, len(pi))
		for k, v := range pi {
			if arr, ok2 := v.([]any); ok2 {
				ints := make([]int, 0, len(arr))
				for _, elem := range arr {
					if f, ok3 := elem.(float64); ok3 {
						ints = append(ints, int(f))
					}
				}
				parsed[k] = ints
			}
		}
		params.PartialIndices = parsed
	}
	if hfpt, ok := raw["history_files_per_turn"].(map[string]any); ok {
		parsed := make(map[string][]string, len(hfpt))
		for k, v := range hfpt {
			if arr, ok2 := v.([]any); ok2 {
				strs := make([]string, 0, len(arr))
				for _, elem := range arr {
					if s, ok3 := elem.(string); ok3 {
						strs = append(strs, s)
					}
				}
				parsed[k] = strs
			}
		}
		params.HistoryFilesPerTurn = parsed
	}
	if flt, ok := raw["filters"].(map[string]any); ok && len(flt) > 0 {
		params.Filters = flt
	}
	if uid, ok := raw["user_id"].(string); ok && uid != "" {
		params.UserID = uid
	}
	if caps, ok := raw["capabilities"].([]any); ok {
		for _, cap := range caps {
			if value, ok := cap.(string); ok && strings.TrimSpace(value) != "" {
				params.Capabilities = append(params.Capabilities, strings.TrimSpace(value))
			}
		}
	}
	return params
}

// handleWorkflowPreflightUpdated stores the latest trigger context outside chat history,
// so long clarification sequences are not lost to agent history compaction.
func handleWorkflowPreflightUpdated(
	ctx context.Context,
	db *gorm.DB,
	convID string,
	ev *WorkflowPreflightUpdatedEvent,
) {
	if db == nil || ev == nil || strings.TrimSpace(convID) == "" {
		return
	}
	var conv orm.Conversation
	if err := db.WithContext(ctx).Select("id", "ext").Where("id = ?", convID).First(&conv).Error; err != nil {
		return
	}
	ext := map[string]any{}
	if len(conv.Ext) > 0 {
		_ = json.Unmarshal(conv.Ext, &ext)
	}
	if ev.Clear {
		delete(ext, "workflow_preflight")
	} else if len(ev.Snapshot) > 0 {
		ext["workflow_preflight"] = ev.Snapshot
	}
	raw, _ := json.Marshal(ext)
	_ = db.WithContext(ctx).Model(&orm.Conversation{}).Where("id = ?", convID).Update("ext", raw).Error
}

func loadWorkflowPreflightContext(ctx context.Context, db *gorm.DB, convID string) map[string]any {
	if db == nil || strings.TrimSpace(convID) == "" {
		return nil
	}
	var conv orm.Conversation
	if err := db.WithContext(ctx).Select("ext").Where("id = ?", convID).First(&conv).Error; err != nil {
		return nil
	}
	ext := map[string]any{}
	if json.Unmarshal(conv.Ext, &ext) != nil {
		return nil
	}
	preflight, _ := ext["workflow_preflight"].(map[string]any)
	return preflight
}

func loadConversationIntentContext(ctx context.Context, db *gorm.DB, convID string) map[string]any {
	if db == nil || strings.TrimSpace(convID) == "" {
		return nil
	}
	var conv orm.Conversation
	if err := db.WithContext(ctx).Select("ext").Where("id = ?", convID).First(&conv).Error; err != nil {
		return nil
	}
	ext := map[string]any{}
	if json.Unmarshal(conv.Ext, &ext) != nil {
		return nil
	}
	intent, _ := ext["intent_context"].(map[string]any)
	return intent
}

// mergeAskPendingIntoExt merges ask_pending data into the ext JSON field so that
// the ask card is persisted and can be restored on page reload.
var intentScalarFields = map[string]bool{"goal": true, "deliverable": true, "execution_mode": true}
var intentListFields = map[string]bool{
	"constraints": true, "corrections": true, "emphasized_points": true, "superseded": true,
}

func normalizeIntentDocument(raw any) map[string]any {
	doc, _ := raw.(map[string]any)
	if doc == nil {
		doc = map[string]any{}
	}
	if text, _ := doc["text"].(string); strings.TrimSpace(text) != "" {
		doc = map[string]any{"constraints": []any{strings.TrimSpace(text)}}
	}
	doc["version"] = 2
	if _, ok := doc["revision"]; !ok {
		doc["revision"] = 0
	}
	return doc
}

func intentRevision(doc map[string]any) int {
	switch value := doc["revision"].(type) {
	case float64:
		return int(value)
	case int:
		return value
	case int64:
		return int(value)
	}
	return 0
}

func applyIntentOperations(doc map[string]any, operations []IntentOperation) (map[string]any, error) {
	doc = normalizeIntentDocument(doc)
	for _, operation := range operations {
		op := strings.TrimSpace(operation.Op)
		field := strings.TrimSpace(operation.Field)
		value := strings.TrimSpace(operation.Value)
		if value == "" {
			return nil, fmt.Errorf("intent value is required")
		}
		if op == "set" {
			if !intentScalarFields[field] {
				return nil, fmt.Errorf("cannot set intent field %q", field)
			}
			doc[field] = value
			continue
		}
		if !intentListFields[field] || (op != "add" && op != "remove" && op != "supersede") {
			return nil, fmt.Errorf("invalid intent operation %q for field %q", op, field)
		}
		items, _ := doc[field].([]any)
		if typed, ok := doc[field].([]string); ok {
			items = make([]any, 0, len(typed))
			for _, item := range typed {
				items = append(items, item)
			}
		}
		if op == "supersede" {
			remaining := make([]any, 0, len(items))
			for _, item := range items {
				text := strings.TrimSpace(fmt.Sprint(item))
				if text != "" && text != value {
					remaining = append(remaining, text)
				}
			}
			doc[field] = remaining
			superseded, _ := doc["superseded"].([]any)
			found := false
			for _, item := range superseded {
				if strings.TrimSpace(fmt.Sprint(item)) == value {
					found = true
				}
			}
			if !found {
				superseded = append(superseded, value)
			}
			doc["superseded"] = superseded
			continue
		}
		filtered := make([]any, 0, len(items)+1)
		seen := false
		for _, item := range items {
			text := strings.TrimSpace(fmt.Sprint(item))
			if text == value {
				seen = true
				if op == "remove" {
					continue
				}
			}
			if text != "" {
				filtered = append(filtered, text)
			}
		}
		if op != "remove" && !seen {
			filtered = append(filtered, value)
		}
		doc[field] = filtered
	}
	doc["revision"] = intentRevision(doc) + 1
	return doc, nil
}

// handleIntentUpdated writes the patch emitted by intentwrite to DB,
// then pushes an intent_updated convEvent so the frontend can refresh immediately.
func handleIntentUpdated(ctx context.Context, db *gorm.DB, stateStore state.Store, convID string, ev *IntentUpdatedEvent) *IntentUpdatedEvent {
	if ev == nil || len(ev.Operations) == 0 {
		return nil
	}
	var conversationUpdate *IntentUpdatedEvent
	if db != nil {
		now := time.Now().UTC()
		if ev.Scope == "conversation" && strings.TrimSpace(convID) != "" {
			var conv orm.Conversation
			if db.WithContext(ctx).Select("id", "ext").Where("id = ?", convID).First(&conv).Error == nil {
				ext := map[string]any{}
				_ = json.Unmarshal(conv.Ext, &ext)
				doc := normalizeIntentDocument(ext["intent_context"])
				if updated, err := applyIntentOperations(doc, ev.Operations); err == nil {
					ext["intent_context"] = updated
					raw, _ := json.Marshal(ext)
					if db.WithContext(ctx).Model(&orm.Conversation{}).Where("id = ?", convID).Update("ext", raw).Error == nil {
						conversationUpdate = &IntentUpdatedEvent{Scope: "conversation", IntentContext: updated}
					}
				}
			}
		} else if ev.Scope == "workflow_session" && ev.SessionID != "" {
			var session orm.WorkflowSession
			if db.WithContext(ctx).Select("intent_context").Where("id = ?", ev.SessionID).First(&session).Error == nil {
				doc := map[string]any{}
				_ = json.Unmarshal([]byte(session.IntentContext), &doc)
				if updated, err := applyIntentOperations(doc, ev.Operations); err == nil {
					payload, _ := json.Marshal(updated)
					_ = db.WithContext(ctx).Model(&orm.WorkflowSession{}).Where("id = ?", ev.SessionID).
						Updates(map[string]any{"intent_context": string(payload), "updated_at": now}).Error
				}
			}
		} else if ev.Scope == "workflow_step" && ev.SessionID != "" && ev.StepID != "" {
			var existing orm.WorkflowStepIntent
			doc := map[string]any{}
			if db.WithContext(ctx).Where("session_id = ? AND step_id = ?", ev.SessionID, ev.StepID).
				First(&existing).Error == nil {
				_ = json.Unmarshal([]byte(existing.IntentContext), &doc)
			}
			updated, err := applyIntentOperations(doc, ev.Operations)
			if err == nil {
				payload, _ := json.Marshal(updated)
				rowID := fmt.Sprintf("psi_%s", common.GenerateID())
				_ = db.WithContext(ctx).Exec(
					`INSERT INTO plugin_step_intents (id, session_id, step_id, intent_context, updated_at)
				 VALUES (?, ?, ?, ?, ?)
				 ON CONFLICT (session_id, step_id) DO UPDATE
				 SET intent_context = EXCLUDED.intent_context, updated_at = EXCLUDED.updated_at`,
					rowID, ev.SessionID, ev.StepID, string(payload), now,
				).Error
			}
		}
	}
	if stateStore != nil {
		_ = AppendConvEvent(ctx, stateStore, convID, &ConvEvent{
			Type: "intent_updated",
			Payload: map[string]any{
				"session_id": ev.SessionID,
				"scope":      ev.Scope,
				"step_id":    ev.StepID,
			},
		})
	}
	return conversationUpdate
}

func mergeIntentUpdatedIntoExt(ext json.RawMessage, intent *IntentUpdatedEvent) json.RawMessage {
	m := make(map[string]any)
	if len(ext) > 0 {
		_ = json.Unmarshal(ext, &m)
	}
	m["intent_updated"] = intent
	b, err := json.Marshal(m)
	if err != nil {
		return ext
	}
	return b
}

func mergeAskPendingIntoExt(ext json.RawMessage, askPending any) json.RawMessage {
	m := make(map[string]any)
	if len(ext) > 0 {
		_ = json.Unmarshal(ext, &m)
	}
	m["ask_pending"] = askPending
	b, err := json.Marshal(m)
	if err != nil {
		return ext
	}
	return b
}

func submittedAskAnswers(structured any) map[string]any {
	payload, ok := structured.(map[string]any)
	if !ok {
		return nil
	}
	questions, ok := payload["questions"].([]any)
	if !ok {
		return nil
	}
	answers := make(map[string]any, len(questions))
	for index, value := range questions {
		question, _ := value.(map[string]any)
		if answer := question["answer"]; answer != nil {
			answers[strconv.Itoa(index)] = answer
		}
	}
	return answers
}

func submitObjectiveVocabularyAnswers(ctx context.Context, db *gorm.DB, owner string, histories []orm.ChatHistory, structured any) (string, error) {
	payload, ok := structured.(map[string]any)
	if !ok {
		return "", nil
	}
	matched := submittedAskHistoryIndex(histories, payload)
	if matched < 0 {
		return "", errors.New("answer does not match an unanswered question card")
	}
	index := matched
	var ext map[string]any
	if len(histories[index].Ext) == 0 || json.Unmarshal(histories[index].Ext, &ext) != nil {
		return "", nil
	}
	pending, _ := ext["ask_pending"].(map[string]any)
	if pending == nil {
		return "", nil
	}
	hook, _ := pending["review_hook"].(map[string]any)
	if hook == nil || hook["kind"] != "vocabulary_review_objective" {
		return "", nil
	}
	if db == nil || db.WithContext(ctx).Where(
		"id = ? AND create_user_id = ? AND deleted_at IS NULL", histories[index].ConversationID, owner,
	).First(&orm.Conversation{}).Error != nil {
		return "", errors.New("question card does not belong to the requesting user")
	}
	if fmt.Sprint(payload["ask_id"]) != fmt.Sprint(pending["ask_id"]) {
		return "", errors.New("vocabulary review answer does not match the pending card")
	}
	questions, _ := payload["questions"].([]any)
	items, _ := hook["items"].([]any)
	sessionID := strings.TrimSpace(fmt.Sprint(hook["session_id"]))
	service := vocabulary.New(db)
	for _, rawItem := range items {
		itemMap, _ := rawItem.(map[string]any)
		questionIndex, _ := strconv.Atoi(fmt.Sprint(itemMap["question_index"]))
		if questionIndex < 0 || questionIndex >= len(questions) {
			return "", errors.New("vocabulary review answer is incomplete")
		}
		question, _ := questions[questionIndex].(map[string]any)
		answer, _ := question["answer"].(map[string]any)
		response := strings.TrimSpace(fmt.Sprint(answer["value"]))
		if response == "" || response == "<nil>" {
			return "", errors.New("vocabulary review answer is incomplete")
		}
		wordID := strings.TrimSpace(fmt.Sprint(itemMap["word_id"]))
		var item vocabulary.ReviewSessionItem
		var err error
		if wordID != "" && wordID != "<nil>" {
			var active vocabulary.ReviewSession
			active, item, err = service.ActiveSessionItemByWord(ctx, owner, wordID)
			if err == nil && active.ID != sessionID {
				err = errors.New("vocabulary review answer does not match the active session")
			}
		} else {
			// Backward compatibility for cards created before word-based hooks.
			itemID := strings.TrimSpace(fmt.Sprint(itemMap["review_item_id"]))
			item, err = service.SessionItem(ctx, owner, sessionID, itemID)
		}
		if err != nil {
			return "", err
		}
		err = service.RecordSessionAnswer(ctx, owner, sessionID, item.WordID, item.Term, vocabulary.ReviewRequest{CardID: item.CardID, Response: response, RowVersion: item.RowVersion, PreviewedAt: item.PreviewedAt, IdempotencyKey: uuid.NewString()})
		if err != nil {
			return "", err
		}
	}
	next, err := service.PreviewReviewSession(ctx, owner, 5)
	if err != nil {
		return "", err
	}
	if next.Session.ID != sessionID {
		return "", errors.New("vocabulary review session changed while recording answers")
	}
	if len(next.Questions) > 0 {
		lines := []string{
			"The user answered the previous review batch. The backend graded and registered it. Do not repeat, re-grade, or ask about the previous batch again.",
			"The backend returned the following candidates for the next batch. Select suitable words and a question type, then call ask_words to continue:",
		}
		for _, question := range next.Questions {
			lines = append(lines, fmt.Sprintf("- %s：%s", question.Word.Term, question.Word.Meaning))
		}
		lines = append(lines, "These words are candidates only. A word is issued for this batch only when it is passed to ask_words.")
		return strings.Join(lines, "\n"), nil
	}
	report, err := service.CompleteReviewSession(ctx, owner, sessionID)
	if err != nil {
		return "", err
	}
	return formatVocabularyReviewReport(report), nil
}

func formatVocabularyReviewReport(report vocabulary.ReviewSessionReport) string {
	lines := []string{
		"This review session is complete. The following is the final report generated by the backend. Present it faithfully in natural language. Do not ask more questions or recalculate or alter the data.",
		fmt.Sprintf("Reviewed %d words: %d correct, %d incorrect, with %.1f%% accuracy.", report.Total, report.Correct, report.Incorrect, report.Accuracy*100),
		fmt.Sprintf("The average review interval changed from %.1f days to %.1f days.", report.AverageIntervalBefore, report.AverageIntervalAfter),
	}
	if len(report.DifficultWords) > 0 {
		lines = append(lines, "Words requiring additional practice: "+strings.Join(report.DifficultWords, ", ")+".")
	} else {
		lines = append(lines, "No difficult words require additional attention in this session.")
	}
	return strings.Join(lines, "\n")
}

// markLastAskPendingAnswered marks the submitted card in the request's owned
// conversation histories, even when newer mail receipts have been appended.
func markLastAskPendingAnswered(ctx context.Context, db *gorm.DB, histories []orm.ChatHistory, structured any) {
	if db == nil {
		return
	}
	payload, ok := structured.(map[string]any)
	if !ok {
		return
	}
	matched := submittedAskHistoryIndex(histories, payload)
	if matched < 0 || histories[matched].ConversationID == "" {
		return
	}
	h := histories[matched]
	// An answer autosave for the same card can commit after the histories were
	// loaded. Retry against the fresh row only while it still holds this
	// unanswered card; any other change means the submission is stale.
	for attempt := 0; attempt < 3; attempt++ {
		var ext map[string]any
		if err := json.Unmarshal(h.Ext, &ext); err != nil {
			return
		}
		ext["ask_answered"] = true
		if answers := submittedAskAnswers(structured); answers != nil {
			ext["ask_saved_answers"] = answers
		}
		updated, err := json.Marshal(ext)
		if err != nil {
			return
		}
		// The caller loaded these histories only after validating conversation ownership.
		// Match both that scope and its snapshot so a stale submission cannot overwrite a newer card.
		result := db.WithContext(ctx).Model(&orm.ChatHistory{}).
			Where("id = ? AND conversation_id = ?", h.ID, h.ConversationID).
			Where("CAST(ext AS TEXT) = ?", string(h.Ext)).
			Update("ext", updated)
		if result.Error != nil || result.RowsAffected > 0 {
			return
		}
		var current orm.ChatHistory
		if err := db.WithContext(ctx).
			Where("id = ? AND conversation_id = ?", h.ID, h.ConversationID).
			First(&current).Error; err != nil {
			return
		}
		if submittedAskHistoryIndex([]orm.ChatHistory{current}, payload) != 0 {
			return
		}
		h = current
	}
}

// SaveAskAnswers persists partial ask answers into the history ext so the
// user can return to the AskCard and continue where they left off.
func SaveAskAnswers(w http.ResponseWriter, r *http.Request) {
	db := store.DB()
	if db == nil {
		common.ReplyErr(w, "store not initialized", http.StatusInternalServerError)
		return
	}
	userID := store.UserID(r)
	if userID == "" {
		userID = "0"
	}
	var body struct {
		HistoryID string         `json:"history_id"`
		AskID     string         `json:"ask_id"`
		Answers   map[string]any `json:"answers"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		common.ReplyErr(w, "invalid request body", http.StatusBadRequest)
		return
	}
	if body.HistoryID == "" || strings.TrimSpace(body.AskID) == "" {
		common.ReplyErr(w, "invalid request body", http.StatusBadRequest)
		return
	}

	var h orm.ChatHistory
	if err := db.WithContext(r.Context()).Where("id = ?", body.HistoryID).First(&h).Error; err != nil {
		common.ReplyErr(w, "history not found", http.StatusNotFound)
		return
	}
	// Verify the conversation owning this history belongs to the requesting user.
	if err := db.WithContext(r.Context()).
		Where("id = ? AND create_user_id = ? AND deleted_at IS NULL", h.ConversationID, userID).
		First(&orm.Conversation{}).Error; err != nil {
		common.ReplyErr(w, "history not found", http.StatusNotFound)
		return
	}
	m := make(map[string]any)
	if len(h.Ext) > 0 {
		if err := json.Unmarshal(h.Ext, &m); err != nil {
			common.ReplyErr(w, "invalid history ext", http.StatusInternalServerError)
			return
		}
	}
	if m == nil {
		m = make(map[string]any)
	}
	pending, _ := m["ask_pending"].(map[string]any)
	if pending == nil || pending["ask_id"] != body.AskID {
		common.ReplyErr(w, "answer does not match an unanswered question card", http.StatusConflict)
		return
	}
	if answered, _ := m["ask_answered"].(bool); answered {
		// Already submitted — do not allow overwriting answers.
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if pending["env_input"] != nil {
		common.ReplyAppErr(w, invalidEnvironmentInput())
		return
	}
	m["ask_saved_answers"] = body.Answers
	updated, err := json.Marshal(m)
	if err != nil {
		common.ReplyErr(w, "failed to marshal ext", http.StatusInternalServerError)
		return
	}
	// Drop stale autosaves instead of overwriting a concurrently consumed confirmation.
	query := db.WithContext(r.Context()).Model(&orm.ChatHistory{}).Where("id = ?", body.HistoryID)
	if h.Ext == nil {
		query = query.Where("ext IS NULL")
	} else {
		query = query.Where("CAST(ext AS TEXT) = ?", string(h.Ext))
	}
	if err := query.Update("ext", updated).Error; err != nil {
		common.ReplyErr(w, "failed to update history", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func validateWorkspaceAskSubmission(histories []orm.ChatHistory, raw map[string]any) error {
	submission := askAnswersStructuredFromRaw(raw)
	if submission == nil {
		if value, exists := raw["ask_answers_structured"]; exists && value != nil {
			return common.ResolveAppError("invalid request", http.StatusBadRequest)
		}
		return nil
	}
	if submittedAskHistoryIndex(histories, submission) >= 0 {
		return nil
	}
	return common.ResolveAppError("invalid request", http.StatusBadRequest)
}

func submittedAskHistoryIndex(histories []orm.ChatHistory, submission map[string]any) int {
	submittedID, _ := submission["ask_id"].(string)
	if strings.TrimSpace(submittedID) == "" {
		return -1
	}
	for i := len(histories) - 1; i >= 0; i-- {
		ext := map[string]any{}
		if json.Unmarshal(histories[i].Ext, &ext) != nil {
			continue
		}
		pending, _ := ext["ask_pending"].(map[string]any)
		pendingID, _ := pending["ask_id"].(string)
		if pending == nil || strings.TrimSpace(pendingID) != strings.TrimSpace(submittedID) {
			continue
		}
		if answered, _ := ext["ask_answered"].(bool); answered {
			return -1
		}
		if validAskSubmission(pending, submission) {
			return i
		}
		return -1
	}
	return -1
}

func validAskSubmission(pending, submission map[string]any) bool {
	if pending["env_input"] != nil {
		return false
	}
	mailOnly, marked := pending["mail_draft_only"].(bool)
	if mailOnly || (!marked && (pending["mail_draft"] != nil || pending["mail_drafts"] != nil)) {
		return false
	}
	pendingID, _ := pending["ask_id"].(string)
	submittedID, _ := submission["ask_id"].(string)
	if strings.TrimSpace(submittedID) == "" || strings.TrimSpace(submittedID) != strings.TrimSpace(pendingID) {
		return false
	}
	body, err := json.Marshal(submission)
	if err != nil {
		return false
	}
	var submitted askAnswersStructuredPayload
	if json.Unmarshal(body, &submitted) != nil {
		return false
	}
	rawQuestions, exists := pending["questions"]
	if !exists {
		return len(submitted.Questions) == 0
	}
	questions, ok := rawQuestions.([]any)
	if !ok || len(questions) != len(submitted.Questions) {
		return false
	}
	for index, rawQuestion := range questions {
		question, ok := rawQuestion.(map[string]any)
		if !ok {
			return false
		}
		text, _ := question["text"].(string)
		kind, _ := question["type"].(string)
		item := submitted.Questions[index]
		id, _ := question["id"].(string)
		if id != item.ID {
			return false
		}
		choices := askStringSlice(question["choices"])
		if strings.TrimSpace(item.Text) != strings.TrimSpace(text) || item.Type != kind || !sameStrings(item.Choices, choices) || len(item.CustomChoices) != len(choices) {
			return false
		}
		if len(item.Answer) == 0 || string(item.Answer) == "null" {
			if required, _ := question["required"].(bool); required {
				return false
			}
			continue
		}
		var answer struct {
			Type      string `json:"type"`
			Value     any    `json:"value"`
			OtherText string `json:"otherText"`
		}
		if json.Unmarshal(item.Answer, &answer) != nil || answer.Type != kind ||
			!validAskAnswerValue(kind, answer.Value, choices, answer.OtherText) {
			return false
		}
		var contract askuser.Question
		questionJSON, err := json.Marshal(question)
		if err != nil || json.Unmarshal(questionJSON, &contract) != nil {
			return false
		}
		if contract.Required && kind == "text" && strings.TrimSpace(fmt.Sprint(answer.Value)) == "" {
			return false
		}
		answerText := ""
		if kind == "text" {
			answerText, _ = answer.Value.(string)
		} else if value, ok := answer.Value.(string); ok && value == askuser.Other {
			answerText = answer.OtherText
		} else if values, ok := answer.Value.([]any); ok && slices.Contains(values, any(askuser.Other)) {
			answerText = answer.OtherText
		}
		if answerText != "" && kind != "text" && contract.AllowOther != nil && !*contract.AllowOther {
			return false
		}
		if (kind == "text" || answerText != "") && askuser.ValidateText(answerText, contract.Validation) != nil {
			return false
		}
	}
	return true
}

func askStringSlice(value any) []string {
	if values, ok := value.([]string); ok {
		return values
	}
	values, _ := value.([]any)
	result := make([]string, 0, len(values))
	for _, value := range values {
		text, ok := value.(string)
		if !ok {
			return nil
		}
		result = append(result, text)
	}
	return result
}

func sameStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func validAskAnswerValue(kind string, value any, choices []string, otherText string) bool {
	validChoice := func(value any) bool {
		choice, ok := value.(string)
		return ok && slices.Contains(choices, choice) &&
			(choice != "__ask_user_other__" || strings.TrimSpace(otherText) != "")
	}
	switch kind {
	case "text":
		_, ok := value.(string)
		return ok
	case "boolean", "single":
		return validChoice(value)
	case "multiple":
		values, ok := value.([]any)
		if !ok || len(values) == 0 {
			return false
		}
		seen := map[string]bool{}
		for _, value := range values {
			text, ok := value.(string)
			if !ok || seen[text] || !validChoice(value) {
				return false
			}
			seen[text] = true
		}
		return true
	default:
		return false
	}
}

func finishRegisteredChatRun(parent context.Context, stateStore state.Store, convID, historyID, runID string) {
	ctx, cancel := terminalWriteContext(parent)
	defer cancel()
	defer func() {
		if err := cleanupNativeControllerLease(ctx, stateStore, convID, historyID, runID); err != nil {
			log.Logger.Error().Err(err).Str("run_id", runID).Msg("native controller lease cleanup failed")
		}
	}()
	current, err := getChatStatus(ctx, stateStore, convID, historyID)
	if err == nil && (current.RunID != runID || current.Status != "generating") {
		return
	}
	terminal := resolveRunTerminal(ctx, stateStore, convID, historyID, runID, nil, "request_closed")
	_ = setChatRuntimeStatus(ctx, stateStore, convID, historyID, terminal.Status, "", runID, terminal)
}
