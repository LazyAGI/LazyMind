package assistantbridge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/connectorlauncher"
)

func TestStartupPublishesLauncherWithoutChangingMCPRegistration(t *testing.T) {
	user := t.TempDir()
	home := filepath.Join(user, "state")
	for name, value := range map[string]string{
		"HOME": user, "USERPROFILE": user, "APPDATA": filepath.Join(user, "roaming"),
		"LAZYMIND_HOME": home, "LAZYMIND_CONNECTOR_CONFIG": "", "LAZYMIND_RUNTIME_PROFILE": "",
		"CODEX_HOME": filepath.Join(user, "codex"), "DSH_HOME": filepath.Join(user, "dsh"), "PATH": "",
	} {
		t.Setenv(name, value)
	}
	reference := connectorconfig.Path(filepath.Join(user, "old-state"), "raccoon", "")
	old := filepath.Join(user, "deleted-old-app", "lazymind")
	entry := map[string]any{"command": old, "args": []string{"mcp", "proxy"}, "env": connectorconfig.Environment(reference), "disabled": true, "custom": "keep"}
	document := map[string]any{"mcpServers": map[string]any{"lazymind": entry, "other": map[string]any{"command": "keep"}}}
	body, _ := json.Marshal(document)
	path := filepath.Join(user, ".box-agent", "config", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	// An unreadable Codex configuration must not block startup or take its lock.
	profile := os.Getenv("CODEX_HOME")
	if err := os.MkdirAll(profile, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profile, "config.toml"), []byte("["), 0600); err != nil {
		t.Fatal(err)
	}
	if err := PublishLauncher(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(connectorlauncher.Path(home)); err != nil {
		t.Fatalf("startup did not publish the fixed launcher: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != string(body) {
		t.Fatalf("startup changed the existing MCP registration: %s, %v", got, err)
	}
	for _, absent := range []string{filepath.Join(user, ".cursor", "mcp.json"), filepath.Join(user, ".workbuddy", "mcp.json"), filepath.Join(profile, ".lazymind-integration.lock")} {
		if _, err := os.Stat(absent); !os.IsNotExist(err) {
			t.Fatalf("startup created a missing integration: %s %v", absent, err)
		}
	}
}
