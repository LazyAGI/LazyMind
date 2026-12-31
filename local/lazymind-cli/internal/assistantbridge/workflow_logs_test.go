package assistantbridge

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestWorkflowHostLogRedactsAndPreservesAllowedTruncation(t *testing.T) {
	at := time.Unix(1800000000, 0)
	read := workflowLogRead{CutoffMS: at.UnixMilli(), ResultsCutoffMS: at.UnixMilli()}
	rows := filterWorkflowHostLogs(read, []workflowHostLog{{
		Time: at, Event: "tool.result", Status: "failed", ErrorDetail: "test failed\nX-Auth-Token: private-header",
		ErrorStack: strings.Repeat("s", 8193), TruncatedFields: []string{"error_detail", "text"},
	}})
	if len(rows) != 1 || strings.Contains(rows[0].ErrorDetail, "private-header") ||
		!slices.Equal(rows[0].TruncatedFields, []string{"error_detail", "error_stack"}) {
		t.Fatalf("unexpected filtered result: %+v", rows)
	}
}

func TestWorkflowHostLogLateAnswerRequiresBoundTurnAndConsent(t *testing.T) {
	at := time.Unix(1800000000, 0)
	read := workflowLogRead{CutoffMS: at.UnixMilli(), ResultsCutoffMS: at.Add(time.Second).UnixMilli(), IncludeConversation: true}
	answer := workflowHostLog{Time: at.Add(time.Second), Event: "conversation.assistant", TurnID: "turn", RunBound: true, Text: "final"}
	unbound, late, prompt := answer, answer, answer
	unbound.RunBound = false
	late.Time = late.Time.Add(time.Millisecond)
	prompt.Event = "conversation.user"
	rows := filterWorkflowHostLogs(read, []workflowHostLog{answer, unbound, late, prompt})
	if len(rows) != 1 || rows[0].Text != "final" || rows[0].RunBound {
		t.Fatalf("unexpected dialogue: %+v", rows)
	}
	read.IncludeConversation = false
	if len(filterWorkflowHostLogs(read, []workflowHostLog{answer})) != 0 {
		t.Fatal("exported dialogue without consent")
	}
}
