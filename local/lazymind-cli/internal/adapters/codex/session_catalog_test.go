package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const catalogCancellationHome = "catalog-cancellation"

func TestChatRunnerListsNativeCodexThreadsAcrossPages(t *testing.T) {
	home := filepath.Join(t.TempDir(), "codex")
	t.Setenv("CODEX_HOME", home)
	rolloutModifiedAt := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	for _, thread := range []struct {
		id        string
		directory string
	}{
		{"assigned", "sessions"},
		{"recent", "sessions"},
		{"unassigned", "sessions"},
		{"archived", "archived_sessions"},
		{"subagent", "sessions"},
	} {
		rollout := writeExecutable(t, home, filepath.Join(thread.directory, "rollout-"+thread.id+".jsonl"), strings.Join([]string{
			fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"cwd":"/current/Project"}}`, thread.id),
			`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Check the report"}]}}`,
			`{"type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"The report is ready."}]}}`,
		}, "\n")+"\n")
		if err := os.Chtimes(rollout, rolloutModifiedAt, rolloutModifiedAt); err != nil {
			t.Fatal(err)
		}
	}
	writeExecutable(t, home, ".codex-global-state.json", `{
		"local-projects": {"project": {"id": "project", "name": "Assigned project"}},
		"thread-project-assignments": {
			"assigned": {"projectKind": "local", "projectId": "project"},
			"archived": {"projectKind": "local", "projectId": "project"},
			"subagent": {"projectKind": "local", "projectId": "project"}
		},
		"projectless-thread-ids": ["recent"]
	}`)
	writeExecutable(t, home, "session_index.jsonl", `{"id":"assigned","thread_name":"Renamed report"}`+"\n")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	runner := &ChatRunner{configured: executable}
	sessions, err := runner.Sessions(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, session := range sessions {
		ids = append(ids, session.ThreadID)
	}
	slices.Sort(ids)
	if want := []string{"assigned", "recent", "unassigned"}; !slices.Equal(ids, want) {
		t.Fatalf("discovered threads %v, want %v", ids, want)
	}
	wantProjects := map[string]string{"assigned": "Assigned project", "recent": "最近", "unassigned": "Project"}
	wantUpdatedAt := map[string]time.Time{
		"assigned":   time.Date(2026, time.November, 17, 12, 30, 0, 0, time.UTC),
		"recent":     time.Date(2026, time.November, 18, 13, 45, 0, 0, time.UTC),
		"unassigned": rolloutModifiedAt,
	}
	for _, session := range sessions {
		if session.ProjectName != wantProjects[session.ThreadID] || session.ProjectKey == "" ||
			session.TurnCount != 1 || len(session.Turns) != 1 ||
			session.Turns[0].User != "Check the report" || session.Turns[0].Assistant != "The report is ready." {
			t.Fatalf("catalog lost metadata or transcript for %s: %+v", session.ThreadID, session)
		}
		if session.ThreadID == "assigned" && session.DisplayName != "Renamed report" {
			t.Fatalf("assigned thread title = %q", session.DisplayName)
		}
		if want := wantUpdatedAt[session.ThreadID]; !session.NativeUpdated.Equal(want) {
			t.Errorf("thread %s updated at %s, want %s", session.ThreadID, session.NativeUpdated, want)
		}
	}
}

func TestListCodexThreadsCancelsWithInheritedStdout(t *testing.T) {
	home := filepath.Join(t.TempDir(), catalogCancellationHome)
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(home, "ready")
	defer os.Remove(ready)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := listCodexThreads(ctx, executable, home)
		done <- err
	}()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	startupDeadline := time.After(5 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("catalog returned before the child inherited stdout: %v", err)
		case <-startupDeadline:
			t.Fatal("child did not inherit stdout")
		case <-ticker.C:
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("catalog error = %v, want context cancellation", err)
		}
	case <-time.After(time.Second):
		t.Fatal("catalog stayed blocked on the child after cancellation")
	}
}

// The test executable also serves as the configured CLI fixture, so the runner
// uses real process I/O on macOS, Linux, and Windows.
func TestMain(m *testing.M) {
	var fixture func() error
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--version":
			fmt.Println("codex-cli 0.171.0")
			return
		case "app-server":
			fixture = serveCatalogFixture
		case "hold-catalog-stdout":
			fixture = func() error { return holdCatalogStdout(os.Args[2]) }
		}
	}
	if fixture != nil {
		if err := fixture(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

func holdCatalogStdout(ready string) error {
	if err := os.WriteFile(ready, nil, 0o600); err != nil {
		return err
	}
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		if _, err := os.Stat(ready); err != nil {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}

func serveCatalogFixture() error {
	if home := os.Getenv("CODEX_HOME"); filepath.Base(home) == catalogCancellationHome {
		child := exec.Command(os.Args[0], "hold-catalog-stdout", filepath.Join(home, "ready"))
		child.Stdout = os.Stdout
		return child.Run()
	}
	decoder, encoder := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	type fixtureRequest struct {
		ID     int    `json:"id"`
		Method string `json:"method"`
		Params struct {
			Archived       *bool    `json:"archived"`
			ModelProviders []string `json:"modelProviders"`
			SourceKinds    []string `json:"sourceKinds"`
			Cursor         string   `json:"cursor"`
		} `json:"params"`
	}
	var request fixtureRequest
	read := func(method string) error {
		request = fixtureRequest{}
		if err := decoder.Decode(&request); err != nil {
			return err
		}
		if request.Method != method {
			return fmt.Errorf("received %q, want %q", request.Method, method)
		}
		return nil
	}
	respond := func(result any) error {
		return encoder.Encode(map[string]any{"id": request.ID, "result": result})
	}
	if err := read("initialize"); err != nil {
		return err
	}
	if err := respond(map[string]any{}); err != nil {
		return err
	}
	if err := read("initialized"); err != nil {
		return err
	}
	for _, page := range []struct {
		cursor string
		result json.RawMessage
	}{
		{"", json.RawMessage(`{"data":[{"id":"assigned","updatedAt":1794918600}],"nextCursor":"page-2"}`)},
		{"page-2", json.RawMessage(`{"data":[{"id":"recent","updatedAt":1795009500},{"id":"unassigned"}],"nextCursor":null}`)},
	} {
		if err := read("thread/list"); err != nil {
			return err
		}
		slices.Sort(request.Params.SourceKinds)
		if request.Params.Archived == nil || *request.Params.Archived ||
			request.Params.ModelProviders == nil || len(request.Params.ModelProviders) != 0 ||
			!slices.Equal(request.Params.SourceKinds, []string{"appServer", "cli", "vscode"}) ||
			request.Params.Cursor != page.cursor {
			return fmt.Errorf("thread/list scope or cursor is incorrect: %+v", request.Params)
		}
		if err := respond(page.result); err != nil {
			return err
		}
	}
	return nil
}
