//go:build !lazymind_unsigned_test && (windows || darwin)

package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

// This fixture is the installed identity helper. Count actual signed-tree checks,
// independently of the CLI's choice of cache, and never treat an argument or
// environment variable as a successful identity result.
const serialProbeEnv = "LAZYMIND_TEST_WINDOWS_SERIAL_PROVIDER"

func init() {
	probe := os.Getenv(serialProbeEnv)
	if probe == "" || len(os.Args) < 2 {
		return
	}
	if os.Args[1] == "update-bootstrap" {
		raw, err := os.ReadFile(filepath.Join(probe, "root"))
		if err != nil {
			panic(err)
		}
		resolveRuntimeRecoveryRoot = func() (string, error) { return string(raw), nil }
		cli := NewCLI(os.Stdout, os.Stderr, &ExecRunner{}, os.Args[0])
		if err := cli.Run(context.Background(), os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Args[1] == "up" && os.Getenv("LAZYMIND_TEST_SERIAL_SERVICE_RESULT") != "" {
		// The worker substitutes only process-compose supervision. Rehydrate
		// the actual service result and persist the same worker-bound diagnostic.
		dir := os.Getenv("LAZYMIND_TEST_SERIAL_SERVICE_RESULT")
		fact := completedBootstrapService(dir, coreProcessName, 101, 1)
		d, _ := runtimeDiagnosticFromError(attachRuntimeDiagnostic(fact, runtimeFailureContext{
			Operation: "up", Phase: runtimeDiagnosticPhaseServiceReadiness, Service: coreProcessName, Fact: runtimeFailureFactProcessExited}))
		statePath := os.Getenv("LAZYMIND_TEST_SERIAL_STATE")
		state, err := readRuntimeState(statePath)
		if err != nil {
			panic(err)
		}
		state.OverallStatus, state.Diagnostic = "failed", d
		if err := writeRuntimeState(statePath, state); err != nil {
			panic(err)
		}
		os.Exit(1)
	}
	if os.Args[1] != "verify-identity" {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	resources := filepath.Dir(filepath.Dir(exe))
	app := filepath.Dir(filepath.Dir(resources))
	raw, err := os.ReadFile(filepath.Join(app, "resources", "installed-manifest.json"))
	if err != nil {
		panic(err)
	}
	var cfg desktopupdate.Config
	data, err := os.ReadFile(filepath.Join(probe, "config.json"))
	if err != nil || json.Unmarshal(data, &cfg) != nil {
		panic("bad test configuration")
	}
	counter, err := os.OpenFile(filepath.Join(probe, "calls"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		panic(err)
	}
	_, err = fmt.Fprintln(counter, "verify")
	if err != nil || counter.Close() != nil {
		panic("cannot record verification")
	}
	if (len(os.Args) > 2 && os.Args[2] != hexDigest(raw)) || desktopupdate.VerifyWindowsInstalledManifest(context.Background(), app, raw, cfg, nil) != nil {
		fmt.Println(`{"status":"check_failed","reason":"build_identity_mismatch"}`)
		os.Exit(1)
	}
	if _, err = os.Stat(filepath.Join(probe, "hold")); err == nil {
		actor, err := desktopupdate.CurrentProcessIdentity()
		if err != nil {
			panic(err)
		}
		data, err := json.Marshal(actor)
		if err != nil {
			panic(err)
		}
		if err = os.WriteFile(filepath.Join(probe, "checked.tmp"), data, 0600); err == nil {
			err = os.Rename(filepath.Join(probe, "checked.tmp"), filepath.Join(probe, "checked"))
		}
		if err != nil {
			panic(err)
		}
		until := time.Now().Add(30 * time.Second)
		for time.Now().Before(until) {
			if _, err = os.Stat(filepath.Join(probe, "hold")); os.IsNotExist(err) {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	if err = json.NewEncoder(os.Stdout).Encode(map[string]any{"status": "enabled", "config": cfg}); err != nil {
		panic(err)
	}
	os.Exit(0)
}

type serialProofFixture struct {
	windowsManifestBootstrapFixture
	probe, subject string
	record         *desktopupdate.NativeRecord
}

func newSerialProofFixture(t *testing.T) serialProofFixture {
	t.Helper()
	probe := t.TempDir()
	self, err := os.Executable()
	requireOwnerFixture(t, err)
	image, err := os.ReadFile(self)
	requireOwnerFixture(t, err)
	f := newWindowsManifestBootstrapFixture(t, "windows-policy", func(resources string, cfg desktopupdate.Config, key ed25519.PrivateKey) []byte {
		app := filepath.Dir(filepath.Dir(resources))
		replacementFile(t, filepath.Join(probe, "config.json"), replacementJSON(t, cfg))
		files := []map[string]any{}
		for _, name := range []string{"LazyMind.exe", "LazyMindApp.exe", "resources/app.asar", "resources/runtime/bin/lazymind-update-helper.exe", "resources/runtime/bin/local-runtime-manager.exe", "resources/runtime/config/python-components.json", "resources/runtime/config/update-format-v2.json"} {
			data := []byte("sealed-" + name)
			switch name {
			case "resources/runtime/bin/lazymind-update-helper.exe", "resources/runtime/bin/local-runtime-manager.exe":
				data = image // A's helper still owns prepare; install B after the transaction exists.
			case "resources/runtime/config/update-format-v2.json":
				data = updateFormatRecipe
			case "resources/runtime/config/python-components.json":
				data = replacementJSON(t, map[string]any{"schemaVersion": 1, "platform": runtime.GOOS, "arch": runtime.GOARCH, "components": map[string]any{}})
			}
			if name != "resources/runtime/bin/lazymind-update-helper.exe" {
				replacementFile(t, filepath.Join(app, filepath.FromSlash(name)), data)
			}
			files = append(files, map[string]any{"path": name, "size": len(data), "sha256": hexDigest(data)})
		}
		return signBootstrapPolicy(t, key, map[string]any{"schemaVersion": 1, "kind": "windows-installed-manifest", "platform": "windows", "arch": "amd64", "trustDomain": cfg.TrustDomain, "audience": cfg.Audience, "channel": cfg.Channel, "releaseId": cfg.ReleaseID, "version": cfg.Version, "files": files})
	})
	replacementFile(t, f.path, f.manifest)
	if view := f.prepare(t, "--installed-manifest", f.path); view["status"] != "prepared" {
		t.Fatalf("source preparation: %v", view)
	}
	r, err := desktopupdate.ReadNativeRecord(f.root)
	if err != nil || r == nil {
		t.Fatalf("missing source record: %v", err)
	}
	resources := f.state.paths.ResourcesRoot
	app := filepath.Dir(filepath.Dir(resources))
	for _, filename := range []string{filepath.Join(resources, "bin", "lazymind-update-helper.exe"), filepath.Join(resources, "bin", executableName("lazymind-update-helper"))} {
		replacementFile(t, filename, image)
		if err = os.Chmod(filename, 0700); err != nil {
			t.Fatal(err)
		}
	}
	replacementFile(t, filepath.Join(app, "resources", "installed-manifest.json"), f.manifest)
	actor, err := desktopupdate.CurrentProcessIdentity()
	requireOwnerFixture(t, err)
	r.Phase, r.WindowsInstallVerified, r.Owner, r.TargetActor = "activated", true, f.state.cfg.OwnerToken, &actor
	replacementFile(t, desktopupdate.NativeRecordPath(f.root), replacementJSON(t, r))
	state, err := readRuntimeState(f.state.paths.StateFile)
	requireOwnerFixture(t, err)
	state.OverallStatus = "ready"
	state.Config.UpdateBootstrap = &RuntimeUpdateBootstrap{TransactionID: r.TransactionID, ReleaseID: r.TargetReleaseID, Owner: r.Owner, Actor: &actor, Storage: nativeStorageSnapshot(r)}
	if err = writeRuntimeState(f.state.paths.StateFile, state); err != nil {
		t.Fatal(err)
	}
	replacementFile(t, filepath.Join(probe, "root"), []byte(f.root))
	if err := os.Chmod(filepath.Join(resources, "bin", "local-runtime-manager.exe"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(serialProbeEnv, probe)
	return serialProofFixture{f, probe, filepath.Join(app, "resources", "app.asar"), r}
}

// Each public action starts a fresh OS process. The public control pipe owns
// cancellation, so a cancelled CLI also stops its verifying child.
func (f serialProofFixture) invoke(t *testing.T, ctx context.Context, runtimeRoot, action string, flags ...string) map[string]any {
	t.Helper()
	exe := filepath.Join(f.state.paths.ResourcesRoot, "bin", "local-runtime-manager.exe")
	args := []string{"update-bootstrap", "--control-stdin", "--action", action, "--profile", "desktop", "--repo-root", f.state.cfg.RepoRoot,
		"--resources-root", f.state.paths.ResourcesRoot, "--owner-token", f.record.Owner}
	if runtimeRoot != "" {
		args = append(args, "--runtime-root", runtimeRoot)
	}
	cmd := exec.CommandContext(t.Context(), exe, append(args, flags...)...)
	in, err := cmd.StdinPipe()
	requireOwnerFixture(t, err)
	stop := context.AfterFunc(ctx, func() { _ = in.Close() })
	defer stop()
	defer in.Close()
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture bootstrap %s: %v %s", action, err, raw)
	}
	var out map[string]any
	if err = json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("fixture bootstrap %s: %s, %v", action, raw, err)
	}
	return out
}

func (f serialProofFixture) command(t *testing.T, action string, flags ...string) map[string]any {
	t.Helper()
	return f.invoke(t, t.Context(), f.state.paths.RuntimeRoot, action, flags...)
}

func (f serialProofFixture) calls(t *testing.T) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.probe, "calls"))
	if os.IsNotExist(err) {
		return 0
	}
	requireOwnerFixture(t, err)
	return strings.Count(string(raw), "verify\n")
}

func TestWindowsBootstrapSerialActionProof(t *testing.T) {
	f := newSerialProofFixture(t)
	run := func(action string) map[string]any {
		return f.command(t, action, "--transaction-id", f.record.TransactionID)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Action, TransactionID, Owner string }
		if r.URL.Path != "/internal/desktop-update" || json.NewDecoder(r.Body).Decode(&req) != nil || req.TransactionID != f.record.TransactionID || req.Owner != f.record.Owner {
			http.Error(w, "wrong peer request", 403)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"active": 0, "bootstrap": map[string]any{"transactionId": req.TransactionID, "owner": req.Owner, "sealed": req.Action == "status"}})
	}))
	defer server.Close()
	state, err := readRuntimeState(f.state.paths.StateFile)
	requireOwnerFixture(t, err)
	port := server.Listener.Addr().(*net.TCPAddr).Port
	state.Config.LocalProxy.CoreHostPort, state.Config.LocalProxy.ScanHostPort = port, port
	if err := writeRuntimeState(f.state.paths.StateFile, state); err != nil {
		t.Fatal(err)
	}
	t.Setenv(runtimeRootEnvVar, "")
	checkCalls := func(action string, before int) {
		t.Helper()
		count := f.calls(t) - before
		t.Logf("%s: %d complete signed-tree checks in fresh CLI", action, count)
		if count < 1 || runtime.GOOS == "windows" && count != 1 {
			t.Errorf("%s emitted %d complete verifications", action, count)
		}
	}
	before := f.calls(t)
	if v := f.invoke(t, t.Context(), "", "inspect"); v["status"] != "maintenance_required" {
		t.Fatalf("default-root lookup: %v", v)
	}
	checkCalls("inspect with default runtime root", before)
	for _, action := range []string{"up", "verify"} {
		before = f.calls(t)
		if v := run(action); v["status"] != "ready" {
			t.Fatalf("clean data and peers %s: %v", action, v)
		}
		checkCalls(action, before)
	}
	_, err = f.state.databases["core"].Exec("CREATE TABLE new_feature (id INTEGER)")
	requireOwnerFixture(t, err)
	state.OverallStatus = "failed"
	requireOwnerFixture(t, writeRuntimeState(f.state.paths.StateFile, state))
	for _, action := range []string{"verify", "complete"} {
		if v := run(action); v["status"] != "blocked" || v["reason"] != "update_startup_failed" {
			t.Fatalf("%s admitted a failed startup: %v", action, v)
		}
	}
	state.OverallStatus = "ready"
	requireOwnerFixture(t, writeRuntimeState(f.state.paths.StateFile, state))
	if v := run("verify"); v["status"] != "ready" {
		t.Fatalf("ready service with migrated database: %v", v)
	}
	original, err := os.ReadFile(f.subject)
	requireOwnerFixture(t, err)
	original[0] ^= 1
	if err = os.WriteFile(f.subject, original, 0600); err != nil {
		t.Fatalf("action retained its old installation handles: %v", err)
	}
	if view := run("up"); view["status"] != "blocked" {
		t.Fatalf("same-size executable resource mutation reused prior proof: %v", view)
	}
	original[0] ^= 1
	requireOwnerFixture(t, os.WriteFile(f.subject, original, 0600))
	before = f.calls(t)
	if v := run("complete"); v["status"] != "completed" {
		t.Fatalf("restored target cannot commit: %v", v)
	}
	checkCalls("complete", before)

}

func TestWindowsBootstrapProofLifetime(t *testing.T) {
	f := newSerialProofFixture(t)
	original := replacementJSON(t, f.record)
	txPath := desktopupdate.NativeRecordPath(f.root)
	for _, scenario := range []string{"changed owner", "cancelled action"} {
		t.Run(scenario, func(t *testing.T) {
			replacementFile(t, txPath, original)
			hold := filepath.Join(f.probe, "hold")
			checked := filepath.Join(f.probe, "checked")
			replacementFile(t, hold, nil)
			t.Cleanup(func() { _ = os.Remove(hold); _ = os.Remove(checked) })
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			done := make(chan map[string]any, 1)
			go func() {
				done <- f.invoke(t, ctx, f.state.paths.RuntimeRoot, "up", "--transaction-id", f.record.TransactionID)
			}()
			for {
				if _, err := os.Stat(checked); err == nil {
					break
				}
				select {
				case result := <-done:
					t.Fatalf("never reached installed-tree check: %v", result)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				case <-time.After(10 * time.Millisecond):
				}
			}
			raw, err := os.ReadFile(checked)
			requireOwnerFixture(t, err)
			var verifier desktopupdate.ProcessIdentity
			if err = json.Unmarshal(raw, &verifier); err != nil {
				t.Fatal(err)
			}
			// No new verification or startup permission can pass this lock.
			// The first verifier has *exited*, so denying writes here proves that
			// its caller still owns the tree, not that the child has a file open.
			err = withFileLock(filepath.Join(f.root, "native-v2", "state.lock"), func() error {
				if err := os.Remove(hold); err != nil {
					return err
				}
				deadline := time.Now().Add(3 * time.Second)
				for {
					alive, err := desktopupdate.SameProcess(verifier)
					if err != nil {
						return err
					}
					if !alive {
						break
					}
					if time.Now().After(deadline) {
						return fmt.Errorf("identity verifier did not exit")
					}
					time.Sleep(10 * time.Millisecond)
				}
				if runtime.GOOS == "windows" {
					handle, err := os.OpenFile(f.subject, os.O_WRONLY, 0)
					if err == nil {
						_ = handle.Close()
						t.Error("signed file became writable after verifier exit and before startup re-admission")
					}
				}
				if scenario == "changed owner" {
					changed := *f.record
					changed.Owner = "different-owner"
					replacementFile(t, txPath, replacementJSON(t, &changed))
				} else {
					cancel()
				}
				return nil
			})
			requireOwnerFixture(t, err)
			select {
			case result := <-done:
				if result["status"] != "blocked" {
					t.Fatalf("%s admitted: %v", scenario, result)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("in-flight check did not stop")
			}
			file, err := os.OpenFile(f.subject, os.O_WRONLY, 0)
			if err != nil {
				t.Fatalf("tree remained locked: %v", err)
			}
			_ = file.Close()
		})
	}
	// No verification result outlives its holder. A new invocation must use
	// its own bounded check and reject a different transaction manifest.
	replacementFile(t, txPath, original)
	before := f.calls(t)
	if result := f.command(t, "up", "--transaction-id", f.record.TransactionID); result["status"] != "ready" || f.calls(t) <= before {
		t.Fatalf("new invocation did not reverify a valid installation: %v", result)
	}
	changed := *f.record
	changed.InstalledManifestSHA256 = strings.Repeat("e", 64)
	replacementFile(t, txPath, replacementJSON(t, &changed))
	result := f.command(t, "up", "--transaction-id", changed.TransactionID)
	t.Logf("different transaction manifest: %v", result)
	if runtime.GOOS == "windows" && result["status"] != "blocked" {
		t.Fatalf("foreign manifest authorized the target: %v", result)
	}
}

func TestWindowsBootstrapServiceIdentityDiagnostic(t *testing.T) {
	f := newSerialProofFixture(t)
	cfg, paths := f.state.cfg, f.state.paths
	cfg.UpdateBootstrap = &RuntimeUpdateBootstrap{TransactionID: f.record.TransactionID, Owner: f.record.Owner, ReleaseID: f.record.TargetReleaseID, Actor: f.record.TargetActor, Storage: nativeStorageSnapshot(f.record)}
	// The regular executable resource has the expected size but the wrong hash.
	raw, err := os.ReadFile(f.subject)
	requireOwnerFixture(t, err)
	raw[0] ^= 1
	if err = os.WriteFile(f.subject, raw, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(startupIdentityEnv, "")
	rejected := bindServiceStartup(t.Context(), &cfg, &paths)
	if rejected == nil {
		t.Fatal("service admission accepted the changed signed file")
	}
	results, err := os.MkdirTemp(paths.RunDir, bootstrapResultsPrefix)
	requireOwnerFixture(t, err)
	t.Setenv(bootstrapResultsEnv, filepath.Base(results))
	diagnostic := func(pid int, failure error) *RuntimeDiagnostic {
		t.Helper()
		if err := writeBootstrapServiceResult(paths, coreProcessName, pid, failure); err != nil {
			t.Fatal(err)
		}
		result := completedBootstrapService(results, coreProcessName, pid, serviceCommandExitCode("internal", failure))
		d, ok := runtimeDiagnosticFromError(attachRuntimeDiagnostic(result, runtimeFailureContext{Operation: "up", Service: coreProcessName,
			Phase: runtimeDiagnosticPhaseServiceReadiness, Fact: runtimeFailureFactProcessExited}))
		if !ok || d.Details == nil || d.Details.Worker == nil || d.Service != coreProcessName {
			t.Fatalf("missing service/worker diagnostic: %+v", d)
		}
		return d
	}
	identity := diagnostic(101, rejected)
	start := diagnostic(102, &os.PathError{Op: "start", Path: "service", Err: os.ErrNotExist})
	clean := diagnostic(103, cleanPreReadyExit("service exited before readiness"))
	if clean.Details.ExitCode == nil || *clean.Details.ExitCode != 0 || start.Details.ExitCode != nil || identity.Details.ExitCode != nil {
		t.Fatalf("incorrect child exit attribution: identity=%+v start=%+v clean=%+v", identity.Details, start.Details, clean.Details)
	}
	if reflect.DeepEqual(identity, start) {
		t.Errorf("service signature rejection collapsed into an ordinary start failure: %s", replacementJSON(t, identity))
	}
	// Exercise the real update-bootstrap up response. Restore B before the
	// top-level proof so only the service admission failure feeds this case.
	raw[0] ^= 1
	if err := os.WriteFile(f.subject, raw, 0600); err != nil {
		t.Fatal(err)
	}
	state, err := readRuntimeState(paths.StateFile)
	requireOwnerFixture(t, err)
	state.OverallStatus = "stopped"
	if err := writeRuntimeState(paths.StateFile, state); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LAZYMIND_TEST_SERIAL_SERVICE_RESULT", results)
	t.Setenv("LAZYMIND_TEST_SERIAL_STATE", paths.StateFile)
	view := f.command(t, "up", "--transaction-id", f.record.TransactionID)
	t.Logf("native %s parent response: %v", runtime.GOOS, view)
	_, hasExitCode := view["exitCode"]
	if runtime.GOOS == "windows" && (view["status"] != "blocked" || view["reason"] != "update_service_identity_failed" || view["service"] != coreProcessName || hasExitCode) {
		t.Errorf("CLI lost the service identity failure or invented an exit code: %v", view)
	}

}
