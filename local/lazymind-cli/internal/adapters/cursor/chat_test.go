package cursor

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"lazymind/agentconnector/internal/chatagent"
	"lazymind/agentconnector/internal/connectorlauncher"
)

func TestCursorAgentAvailabilityUsesOfficialStatus(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX script")
	}
	root := t.TempDir()
	binary := writeCursorFixture(t, root, `#!/bin/sh
if [ "$1" = "--version" ] || [ "$1" = "status" ]; then exit 0; fi
exit 1
`)
	runner := newCursorChatRunnerFixture(t, root, binary)
	if status := runner.Availability(t.Context()); !status.Ready || status.Reason != "" {
		t.Fatalf("availability=%+v", status)
	}
}

func TestCursorAgentAvailabilityExplainsLoginRequirement(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX script")
	}
	root := t.TempDir()
	binary := writeCursorFixture(t, root, "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then exit 0; fi\nif [ \"$1\" = \"status\" ]; then echo 'Not logged in'; exit 0; fi\nexit 1\n")
	runner := newCursorChatRunnerFixture(t, root, binary)
	if status := runner.Availability(t.Context()); status.Ready || status.TimedOut || status.Reason != "Cursor Agent CLI is not signed in; run `cursor-agent login`" {
		t.Fatalf("availability=%+v", status)
	}
}

func TestCursorAgentAvailabilityDoesNotMisreportStatusFailureAsSignedOut(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX script")
	}
	root := t.TempDir()
	binary := writeCursorFixture(t, root, "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then exit 0; fi\nif [ \"$1\" = \"status\" ]; then echo 'ERROR: SecItemCopyMatching failed -50' >&2; exit 139; fi\nexit 1\n")
	runner := newCursorChatRunnerFixture(t, root, binary)
	status := runner.Availability(t.Context())
	if status.Ready || status.TimedOut || status.Reason != "Cursor Agent CLI status check failed; retry or run `cursor-agent status`" {
		t.Fatalf("availability=%+v", status)
	}
}

func TestCursorAgentAvailabilityAllowsSlowOfficialStatus(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX script")
	}
	root := t.TempDir()
	binary := writeCursorFixture(t, root, `#!/bin/sh
if [ "$1" = "--version" ]; then exit 0; fi
if [ "$1" = "status" ]; then sleep 6; echo 'Logged in'; exit 0; fi
exit 1
`)
	runner := newCursorChatRunnerFixture(t, root, binary)
	if status := runner.Availability(t.Context()); !status.Ready || status.Reason != "" {
		t.Fatalf("availability=%+v", status)
	}
}

func TestCursorAgentAvailabilityRetriesTransientStatusFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX script")
	}
	root := t.TempDir()
	attempt := filepath.Join(root, "status-attempted")
	binary := writeCursorFixture(t, root, `#!/bin/sh
if [ "$1" = "--version" ]; then exit 0; fi
if [ "$1" = "status" ]; then
  if [ ! -f "`+attempt+`" ]; then touch "`+attempt+`"; echo 'temporary status failure' >&2; exit 1; fi
  echo 'Logged in'; exit 0
fi
exit 1
`)
	runner := newCursorChatRunnerFixture(t, root, binary)
	if status := runner.Availability(t.Context()); !status.Ready || status.Reason != "" {
		t.Fatalf("availability=%+v", status)
	}
}

func TestCursorAgentAvailabilityRecognizesSignedOutFailureOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX script")
	}
	root := t.TempDir()
	binary := writeCursorFixture(t, root, "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then exit 0; fi\nif [ \"$1\" = \"status\" ]; then echo 'Not logged in' >&2; exit 1; fi\nexit 1\n")
	runner := newCursorChatRunnerFixture(t, root, binary)
	if status := runner.Availability(t.Context()); status.Ready || status.TimedOut || status.Reason != "Cursor Agent CLI is not signed in; run `cursor-agent login`" {
		t.Fatalf("availability=%+v", status)
	}
}

func TestCursorLoginUsesAgentCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX script")
	}
	root := t.TempDir()
	marker := filepath.Join(root, "logged-in")
	binary := writeCursorFixture(t, root, "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then exit 0; fi\nif [ \"$1\" = \"login\" ]; then touch \""+marker+"\"; exit 0; fi\nexit 1\n")
	if err := Login(context.Background(), binary); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("login command was not invoked: %v", err)
	}
}

func TestCursorRunForcesMCPApprovalInsideSandbox(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fixture uses a POSIX script")
	}
	root := t.TempDir()
	t.Setenv("LAZYMIND_HOME", filepath.Join(root, "lazymind"))
	argumentsPath := filepath.Join(root, "arguments")
	binary := writeCursorFixture(t, root, `#!/bin/sh
printf '%s\n' "$@" > "`+argumentsPath+`"
echo '{"type":"system","subtype":"init","session_id":"thread-1"}'
echo '{"type":"assistant","timestamp_ms":1,"message":{"content":[{"type":"text","text":"ok"}]}}'
echo '{"type":"result","subtype":"success","is_error":false,"result":"ok"}'
`)
	runner := &ChatRunner{binary: binary, self: binary, home: filepath.Join(root, "lazymind")}
	err := runner.Run(context.Background(), chatagent.Run{
		RunID: "run-1", ConversationID: "conversation-1", Action: "start",
		LeaseToken: "lease-1", HostID: "host-1", Prompt: "test",
	}, func(chatagent.Event) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(argumentsPath)
	if err != nil {
		t.Fatal(err)
	}
	arguments := "\n" + string(body)
	if !strings.Contains(arguments, "\n--force\n") || !strings.Contains(arguments, "\n--sandbox\nenabled\n") {
		t.Fatalf("Cursor arguments do not force MCP approval inside the sandbox:\n%s", body)
	}
}

func newCursorChatRunnerFixture(t *testing.T, root, binary string) *ChatRunner {
	t.Helper()
	home := filepath.Join(root, "lazymind")
	t.Setenv("LAZYMIND_HOME", home)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := connectorlauncher.Publish(t.Context(), home, self); err != nil {
		t.Fatal(err)
	}
	runner, err := NewChatRunner(binary)
	if err != nil {
		t.Fatal(err)
	}
	return runner
}

func writeCursorFixture(t *testing.T, root, body string) string {
	t.Helper()
	path := filepath.Join(root, "cursor-agent")
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}
