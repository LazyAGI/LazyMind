package codex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"lazymind/agentconnector/internal/agentintegration"
	"lazymind/agentconnector/internal/codexhost"
	"lazymind/agentconnector/internal/codexplugin"
	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/connectorlauncher"
	"lazymind/agentconnector/internal/credentials"
	"lazymind/agentconnector/internal/localfile"
	"lazymind/agentconnector/internal/mcpbridge"
	"lazymind/agentconnector/internal/workflowconnector/connectortest"
	"lazymind/agentconnector/internal/workflowhost"
)

func TestPluginConnectOfflineMigrationFailureAndDisconnect(t *testing.T) {
	originalPrepare := prepareCodexDesktop
	originalWait := waitCodexReady
	originalHealth := startupHealth
	originalCleanup := cleanupCodexPresentation
	var cleanupError error
	cleanupCodexPresentation = func(string) error { return cleanupError }
	prepareCalls := 0
	var prepareError error
	var onPrepare func(string)
	prepareCodexDesktop = func(_ context.Context, home string) error {
		prepareCalls++
		if onPrepare != nil {
			onPrepare(home)
		}
		return prepareError
	}
	waitCodexReady = func(context.Context, string, string, time.Time) error { return nil }
	startupHealth = func(context.Context, string) string { return "" }
	t.Cleanup(func() {
		prepareCodexDesktop = originalPrepare
		waitCodexReady = originalWait
		startupHealth = originalHealth
		cleanupCodexPresentation = originalCleanup
	})
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable fixtures")
	}
	root := t.TempDir()
	home := filepath.Join(root, "state")
	profile := filepath.Join(root, "profile")
	t.Setenv("HOME", root)
	t.Setenv("LAZYMIND_HOME", home)
	t.Setenv("CODEX_HOME", profile)
	bindCodexDesktopForTest(t, root)
	store, _ := credentials.NewStore(home, "")
	if err := store.Save(credentials.Credentials{ServerURL: "http://127.0.0.1:1", AccessToken: "test", RefreshToken: "test"}); err != nil {
		t.Fatal(err)
	}
	self := writeExecutable(t, root, "lazymind", "#!/bin/sh\nexit 0\n")
	connectortest.WriteMinimalPackage(t, self, "codex")
	node := writeExecutable(t, root, "node", "#!/bin/sh\necho v22.23.0\n")
	t.Setenv("LAZYMIND_NODE_BIN", node)
	binary := writeExecutable(t, root, "codex", `#!/bin/sh
if [ "$1" = "--version" ]; then echo codex-cli 1.0.0; exit 0; fi
if [ "$1" = "queue" ]; then exit 0; fi
if [ "$1" = "plugin" ] && [ "$2" = "add" ]; then
 if [ -f "$CODEX_HOME/fail-install" ]; then echo install-failed >&2; exit 1; fi
 if [ -f "$CODEX_HOME/hold-install" ]; then
  /usr/bin/touch "$CODEX_HOME/install-started"
  while [ -f "$CODEX_HOME/hold-install" ]; do /bin/sleep 0.02; done
 fi
 if ! /usr/bin/grep -Fq "$3" "$CODEX_HOME/config.toml"; then
  printf '\n[plugins."%s"]\nenabled = true\n' "$3" >> "$CODEX_HOME/config.toml"
 fi
 cache="$CODEX_HOME/plugins/cache/personal/lazymind-workflow/current"
 /bin/mkdir -p "$cache"
 /bin/cp "$HOME/plugins/lazymind-workflow/.mcp.json" "$cache/.mcp.json" || exit 1
 echo installed >> "$CODEX_HOME/events"
 exit 0
fi
if [ "$1" = "mcp" ] && [ "$2" = "remove" ]; then
 printf '[mcp_servers.other]\ncommand = "other-server"\n[plugins."lazymind-workflow@personal"]\nenabled = true\n' > "$CODEX_HOME/config.toml"
 echo migrated >> "$CODEX_HOME/events"
 exit 0
fi
if [ "$1" = "plugin" ] && [ "$2" = "remove" ]; then
 printf '[mcp_servers.other]\ncommand = "other-server"\n' > "$CODEX_HOME/config.toml"
 exit 0
fi
exit 1
`)
	adapter, err := New(binary, self, &mcpbridge.Bridge{})
	if err != nil {
		t.Fatal(err)
	}
	original := "[mcp_servers.lazymind]\ncommand = \"" + self + "\"\nargs = [\"mcp\", \"proxy\"]\n[mcp_servers.other]\ncommand = \"other-server\"\n"
	path := filepath.Join(profile, "config.toml")
	_ = os.WriteFile(path, []byte(original), 0600)
	fail := filepath.Join(profile, "fail-install")
	_ = os.WriteFile(fail, []byte("fail"), 0600)
	if status := adapter.Connect(context.Background()); status.State != agentintegration.Failed {
		t.Fatalf("expected failed installation: %+v", status)
	}
	if prepareCalls != 0 {
		t.Fatal("restarted Codex after a failed plugin install")
	}
	if data, _ := os.ReadFile(path); string(data) != original {
		t.Fatal("failed install changed original MCP")
	}
	_ = os.Remove(fail)
	if status := adapter.Connect(context.Background()); status.State != agentintegration.Enabled {
		t.Fatalf("offline install failed: %+v", status)
	}
	events, _ := os.ReadFile(filepath.Join(profile, "events"))
	if string(events) != "installed\nmigrated\n" {
		t.Fatalf("migration ordering: %s", events)
	}
	if status := adapter.Connect(context.Background()); status.State != agentintegration.Enabled {
		t.Fatalf("idempotent connect failed: %+v", status)
	}
	after, _ := os.ReadFile(filepath.Join(profile, "events"))
	if string(after) != string(events) {
		t.Fatal("repeated connect reinstalled plugin")
	}
	if prepareCalls != 2 {
		t.Fatal("installed plugin skipped desktop connection")
	}
	prepareError = &codexhost.SetupError{Code: "launch_failed", Err: errors.New("fixture launch failure")}
	if status := adapter.Connect(context.Background()); status.State != agentintegration.Failed || status.Issue == nil || status.Issue.Code != "launch_failed" {
		t.Fatalf("installed plugin hid a failed restart: %+v", status)
	}
	prepareError = nil
	record, err := codexplugin.Read()
	if err != nil {
		t.Fatal(err)
	}
	heartbeat, _ := json.Marshal(map[string]any{"connector_id": record.ConnectorID, "ready": false,
		"checked_at": time.Now().UnixMilli(), "issue": "capability_unavailable"})
	if err := os.WriteFile(record.PairingFile+".codex-status.json", heartbeat, 0600); err != nil {
		t.Fatal(err)
	}
	if status := adapter.Status(context.Background()); status.State != agentintegration.Enabled || status.Connection == nil || !status.Connection.MCPConfigured || status.Connection.ControlReady || status.Issue == nil || status.Issue.Code != "capability_unavailable" {
		t.Fatalf("installed plugin and native compatibility were conflated: %+v", status)
	}
	// A removed CLI must not prevent disconnecting the registered plugin.
	useLegacyPluginCommand(t, adapter, "v0.5.0", filepath.Join(t.TempDir(), "removed", "lazymind"))
	cleanupError = errors.New("fixture cleanup failed")
	if status := adapter.Disconnect(context.Background()); status.State != agentintegration.Failed || status.Enabled == nil || *status.Enabled || status.RetryAction != "disconnect" {
		t.Fatalf("cleanup failure lost the removed configuration: %+v", status)
	}
	cleanupError = nil
	if status := adapter.Disconnect(context.Background()); status.State != agentintegration.Ready {
		t.Fatalf("disconnect failed: %+v", status)
	}
	account, _ := store.AccountScope()
	if workflowhost.Configured(home, record.ConnectorID, account) {
		t.Fatal("disconnect left pairing enabled")
	}
	config, _ := os.ReadFile(path)
	if !strings.Contains(string(config), "other-server") {
		t.Fatal("disconnect removed unrelated server")
	}
	if status := adapter.Connect(t.Context()); status.State != agentintegration.Enabled {
		t.Fatalf("restore first deployment before switching: %+v", status)
	}
	hold := filepath.Join(profile, "hold-install")
	if err := os.WriteFile(hold, nil, 0600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(hold)
	refreshResult := make(chan agentintegration.Status, 1)
	go func() { refreshResult <- adapter.Refresh(t.Context()) }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(profile, "install-started")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("native refresh never began")
		}
		time.Sleep(10 * time.Millisecond)
	}
	lockCtx, cancelLock := context.WithTimeout(t.Context(), 30*time.Millisecond)
	unlock, lockErr := localfile.LockContext(lockCtx, filepath.Join(profile, ".lazymind-integration.lock"))
	cancelLock()
	if unlock != nil {
		unlock()
	}
	if err := os.Remove(hold); err != nil {
		t.Fatal(err)
	}
	if status := <-refreshResult; status.State != agentintegration.Enabled || !errors.Is(lockErr, context.DeadlineExceeded) {
		t.Fatalf("refresh ran outside the profile integration lock: %+v, %v", status, lockErr)
	}
	secondHome := filepath.Join(root, "second-state")
	secondStore, err := credentials.NewStore(secondHome, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := secondStore.Save(credentials.Credentials{ServerURL: "http://127.0.0.1:1", AccessToken: "test", RefreshToken: "test"}); err != nil {
		t.Fatal(err)
	}
	second := *adapter
	second.home = secondHome
	second.hostID = "host-second"
	if status := second.Status(t.Context()); status.State != agentintegration.Conflict || status.Enabled == nil || *status.Enabled || !status.CanConnect || status.CanDisconnect {
		t.Fatalf("expected the first deployment's plugin to be switchable: %+v", status)
	}
	assertFirstStillRegistered := func() {
		t.Helper()
		registration, err := codexplugin.Read()
		if err != nil || registration.Home != adapter.home || adapter.Status(t.Context()).State != agentintegration.Enabled {
			t.Fatalf("lost the original Codex registration: %+v, %v", registration, err)
		}
		originalReference := connectorconfig.Path(adapter.home, "codex", profile)
		for _, path := range []string{
			filepath.Join(root, "plugins", codexplugin.Name, ".mcp.json"),
			filepath.Join(profile, "plugins", "cache", "personal", codexplugin.Name, "current", ".mcp.json"),
		} {
			body, err := os.ReadFile(path)
			if err != nil || !strings.Contains(string(body), originalReference) {
				t.Fatalf("the original MCP reference did not survive in %s: %v", path, err)
			}
		}
	}
	assertFirstStillRegistered()
	callsBeforeQuit := prepareCalls
	prepareError = &codexhost.SetupError{Code: "quit_required", Err: errors.New("fixture app declined to quit")}
	if status := second.Connect(t.Context()); status.State != agentintegration.ActionRequired ||
		status.Issue == nil || status.Issue.Code != "quit_required" || prepareCalls != callsBeforeQuit+1 {
		t.Fatalf("refused quit lost the user action or restarted the app again: %+v, calls %d", status, prepareCalls-callsBeforeQuit)
	}
	assertFirstStillRegistered()
	prepareError = &codexhost.SetupError{Code: "launch_failed", Err: errors.New("fixture launch failure")}
	onPrepare = func(home string) {
		if home == second.home {
			body, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, append(body, []byte("\n[user_setting]\nupdated = true\n")...), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	if status := second.Connect(t.Context()); status.State != agentintegration.Failed || status.Issue == nil || status.Issue.Code != "launch_failed" {
		t.Fatalf("failed switch lost the original error: %+v", status)
	}
	onPrepare, prepareError = nil, nil
	assertFirstStillRegistered()
	if config, err := os.ReadFile(path); err != nil || !strings.Contains(string(config), "[user_setting]\nupdated = true") {
		t.Fatalf("rollback lost an unrelated setting: %v", err)
	}
	if status := second.Connect(context.Background()); status.State != agentintegration.Enabled || status.Enabled == nil || !*status.Enabled {
		t.Fatalf("second environment install: %+v", status)
	}
	// A native-disabled plugin is still a saved registration and can be cleared.
	savedConfig, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(savedConfig), "enabled = true", "enabled = false")), 0600); err != nil {
		t.Fatal(err)
	}
	if status := second.Status(context.Background()); status.Enabled == nil || !*status.Enabled || status.Connection == nil || status.Connection.MCPEnabled {
		t.Fatalf("native-disabled registration: %+v", status)
	}
	if status := adapter.Status(context.Background()); status.State != agentintegration.Conflict || status.Enabled == nil || *status.Enabled || status.CanDisconnect {
		t.Fatalf("first environment did not detect replacement: %+v", status)
	}
	if status := adapter.Disconnect(context.Background()); status.State != agentintegration.Conflict || status.Enabled == nil || *status.Enabled || status.CanDisconnect {
		t.Fatalf("cross-environment disconnect: %+v", status)
	}
	if status := adapter.Refresh(t.Context()); status.State == agentintegration.Enabled {
		t.Fatalf("old deployment refreshed the replacement plugin: %+v", status)
	}
	installed, nativeEnabled, err := codexplugin.Registration(profile, "personal")
	registration, readErr := codexplugin.Read()
	if err != nil || readErr != nil || !installed || nativeEnabled || registration.Home != second.home {
		t.Fatalf("old deployment changed the new registration: %+v, %t, %t, %v, %v", registration, installed, nativeEnabled, err, readErr)
	}

	manualConfig, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	reference := connectorconfig.Path(filepath.Join(root, "missing-owner"), "codex", profile)
	manualConfig = append(manualConfig, []byte(fmt.Sprintf("\n[mcp_servers.lazymind]\ncommand = %q\nargs = ['mcp', 'proxy']\n[mcp_servers.lazymind.env]\n%s = %q\n",
		filepath.Join(root, "custom-server"), connectorconfig.EnvironmentKey, reference))...)
	if err := os.WriteFile(path, manualConfig, 0600); err != nil {
		t.Fatal(err)
	}
	if status := second.Connect(t.Context()); status.State != agentintegration.Conflict || status.CanConnect {
		t.Fatalf("unmanaged same-name MCP was treated as switchable: %+v", status)
	}
	adapter.Disconnect(t.Context())
	if saved, err := os.ReadFile(path); err != nil || string(saved) != string(manualConfig) {
		t.Fatalf("a connect or stale disconnect changed manual Codex settings: %v", err)
	}
}

// Both releases saved the CLI path in the marker and MCP entry. v0.4.0 used
// inline settings and v0.5.0 used a connector configuration reference.
func useLegacyPluginCommand(t *testing.T, adapter *Adapter, version, command string) codexplugin.Installation {
	t.Helper()
	root, _, err := codexplugin.Paths()
	if err != nil {
		t.Fatal(err)
	}
	record, err := codexplugin.Read()
	if err != nil {
		t.Fatal(err)
	}
	record.Self = command
	record.BuildID = "legacy-build"
	env := connectorconfig.Environment(connectorconfig.Path(adapter.home, "codex", record.Profile))
	if version == "v0.4.0" {
		env = map[string]string{
			"LAZYMIND_HOME": adapter.home, "LAZYMIND_AGENT_HOST_ID": adapter.hostID, "LAZYMIND_AGENT_PROVIDER": "codex",
			"LAZYMIND_WORKFLOW_HOST_CONTROL": "1", "LAZYMIND_WORKFLOW_PAIRING_FILE": record.PairingFile,
			"LAZYMIND_CODEX_BIN": record.Binary, "LAZYMIND_NODE_BIN": record.Node, "CODEX_HOME": record.Profile,
		}
	}
	for name, value := range map[string]any{
		".lazymind-installation.json": record,
		".mcp.json": map[string]any{"mcpServers": map[string]any{"lazymind": map[string]any{
			"command": command, "args": []string{"mcp", "codex-workflow"}, "env": env,
		}}},
	} {
		body, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return record
}

func TestLegacyPluginUpgradeAndDisconnect(t *testing.T) {
	for _, version := range []string{"v0.4.0", "v0.5.0"} {
		for _, scenario := range []string{"in_place", "old_cli_present", "old_cli_removed"} {
			t.Run(version+"/"+scenario, func(t *testing.T) {
				adapter, _, _ := newPluginReconnectTestAdapter(t)
				command := adapter.self
				if scenario != "in_place" {
					command = writeExecutable(t, t.TempDir(), "lazymind", "#!/bin/sh\nexit 0\n")
					if scenario == "old_cli_removed" {
						if err := os.Remove(command); err != nil {
							t.Fatal(err)
						}
					}
				}
				record := useLegacyPluginCommand(t, adapter, version, command)
				status := adapter.Status(t.Context())
				if status.Enabled == nil || !*status.Enabled || !status.CanDisconnect || !status.CanConnect {
					t.Fatalf("lost plugin ownership: %+v", status)
				}
				if scenario != "in_place" && (status.Issue == nil || status.Issue.Code != "startup_unavailable") {
					t.Fatalf("stale command reported as current: %+v", status)
				}
				if unchanged, err := codexplugin.Read(); err != nil || unchanged != record {
					t.Fatalf("inspection rewrote the plugin: %+v %v", unchanged, err)
				}
				foreign := *adapter
				foreign.hostID = "other-host"
				if other := foreign.Disconnect(t.Context()); other.CanDisconnect || other.CanConnect || other.State != agentintegration.Conflict {
					t.Fatalf("claimed another host's plugin: %+v", other)
				}
				if version == "v0.4.0" {
					foreign.hostID = ""
					useLegacyPluginCommand(t, &foreign, version, command)
					if other := foreign.Disconnect(t.Context()); other.CanDisconnect || other.CanConnect || other.State != agentintegration.Conflict {
						t.Fatalf("claimed an unidentified plugin: %+v", other)
					}
					useLegacyPluginCommand(t, adapter, version, command)
				}
				if status := adapter.Connect(t.Context()); status.State != agentintegration.Enabled {
					t.Fatalf("reconnect: %+v", status)
				}
				if updated, err := codexplugin.Read(); err != nil || updated.Self != connectorlauncher.Path(adapter.home) || updated.ConnectorID != record.ConnectorID {
					t.Fatalf("reconnect changed the pairing or failed to update the command: %+v %v", updated, err)
				}
				useLegacyPluginCommand(t, adapter, version, command)
				if err := os.WriteFile(filepath.Join(record.Profile, "allow-remove"), nil, 0600); err != nil {
					t.Fatal(err)
				}
				if status := adapter.Disconnect(t.Context()); status.State != agentintegration.Ready || status.Enabled == nil || *status.Enabled {
					t.Fatalf("disconnect: %+v", status)
				}
			})
		}
	}
}
