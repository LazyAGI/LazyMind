//go:build !lazymind_unsigned_test && (darwin || windows)

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

type windowsManifestBootstrapFixture struct {
	state                                  *updateStateFixture
	root, packagePath, componentPath, path string
	manifest                               []byte
}

func newWindowsManifestBootstrapFixture(t *testing.T, mode string, target ...func(string, desktopupdate.Config, ed25519.PrivateKey) []byte) windowsManifestBootstrapFixture {
	t.Helper()
	f := actualUpdateFormatFixture(t, 2)
	if len(target) != 0 {
		f.paths.ResourcesRoot = filepath.Join(f.paths.ResourcesRoot, "resources", "runtime")
		f.cfg.ResourcesRoot = f.paths.ResourcesRoot
		state, err := readRuntimeState(f.paths.StateFile)
		if err != nil {
			t.Fatal(err)
		}
		state.ResourcesRoot = f.paths.ResourcesRoot
		if err := writeRuntimeState(f.paths.StateFile, state); err != nil {
			t.Fatal(err)
		}
	}
	replacementFile(t, filepath.Join(f.paths.ResourcesRoot, "config", "update-format-v2.json"), updateFormatRecipe)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	previousRoot := resolveRuntimeRecoveryRoot
	resolveRuntimeRecoveryRoot = func() (string, error) { return root, nil }
	t.Cleanup(func() { resolveRuntimeRecoveryRoot = previousRoot })

	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	configuration := desktopupdate.Config{
		Mode: mode, TrustDomain: "fixture-windows-policy", Audience: "official", Channel: "stable",
		ReleaseID: "source", Version: "1.0.0", Platform: "windows", Arch: "amd64", SigningIdentity: "fixture", UpdaterProtocol: 2,
		PolicyURL: "https://updates.example.invalid/policy.json", AllowedOrigins: []string{"https://updates.example.invalid"},
		PublicKeys: map[string]string{"fixture": base64.StdEncoding.EncodeToString(publicKey)},
	}
	// The helper replaces only the host identity provider. The signed policy,
	// CLI, database preflight and atomic transaction writer are real.
	configJSON := replacementJSON(t, map[string]any{"status": "enabled", "config": configuration})
	helper := filepath.Join(f.paths.ResourcesRoot, "bin", executableName("lazymind-update-helper"))
	if err := os.MkdirAll(filepath.Dir(helper), 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "identity.go")
	replacementFile(t, source, []byte(`package main
import "os"
func main() {
	if len(os.Args) != 2 || os.Args[1] != "verify-identity" { os.Exit(2) }
	os.Stdout.Write([]byte(`+strconv.Quote(string(configJSON))+`))
}`))
	if output, err := exec.CommandContext(t.Context(), executablePath(filepath.Join(runtime.GOROOT(), "bin"), "go"), "build", "-o", helper, source).CombinedOutput(); err != nil {
		t.Fatalf("build synthetic identity provider: %v %s", err, output)
	}

	// Match the actual host catalog reader. Program and manifest bytes are
	// synthetic data, bound by the real release signature and never executed.
	catalog := replacementJSON(t, map[string]any{
		"schemaVersion": 1, "platform": runtime.GOOS, "arch": runtime.GOARCH, "components": map[string]any{},
	})
	pkg := []byte("synthetic Windows installer bytes for target")
	manifest := bytes.Repeat([]byte("m"), (1<<20)+1)
	if len(target) != 0 {
		dest := configuration
		dest.ReleaseID, dest.Version = "target", "1.1.0"
		manifest = target[0](f.paths.ResourcesRoot, dest, privateKey)
	}
	partition := hexDigest([]byte(configuration.TrustDomain + "\x00" + configuration.Audience + "\x00" + configuration.Channel))
	cache := filepath.Join(root, "downloads", partition)
	fixture := windowsManifestBootstrapFixture{
		state: f, root: root, manifest: manifest,
		packagePath: filepath.Join(cache, hexDigest(pkg)+".exe"), componentPath: filepath.Join(cache, hexDigest(catalog)+".json"),
		path: filepath.Join(cache, hexDigest(manifest)+".json"),
	}
	if mode == "windows-policy" {
		fixture.packagePath = filepath.Join(cache, hexDigest(pkg)+".guarded.exe")
		// The CLI consumes the complete source stage published by the download
		// helper. This fixture exercises preparation, not worker execution.
		stage := fixture.packagePath + ".stage"
		replacementFile(t, filepath.Join(stage, "source.json"), []byte("fixture source manifest"))
		replacementFile(t, filepath.Join(stage, "worker.exe"), []byte("fixture source worker"))
	}
	replacementFile(t, fixture.packagePath, pkg)
	replacementFile(t, fixture.componentPath, catalog)
	local := bootstrapPolicyLocalState(f.measure(t))
	now := time.Now().UTC()
	policy := bootstrapPolicyPayload(configuration, map[string]any{
		"sourceDataProfile": local.DataProfile, "targetDataProfile": local.DataProfile,
		"packageSHA256": hexDigest(pkg), "packageSize": len(pkg), "componentsSHA256": hexDigest(catalog), "componentsSize": len(catalog),
	}, 42, now)
	for _, item := range policy["releases"].([]any) {
		release := item.(map[string]any)
		id := release["releaseId"].(string)
		pkgArtifact := release["package"].(map[string]any)
		pkgArtifact["unpackedBytes"] = len(pkg) + 128
		if mode == "windows-policy" {
			body := manifest
			if id == "source" {
				body = []byte("synthetic installed manifest bytes for source")
			}
			release["installedManifest"] = desktopupdate.Artifact{
				URL:    "https://updates.example.invalid/releases/" + id + "/installed-manifest.json",
				SHA256: hexDigest(body), Size: int64(len(body)),
			}
		}
	}
	offer, err := desktopupdate.Check(t.Context(), signBootstrapPolicy(t, privateKey, policy), configuration, local, root, false, now)
	if err != nil || offer.Status != "direct" || offer.Next == nil || offer.Next.ID != "target" {
		t.Fatalf("fixture could not accept the signed target: %+v err=%v", offer, err)
	}
	return fixture
}

func (f windowsManifestBootstrapFixture) command(t *testing.T, action string, flags ...string) map[string]any {
	t.Helper()
	var out, diagnostic bytes.Buffer
	cli := NewCLI(&out, &diagnostic, &ExecRunner{}, "fixture-manager")
	args := []string{"update-bootstrap", "--action", action, "--profile", "desktop",
		"--repo-root", f.state.cfg.RepoRoot, "--resources-root", f.state.paths.ResourcesRoot,
		"--runtime-root", f.state.paths.RuntimeRoot, "--owner-token", f.state.cfg.OwnerToken}
	if err := cli.Run(t.Context(), append(args, flags...)); err != nil {
		t.Fatalf("%s CLI failed: %v (%s)", action, err, diagnostic.String())
	}
	var result map[string]any
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatalf("decode %s reply: %v (%s)", action, err, out.String())
	}
	return result
}

func (f windowsManifestBootstrapFixture) prepare(t *testing.T, flags ...string) map[string]any {
	t.Helper()
	return f.command(t, "prepare-components", append([]string{"--release-id", "target", "--package", f.packagePath, "--components", f.componentPath}, flags...)...)
}

func TestWindowsPolicyManifestBootstrapCLI(t *testing.T) {
	t.Run("legacy fixture prepares without a manifest", func(t *testing.T) {
		f := newWindowsManifestBootstrapFixture(t, "official")
		if result := f.prepare(t); result["status"] != "prepared" {
			t.Fatalf("legacy fixture preparation failed: %v", result)
		}
	})
	t.Run("plain installer cannot start a new Windows transaction", func(t *testing.T) {
		f := newWindowsManifestBootstrapFixture(t, "windows-policy")
		replacementFile(t, f.path, f.manifest)
		plain := strings.TrimSuffix(f.packagePath, ".guarded.exe") + ".exe"
		raw, err := os.ReadFile(f.packagePath)
		if err != nil {
			t.Fatal(err)
		}
		replacementFile(t, plain, raw)
		f.packagePath = plain
		if result := f.prepare(t, "--installed-manifest", f.path); result["status"] != "blocked" || result["reason"] != "windows_source_inventory_unknown" {
			t.Fatalf("unguarded full installer accepted: %v", result)
		}
		if record, err := desktopupdate.ReadNativeRecord(f.root); err != nil || record != nil {
			t.Fatalf("new unguarded transaction: %+v %v", record, err)
		}
	})
	t.Run("binds and rechecks exact manifest bytes", func(t *testing.T) {
		f := newWindowsManifestBootstrapFixture(t, "windows-policy")
		replacementFile(t, f.path, f.manifest)
		if result := f.prepare(t, "--installed-manifest", f.path); result["status"] != "prepared" {
			t.Fatalf("manifest preparation failed: %v", result)
		}
		record, err := desktopupdate.ReadNativeRecord(f.root)
		if err != nil || record == nil || record.Phase != "pending" || record.TargetReleaseID != "target" {
			t.Fatalf("read pending target: %+v err=%v", record, err)
		}
		var binding struct {
			Mode string `json:"mode"`
			Path string `json:"installedManifestPath"`
			SHA  string `json:"installedManifestSHA256"`
			Size int64  `json:"installedManifestSize"`
		}
		if err := json.Unmarshal(replacementJSON(t, record), &binding); err != nil || binding.Mode != "windows-policy" ||
			binding.Path != f.path || binding.SHA != hexDigest(f.manifest) || binding.Size != int64(len(f.manifest)) {
			t.Fatalf("durable installed manifest binding changed: %+v err=%v", binding, err)
		}
		verify := func() map[string]any {
			return f.command(t, "verify-components", "--transaction-id", record.TransactionID)
		}
		if result := verify(); result["status"] != "compatible" {
			t.Fatalf("exact cached manifest was rejected before handoff: %v", result)
		}
		changed := bytes.Clone(f.manifest)
		changed[0] ^= 1
		replacementFile(t, f.path, changed)
		if result := verify(); result["status"] != "blocked" || result["reason"] != "artifact_hash" {
			t.Fatalf("same-length corrupt manifest passed pre-handoff verification: %v", result)
		}
		after, err := desktopupdate.ReadNativeRecord(f.root)
		if err != nil || after == nil || !bytes.Equal(replacementJSON(t, after), replacementJSON(t, record)) {
			t.Fatalf("failed verification changed the pending transaction: %+v err=%v", after, err)
		}
	})
	t.Run("corrupt manifest cannot create a transaction", func(t *testing.T) {
		f := newWindowsManifestBootstrapFixture(t, "windows-policy")
		changed := bytes.Clone(f.manifest)
		changed[0] ^= 1
		replacementFile(t, f.path, changed)
		if result := f.prepare(t, "--installed-manifest", f.path); result["status"] != "blocked" || result["reason"] != "artifact_hash" {
			t.Fatalf("corrupt manifest passed preparation: %v", result)
		}
		if record, err := desktopupdate.ReadNativeRecord(f.root); err != nil || record != nil {
			t.Fatalf("failed preparation left a native transaction: %+v err=%v", record, err)
		}
	})
}

func TestEmptyComponentPlanActivatesDespiteMalformedOldComponent(t *testing.T) {
	f := newWindowsManifestBootstrapFixture(t, "official")
	result := f.prepare(t)
	if result["status"] != "prepared" {
		t.Fatalf("prepare optional-free update: %v", result)
	}
	record, err := desktopupdate.ReadNativeRecord(f.root)
	if err != nil || record == nil {
		t.Fatalf("read prepared transaction: %v", err)
	}
	if err := nativeCommand(t.Context(), f.root, "installing", map[string]any{
		"transactionId": record.TransactionID, "dataProfile": record.SourceDataProfile,
		"componentMode": record.ComponentMode, "sourcePaused": true, "sourceActive": 0,
	}); err != nil {
		t.Fatal(err)
	}
	record, err = desktopupdate.ReadNativeRecord(f.root)
	if err != nil || record == nil {
		t.Fatalf("read installing transaction: %v", err)
	}
	replacementFile(t, filepath.Join(f.state.paths.RuntimeRoot, "deps", "python-components", "cluster"), []byte("malformed old component"))
	f.state.paths.CoreBin = filepath.Join(t.TempDir(), "optional-maintenance-must-not-run")
	if err := activateVerifiedTarget(t.Context(), nil, f.state.cfg, f.state.paths, f.root, record); err != nil {
		t.Fatalf("old optional files blocked App activation: %v", err)
	}
}

func TestWindowsBootstrapActivationAndUpKeepOneOwner(t *testing.T) {
	f := newWindowsManifestBootstrapFixture(t, "windows-policy")
	replacementFile(t, f.path, f.manifest)
	if result := f.prepare(t, "--installed-manifest", f.path); result["status"] != "prepared" {
		t.Fatalf("fixture preparation failed: %v", result)
	}
	record, err := desktopupdate.ReadNativeRecord(f.root)
	if err != nil || record == nil {
		t.Fatalf("read prepared fixture: %+v, %v", record, err)
	}
	actor, err := desktopupdate.CurrentProcessIdentity()
	if err != nil {
		t.Fatal(err)
	}
	cfg, paths := f.state.cfg, f.state.paths
	record.Phase, record.Owner, record.TargetActor, record.WindowsInstallVerified = "activated", cfg.OwnerToken, &actor, true
	replacementFile(t, desktopupdate.NativeRecordPath(f.root), replacementJSON(t, record))
	cfg.UpdateBootstrap = &RuntimeUpdateBootstrap{TransactionID: record.TransactionID, Owner: record.Owner,
		ReleaseID: record.TargetReleaseID, Actor: &actor, Storage: nativeStorageSnapshot(record)}
	release, err := acquireUpLock(paths)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	if err := recheckWindowsBootstrapOwner(t.Context(), cfg, paths); err != nil {
		t.Fatalf("current owner could not pass the locked startup check: %v", err)
	}
	manager := NewRuntimeManager(&fakeRunner{t: t}, "fixture-manager")
	if err := activateVerifiedTarget(t.Context(), manager, cfg, paths, f.root, record); desktopupdate.ErrorCode(err) != "update_startup_timeout" {
		t.Fatalf("Windows activation crossed a held startup lock: %v", err)
	}
	release()
	replacement := *record
	replacement.Owner = "another-verified-owner"
	replacementRaw := replacementJSON(t, &replacement)
	replacementFile(t, desktopupdate.NativeRecordPath(f.root), replacementRaw)
	if err := activateVerifiedTarget(t.Context(), manager, cfg, paths, f.root, record); desktopupdate.ErrorCode(err) != "update_transaction_conflict" {
		t.Fatalf("delayed Windows activation replaced a more recent owner: %v", err)
	}
	release, err = acquireUpLock(paths)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := recheckWindowsBootstrapOwner(t.Context(), cfg, paths); desktopupdate.ErrorCode(err) != "update_transaction_conflict" {
		t.Fatalf("delayed Up retained a prior owner's permission: %v", err)
	}
	if saved, err := os.ReadFile(desktopupdate.NativeRecordPath(f.root)); err != nil || !bytes.Equal(saved, replacementRaw) {
		t.Fatalf("a rejected operation changed the winning owner: %q %v", saved, err)
	}
}

func TestWindowsDeltaSourceStateRequiresStoppedOriginalStorage(t *testing.T) {
	f := newWindowsManifestBootstrapFixture(t, "windows-policy")
	replacementFile(t, f.path, f.manifest)
	if result := f.prepare(t, "--installed-manifest", f.path); result["status"] != "prepared" {
		t.Fatalf("prepare: %v", result)
	}
	r, err := desktopupdate.ReadNativeRecord(f.root)
	if err != nil || r == nil {
		t.Fatalf("record: %v", err)
	}
	r.Phase = "installing"
	original, err := readRuntimeState(f.state.paths.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	original.OverallStatus = "stopped"
	requireOwnerFixture(t, writeRuntimeState(f.state.paths.StateFile, original))
	exe := filepath.Join(r.InstallationRoot, "bin", "local-runtime-manager.exe")
	before, err := os.ReadFile(f.state.paths.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{".cdc-manifest.json.gz", ".guarded.exe"} {
		r.PackagePath = filepath.Join(filepath.Dir(r.PackagePath), r.PackageSHA256+suffix)
		replacementFile(t, desktopupdate.NativeRecordPath(f.root), replacementJSON(t, r))
		measured, err := windowsDeltaSourceState(t.Context(), f.root, exe, r.TransactionID)
		if err != nil || measured.Dirty || measured.DataProfile != r.SourceDataProfile {
			t.Fatalf("source measurement: %+v %v", measured, err)
		}
	}
	after, err := os.ReadFile(f.state.paths.StateFile)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("measurement changed runtime state", err)
	}
	original.Config.UpdateStorage.Databases["core"] = filepath.Join(t.TempDir(), "different-core.db")
	requireOwnerFixture(t, writeRuntimeState(f.state.paths.StateFile, original))
	if _, err := windowsDeltaSourceState(t.Context(), f.root, exe, r.TransactionID); desktopupdate.ErrorCode(err) != "update_storage_mismatch" {
		t.Fatalf("changed storage: %v", err)
	}
}
