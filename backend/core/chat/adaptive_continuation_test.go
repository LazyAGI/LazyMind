package chat

import (
	"encoding/json"
	"testing"

	"lazymind/core/common/orm"
	"lazymind/core/workflow"
)

func TestAdaptiveAnswerContinuationPreservesContextAndDistinguishesUserInput(t *testing.T) {
	for _, kind := range []string{"", "continue", "adaptive_answer"} {
		t.Run(kind, func(t *testing.T) {
			context := map[string]any{"session_id": "session", "workflow_id": "notice", "revision_id": "revision"}
			body := map[string]any{"workflow_context": context, "query": "请继续；活动改为15:00"}
			markAdaptiveAnswerContinuation(body, workflow.NativeControlCommand{Kind: kind, SessionID: "session"})
			if context["revision_id"] != "revision" || context["workflow_id"] != "notice" {
				t.Fatal("lost revision-bound workflow context")
			}
			_, synthetic := context["synthetic_source"]
			if synthetic != (kind == "adaptive_answer") {
				t.Fatal("ordinary user input was confused with an admitted clarification wake-up")
			}
		})
	}
}

func TestAdaptiveAnswerMarkerSurvivesHistoryAndOnlyExactRegeneration(t *testing.T) {
	query := "已补充动态工作流所需信息，请读取最新状态继续执行。"
	raw := map[string]any{"input": []any{map[string]any{"input_type": "text", "text": query}}}
	ext, err := adaptiveAnswerHistoryExt(buildChatHistoryExt(raw, query))
	if err != nil {
		t.Fatal(err)
	}
	var stored orm.ChatHistory
	stored.Ext = ext // Persisted metadata is the only source after a reload.
	for _, tc := range []struct {
		name, query        string
		regeneration, want bool
	}{
		{"regenerate", query, true, true},
		{"new turn with identical text", query, false, false},
		{"real goal edit", "活动改为15:00，地点不变", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := map[string]any{"input": []any{map[string]any{"input_type": "text", "text": tc.query}}}
			target := chatPersistTarget{IsRegeneration: tc.regeneration, Existing: &stored}
			if got := isAdaptiveAnswerRegeneration(request, tc.query, target); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			var next map[string]any
			if err := json.Unmarshal(buildChatHistoryExtWithTrail(request, tc.query, nil, target), &next); err != nil {
				t.Fatal(err)
			}
			if (next["synthetic_source"] == "adaptive_answer") != tc.want {
				t.Fatal("history misclassified edited/new input", next)
			}
		})
	}
	if _, err := adaptiveAnswerHistoryExt(json.RawMessage(`broken`)); err == nil {
		t.Fatal("invalid metadata was discarded")
	}
}
