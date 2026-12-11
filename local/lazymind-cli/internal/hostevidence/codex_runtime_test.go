package hostevidence

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCodexTurnRuntimeOnlyReadsBoundTurnsBeforeCutoff(t *testing.T) {
	const transcript = `{"type":"session_meta","payload":{"id":"thread","cli_version":"1.2.3","model_provider":"test-provider","cwd":"/private/workspace"}}
{"type":"turn_context","timestamp":"2026-12-01T00:00:00Z","payload":{"turn_id":"unrelated","model":"private-model"}}
{"type":"turn_context","timestamp":"2026-12-01T00:00:00Z","payload":{"turn_id":"bound","model":"recorded-model","effort":"low","user_instructions":"private"}}
{"type":"turn_context","timestamp":"2026-12-01T00:00:02Z","payload":{"turn_id":"late","model":"future-model"}}`
	cutoff := time.Date(2026, 12, 1, 0, 0, 1, 0, time.UTC)
	turns := map[string]bool{"bound": true, "late": true}
	got := readCodexTurnRuntime(t.Context(), strings.NewReader(transcript), "thread", turns, cutoff)
	want := []CodexTurnRuntime{{TurnID: "bound", ClientVersion: "1.2.3", Model: "recorded-model", ModelProvider: "test-provider", ReasoningEffort: "low"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if got := readCodexTurnRuntime(t.Context(), strings.NewReader(transcript), "other", turns, cutoff); len(got) != 0 {
		t.Fatalf("accepted runtime for another thread: %+v", got)
	}
}
