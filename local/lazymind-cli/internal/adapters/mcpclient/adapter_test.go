package mcpclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"lazymind/agentconnector/internal/agentexec"
	"lazymind/agentconnector/internal/agentintegration"
	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/connectorlauncher"
)

func TestCursorStatusUsesFilesystemRequirementWithoutRunningDesktop(t *testing.T) {
	home := t.TempDir()
	setTestHome(t, home)
	t.Setenv("LAZYMIND_HOME", filepath.Join(home, "lazymind"))
	adapter := testAdapter(Cursor)

	status := adapter.Status(context.Background())
	if status.State != agentintegration.RequirementsMissing {
		t.Fatalf("state=%q, want requirements_missing", status.State)
	}

	if err := os.MkdirAll(filepath.Join(home, ".cursor"), 0o700); err != nil {
		t.Fatal(err)
	}
	bindDesktopForTest(t, agentexec.CursorDesktop)
	status = adapter.Status(context.Background())
	if status.State != agentintegration.Ready {
		t.Fatalf("state=%q, want ready", status.State)
	}
}

func TestCursorInstallURLCarriesOneManagedStdioDefinition(t *testing.T) {
	adapter := testAdapter(Cursor)
	adapter.home = t.TempDir()
	value, err := adapter.cursorInstallURL()
	if err != nil {
		t.Fatal(err)
	}
	installURL, err := url.Parse(value)
	if err != nil {
		t.Fatal(err)
	}
	if installURL.Scheme != "cursor" || installURL.Host != "anysphere.cursor-deeplink" || installURL.Path != "/mcp/install" {
		t.Fatalf("install URL=%q", value)
	}
	encoded, err := base64.StdEncoding.DecodeString(installURL.Query().Get("config"))
	if err != nil {
		t.Fatal(err)
	}
	assertStdioDefinition(t, encoded, adapter.self, adapter.home, Cursor)
}

func TestCursorInstallURLPreservesNativeWindowsPaths(t *testing.T) {
	adapter := &Adapter{
		kind: Cursor, self: `C:\Program Files\LazyMind\runtime\bin\lazymind.exe`,
		home: t.TempDir(), hostID: "host-1",
	}
	value, err := adapter.cursorInstallURL()
	if err != nil {
		t.Fatal(err)
	}
	installURL, err := url.Parse(value)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := base64.StdEncoding.DecodeString(installURL.Query().Get("config"))
	if err != nil {
		t.Fatal(err)
	}
	assertStdioDefinition(t, encoded, adapter.self, adapter.home, Cursor)
}

func TestWorkBuddyUsesWorkBuddyConfiguration(t *testing.T) {
	home := t.TempDir()
	setTestHome(t, home)
	t.Setenv("LAZYMIND_HOME", filepath.Join(home, "lazymind"))
	path := configPath(WorkBuddy)
	if path != filepath.Join(home, ".workbuddy", "mcp.json") {
		t.Fatalf("path=%q", path)
	}
	if strings.Contains(path, ".codebuddy") {
		t.Fatalf("WorkBuddy path must not target CodeBuddy: %q", path)
	}
}

func TestRaccoonUsesDesktopConfiguration(t *testing.T) {
	home := t.TempDir()
	setTestHome(t, home)
	path := configPath(Raccoon)
	if path != filepath.Join(home, ".box-agent", "config", "mcp.json") {
		t.Fatalf("path=%q", path)
	}
	adapter := testAdapter(Raccoon)
	status := adapter.Status(context.Background())
	if status.State != agentintegration.RequirementsMissing {
		t.Fatalf("status=%#v", status)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	bindDesktopForTest(t, agentexec.RaccoonDesktop)
	status = adapter.Status(context.Background())
	if status.State != agentintegration.Ready {
		t.Fatalf("status=%#v", status)
	}
}

func TestDeepSeekDetectsInitializedWebProfileWithoutCLIPath(t *testing.T) {
	root := t.TempDir()
	setTestHome(t, root)
	home := filepath.Join(root, ".dsh")
	t.Setenv("DSH_HOME", home)
	t.Setenv("LAZYMIND_DSH_PATH", filepath.Join(root, "missing-dsh"))
	t.Setenv("LAZYMIND_HOME", filepath.Join(root, "state"))
	t.Setenv("LAZYMIND_CONNECTOR_CONFIG", "")
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", "")
	adapter := testAdapter(DeepSeekHarness)
	adapter.home = filepath.Join(root, "state")
	adapter.self = filepath.Join(root, "lazymind")

	status := adapter.Status(context.Background())
	if status.State != agentintegration.RequirementsMissing || len(status.Requirements) != 2 {
		t.Fatalf("status=%#v", status)
	}
	if status.Requirements[0].ID != "dsh_web" || status.Requirements[0].Satisfied {
		t.Fatalf("install requirement=%#v", status.Requirements[0])
	}

	if err := os.MkdirAll(filepath.Join(home, "profiles", "web"), 0o700); err != nil {
		t.Fatal(err)
	}
	status = adapter.Status(context.Background())
	if status.State != agentintegration.Ready {
		t.Fatalf("status=%#v", status)
	}
	for _, requirement := range status.Requirements {
		if !requirement.Satisfied {
			t.Fatalf("unsatisfied requirement=%#v", requirement)
		}
	}

	path := configPath(DeepSeekHarness)
	oldHome := filepath.Join(root, "previous-state")
	if err := writeDSHConfig(path, adapter.self, adapter.home, adapter.hostID, true); err != nil {
		t.Fatal(err)
	}
	reference := connectorconfig.Path(oldHome, string(DeepSeekHarness), filepath.Dir(path))
	writeTestFile(t, reference, "{broken")
	if err := configureDSHWorkflow(path, reference, adapter.self, false); err != nil {
		t.Fatal(err)
	}
	status = adapter.Status(t.Context())
	if status.State != agentintegration.Conflict || status.Issue == nil || status.Issue.Code != "environment_mismatch" ||
		status.Enabled == nil || *status.Enabled || !status.CanConnect || status.CanDisconnect {
		t.Fatalf("Web profile should allow an explicit connection over the old Workflow reference: %+v", status)
	}
}

func TestManagedJSONConfigPreservesOtherServersAndRemovesOnlyLazyMind(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "mcp.json")
	selfName := "lazymind"
	if runtime.GOOS == "windows" {
		selfName += ".exe"
	}
	self := filepath.Join(root, "bin", selfName)
	home := filepath.Join(root, "home")
	writeTestFile(t, self, "test connector")
	writeTestFile(t, path, `{"theme":"dark","mcpServers":{"existing":{"description":"keep","url":"https://example.com/mcp","type":"streamable_http","alwaysLoad":true,"disabled":false,"connect_timeout":15}}}`)

	if err := writeManagedConfig(Cursor, path, self, home, "host-1", false); err != nil {
		t.Fatal(err)
	}
	state, err := readManagedConfig(Cursor, path, self, home, "host-1")
	if err != nil {
		t.Fatal(err)
	}
	if !state.configured || !state.owned || !state.current {
		t.Fatalf("managed state=%#v", state)
	}
	var configured struct {
		Theme      string                     `json:"theme"`
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	body, _ := os.ReadFile(path)
	if err := json.Unmarshal(body, &configured); err != nil {
		t.Fatal(err)
	}
	var existing map[string]any
	if err := json.Unmarshal(configured.MCPServers["existing"], &existing); err != nil {
		t.Fatal(err)
	}
	if configured.Theme != "dark" || len(existing) != 6 || existing["description"] != "keep" ||
		existing["url"] != "https://example.com/mcp" || existing["connect_timeout"] != float64(15) {
		t.Fatalf("unrelated configuration changed: %#v", configured)
	}
	if _, err := os.Stat(path + ".lazymind-backup"); err != nil {
		t.Fatalf("backup missing: %v", err)
	}

	if err := removeManagedConfig(Cursor, path, home, "host-1"); err != nil {
		t.Fatal(err)
	}
	body, _ = os.ReadFile(path)
	configured.MCPServers = nil
	if err := json.Unmarshal(body, &configured); err != nil {
		t.Fatal(err)
	}
	existing = nil
	if err := json.Unmarshal(configured.MCPServers["existing"], &existing); err != nil {
		t.Fatal(err)
	}
	if _, exists := configured.MCPServers[serverName]; exists || len(existing) != 6 ||
		existing["description"] != "keep" || existing["url"] != "https://example.com/mcp" ||
		existing["connect_timeout"] != float64(15) {
		t.Fatalf("unexpected servers after disconnect: %#v", configured.MCPServers)
	}
}

func TestForeignLazyMindEntryBecomesConflict(t *testing.T) {
	for _, kind := range []Kind{WorkBuddy, Cursor} {
		t.Run(string(kind), func(t *testing.T) {
			root := t.TempDir()
			setTestHome(t, root)
			path := configPath(kind)
			writeTestFile(t, path, `{"mcpServers":{"lazymind":{"command":"foreign","args":["run"]}}}`)
			adapter := testAdapter(kind)
			if kind == Cursor {
				adapter.home = filepath.Join(root, "state")
				t.Setenv("LAZYMIND_HOME", adapter.home)
				t.Setenv(connectorconfig.EnvironmentKey, "")
				bindDesktopForTest(t, agentexec.CursorDesktop)
				adapter.self = connectorlauncher.Path(adapter.home)
				adapter.actualSelf = filepath.Join(root, "old-cli")
				writeTestFile(t, adapter.actualSelf, "old CLI")
				newCLI := filepath.Join(root, "new-cli")
				writeTestFile(t, newCLI, "new CLI")
				if _, err := connectorlauncher.Publish(t.Context(), adapter.home, newCLI); err != nil {
					t.Fatal(err)
				}
				target := filepath.Join(filepath.Dir(adapter.self), "target.json")
				before, err := os.ReadFile(target)
				if err != nil {
					t.Fatal(err)
				}
				if status := adapter.Connect(t.Context()); status.State != agentintegration.Conflict || status.CanConnect {
					t.Fatalf("Cursor accepted a foreign entry: %+v", status)
				}
				if after, err := os.ReadFile(target); err != nil || string(after) != string(before) {
					t.Fatalf("refused install changed the launcher target: %v", err)
				}
				if err := os.Remove(adapter.self); err != nil {
					t.Fatal(err)
				}
				writeTestFile(t, path, `{"mcpServers":{}}`)
				adapter.bridge = dshTestProbe{}
				if status := adapter.Connect(t.Context()); status.Action == nil || status.Action.Kind != "open_url" {
					t.Fatalf("Cursor installation did not request approval: %+v", status)
				}
				if err := connectorlauncher.Check(adapter.home); err != nil {
					t.Fatalf("explicit install did not restore the launcher: %v", err)
				}
				return
			}
			if status := adapter.Status(t.Context()); status.State != agentintegration.Conflict {
				t.Fatalf("status=%+v", status)
			}
		})
	}
}

func TestManagedDSHConfigDoesNotAbortHarnessWhenMCPIsOffline(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "cordis.patch.yml")
	self := filepath.Join(root, "bin", "lazymind")
	home := filepath.Join(root, "home")
	writeTestFile(t, self, "test connector")
	writeTestFile(t, path, "- insert:\n    - id: mcp-lazymind\n      name: '@deepseek-ai/dsh-mcp-client'\n      config:\n        serverName: lazymind\n        failOnStartupError: true\n")

	if err := writeManagedConfig(DeepSeekHarness, path, self, home, "host-1", false); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if !strings.Contains(text, "failOnStartupError: false") {
		t.Fatalf("expected failOnStartupError false so DSH can start without LazyMind:\n%s", text)
	}
	if strings.Contains(text, "failOnStartupError: true") {
		t.Fatalf("stale failOnStartupError true would abort DSH boot:\n%s", text)
	}
}

func TestManagedDSHConfigPreservesOtherPatchEntries(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "cordis.patch.yml")
	self := filepath.Join(root, "bin", "lazymind")
	home := filepath.Join(root, "home")
	writeTestFile(t, self, "test connector")
	writeTestFile(t, path, "- insert:\n    - id: existing\n      name: existing-plugin\n      config:\n        value: keep\n")

	if err := writeManagedConfig(DeepSeekHarness, path, self, home, "host-1", false); err != nil {
		t.Fatal(err)
	}
	if err := removeManagedConfig(DeepSeekHarness, path, "", ""); err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(path)
	if !strings.Contains(string(body), "id: existing") || strings.Contains(string(body), "mcp-lazymind") {
		t.Fatalf("unexpected DSH patch:\n%s", body)
	}
}

func testAdapter(kind Kind) *Adapter {
	return &Adapter{
		kind:   kind,
		self:   filepath.Join(string(filepath.Separator), "opt", "lazymind"),
		home:   filepath.Join(string(filepath.Separator), "tmp", "lazymind-home"),
		hostID: "host-1",
	}
}

func assertStdioDefinition(t *testing.T, body []byte, command, home string, kind Kind) {
	t.Helper()
	var definition stdioMCPDefinition
	if err := json.Unmarshal(body, &definition); err != nil {
		t.Fatal(err)
	}
	if definition.Command != command || len(definition.Args) != 2 || definition.Args[0] != "mcp" || definition.Args[1] != "proxy" {
		t.Fatalf("definition=%#v", definition)
	}
	c, err := connectorconfig.Load(definition.Env[connectorconfig.EnvironmentKey])
	if err != nil || c.Home != home || c.Provider != string(kind) || c.HostID != "host-1" || len(definition.Env) != 1 {
		t.Fatalf("env=%#v connection=%+v error=%v", definition.Env, c, err)
	}

}

func writeTestFile(t *testing.T, path, value string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
}

func bindDesktopForTest(t *testing.T, target agentexec.BindingTarget) {
	t.Helper()
	path := filepath.Join(t.TempDir(), string(target)+".exe")
	if err := os.WriteFile(path, []byte("test"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := agentexec.SetExecutableBinding(target, path); err != nil {
		t.Fatal(err)
	}
}

func setTestHome(t *testing.T, home string) {
	t.Helper()
	t.Setenv("LAZYMIND_DSH_DESKTOP_PATH", filepath.Join(home, "missing-desktop"))
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}
