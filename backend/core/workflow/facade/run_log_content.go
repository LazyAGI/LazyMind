package facade

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
)

var privateLogKey = regexp.MustCompile(`(?is)-----BEGIN [A-Z ]*PRIVATE KEY-----.*?(?:-----END [A-Z ]*PRIVATE KEY-----|\z)`)
var privateLogText = regexp.MustCompile(`(?im)^.*(?:authorization|cookie|api[-_ ]?key|[\w-]*token|password|[\w-]*secret|credential|execution[-_ ]?handle|\bx-[\w-]+)["\x27]?\s*[:=].*$|\b(?:Bearer|Basic)\s+[A-Za-z0-9+/_.~=-]+|\b(?:sk-|gh[pousr]_|github_pat_|xox[baprs]-)\w[\w.-]*|\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+|[a-z][a-z0-9+.-]*://[^\s/@]+:[^\s/@]+@[^\s]+|https?://[^\s?#]+\?[^\s#]+`)
var internalChatTags = regexp.MustCompile(`(?i)<(/?)(think|tool_call|tool_result)\b[^>]*(?:>|$)`)

func safeLogText(text string, limit int) (string, bool) {
	text = privateLogKey.ReplaceAllString(text, "[REDACTED]")
	text = strings.TrimSpace(privateLogText.ReplaceAllString(text, "[REDACTED]"))
	if len(text) <= limit {
		return text, false
	}
	for i := limit; i >= 0; i-- {
		if utf8.RuneStart(text[i]) {
			return text[:i] + "…", true
		}
	}
	return "", true
}

func (entry *runLog) readFailure(raw []byte) {
	var failure struct {
		OK         *bool           `json:"ok"`
		Value      json.RawMessage `json:"value"`
		Message    string          `json:"message"`
		Detail     string          `json:"error_message"`
		Stack      string          `json:"stack"`
		StackTrace string          `json:"stack_trace"`
		Error      json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &failure) != nil {
		return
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
	if message == "" && failure.OK != nil && !*failure.OK {
		_ = json.Unmarshal(failure.Value, &message)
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
	entry.ErrorDetail = entry.limitText("error_detail", message, 2048)
	entry.ErrorStack = entry.limitText("error_stack", stack, 8192)
}

func (entry *runLog) limitText(field, value string, limit int) string {
	text, truncated := safeLogText(value, limit)
	if truncated {
		entry.TruncatedFields = append(entry.TruncatedFields, field)
	}
	return text
}

func visibleLogAnswer(result string) string {
	var visible strings.Builder
	var open []string
	end := 0
	for _, match := range internalChatTags.FindAllStringSubmatchIndex(result, -1) {
		if len(open) == 0 {
			visible.WriteString(result[end:match[0]])
		}
		tag := strings.ToLower(result[match[4]:match[5]])
		if match[2] == match[3] {
			open = append(open, tag)
		} else if len(open) > 0 && open[len(open)-1] == tag {
			open = open[:len(open)-1]
		}
		end = match[1]
	}
	if len(open) == 0 {
		visible.WriteString(result[end:])
	}
	return visible.String()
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
	prompt := runLog{Time: row.CreateTime, Event: "conversation.user"}
	if prompt.Text = prompt.limitText("text", row.RawContent, 8192); prompt.Text != "" {
		messages = append(messages, prompt)
	}
	if !row.UpdateTime.After(cutoff) {
		answer := runLog{Time: row.UpdateTime, Event: "conversation.assistant"}
		if answer.Text = answer.limitText("text", visibleLogAnswer(row.Result), 8192); answer.Text != "" {
			messages = append(messages, answer)
		}
	}
	if len(messages) == 0 {
		return nil, "no_bound_history"
	}
	return messages, "exported"
}
