package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

func TestWindowsUpdateVersionWithoutShell(t *testing.T) {
	// Match the three version fields previously used for update eligibility.
	legacy := exec.CommandContext(t.Context(), "cmd.exe", "/d", "/c", "ver")
	configureRunnerProcess(legacy)
	raw, err := legacy.Output()
	if err != nil {
		t.Fatal(err)
	}
	want := regexp.MustCompile(`[0-9]+\.[0-9]+\.[0-9]+`).FindString(string(raw))
	t.Setenv("PATH", t.TempDir())
	got, err := localUpdateSystemVersion(t.Context())
	if err != nil || want == "" || got != want {
		t.Fatalf("system version = %q, %v; want %q without cmd.exe", got, err, want)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := localUpdateSystemVersion(ctx); desktopupdate.ErrorCode(err) != "system_unknown" {
		t.Fatalf("cancelled version query: %v", err)
	}
}

func TestWindowsUpdateBootstrapWithoutConsole(t *testing.T) {
	// Both production launch paths must reach a console-subsystem child with
	// working pipes and no console, even when the test runner has a console.
	const probe = `package main
import ("encoding/json"; "fmt"; "os"; "strings"; "syscall")
func main() {
	window, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleWindow").Call()
	if window != 0 { os.Exit(2) }
	switch os.Args[1] {
	case "-NoProfile":
		if !strings.Contains(os.Args[len(os.Args)-1], "LastBootUpTime") { os.Exit(3) }
		fmt.Println("133700000000000000")
	case "--component-maintenance":
		var request struct{ TransactionID string }
		if json.NewDecoder(os.Stdin).Decode(&request) != nil { os.Exit(4) }
		status := map[string]string{"stage":"prepared", "activate":"activated", "defer":"deferred"}[os.Args[2]]
		json.NewEncoder(os.Stdout).Encode(map[string]string{"status":status, "transactionId":request.TransactionID})
	default:
		os.Exit(5)
	}
}`
	dir := t.TempDir()
	source := filepath.Join(dir, "probe.go")
	exe := filepath.Join(dir, "powershell.exe")
	if err := os.WriteFile(source, []byte(probe), 0600); err != nil {
		t.Fatal(err)
	}
	build := exec.CommandContext(t.Context(), filepath.Join(runtime.GOROOT(), "bin", "go.exe"), "build", "-o", exe, source)
	configureRunnerProcess(build)
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build probe: %v %s", err, output)
	}
	t.Setenv("PATH", dir)
	if got, err := currentUpdateBootID(t.Context()); err != nil || got != hexDigest([]byte("133700000000000000")) {
		t.Errorf("boot session = %q, %v", got, err)
	}
	for _, action := range []string{"stage", "activate", "defer"} {
		if _, err := invokeCoreMaintenance(t.Context(), RuntimePaths{CoreBin: exe}, action, "update-tx"); err != nil {
			t.Errorf("component maintenance %s: %v", action, err)
		}
	}
}
