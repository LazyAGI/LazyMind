package codex

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/connectorlauncher"
	"lazymind/agentconnector/internal/mcpbridge"
)

func newLegacyAdapter(t *testing.T) (*Adapter, string) {
	t.Helper()
	root := t.TempDir()
	home, profile := filepath.Join(root, "state"), filepath.Join(root, "codex-profile")
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	t.Setenv("LAZYMIND_HOME", home)
	t.Setenv("CODEX_HOME", profile)
	t.Setenv(connectorconfig.EnvironmentKey, "")
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", "")
	if err := os.MkdirAll(profile, 0700); err != nil {
		t.Fatal(err)
	}
	executableName := "lazymind"
	if runtime.GOOS == "windows" {
		executableName += ".exe"
	}
	self := writeExecutable(t, root, filepath.Join("new-installation", executableName), "unused executable fixture")
	// Discovery can fail: status must work without a usable Codex CLI.
	adapter, err := New(filepath.Join(root, "missing-codex"), self, &mcpbridge.Bridge{})
	if err != nil {
		t.Fatal(err)
	}
	return adapter, profile
}

func TestStatusChecksLegacyMCPOwnershipWithoutRepair(t *testing.T) {
	for _, scenario := range []string{"reference", "inline", "home", "host", "profile", "provider", "manual", "args"} {
		t.Run(scenario, func(t *testing.T) {
			adapter, profile := newLegacyAdapter(t)
			connection := connectorconfig.Config{Home: adapter.home, HostID: adapter.hostID, Profile: profile, Provider: "codex"}
			switch scenario {
			case "home":
				connection.Home = t.TempDir()
			case "host":
				connection.HostID = "another-host"
			case "profile":
				connection.Profile = t.TempDir()
			case "provider":
				connection.Provider = "workbuddy"
			}
			reference, err := connectorconfig.Save(connection)
			if err != nil {
				t.Fatal(err)
			}
			env := map[string]string{connectorconfig.EnvironmentKey: reference}
			switch scenario {
			case "inline":
				env = map[string]string{"LAZYMIND_HOME": adapter.home, "LAZYMIND_AGENT_HOST_ID": adapter.hostID, "LAZYMIND_AGENT_PROVIDER": "codex", "LAZYMIND_WEB_URL": "http://user-setting.example"}
			case "manual":
				env = map[string]string{}
			}
			args := []string{"mcp", "proxy"}
			if scenario == "args" {
				args = []string{"custom"}
			}
			body, err := toml.Marshal(map[string]any{"mcp_servers": map[string]any{"lazymind": map[string]any{"command": filepath.Join(t.TempDir(), "removed-lazymind"), "args": args, "env": env, "enabled": false}}})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(profile, "config.toml")
			if err := os.WriteFile(path, body, 0600); err != nil {
				t.Fatal(err)
			}
			status := adapter.Status(t.Context())
			owned := scenario == "reference" || scenario == "inline"
			want := "environment_mismatch"
			if owned {
				want = "startup_unavailable"
			}
			if status.Enabled == nil || *status.Enabled != owned || status.CanDisconnect != owned || status.Issue == nil || status.Issue.Code != want {
				t.Fatalf("wrong registration status: %+v", status)
			}
			if after, err := os.ReadFile(path); err != nil || string(after) != string(body) {
				t.Fatalf("modified %s entry: %s %v", scenario, after, err)
			}
			if _, err := os.Stat(filepath.Dir(connectorlauncher.Path(adapter.home))); !os.IsNotExist(err) {
				t.Fatalf("status prepared a launcher: %v", err)
			}
		})
	}
}
