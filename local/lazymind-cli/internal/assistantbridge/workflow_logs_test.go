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
