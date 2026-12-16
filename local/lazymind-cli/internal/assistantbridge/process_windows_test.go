//go:build windows

package assistantbridge

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"

	"lazymind/agentconnector/internal/connectorconfig"
)

func TestBridgeBootstrapInWindowsPowerShell(t *testing.T) {
	for _, tc := range []struct {
		name string
		want string
		fail bool
		long bool
	}{
		{name: "valid environment and literal path", want: "bootstrap environment verified"},
		{name: "executable path beyond MAX_PATH", want: "bootstrap environment verified", long: true},
		{name: "missing executable reports its stage", want: "bootstrap failed during prepare executable", fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "O'Brien [资料]")
			for tc.long && len(utf16.Encode([]rune(dir))) < 180 {
				dir = filepath.Join(dir, "Assistant Bridge deployment")
			}
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			configPath := filepath.Join(dir, "launch.json")
			logPath := filepath.Join(dir, "bridge.log")
			executable := filepath.Join(dir, "missing.exe")
			if !tc.fail {
				build, err := openCurrentBuild()
				if err != nil {
					t.Fatal(err)
				}
				defer build.Close()
				staged, err := build.stage(dir)
				if err != nil {
					t.Fatal(err)
				}
				executable = staged
			}
			if tc.long && len(utf16.Encode([]rune(executable))) < 260 {
				t.Fatalf("staged path is too short to exercise MAX_PATH: %s", executable)
			}
			command := exec.Command(executable, "-test.run=^TestBridgeBootstrapFixture$", "-test.v", "--", `argument with spaces`, `quotes & [" ]`)
			command.Env = []string{
				"LAZYMIND_BRIDGE_BOOTSTRAP_TEST=one=two", "LAZYMIND_BRIDGE_BOOTSTRAP_DIR=" + dir, "=C:=C:\\temp",
				connectorconfig.DeploymentIDEnv + "=local-" + strings.Repeat("a", 64),
			}
			payload, err := json.Marshal(bridgeBootstrapConfig(command, dir))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(configPath, payload, 0600); err != nil {
				t.Fatal(err)
			}
			if length := len("powershell.exe -NoProfile -NonInteractive -EncodedCommand ") + len(bridgeBootstrapWMICommand(configPath, logPath)) + 1; length > 32767 {
				t.Fatalf("WMI command line is %d characters, exceeding the Win32 limit", length)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive",
				"-EncodedCommand", encodePowerShell(bridgeBootstrapCommand(configPath, logPath)))
			output, runErr := cmd.CombinedOutput()
			log, err := os.ReadFile(logPath)
			if (runErr != nil) != tc.fail || err != nil || !strings.Contains(string(log), tc.want) {
				t.Fatalf("PowerShell exit = %v, bootstrap log = %q, read error = %v, shell output: %s", runErr, log, err, output)
			}
			_, err = os.Stat(configPath)
			if tc.fail && err != nil || !tc.fail && !os.IsNotExist(err) {
				t.Fatalf("unexpected handoff receipt: config stat = %v", err)
			}
		})
	}
}

func TestBridgeBootstrapFixture(t *testing.T) {
	value := os.Getenv("LAZYMIND_BRIDGE_BOOTSTRAP_TEST")
	if value == "" {
		t.Skip("only run as a Windows PowerShell bootstrap child")
	}
	if value != "one=two" {
		t.Fatalf("bootstrap did not preserve an environment value containing '='")
	}
	if os.Getenv(connectorconfig.DeploymentIDEnv) != "local-"+strings.Repeat("a", 64) {
		t.Fatal("bootstrap did not preserve the deployment identity")
	}
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != `argument with spaces` || os.Args[len(os.Args)-1] != `quotes & [" ]` {
		t.Fatalf("bootstrap split quoted arguments: %q", os.Args)
	}
	want := os.Getenv("LAZYMIND_BRIDGE_BOOTSTRAP_DIR")
	expected, err := os.Stat(want)
	if err != nil {
		t.Fatal(err)
	}
	actual, err := os.Stat(".")
	if err != nil || !os.SameFile(actual, expected) {
		dir, _ := os.Getwd()
		t.Fatalf("bootstrap working directory = %q, want %q, err = %v", dir, want, err)
	}
	t.Log("bootstrap environment verified")
}

func TestDetachedServiceRequestsBreakawayWhenInAJob(t *testing.T) {
	t.Setenv("LAZYMIND_CONNECTOR_LAUNCHER_JOB", "")
	if got := detachedProcessAttributes().CreationFlags&windows.CREATE_BREAKAWAY_FROM_JOB != 0; got != currentProcessInJob() {
		t.Fatalf("without the launcher marker, breakaway=%t must match Job membership", got)
	}
	t.Setenv("LAZYMIND_CONNECTOR_LAUNCHER_JOB", "1")
	if detachedProcessAttributes().CreationFlags&windows.CREATE_BREAKAWAY_FROM_JOB == 0 {
		t.Fatal("Assistant Bridge would be killed with foreground MCP")
	}
}
