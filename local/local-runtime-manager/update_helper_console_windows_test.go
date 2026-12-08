//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"debug/pe"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
	"golang.org/x/sys/windows"
)

type updateHelperConsoleObservation struct {
	PID       uint32
	ParentPID uint32
	Peers     []uint32
	Window    uint64
	WindowPID uint32
	Visible   bool
}

func TestWindowsUpdateHelperConsoleBoundary(t *testing.T) {
	mode := os.Getenv("LAZYMIND_WINDOWS_HELPER_CONSOLE")
	if mode == "" {
		t.Skip("run the opt-in test executable built with -ldflags=-H=windowsgui")
	}
	if mode != "baseline" && mode != "fixed" {
		t.Fatalf("unknown console test mode %q", mode)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	peFile, err := pe.Open(executable)
	if err != nil {
		t.Fatal(err)
	}
	defer peFile.Close()
	header, ok := peFile.OptionalHeader.(*pe.OptionalHeader64)
	if !ok || header.Subsystem != 2 {
		t.Fatal("the test must run in a Windows GUI-subsystem x64 PE")
	}
	consoleWindow, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow").Call()
	if consoleWindow != 0 {
		t.Fatal("the GUI parent unexpectedly has a console")
	}

	temporary := t.TempDir()
	resources := filepath.Join(temporary, "LazyMind", "resources", "runtime")
	helper := filepath.Join(resources, "bin", "lazymind-update-helper.exe")
	if err := os.MkdirAll(filepath.Dir(helper), 0700); err != nil {
		t.Fatal(err)
	}
	updater := filepath.Join(temporary, "updater")
	if err := os.Mkdir(updater, 0700); err != nil {
		t.Fatal(err)
	}
	oldRoot := resolveRuntimeRecoveryRoot
	resolveRuntimeRecoveryRoot = func() (string, error) { return updater, nil }
	t.Cleanup(func() { resolveRuntimeRecoveryRoot = oldRoot })

	publicKey, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	config := desktopupdate.Config{
		Mode: "windows-policy", TrustDomain: "console-fixture", Audience: "official", Channel: "stable",
		ReleaseID: "windows-amd64-1.0.0", Version: "1.0.0", Platform: "windows", Arch: "amd64",
		SigningIdentity: "CONSOLE_FIXTURE", UpdaterProtocol: 2,
		PolicyURL: "https://updates.example.invalid/policy.json", AllowedOrigins: []string{"https://updates.example.invalid"},
		PublicKeys: map[string]string{"fixture": base64.StdEncoding.EncodeToString(publicKey)},
	}
	if err := desktopupdate.ValidateConfig(config); err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(map[string]any{"status": "enabled", "config": config})
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(temporary, "console-probe.go")
	code := updateHelperConsoleProbeSource + "\nconst identity = " + strconv.Quote(string(wire)) + "\n"
	if err := os.WriteFile(source, []byte(code), 0600); err != nil {
		t.Fatal(err)
	}
	build := exec.CommandContext(t.Context(), filepath.Join(runtime.GOROOT(), "bin", "go.exe"), "build", "-o", helper, source)
	build.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, HideWindow: true}
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("compile console fixture: %v\n%s", err, output)
	}
	childPE, err := pe.Open(helper)
	if err != nil {
		t.Fatal(err)
	}
	childHeader, ok := childPE.OptionalHeader.(*pe.OptionalHeader64)
	_ = childPE.Close()
	if !ok || childHeader.Subsystem != 3 {
		t.Fatal("the identity fixture must use the Windows console subsystem")
	}

	for _, test := range []struct {
		name    string
		flags   uint32
		visible bool
	}{
		{"explicit new console", windows.CREATE_NEW_CONSOLE, true},
		{"explicit no console", windows.CREATE_NO_WINDOW, false},
		{"installed identity helper", 0, mode == "baseline"},
	} {
		t.Run(test.name, func(t *testing.T) {
			caseDir := t.TempDir()
			report := filepath.Join(caseDir, "observed.json")
			release := filepath.Join(caseDir, "release")
			t.Setenv("LAZYMIND_HELPER_CONSOLE_OBSERVATION", report)
			t.Setenv("LAZYMIND_HELPER_CONSOLE_RELEASE", release)

			observation := observeUpdateHelperConsole(t, report, release, func(ctx context.Context) error {
				if test.flags == 0 {
					actual, err := readInstalledUpdateConfiguration(ctx, RuntimePaths{ResourcesRoot: resources}, "verify-identity")
					if err != nil {
						return err
					}
					if !reflect.DeepEqual(actual, config) {
						return fmt.Errorf("identity protocol config differs: release %q", actual.ReleaseID)
					}
					return nil
				}
				command := exec.CommandContext(ctx, helper, "verify-identity")
				command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: test.flags, HideWindow: test.flags == windows.CREATE_NO_WINDOW}
				output, err := command.Output()
				if err == nil && !bytes.Equal(output, wire) {
					return fmt.Errorf("control stdout did not match the identity protocol")
				}
				return err
			})
			if test.visible {
				if observation.Window == 0 || !observation.Visible {
					t.Errorf("expected a visible console window: %+v", observation)
				}
				return
			}
			// Windows can report console peers without creating a window.
			if observation.Window != 0 || observation.WindowPID != 0 || observation.Visible {
				t.Errorf("unexpected console window: %+v", observation)
			}
		})
	}
}

func observeUpdateHelperConsole(t *testing.T, report, release string, launch func(context.Context) error) updateHelperConsoleObservation {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- launch(ctx) }()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	var observed updateHelperConsoleObservation
	for observed.PID == 0 {
		raw, err := os.ReadFile(report)
		if err == nil {
			if err := json.Unmarshal(raw, &observed); err != nil {
				t.Fatalf("invalid fixture observation: %v", err)
			}
			break
		}
		if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		select {
		case err := <-result:
			t.Fatalf("identity fixture ended before its observation: %v", err)
		case <-ctx.Done():
			t.Fatal("timeout waiting for identity fixture observation")
		case <-ticker.C:
		}
	}
	if observed.PID == 0 || observed.ParentPID != uint32(os.Getpid()) {
		t.Fatalf("unexpected process chain: GUI %d with its parent %d, child %+v", os.Getpid(), os.Getppid(), observed)
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, observed.PID)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	if err := os.WriteFile(release, nil, 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("identity process failed: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("timeout waiting for identity process to exit")
	}
	wait, err := windows.WaitForSingleObject(handle, 0)
	if err != nil || wait != windows.WAIT_OBJECT_0 {
		t.Fatalf("identity process handle was not signaled: wait=%d err=%v", wait, err)
	}
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &created, &exited, &kernel, &user); err != nil {
		t.Fatal(err)
	}
	start, end := time.Unix(0, created.Nanoseconds()).UTC(), time.Unix(0, exited.Nanoseconds()).UTC()
	if !start.Before(end) {
		t.Fatalf("no positive process lifetime: start %s end %s", start, end)
	}
	t.Logf("GUI parentPID=%d guiPID=%d childPID=%d childImage=%q childParentPID=%d started=%s exited=%s consolePeers=%v hwnd=%#x hostPID=%d visible=%t",
		os.Getppid(), os.Getpid(), observed.PID, "lazymind-update-helper.exe", observed.ParentPID,
		start.Format(time.RFC3339Nano), end.Format(time.RFC3339Nano), observed.Peers, observed.Window, observed.WindowPID, observed.Visible)
	return observed
}

const updateHelperConsoleProbeSource = `package main

import (
    "encoding/json"
    "os"
    "syscall"
    "time"
    "unsafe"
)

func main() {
    if len(os.Args) != 2 || os.Args[1] != "verify-identity" { os.Exit(1) }
    kernel := syscall.NewLazyDLL("kernel32.dll")
    window, _, _ := kernel.NewProc("GetConsoleWindow").Call()
    var peers [256]uint32
    n, _, _ := kernel.NewProc("GetConsoleProcessList").Call(uintptr(unsafe.Pointer(&peers[0])), uintptr(len(peers)))
    if n > uintptr(len(peers)) { os.Exit(2) }
    var windowPID uint32
    visible := uintptr(0)
    if window != 0 {
        user := syscall.NewLazyDLL("user32.dll")
        user.NewProc("GetWindowThreadProcessId").Call(window, uintptr(unsafe.Pointer(&windowPID)))
        visible, _, _ = user.NewProc("IsWindowVisible").Call(window)
    }
    value := struct {
        PID, ParentPID int
        Peers []uint32
        Window uintptr
        WindowPID uint32
        Visible bool
    }{os.Getpid(), os.Getppid(), peers[:n], window, windowPID, visible != 0}
    raw, err := json.Marshal(value)
    if err != nil { os.Exit(3) }
    report := os.Getenv("LAZYMIND_HELPER_CONSOLE_OBSERVATION")
    if os.WriteFile(report+".tmp", raw, 0600) != nil || os.Rename(report+".tmp", report) != nil { os.Exit(4) }
    release := os.Getenv("LAZYMIND_HELPER_CONSOLE_RELEASE")
    deadline := time.Now().Add(20*time.Second)
    for {
        if _, err := os.Stat(release); err == nil { break }
        if time.Now().After(deadline) { os.Exit(5) }
        time.Sleep(10*time.Millisecond)
    }
    if _, err := os.Stdout.WriteString(identity); err != nil { os.Exit(6) }
}
`
