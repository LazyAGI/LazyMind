package hostevidence

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func traceFixture(t *testing.T, parent, attempt string, extra map[string]any, closed bool) string {
	t.Helper()
	rows := []map[string]any{
		{"type": "session_meta", "payload": map[string]any{"id": "child", "timestamp": "2026-12-07T08:00:00Z", "source": map[string]any{"subagent": map[string]any{"thread_spawn": map[string]any{"parent_thread_id": parent, "agent_path": "/root/worker"}}}}},
		{"type": "event_msg", "payload": map[string]any{"type": "task_started"}},
		{"type": "event_msg", "timestamp": "2026-12-07T08:00:01Z", "payload": map[string]any{"type": "item_completed", "item": map[string]any{"type": "CommandExecution", "id": "read", "status": "completed", "command": []string{"/bin/zsh", "-lc", "cat /private/contract.json"}, "exit_code": 0, "aggregated_output": `{"session_id":"run","attempt_id":"` + attempt + `","workflow_revision":"rev","step_id":"draw"}`}}},
	}
	if extra != nil {
		rows = append(rows, map[string]any{"type": "event_msg", "timestamp": "2026-12-07T08:00:02Z", "payload": map[string]any{"type": "item_completed", "item": extra}})
	}
	if closed {
		rows = append(rows, map[string]any{"type": "event_msg", "timestamp": "2026-12-07T08:00:03Z", "payload": map[string]any{"type": "task_complete"}})
	}
	var out strings.Builder
	for _, r := range rows {
		b, e := json.Marshal(r)
		if e != nil {
			t.Fatal(e)
		}
		out.Write(b)
		out.WriteByte('\n')
	}
	return out.String()
}

func TestNativeTraceBindsContractAndRedactsPrivateData(t *testing.T) {
	raw := traceFixture(t, "parent", "attempt", map[string]any{"type": "Extension", "id": "image", "kind": "image_gen.generation", "status": "completed", "revisedPrompt": "private prompt"}, true)
	e, err := readCodexTrace(context.Background(), strings.NewReader(raw), "parent", "/root/worker", "run", "attempt")
	if err != nil {
		t.Fatal(err)
	}
	if !e.Complete || e.RevisionID != "rev" || e.StepID != "draw" || len(e.Calls) != 2 || e.Calls[1].Tool != "image_gen.generation" {
		t.Fatalf("bad receipts: %+v", e)
	}
	b, _ := json.Marshal(e)
	for _, secret := range []string{"private prompt", "aggregated_output"} {
		if strings.Contains(string(b), secret) {
			t.Fatalf("leaked %s", secret)
		}
	}
}

func TestNativeInputEvidenceIsBoundedAndOmitsCredentials(t *testing.T) {
	budget := 64 << 10
	if value, omitted := inputPreview([]byte(`["python3","-c","print(1)"]`), &budget); value == "" || omitted {
		t.Fatal("safe invocation lost")
	}
	for _, source := range []string{`API_KEY=private-value python3 app.py`, `Authorization: Bearer private-value`, strings.Repeat("x", (16<<10)+1)} {
		if value, omitted := inputPreview([]byte(source), &budget); value != "" || !omitted {
			t.Fatal("unsafe or oversized input exposed")
		}
	}
}

func TestNativeTraceRejectsUnboundOrOpenWorkers(t *testing.T) {
	for _, tc := range []struct {
		parent, attempt string
		closed          bool
	}{{"foreign", "attempt", true}, {"parent", "other", true}, {"parent", "attempt", false}} {
		raw := traceFixture(t, tc.parent, tc.attempt, nil, tc.closed)
		if _, err := readCodexTrace(context.Background(), strings.NewReader(raw), "parent", "/root/worker", "run", "attempt"); err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
}

func TestClosedWorkerFollowupCannotReuseEarlierEvidence(t *testing.T) {
	raw := traceFixture(t, "parent", "attempt", nil, true) + `{"type":"event_msg","payload":{"type":"task_started"}}` + "\n"
	if _, err := readCodexTrace(context.Background(), strings.NewReader(raw), "parent", "/root/worker", "run", "attempt"); err == nil {
		t.Fatal("followup turn reused earlier coverage")
	}
}

func TestUnknownAndDelegatedEventsDoNotClaimCompleteCoverage(t *testing.T) {
	for _, event := range []map[string]any{
		{"type": "NewTool", "id": "new"},
		{"type": "McpToolCall", "id": "live", "tool": "lookup", "status": "inProgress"},
		{"type": "CollabAgentToolCall", "id": "spawn", "tool": "spawn_agent", "status": "completed"},
	} {
		e, err := readCodexTrace(context.Background(), strings.NewReader(traceFixture(t, "parent", "attempt", event, true)), "parent", "/root/worker", "run", "attempt")
		if err != nil {
			t.Fatal(err)
		}
		if e.Complete {
			t.Fatalf("uncovered event accepted: %v", event)
		}
	}
}

func TestForkMetadataDoesNotReplaceWorkerOwnership(t *testing.T) {
	raw := traceFixture(t, "parent", "attempt", nil, true)
	split := strings.IndexByte(raw, '\n') + 1
	inherited := `{"type":"session_meta","payload":{"id":"parent","source":"vscode"}}` + "\n"
	e, err := readCodexTrace(context.Background(), strings.NewReader(raw[:split]+inherited+raw[split:]), "parent", "/root/worker", "run", "attempt")
	if err != nil || e.TraceID != "child" || !e.Complete {
		t.Fatalf("inherited context replaced child: %v", err)
	}
	foreign := strings.Replace(inherited, `"id":"parent"`, `"id":"foreign"`, 1)
	if _, err := readCodexTrace(context.Background(), strings.NewReader(raw[:split]+foreign+raw[split:]), "parent", "/root/worker", "run", "attempt"); err == nil {
		t.Fatal("accepted foreign metadata")
	}
}
