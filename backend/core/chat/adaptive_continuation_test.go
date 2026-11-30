package chat

import (
	"testing"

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
