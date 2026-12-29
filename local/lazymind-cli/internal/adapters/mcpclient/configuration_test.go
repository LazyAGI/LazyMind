package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	workbuddyadapter "lazymind/agentconnector/internal/adapters/workbuddy"
	"lazymind/agentconnector/internal/agentexec"
	"lazymind/agentconnector/internal/agentintegration"
	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/credentials"
	"lazymind/agentconnector/internal/localfile"
	"lazymind/agentconnector/internal/workbuddyhost"
	"lazymind/agentconnector/internal/workflowconnector"
)

func TestProductEntryCanBeReplacedAcrossLazyMindEnvironments(t *testing.T) {
	for _, kind := range []Kind{Cursor, Raccoon, TRAEWork} {
		t.Run(string(kind), func(t *testing.T) {
			root := t.TempDir()
			setTestHome(t, root)
			t.Setenv("APPDATA", filepath.Join(root, "roaming"))
			home := filepath.Join(root, "current")
			t.Setenv("LAZYMIND_HOME", home)
			t.Setenv("LAZYMIND_CONNECTOR_CONFIG", "")
			adapter := testAdapter(kind)
			adapter.home = home
			adapter.self, _ = os.Executable()
			adapter.bridge = dshTestProbe{}
			targets := map[Kind]agentexec.BindingTarget{Cursor: agentexec.CursorDesktop, Raccoon: agentexec.RaccoonDesktop, TRAEWork: agentexec.TRAEWorkDesktop}
			bindDesktopForTest(t, targets[kind])
			path := configPath(kind)
			writeTestFile(t, path, `{"mcpServers":{"unrelated":{"command":"keep"}}}`)
			oldCLI := filepath.Join(root, "local", "lazymind")
			writeTestFile(t, oldCLI, "old CLI")
			if err := writeManagedConfig(kind, path, oldCLI, filepath.Join(root, "old-home"), "old-host", false); err != nil {
				t.Fatal(err)
			}
			oldReference := connectorconfig.Path(filepath.Join(root, "old-home"), string(kind), "")
			writeTestFile(t, oldReference, "{broken")
			status := adapter.Status(context.Background())
			if status.Enabled == nil || *status.Enabled || status.CanDisconnect || !status.CanConnect ||
				status.State != agentintegration.Conflict || status.Issue.Code != "environment_mismatch" {
				t.Fatalf("foreign configuration: %+v", status)
			}
			status = adapter.Connect(context.Background())
			if kind == Cursor {
				if status.Action == nil || status.Action.Kind != "open_url" {
					t.Fatalf("Cursor did not request native approval: %+v", status)
				}
				if err := writeManagedConfig(kind, path, adapter.self, home, adapter.hostID, false); err != nil {
					t.Fatal(err)
				}
			} else if status.State != agentintegration.Enabled {
				t.Fatalf("reconnect: %+v", status)
			}
			state, err := readManagedConfig(kind, path, adapter.self, home, adapter.hostID)
			if err != nil || !state.current {
				t.Fatalf("current configuration: %+v %v", state, err)
			}
			_, servers, err := readJSONConfig(path)
			if err != nil || servers["unrelated"] == nil {
				t.Fatal("lost unrelated entry", err)
			}

		})
	}
}

func TestWorkBuddySwitchesDeploymentsThroughConnect(t *testing.T) {
	for _, tc := range []struct {
		name           string
		sameDeployment bool
		restartIssue   string
		controlIssue   string
		expectedReload []int
	}{
		{name: "old deployment has invalid private records", expectedReload: []int{9333}},
		{name: "existing approval and choices survive publication", sameDeployment: true, expectedReload: []int{9333}},
		{name: "WorkBuddy must exit first", restartIssue: "quit_required", expectedReload: []int{9333}},
		{name: "new control check fails", controlIssue: "pairing_account_mismatch", expectedReload: []int{9333, 9433}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			setTestHome(t, root)
			owner := testAdapter(WorkBuddy)
			owner.home, owner.hostID = filepath.Join(root, "desktop"), "desktop-host"
			owner.self = installWorkBuddyTestConnector(t, root)
			other := testAdapter(WorkBuddy)
			other.home = filepath.Join(root, "compose")
			other.self = owner.self
			if tc.sameDeployment {
				owner.home, owner.hostID = other.home, other.hostID
				owner.self = filepath.Join(root, "old-launcher")
			}
			other.bridge = workBuddyTestProbe{}
			t.Setenv("LAZYMIND_HOME", other.home)
			t.Setenv("LAZYMIND_CONNECTOR_CONFIG", "")
			t.Setenv("LAZYMIND_RUNTIME_PROFILE", "")
			installWorkBuddyAuthTestDesktop(t, root)
			node := filepath.Join(root, "node")
			if runtime.GOOS == "windows" {
				var err error
				node, err = exec.LookPath("node.exe")
				if err != nil {
					t.Skip("Node is required for the WorkBuddy desktop fixture")
				}
			} else {
				writeTestFile(t, node, "#!/bin/sh\nprintf 'v24.0.0\n'\n")
				if err := os.Chmod(node, 0700); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("LAZYMIND_NODE_BIN", node)

			path := configPath(WorkBuddy)
			writeTestFile(t, path, `{"mcpServers":{"unrelated":{"command":"keep"}}}`)
			if err := writeManagedConfig(WorkBuddy, path, owner.self, owner.home, owner.hostID, false); err != nil {
				t.Fatal(err)
			}
			cwd := ""
			if tc.sameDeployment {
				cwd = root
				entry := map[string]any{"command": owner.self, "args": []string{"mcp", "proxy"},
					"env": legacyTestStdio(owner.self, owner.home, owner.hostID, WorkBuddy).Env,
					"cwd": cwd, "disabled": true, "custom": "keep"}
				body, err := json.Marshal(map[string]any{"mcpServers": map[string]any{serverName: entry, "unrelated": map[string]string{"command": "keep"}}})
				if err != nil {
					t.Fatal(err)
				}
				var indented bytes.Buffer
				if err := json.Indent(&indented, body, "", "  "); err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, path, indented.String())
			} else {
				// An inaccessible directory in place of a connection record and
				// invalid startup files cannot prevent status or takeover.
				ref := connectorconfig.Path(owner.home, string(WorkBuddy), "")
				if err := os.Remove(ref); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(ref, 0000); err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, workbuddyhost.ConfigPath(owner.home), "{broken")
				writeTestFile(t, filepath.Join(owner.home, "workbuddy-workflow", "startup-environment.json"), "{broken")
			}
			_, oldServers, err := readJSONConfig(path)
			if err != nil {
				t.Fatal(err)
			}
			var oldEntry stdioMCPDefinition
			if err := json.Unmarshal(oldServers[serverName], &oldEntry); err != nil {
				t.Fatal(err)
			}
			key := workbuddyApprovalKey(oldEntry, cwd)
			approvalPath := filepath.Join(filepath.Dir(path), "mcp-approvals.json")
			writeTestFile(t, approvalPath, `{"`+key+`":123}`)
			store, err := credentials.NewStore(other.home, "")
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Save(credentials.Credentials{
				ServerURL: "http://localhost:8091", Username: "tester", AccessToken: "access", RefreshToken: "refresh",
			}); err != nil {
				t.Fatal(err)
			}
			oldAuth, oldStartup, oldPrepare, oldHealth := workBuddyAuthentication, workBuddyConfigureStartup, workBuddyPrepareDesktop, workBuddyStartupHealth
			oldWaitReady := workBuddyWaitReady
			t.Cleanup(func() {
				workBuddyAuthentication, workBuddyConfigureStartup, workBuddyPrepareDesktop, workBuddyStartupHealth = oldAuth, oldStartup, oldPrepare, oldHealth
				workBuddyWaitReady = oldWaitReady
			})
			workBuddyAuthentication = func() workbuddyadapter.AuthenticationResult {
				return workbuddyadapter.AuthenticationResult{Ready: true}
			}
			workBuddyStartupHealth = func(context.Context, string, int) string { return "" }
			oldStartupPort := workBuddyStartupControlPort
			t.Cleanup(func() { workBuddyStartupControlPort = oldStartupPort })
			workBuddyStartupControlPort = func(context.Context) int { return 9433 }
			startupOwner := owner.home
			workBuddyConfigureStartup = func(_ context.Context, home, previous, _ string, _ int, publish func() error) (func(context.Context) error, error) {
				wantPrevious := owner.home
				if tc.sameDeployment {
					wantPrevious = ""
				}
				if home != other.home || previous != wantPrevious {
					t.Fatalf("startup handoff selected %q and %q", home, previous)
				}
				if err := publish(); err != nil {
					return nil, err
				}
				startupOwner = home
				return func(context.Context) error { startupOwner = previous; return nil }, nil
			}
			var ports []int
			workBuddyPrepareDesktop = func(_ context.Context, port int, reload bool) error {
				ports = append(ports, port)
				if !reload {
					t.Fatal("WorkBuddy MCP was not reloaded")
				}
				if len(ports) > 1 {
					return nil
				}
				if tc.restartIssue != "" {
					return &workbuddyhost.SetupError{Code: tc.restartIssue, Err: errors.New("WorkBuddy fixture restart")}
				}
				return nil
			}
			workBuddyWaitReady = func(ctx context.Context, home, scope string, since time.Time) error {
				config, pair, err := workbuddyhost.Load(home, scope)
				if err != nil {
					return err
				}
				// Publish one fresh heartbeat for both readiness and status reads.
				now := time.Now().UnixMilli()
				heartbeat := workbuddyhost.Status{ConnectorID: pair.ConnectorID, CheckedAt: now, Ready: true, Version: "5.9.3",
					Cancellation: "session", BridgeURL: "http://127.0.0.1:19091",
					ConnectionEvidence: workflowconnector.ConnectionEvidence{PairingRevision: pair.RuntimeRevision,
						Connection: &workflowconnector.ConnectionObservation{CheckedAt: now, Issue: tc.controlIssue}}}
				body, err := json.Marshal(heartbeat)
				if err != nil {
					return err
				}
				if err := localfile.Write(config.PairingFile+".workbuddy-status.json", body, 0600); err != nil {
					return err
				}
				return workbuddyhost.WaitReady(ctx, home, scope, since)
			}

			assertSwitchable := func(status agentintegration.Status) {
				t.Helper()
				if status.State != agentintegration.Conflict || status.Issue == nil || status.Issue.Code != "environment_mismatch" ||
					status.Enabled == nil || *status.Enabled || !status.CanConnect || status.CanDisconnect {
					t.Fatalf("expected a switchable registration owned by another deployment, got %+v", status)
				}
			}
			if !tc.sameDeployment {
				assertSwitchable(other.Status(t.Context()))
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			result := other.Connect(ctx)
			if !slices.Equal(ports, tc.expectedReload) {
				t.Fatalf("WorkBuddy reloads: %v, want %v (result %+v)", ports, tc.expectedReload, result)
			}
			_, currentServers, err := readJSONConfig(path)
			if err != nil || len(currentServers) != 2 || !bytes.Equal(currentServers["unrelated"], oldServers["unrelated"]) {
				t.Fatalf("another MCP server changed: %+v, %v", currentServers, err)
			}
			if tc.restartIssue != "" || tc.controlIssue != "" {
				want, stage, state := tc.restartIssue, "restart", agentintegration.ActionRequired
				if want == "" {
					want, stage, state = tc.controlIssue, "control", agentintegration.Failed
				}
				if result.State != state || result.Issue == nil || result.Issue.Code != want || result.Issue.Stage != stage ||
					result.CanDisconnect || result.RetryAction != "connect" || result.DiagnosticReason == "rollback_failed" {
					t.Fatalf("lost original failure or retry action: %+v (issue %+v)", result, result.Issue)
				}
				if startupOwner != owner.home || !bytes.Equal(currentServers[serverName], oldServers[serverName]) {
					t.Fatal("failed connection did not restore the previous startup and registration")
				}
				if trusted, enabled, err := workbuddySetup(path, currentServers[serverName]); err != nil || !trusted || !enabled {
					t.Fatalf("failed connection did not restore the prior approval: %v, %v, %v", trusted, enabled, err)
				}
				return
			}
			wantIssue := "mcp_trust_required"
			if tc.sameDeployment {
				wantIssue = "mcp_enable_required"
				var installed map[string]any
				if err := json.Unmarshal(currentServers[serverName], &installed); err != nil || installed["cwd"] != cwd ||
					installed["disabled"] != true || installed["custom"] != "keep" {
					t.Fatalf("reconnect lost WorkBuddy settings: %s, %v", currentServers[serverName], err)
				}
			}
			if result.State != agentintegration.Enabled || result.Connection == nil || !result.Connection.ControlReady ||
				!result.Connection.MCPConfigured || result.Issue == nil || result.Issue.Code != wantIssue || startupOwner != other.home {
				t.Fatalf("new connection did not reach the expected WorkBuddy step: %+v (connection %+v, issue %+v)",
					result, result.Connection, result.Issue)
			}
			state, err := readManagedConfig(WorkBuddy, path, other.self, other.home, other.hostID)
			if err != nil || !state.current || state.reference != connectorconfig.Path(other.home, string(WorkBuddy), "") {
				t.Fatalf("new registration does not target the current deployment: %+v, %v", state, err)
			}
			if tc.sameDeployment {
				return
			}
			assertSwitchable(owner.Status(t.Context()))
			assertSwitchable(owner.Disconnect(t.Context()))
			if checked := other.Status(t.Context()); checked.Enabled == nil || !*checked.Enabled || !checked.CanDisconnect {
				t.Fatalf("recheck lost actual WorkBuddy ownership after stale disconnect: %+v", checked)
			}
			read, err := readManagedConfig(WorkBuddy, path, other.self, other.home, other.hostID)
			if err != nil || !read.owned {
				t.Fatalf("late disconnect changed the new registration: %+v, %v", read, err)
			}

		})
	}
}

func TestWorkBuddyKeepsUnknownRegistration(t *testing.T) {
	for _, tc := range []struct{ body, issue string }{
		{`{"mcpServers":{"lazymind":{"command":"/other-tool","args":["mcp","proxy"]}}}`, "environment_mismatch"},
		{`{"mcpServers":{"lazymind":42}}`, "configuration_unreadable"},
		{`{malformed`, "configuration_unreadable"},
	} {
		t.Run(tc.body, func(t *testing.T) {
			root := t.TempDir()
			setTestHome(t, root)
			a := testAdapter(WorkBuddy)
			a.home = filepath.Join(root, "deployment")
			t.Setenv("LAZYMIND_HOME", a.home)
			installWorkBuddyAuthTestDesktop(t, root)
			path := configPath(WorkBuddy)
			writeTestFile(t, path, tc.body)
			for _, status := range []agentintegration.Status{a.Status(t.Context()), a.Connect(t.Context()), a.Disconnect(t.Context())} {
				if status.Issue == nil || status.Issue.Code != tc.issue || status.CanConnect || status.CanDisconnect {
					t.Fatalf("unprotected WorkBuddy configuration: %+v", status)
				}
			}
			body, err := os.ReadFile(path)
			if err != nil || string(body) != tc.body {
				t.Fatalf("WorkBuddy configuration was modified: %s, %v", body, err)
			}
		})
	}
}

func TestWorkBuddyKeepsRegistrationWhenDisconnectCleanupFails(t *testing.T) {
	root := t.TempDir()
	setTestHome(t, root)
	owner := testAdapter(WorkBuddy)
	owner.home = filepath.Join(root, "owner")
	owner.self, _ = os.Executable()
	path := configPath(WorkBuddy)
	if err := writeManagedConfig(WorkBuddy, path, owner.self, owner.home, owner.hostID, false); err != nil {
		t.Fatal(err)
	}
	localConfig := workbuddyhost.ConfigPath(owner.home)
	writeTestFile(t, localConfig, "{invalid")
	status := owner.Disconnect(t.Context())
	if status.State != agentintegration.Failed {
		t.Fatalf("expected cleanup to fail, got %+v", status)
	}
	state, err := readManagedConfig(WorkBuddy, path, owner.self, owner.home, owner.hostID)
	if err != nil || !state.owned {
		t.Fatalf("cleanup failure released WorkBuddy ownership: %+v, %v", state, err)
	}
	if err := os.Remove(localConfig); err != nil {
		t.Fatal(err)
	}
	if status = owner.Disconnect(t.Context()); status.State == agentintegration.Failed {
		t.Fatalf("owning deployment could not retry: %+v", status)
	}
	other := filepath.Join(root, "other")
	if err := writeManagedConfig(WorkBuddy, path, owner.self, other, "other-host", false); err != nil {
		t.Fatalf("WorkBuddy could not be configured after successful cleanup: %v", err)
	}
}

func TestUnreadableConfigurationIsUnknownAndHasDiagnostic(t *testing.T) {
	root := t.TempDir()
	setTestHome(t, root)
	adapter := testAdapter(Raccoon)
	adapter.home = filepath.Join(root, "state")
	writeTestFile(t, configPath(Raccoon), "{broken")
	status := adapter.Status(context.Background())
	if status.Enabled != nil || status.CanConnect || status.Issue == nil || status.Issue.Code != "configuration_unreadable" || status.DiagnosticID == "" {
		t.Fatalf("unknown: %+v", status)
	}
	before, _ := os.ReadFile(configPath(Raccoon))
	status = adapter.Disconnect(context.Background())
	after, _ := os.ReadFile(configPath(Raccoon))
	if string(before) != string(after) || status.Enabled != nil {
		t.Fatal("failed read changed the configuration")
	}
	var row map[string]any
	body, _ := os.ReadFile(status.DiagnosticLog)
	for _, line := range bytes.Split(bytes.TrimSpace(body), []byte("\n")) {
		if json.Unmarshal(line, &row) != nil {
			t.Fatal("invalid log record")
		}
	}
}

func TestFailedDisconnectKeepsActualEntryAndReportsRetry(t *testing.T) {
	root := t.TempDir()
	setTestHome(t, root)
	adapter := testAdapter(Raccoon)
	adapter.home = filepath.Join(root, "state")
	adapter.self, _ = os.Executable()
	path := configPath(Raccoon)
	if err := writeManagedConfig(Raccoon, path, adapter.self, adapter.home, adapter.hostID, false); err != nil {
		t.Fatal(err)
	}
	// An invalid lock path simulates an I/O failure without relying on OS privilege levels.
	if err := os.Remove(path + ".lazymind-lock"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+".lazymind-lock", 0700); err != nil {
		t.Fatal(err)
	}
	status := adapter.Disconnect(context.Background())
	if status.State != agentintegration.Failed || status.Enabled == nil || !*status.Enabled || status.RetryAction != "disconnect" || !status.CanDisconnect {
		t.Fatalf("failed disconnect: %+v", status)
	}
	if err := os.Remove(path + ".lazymind-lock"); err != nil {
		t.Fatal(err)
	}
	status = adapter.Disconnect(context.Background())
	if status.State == agentintegration.Failed || status.Enabled == nil || *status.Enabled {
		t.Fatalf("retry: %+v", status)
	}
}
