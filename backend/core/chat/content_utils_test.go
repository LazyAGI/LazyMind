package chat

import (
	"testing"

	"lazymind/core/common/orm"
)

func TestStripToolTagsPreservesDisplayTags(t *testing.T) {
	raw := `before<tool_call>{"name":"kb"}</tool_call><tp>thinking</tp><tool_result>{"ok":true}</tool_result>after<trp>done</trp>`

	got := stripToolTags(raw)

	want := `before<tp>thinking</tp>after<trp>done</trp>`
	if got != want {
		t.Fatalf("unexpected stripped content: got %q want %q", got, want)
	}
}

func TestStripThinkTags(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{"empty", "", ""},
		{"no think tags", "hello world", "hello world"},
		{"think tag stripped", "before<think>reasoning content</think>after", "beforeafter"},
		{"multiline think", "<think>step1\nstep2</think>result", "result"},
		{"think only", "<think>just thinking</think>", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := stripThinkTags(tt.raw)
			if got != tt.want {
				t.Fatalf("stripThinkTags: got %q want %q", got, tt.want)
			}
		})
	}
}

func TestExtractThinkContent(t *testing.T) {
	got := extractThinkContent("<think>first</think>answer<think>second</think>")
	if got != "first\nsecond" {
		t.Fatalf("extractThinkContent: got %q", got)
	}
}

func TestBuildAssistantHistoryContentPassthrough(t *testing.T) {
	// Result now contains think tags directly; buildAssistantHistoryContent passes it through.
	history := orm.ChatHistory{
		Result: "<think>先想一步</think>最终答案",
	}

	got := buildAssistantHistoryContent(history)
	want := "<think>先想一步</think>最终答案"
	if got != want {
		t.Fatalf("unexpected assistant history content: got %q want %q", got, want)
	}
}

func TestOrderedThinkingActivity(t *testing.T) {
	raw := "<think>First thought</think>commentary" +
		"<tp id=\"search\">Search papers</tp><tool_call>{\"hidden\":\"<tp>private</tp>\"}</tool_call>" +
		"<trp id=\"search\">Found a paper</trp><tool_result>private result</tool_result>" +
		"<think>Second thought</think>final answer"
	want := "<think>First thought</think><tp id=\"search\">Search papers</tp>" +
		"<trp id=\"search\">Found a paper</trp><think>Second thought</think>"
	if got := orderedThinkingActivity(raw); got != want {
		t.Fatalf("orderedThinkingActivity() = %q, want %q", got, want)
	}
}
