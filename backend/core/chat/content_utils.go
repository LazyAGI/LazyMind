package chat

import (
	"regexp"
	"strings"

	"lazymind/core/common/orm"
)

var (
	toolCallTagPattern      = regexp.MustCompile(`(?s)<tool_call\b[^>]*>.*?</tool_call>`)
	toolResultTagPattern    = regexp.MustCompile(`(?s)<tool_result\b[^>]*>.*?</tool_result>`)
	thinkBlockPattern       = regexp.MustCompile(`(?s)<think>.*?</think>`)
	toolPreviewPattern      = regexp.MustCompile(`(?s)<tp\b[^>]*>.*?</tp>|<trp\b[^>]*>.*?</trp>`)
	thinkingActivityPattern = regexp.MustCompile(`(?s)<think>.*?</think>|<tp\b[^>]*>.*?</tp>|<trp\b[^>]*>.*?</trp>`)
)

func stripToolTags(text string) string {
	if text == "" {
		return ""
	}
	text = toolCallTagPattern.ReplaceAllString(text, "")
	text = toolResultTagPattern.ReplaceAllString(text, "")
	return text
}

func stripThinkTags(text string) string {
	if text == "" {
		return ""
	}
	return strings.TrimSpace(thinkBlockPattern.ReplaceAllString(text, ""))
}

func extractThinkContent(text string) string {
	matches := thinkBlockPattern.FindAllString(text, -1)
	parts := make([]string, 0, len(matches))
	for _, match := range matches {
		part := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(match, "<think>"), "</think>"))
		if part != "" {
			parts = append(parts, part)
		}
	}
	return strings.Join(parts, "\n")
}

func buildAssistantHistoryContent(history orm.ChatHistory) string {
	return history.Result
}

func orderedThinkingActivity(raw string) string {
	return strings.Join(thinkingActivityPattern.FindAllString(stripToolTags(raw), -1), "")
}

func thinkingActivityDelta(reasoning, delta string) string {
	activity := strings.Join(toolPreviewPattern.FindAllString(stripToolTags(delta), -1), "")
	if reasoning != "" {
		return "<think>" + reasoning + "</think>" + activity
	}
	return activity
}
