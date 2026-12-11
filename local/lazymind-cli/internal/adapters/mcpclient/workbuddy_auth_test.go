package mcpclient

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	workbuddyadapter "lazymind/agentconnector/internal/adapters/workbuddy"
	"lazymind/agentconnector/internal/agentexec"
	"lazymind/agentconnector/internal/agentintegration"
	"lazymind/agentconnector/internal/credentials"
	"lazymind/agentconnector/internal/mcpbridge"
	"lazymind/agentconnector/internal/workbuddyhost"
	"lazymind/agentconnector/internal/workflowconnector"
)

type workBuddyTestProbe struct{ err error }

func (p workBuddyTestProbe) Probe(context.Context) (mcpbridge.ProbeResult, error) {
	return mcpbridge.ProbeResult{}, p.err
}

func TestWorkBuddyConnectChecksAuthenticationBeforeConfigurationOrRestart(t *testing.T) {
	for _, tc := range []struct {
		name     string
		auth     workbuddyadapter.AuthenticationResult
		state    agentintegration.State
		issue    string
		login    bool
		stage    string
		probeErr error
	}{
		{name: "LazyMind signed out during probe", probeErr: fmt.Errorf("connect MCP: %w", credentials.ErrAuthenticationRequired), state: agentintegration.Failed, issue: "lazymind_auth_required", stage: "probe"},
		{name: "signed out", auth: workbuddyadapter.AuthenticationResult{LoginRequired: true, Message: "signed out"}, state: agentintegration.ActionRequired, issue: "workbuddy_login_required", login: true, stage: "login"},
		{name: "expired", auth: workbuddyadapter.AuthenticationResult{LoginRequired: true, Message: "expired"}, state: agentintegration.ActionRequired, issue: "workbuddy_login_required", login: true, stage: "login"},
		{name: "unreadable", auth: workbuddyadapter.AuthenticationResult{Message: "fixture private diagnostic"}, state: agentintegration.Failed, issue: "workbuddy_auth_unreadable", stage: "login"},
		// A valid WorkBuddy session proceeds to the separate LazyMind account
		// check. It must not be sent back through WorkBuddy login.
		{name: "signed in", auth: workbuddyadapter.AuthenticationResult{Ready: true}, state: agentintegration.Failed, issue: "lazymind_auth_required", stage: "pairing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			setTestHome(t, root)
			home := filepath.Join(root, "lazy-home")
			t.Setenv("LAZYMIND_HOME", home)
			t.Setenv("LAZYMIND_CONNECTOR_CONFIG", "")
			installWorkBuddyAuthTestDesktop(t, root)
			path := configPath(WorkBuddy)
			original := `{"mcpServers":{"other":{"command":"keep"}}}`
			writeTestFile(t, path, original)
			previous := workBuddyAuthentication
			calls := 0
			workBuddyAuthentication = func() workbuddyadapter.AuthenticationResult { calls++; return tc.auth }
			t.Cleanup(func() { workBuddyAuthentication = previous })
			adapter := testAdapter(WorkBuddy)
			adapter.self, _ = os.Executable()
			adapter.home = home
			adapter.bridge = workBuddyTestProbe{err: tc.probeErr}
			status := adapter.Connect(context.Background())
			wantCalls := 1
			if tc.probeErr != nil {
				wantCalls = 0
			}
			if calls != wantCalls || status.State != tc.state || status.Issue == nil || status.Issue.Code != tc.issue {
				t.Fatalf("calls=%d status=%+v issue=%+v", calls, status, status.Issue)
			}
			if tc.login {
				if status.Action == nil || status.Action.Kind != "login" {
					t.Fatalf("missing login action: %+v", status.Action)
				}
			} else if status.Action != nil {
				t.Fatalf("unknown auth must not initiate login: %+v", status.Action)
			}
			if status.Issue.Stage != tc.stage || status.Issue.OperationID == "" {
				t.Fatalf("missing login operation correlation: %+v", status.Issue)
			}
			body, err := os.ReadFile(path)
			if err != nil || string(body) != original {
				t.Fatalf("auth precheck changed MCP config: %s, %v", body, err)
			}

			for _, path := range []string{workbuddyhost.ConfigPath(home), filepath.Join(home, "workflow-hosts")} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("auth precheck created pairing/configuration %q: %v", path, err)
				}
			}
			log, err := os.ReadFile(filepath.Join(home, "logs", "agent-setup.log"))
			if err != nil {
				t.Fatal(err)
			}
			for _, stage := range []string{"pairing", "configuration", "restart", "control"} {
				if stage == tc.stage {
					continue
				}
				if strings.Contains(string(log), `"stage":"`+stage+`"`) {
					t.Fatalf("auth failure advanced to %s", stage)
				}
			}
			if strings.Contains(string(log)+status.Message, "fixture private diagnostic") {
				t.Fatal("auth inspection detail leaked into user result or log")
			}
		})
	}
}

func TestWorkBuddyRegistrationOnInstallFailure(t *testing.T) {
	for _, registration := range []string{"first connection", "existing", "existing with old launcher", "another deployment"} {
		t.Run(registration, func(t *testing.T) {
			root := t.TempDir()
			setTestHome(t, root)
			home := filepath.Join(root, "lazy-home")
			t.Setenv("LAZYMIND_HOME", home)
			t.Setenv("LAZYMIND_CONNECTOR_CONFIG", "")
			t.Setenv("LAZYMIND_RUNTIME_PROFILE", "")
			t.Setenv("LAZYMIND_NODE_BIN", filepath.Join(root, "missing-node"))
			installWorkBuddyAuthTestDesktop(t, root)
			previous := workBuddyAuthentication
			workBuddyAuthentication = func() workbuddyadapter.AuthenticationResult {
				return workbuddyadapter.AuthenticationResult{Ready: true}
			}
			t.Cleanup(func() { workBuddyAuthentication = previous })

			adapter := testAdapter(WorkBuddy)
			adapter.self = installWorkBuddyTestConnector(t, root)
			adapter.home = home
			adapter.bridge = workBuddyTestProbe{}
			store, err := credentials.NewStore(home, "")
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Save(credentials.Credentials{
				ServerURL: "http://localhost:8091", Username: "tester", AccessToken: "access", RefreshToken: "refresh",
			}); err != nil {
				t.Fatal(err)
			}
			path := configPath(WorkBuddy)
			var original []byte
			if registration != "first connection" {
				command := adapter.self
				if registration == "existing with old launcher" {
					command = filepath.Join(root, "old-launcher.exe")
				}
				entryHome := home
				if registration == "another deployment" {
					entryHome = filepath.Join(root, "previous")
				}
				entry := struct {
					stdioMCPDefinition
					Disabled bool   `json:"disabled"`
					Cwd      string `json:"cwd"`
				}{legacyTestStdio(command, entryHome, adapter.hostID, WorkBuddy), true, root}
				original, err = json.Marshal(map[string]any{"mcpServers": map[string]any{serverName: entry}})
				if err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, path, string(original))
			}
			status := adapter.Connect(t.Context())
			if status.State != agentintegration.Failed || status.Issue == nil || status.Issue.Code != "runtime_unavailable" || status.Issue.Stage != "pairing" {
				t.Fatalf("expected a Node runtime failure, got %+v", status)
			}
			if _, err := workflowconnector.Resolve(home, string(WorkBuddy)); err != nil {
				t.Fatalf("Node check never reached a prepared Connector: %v", err)
			}
			if original != nil {
				got, err := os.ReadFile(path)
				if err != nil || string(got) != string(original) {
					t.Fatalf("failed reconnect rewrote the existing registration: %s, %v", got, err)
				}
				return
			}
			state, err := readManagedConfig(WorkBuddy, path, adapter.self, home, adapter.hostID)
			if err != nil || state.configured || status.CanDisconnect || status.RetryAction != "connect" {
				t.Fatalf("failed Node preparation published shared state or lost retry: %+v, %+v, %v", state, status, err)
			}
		})
	}
}

func installWorkBuddyAuthTestDesktop(t *testing.T, root string) {
	t.Helper()
	app := filepath.Join(root, "WorkBuddy.exe")
	writeTestFile(t, app, "non-executable fixture")
	if _, err := agentexec.SetExecutableBinding(agentexec.WorkBuddyDesktop, app); err != nil {
		t.Fatal(err)
	}
	manifest := []byte(`{"version":"5.9.3"}`)
	header, err := json.Marshal(map[string]any{"files": map[string]any{"package.json": map[string]any{"size": len(manifest), "offset": "0"}}})
	if err != nil {
		t.Fatal(err)
	}
	size := (len(header) + 3) &^ 3
	archive := make([]byte, 16+size)
	binary.LittleEndian.PutUint32(archive, 4)
	binary.LittleEndian.PutUint32(archive[4:], uint32(size+8))
	binary.LittleEndian.PutUint32(archive[8:], uint32(size+4))
	binary.LittleEndian.PutUint32(archive[12:], uint32(len(header)))
	copy(archive[16:], header)
	archive = append(archive, manifest...)
	writeTestFile(t, filepath.Join(root, "resources", "app.asar"), string(archive))
}

func installWorkBuddyTestConnector(t *testing.T, root string) string {
	t.Helper()
	executable := filepath.Join(root, "lazymind.exe")
	writeTestFile(t, executable, "connector test executable")
	dir := filepath.Join(root, "workflow-connectors", string(WorkBuddy))
	files := []string{"main.mjs", "presentation.mjs", "control.mjs"}
	digest := sha256.New()
	for _, file := range files {
		body := "export {}; // " + file
		writeTestFile(t, filepath.Join(dir, file), body)
		sum := sha256.Sum256([]byte(body))
		digest.Write([]byte(file))
		digest.Write([]byte{0})
		digest.Write(sum[:])
	}
	manifest := workflowconnector.Manifest{Schema: 1, Host: string(WorkBuddy), Version: "1.0.0", Release: fmt.Sprintf("%x", digest.Sum(nil)),
		Entry: files[0], Presentation: files[1], Control: files[2], Files: files}
	body, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(dir, "connector.json"), string(body))
	return executable
}
