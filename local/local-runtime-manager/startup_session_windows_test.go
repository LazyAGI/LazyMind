//go:build windows && !lazymind_unsigned_test

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	update "github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
	"golang.org/x/sys/windows"
)

const launchTestRoot = "LAZYMIND_TEST_UPDATE_LAUNCH_ROOT"
const launchTestRun = "-test.run=^TestWindowsUpdateLaunch$"

// Keep actual invocations in fresh test processes under TestMain's private
// registry. Only the helper fixture does not use application storage at all.
func init() {
	root := os.Getenv(launchTestRoot)
	if root == "" || len(os.Args) < 2 {
		return
	}
	switch os.Args[1] {
	case "startup-guard", "update-bootstrap", "up":
		os.Args = append([]string{os.Args[0], launchTestRun, "--"}, os.Args[1:]...)
	case "config", "verify-identity":
		if err := launchTestHelper(root); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
}

func launchTestHelper(root string) error {
	var cfg update.Config
	raw, err := os.ReadFile(filepath.Join(root, "target-config"))
	if err != nil || json.Unmarshal(raw, &cfg) != nil {
		return errors.New("missing test identity")
	}
	if os.Args[1] == "config" && os.Getenv("LAZYMIND_TEST_DIFFERENT_KEY") == "1" {
		pub, _, err := ed25519.GenerateKey(nil)
		if err != nil {
			return err
		}
		cfg.PublicKeys["fixture"] = base64.StdEncoding.EncodeToString(pub)
	}
	if os.Args[1] == "verify-identity" {
		self, err := os.Executable()
		if err != nil {
			return err
		}
		app := filepath.Clean(filepath.Join(filepath.Dir(self), "..", "..", ".."))
		manifest, err := os.ReadFile(filepath.Join(app, "resources", "installed-manifest.json"))
		if err != nil || len(os.Args) != 3 || os.Args[2] != hexDigest(manifest) {
			return errors.New("verification missing its manifest binding")
		}
		log, err := os.OpenFile(filepath.Join(root, "scans"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(log, os.Getppid())
		if closeErr := log.Close(); err != nil || closeErr != nil {
			return errors.Join(err, closeErr)
		}
		if err := update.VerifyWindowsInstalledManifest(context.Background(), app, manifest, cfg, nil); err != nil {
			if os.Getenv("LAZYMIND_TEST_LAUNCH_CASE") == "busy" {
				_ = os.WriteFile(filepath.Join(root, "failed-scan"), []byte(fmt.Sprint(os.Getppid())), 0600)
			}
			return err
		}
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"status": "enabled", "config": cfg})
}

func TestWindowsUpdateLaunch(t *testing.T) {
	if root := os.Getenv(launchTestRoot); root != "" {
		resolveRuntimeRecoveryRoot = func() (string, error) { return root, nil }
		args := os.Args[3:]
		if len(args) == 0 {
			runLaunchTestElectron(t, root)
		} else if args[0] == "up" {
			runLaunchTestWorker(t, root, args[1:])
		} else {
			var out bytes.Buffer
			cli := NewCLI(&out, os.Stderr, &ExecRunner{}, os.Args[0])
			requireOwnerFixture(t, cli.Run(t.Context(), args))
			replacementFile(t, filepath.Join(root, "reply"), out.Bytes())
		}
		return
	}

	self, err := os.Executable()
	requireOwnerFixture(t, err)
	image, err := os.ReadFile(self)
	requireOwnerFixture(t, err)
	var target update.Config
	f := newWindowsManifestBootstrapFixture(t, "windows-policy", func(resources string, cfg update.Config, key ed25519.PrivateKey) []byte {
		target = cfg
		app := filepath.Dir(filepath.Dir(resources))
		launcher := filepath.Join(app, "LazyMind.exe")
		build := exec.CommandContext(t.Context(), filepath.Join(runtime.GOROOT(), "bin", "go.exe"), "test", "-c", "-o", launcher, "./cmd/desktop-launcher")
		if raw, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build test launcher: %v %s", err, raw)
		}
		launcherImage, err := os.ReadFile(launcher)
		requireOwnerFixture(t, err)
		var files []map[string]any
		for name, data := range map[string][]byte{
			"LazyMind.exe": launcherImage, "LazyMindApp.exe": image, "resources/app.asar": []byte("sealed"),
			"resources/runtime/bin/local-runtime-manager.exe":  image,
			"resources/runtime/bin/lazymind-update-helper.exe": image,
			"resources/runtime/config/update-format-v2.json":   updateFormatRecipe,
			"resources/runtime/config/python-components.json":  replacementJSON(t, map[string]any{"schemaVersion": 1, "platform": runtime.GOOS, "arch": runtime.GOARCH, "components": map[string]any{}}),
		} {
			if name != "LazyMind.exe" && !strings.HasSuffix(name, "update-helper.exe") {
				replacementFile(t, filepath.Join(app, filepath.FromSlash(name)), data)
			}
			files = append(files, map[string]any{"path": name, "size": len(data), "sha256": hexDigest(data)})
		}
		return signBootstrapPolicy(t, key, map[string]any{"schemaVersion": 1, "kind": "windows-installed-manifest", "platform": "windows", "arch": "amd64", "trustDomain": cfg.TrustDomain, "audience": cfg.Audience, "channel": cfg.Channel, "releaseId": cfg.ReleaseID, "version": cfg.Version, "files": files})
	})
	replacementFile(t, f.path, f.manifest)
	if result := f.prepare(t, "--installed-manifest", f.path); result["status"] != "prepared" {
		t.Fatal(result)
	}
	r, err := update.ReadNativeRecord(f.root)
	requireOwnerFixture(t, err)
	r.Phase, r.WindowsInstallVerified = "installing", true
	app := filepath.Dir(filepath.Dir(r.InstallationRoot))
	replacementFile(t, filepath.Join(r.InstallationRoot, "bin", "lazymind-update-helper.exe"), image)
	replacementFile(t, filepath.Join(app, "resources", "installed-manifest.json"), f.manifest)
	replacementFile(t, filepath.Join(f.root, "target-config"), replacementJSON(t, target))
	state, err := readRuntimeState(f.state.paths.StateFile)
	requireOwnerFixture(t, err)
	state.OverallStatus = "stopped"
	requireOwnerFixture(t, writeRuntimeState(f.state.paths.StateFile, state))
	t.Setenv(launchTestRoot, f.root)
	t.Setenv("LAZYMIND_TEST_LAUNCH_REPO", f.state.cfg.RepoRoot)
	for _, scenario := range []string{"busy", "changed-policy", "wrong-key", "other-manager", "wrong-actor", "success"} {
		t.Run(scenario, func(t *testing.T) {
			replacementFile(t, update.NativeRecordPath(f.root), replacementJSON(t, r))
			replacementFile(t, filepath.Join(f.root, "scans"), nil)
			t.Setenv("LAZYMIND_TEST_LAUNCH_CASE", scenario)
			ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, filepath.Join(app, "LazyMind.exe"), launchTestRun, "--")
			if raw, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v %s", scenario, err, raw)
			}
			scans, err := os.ReadFile(filepath.Join(f.root, "scans"))
			requireOwnerFixture(t, err)
			if scenario == "busy" {
				if len(strings.Fields(string(scans))) < 2 {
					t.Fatalf("a busy installation must be checked independently: %q", scans)
				}
				return
			}
			if strings.TrimSpace(string(scans)) != fmt.Sprint(cmd.Process.Pid) {
				t.Fatalf("expected exactly one full verification by launcher %d, got parents %q", cmd.Process.Pid, scans)
			}
		})
	}
}

// Run the same command sequence as the packaged Electron entry. Each command
// exits before the next one starts, so an action-local proof cannot pass.
func runLaunchTestElectron(t *testing.T, root string) {
	r, err := update.ReadNativeRecord(root)
	requireOwnerFixture(t, err)
	manager := filepath.Join(r.InstallationRoot, "bin", "local-runtime-manager.exe")
	subject := filepath.Join(filepath.Dir(r.InstallationRoot), "app.asar")
	owner := fmt.Sprintf("new-desktop-%d", os.Getpid())
	action := func(step, want string) int {
		t.Helper()
		args := []string{"startup-guard"}
		if step != "startup-guard" {
			args = []string{"update-bootstrap", "--action", step}
			if step != "inspect" {
				args = append(args, "--transaction-id", r.TransactionID)
			}
		}
		args = append(args, "--profile", "desktop", "--owner-token", owner, "--repo-root", os.Getenv("LAZYMIND_TEST_LAUNCH_REPO"), "--resources-root", r.InstallationRoot, "--runtime-root", r.RuntimeRoot)
		replacementFile(t, filepath.Join(root, "reply"), nil)
		cmd := exec.CommandContext(t.Context(), manager, args...)
		if raw, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", step, err, raw)
		}
		raw, err := os.ReadFile(filepath.Join(root, "reply"))
		var reply struct{ Status, Reason string }
		if err != nil || json.Unmarshal(raw, &reply) != nil || reply.Status != want {
			t.Fatalf("%s expected %s: %s %v", step, want, raw, err)
		}
		return cmd.Process.Pid
	}
	scenario := os.Getenv("LAZYMIND_TEST_LAUNCH_CASE")
	if scenario == "busy" {
		writer, err := os.OpenFile(subject, os.O_WRONLY, 0)
		requireOwnerFixture(t, err)
		defer writer.Close()
		guard := action("startup-guard", "allowed")
		scans, err := os.ReadFile(filepath.Join(root, "scans"))
		if err != nil || strings.TrimSpace(string(scans)) != fmt.Sprint(guard) {
			t.Fatalf("guard did not verify independently: %q %v", scans, err)
		}
		if _, err := writer.WriteAt([]byte("Sealed"), 0); err != nil {
			t.Fatal(err)
		}
		requireOwnerFixture(t, writer.Sync())
		inspect := action("inspect", "blocked")
		failed, err := os.ReadFile(filepath.Join(root, "failed-scan"))
		if err != nil || string(failed) != fmt.Sprint(inspect) {
			t.Fatalf("inspect did not detect tampering independently: %q %v", failed, err)
		}
		_, err = writer.WriteAt([]byte("sealed"), 0)
		requireOwnerFixture(t, err)
		return
	}
	action("startup-guard", "allowed")
	action("inspect", "maintenance_required")
	assertProtected := func() {
		t.Helper()
		for _, path := range []string{subject, filepath.Join(filepath.Dir(subject), "installed-manifest.json")} {
			file, err := os.OpenFile(path, os.O_WRONLY, 0)
			if err == nil {
				file.Close()
			}
			if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
				t.Fatalf("expected write protection for %s: %v", path, err)
			}
		}
	}
	assertReleased := func() {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
			file, err := os.OpenFile(subject, os.O_WRONLY, 0)
			if err == nil {
				file.Close()
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("launcher retained the installation: %v", err)
			}
		}
	}
	assertProtected()
	switch scenario {
	case "other-manager":
		data, err := os.ReadFile(manager)
		requireOwnerFixture(t, err)
		manager = filepath.Join(root, "local-runtime-manager.exe")
		replacementFile(t, manager, data)
		action("inspect", "blocked")
		return
	case "changed-policy", "wrong-key":
		if scenario == "changed-policy" {
			r.PolicyDigest = hexDigest([]byte("new policy under the same transaction"))
			replacementFile(t, update.NativeRecordPath(root), replacementJSON(t, r))
		} else {
			// Only the new manager's local config changes. The launcher's
			// embedded key and successful check still match each other.
			t.Setenv("LAZYMIND_TEST_DIFFERENT_KEY", "1")
		}
		action("activate", "blocked")
		current, err := update.ReadNativeRecord(root)
		if err != nil || current == nil || current.Phase != "installing" {
			t.Fatalf("identity conflict caused activation: %+v %v", current, err)
		}
		if scenario == "changed-policy" {
			assertReleased()
		}
		return
	}

	action("activate", "activated")
	activated, err := update.ReadNativeRecord(root)
	actor, actorErr := update.CurrentProcessIdentity()
	if err != nil || actorErr != nil || activated == nil || activated.TargetActor == nil || *activated.TargetActor != actor || activated.Owner != owner {
		t.Fatal("activation did not bind this Electron process")
	}
	if scenario == "wrong-actor" {
		activated.TargetActor.StartID++
		replacementFile(t, update.NativeRecordPath(root), replacementJSON(t, activated))
		action("inspect", "blocked")
		assertReleased()
		return
	}
	var busy, released, observedBusy atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var in struct{ Action, TransactionID, Owner string }
		if json.NewDecoder(req.Body).Decode(&in) != nil || in.TransactionID != r.TransactionID || in.Owner != owner {
			http.Error(w, "invalid peer request", 403)
			return
		}
		active := 0
		if in.Action == "bootstrap-complete" {
			released.Store(true)
		} else if busy.Load() {
			active = 1
			observedBusy.Store(true)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"active": active, "bootstrap": map[string]any{"transactionId": in.TransactionID, "owner": in.Owner, "sealed": in.Action == "status"}})
	}))
	defer server.Close()
	t.Setenv("LAZYMIND_TEST_LAUNCH_PEER", fmt.Sprint(server.Listener.Addr().(*net.TCPAddr).Port))
	defer func() {
		replacementFile(t, filepath.Join(root, "stop-worker"), nil)
		raw, err := os.ReadFile(filepath.Join(root, "worker"))
		var worker update.ProcessIdentity
		if err != nil || json.Unmarshal(raw, &worker) != nil {
			t.Error("missing worker identity")
			return
		}
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			if alive, err := update.SameProcess(worker); err == nil && !alive {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Error("test worker did not exit")
	}()
	action("up", "ready")
	action("verify", "ready")
	assertProtected()
	busy.Store(true)
	action("complete", "blocked")
	if current, err := update.ReadNativeRecord(root); err != nil || current == nil || current.Phase != "activated" || released.Load() || !observedBusy.Load() {
		t.Fatal("commit must obtain fresh service status and leave busy peers sealed")
	}
	busy.Store(false)
	action("complete", "completed")
	if record, err := update.ReadNativeRecord(root); err != nil || record != nil || !released.Load() {
		t.Fatal("transaction or services still sealed after complete")
	}
	assertReleased()
}

// Only replace the supervisor and service readiness. Exercise the separate Up
// process and the service batch's real verifier after releasing the Up proof.
func runLaunchTestWorker(t *testing.T, root string, args []string) {
	opts, err := parseCommonArgs("up", args, io.Discard)
	requireOwnerFixture(t, err)
	cfg, paths, err := newRuntimeConfigWithOptions(opts, true)
	requireOwnerFixture(t, err)
	ctx, release := withBootstrapActionProof(t.Context())
	defer release()
	requireOwnerFixture(t, bindNativeStartup(ctx, &cfg, &paths, opts.UpdateBootstrapTx, opts.UpdateBootstrapOwner))
	if keep, err := keepSignedPythonPayload(ctx, paths); err != nil || !keep {
		t.Fatalf("signed Python payload not retained: %v", err)
	}
	releaseActionPins(ctx)
	server := newStartupIdentityServer(ctx, cfg, paths)
	if server == nil {
		t.Fatal("missing service verifier")
	}
	defer server.cancel()
	batch := server.join()
	<-batch.done
	if batch.reply.Status != "verified" || batch.reply.Config == nil || batch.reply.Config.ReleaseID != cfg.UpdateBootstrap.ReleaseID {
		t.Fatalf("service verification failed: %s", batch.reply.Status)
	}
	server.leave(batch)
	server.stopAccepting()
	<-batch.drained
	state, err := readRuntimeState(paths.StateFile)
	requireOwnerFixture(t, err)
	var port int
	_, err = fmt.Sscan(os.Getenv("LAZYMIND_TEST_LAUNCH_PEER"), &port)
	requireOwnerFixture(t, err)
	state.Config.LocalProxy.CoreHostPort, state.Config.LocalProxy.ScanHostPort = port, port
	state.Config.UpdateBootstrap = cfg.UpdateBootstrap
	state.OwnerToken, state.OverallStatus = cfg.OwnerToken, "ready"
	worker, err := update.CurrentProcessIdentity()
	requireOwnerFixture(t, err)
	replacementFile(t, filepath.Join(root, "worker"), replacementJSON(t, worker))
	requireOwnerFixture(t, writeRuntimeState(paths.StateFile, state))
	for until := time.Now().Add(30 * time.Second); time.Now().Before(until); {
		if _, err := os.Stat(filepath.Join(root, "stop-worker")); err == nil {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatal("worker never released")
}
