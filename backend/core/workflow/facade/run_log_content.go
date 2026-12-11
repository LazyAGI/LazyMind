package facade

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
)

var privateLogText = regexp.MustCompile(`(?im)(?:^.*(?:authorization|cookie|api[-_ ]?key|(?:access|refresh|session)[-_ ]?token|password|client[-_ ]?secret|credential)["']?\s*[:=].*$)|(?:\bBearer\s+\S+)|(?:\b(?:sk-|gh[pousr]_|github_pat_|xox[baprs]-)\w[\w.-]*)|(?:[a-z][a-z0-9+.-]*://[^\s/@]+:[^\s/@]+@[^\s]+)|(?:https?://[^\s?#]+\?[^\s#]+)|(?:-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?(?:-----END [A-Z ]*PRIVATE KEY-----|$))`)
var internalChatBlocks = regexp.MustCompile(`(?is)<(think|tool_call|tool_result)\b[^>]*>.*?(?:</(?:think|tool_call|tool_result)>|$)`)

func safeLogText(text string, limit int) string {
	text = strings.TrimSpace(privateLogText.ReplaceAllString(text, "[REDACTED]"))
	for i := range text {
		if i >= limit {
			return text[:i] + "…"
		}
	}
	return text
}

func readLogFailure(raw []byte) (string, string) {
	var failure struct {
		Message    string          `json:"message"`
		Detail     string          `json:"error_message"`
		Stack      string          `json:"stack"`
		StackTrace string          `json:"stack_trace"`
		Error      json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &failure) != nil {
		return "", ""
	}
	message, stack := failure.Detail, failure.Stack
	var nested struct {
		Message string `json:"message"`
		Stack   string `json:"stack"`
		Trace   string `json:"stack_trace"`
	}
	if len(failure.Error) != 0 {
		if json.Unmarshal(failure.Error, &nested) != nil && message == "" {
			_ = json.Unmarshal(failure.Error, &message)
		}
	}
	if message == "" {
		message = nested.Message
	}
	if message == "" {
		message = failure.Message
	}
	if stack == "" {
		stack = failure.StackTrace
	}
	if stack == "" {
		stack = nested.Stack
	}
	if stack == "" {
		stack = nested.Trace
	}
	return safeLogText(message, 2048), safeLogText(stack, 8192)
}

// Only the trigger history is definitively bound to this workflow run.
func (h Handler) readRunConversation(ctx context.Context, session orm.WorkflowSession, cutoff time.Time) ([]runLog, string) {
	if session.TriggerHistoryID == "" {
		return nil, "no_bound_history"
	}
	var row orm.ChatHistory
	err := h.Store.Database().WithContext(ctx).Select("raw_content", "result", "create_time", "update_time").
		Where("id = ? AND conversation_id = ? AND create_time <= ?", session.TriggerHistoryID, session.ConversationID, cutoff).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, "no_bound_history"
	}
	if err != nil {
		return nil, "conversation_read_failed"
	}
	var messages []runLog
	if prompt := safeLogText(row.RawContent, 8192); prompt != "" {
		messages = append(messages, runLog{Time: row.CreateTime, Event: "conversation.user", Text: prompt})
	}
	if !row.UpdateTime.After(cutoff) {
		answer := safeLogText(internalChatBlocks.ReplaceAllString(row.Result, ""), 8192)
		if answer != "" {
			messages = append(messages, runLog{Time: row.UpdateTime, Event: "conversation.assistant", Text: answer})
		}
	}
	if len(messages) == 0 {
		return nil, "no_bound_history"
	}
	return messages, "exported"
}
