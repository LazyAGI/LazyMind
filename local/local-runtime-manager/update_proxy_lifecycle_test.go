package main

import (
	"context"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

func buildUpdateTestChild(t *testing.T, exe string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(exe), 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "proxy.go")
	if err := os.WriteFile(source, []byte(`package main
import ("io";"os";"strconv";"time")
func main(){
 if len(os.Args)==1 {io.Copy(io.Discard, os.Stdin); return}
 if len(os.Args)!=3 || os.Args[1]!="--config" {os.Exit(2)}
 if os.WriteFile(os.Args[2]+".pid",[]byte(strconv.Itoa(os.Getpid())),0600)!=nil{os.Exit(3)}
 time.Sleep(30*time.Second)
}`), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-o", exe, source).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
}

// Run a real child without contacting the installed proxy or any user service.
func TestDesktopProxyTracksActualChild(t *testing.T) {
	f := newUpdateStateFixtureLayout(t)
	buildUpdateTestChild(t, f.paths.LocalProxyBin)
	if err := os.MkdirAll(filepath.Dir(f.paths.LocalProxyConfig), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	done := make(chan struct{})
	var result error
	proxy := NewLocalProxyManager(&ExecRunner{})
	go func() { defer close(done); result = proxy.Run(ctx, f.cfg, f.paths) }()
	defer func() { cancel(); <-done }()
	var pid int
	for pid == 0 {
		select {
		case <-done:
			t.Fatalf("proxy exited before registration: %v", result)
		case <-ctx.Done():
			t.Fatal("proxy did not start")
		case <-time.After(20 * time.Millisecond):
			data, _ := os.ReadFile(f.paths.LocalProxyConfig + ".pid")
			pid, _ = strconv.Atoi(string(data))
		}
	}
	for {
		r, err := readLocalProcessRegistry(f.paths)
		if err == nil {
			for _, p := range r.Processes {
				if p.Service == localProxyProcessName && p.PID == pid && p.StartID != 0 && p.StartID == processStartIdentity(pid) {
					if err := proxy.Down(ctx, f.cfg, f.paths); err != nil {
						t.Fatal(err)
					}
					select {
					case <-done:
					case <-ctx.Done():
						t.Fatal("proxy required external cancellation")
					}
					if processAlive(pid) {
						t.Fatal("proxy survived shutdown")
					}
					registry, err := readLocalProcessRegistry(f.paths)
					if err != nil && !os.IsNotExist(err) {
						t.Fatal(err)
					}
					for _, remaining := range registry.Processes {
						if remaining.PID == pid {
							t.Fatal("stale proxy registration")
						}
					}
					return
				}
			}
		}
		select {
		case <-done:
			t.Fatalf("child exited without a registration: %v", result)
		case <-ctx.Done():
			t.Fatal("actual proxy PID and creation identity were never registered")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestGuardAfterUpdateStop(t *testing.T) {
	requirePackagedDesktopStorage(t)
	exe := filepath.Join(t.TempDir(), executableName("owner"))
	buildUpdateTestChild(t, exe)
	for _, windows := range []bool{false, true} {
		t.Run(map[bool]string{false: "native", true: "windows-policy"}[windows], func(t *testing.T) {
			f, root, record, _ := stopRecoveryFixture(t, windows)
			if windows {
				worker, err := desktopupdate.CurrentProcessIdentity()
				if err != nil {
					t.Fatal(err)
				}
				record["handoffActor"] = worker
			}
			modes := []string{"confirmed", "still running", "different owner", "different installation", "no transaction", "wrong actor", "reused PID", "repair"}
			if windows {
				modes = append(modes, "before worker claim")
			}
			for _, mode := range modes {
				t.Run(mode, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
					defer cancel()
					cmd := exec.CommandContext(ctx, exe)
					in, err := cmd.StdinPipe()
					if err != nil {
						t.Fatal(err)
					}
					if err := cmd.Start(); err != nil {
						t.Fatal(err)
					}
					exit := sync.OnceFunc(func() {
						_ = in.Close()
						if err := cmd.Wait(); err != nil {
							t.Error(err)
						}
					})
					defer exit()
					owner, err := desktopupdate.IdentifyProcess(cmd.Process.Pid)
					if err != nil {
						t.Fatal(err)
					}
					r := maps.Clone(record)
					r["sourceActor"] = owner
					state := defaultRuntimeState(f.cfg, 0, f.paths.RunDirTokenFile)
					state.OverallStatus = "stopped"
					switch mode {
					case "still running":
						state.OverallStatus = "ready"
					case "different owner":
						r["sourceOwnerDigest"] = digestOwner("other")
					case "different installation":
						r["installationRoot"] = t.TempDir()
					case "no transaction":
						original := resolveRuntimeRecoveryRoot
						empty := t.TempDir()
						resolveRuntimeRecoveryRoot = func() (string, error) { return empty, nil }
						defer func() { resolveRuntimeRecoveryRoot = original }()
					case "wrong actor":
						r["sourceActor"] = record["sourceActor"]
					case "before worker claim":
						delete(r, "handoffActor")
					case "reused PID":
						actor := r["sourceActor"].(desktopupdate.ProcessIdentity)
						actor.StartID++
						r["sourceActor"] = actor
					case "repair":
						r["phase"] = "repair"
					}
					if mode != "no transaction" {
						saveReadableStopRecord(t, root, r)
					}
					if err := writeRuntimeState(f.paths.StateFile, state); err != nil {
						t.Fatal(err)
					}
					calls, polls := 0, 0
					err = runRuntimeGuard(ctx, f.cfg, f.paths, owner.PID, time.Millisecond, func(pid int) bool {
						polls++
						if polls == 2 {
							exit()
						}
						return ownerProcessAlive(pid)
					}, func(context.Context, RuntimeConfig, RuntimePaths) error { calls++; return nil })
					want := 1
					if mode == "confirmed" {
						want = 0
					}
					if err != nil || calls != want || polls < 2 || ownerProcessAlive(owner.PID) {
						t.Fatalf("shutdown calls=%d want=%d err=%v", calls, want, err)
					}
				})
			}
		})
	}
}
