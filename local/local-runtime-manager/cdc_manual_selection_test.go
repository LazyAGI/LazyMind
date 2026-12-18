//go:build !lazymind_unsigned_test && (darwin || windows)

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	update "github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

func artifactOnlyFixture(t *testing.T) (RuntimeConfig, RuntimePaths) {
	t.Helper()
	cfg, paths, _ := legacyDesktopStartupFixture(t)
	t.Setenv(desktopAppVersionEnvVar, "1.1.0")
	for _, file := range []string{filepath.Join(filepath.Dir(paths.ResourcesRoot), "app-update.yml"),
		filepath.Join(paths.ResourcesRoot, "config", "update-format-v2.json")} {
		if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	cfg.UpdateStorage = captureUpdateStorage(paths, authServiceDatabaseURL(paths.AuthServiceDBPath))
	if cfg.UpdateStorage.Version != 1 {
		t.Fatal("expected the artifact-only storage layout")
	}
	return cfg, paths
}

func TestFullInstallArtifactCover(t *testing.T) {
	installDisabledHelper := func(t *testing.T, paths RuntimePaths) {
		t.Helper()
		helper := filepath.Join(paths.ResourcesRoot, "bin", executableName("lazymind-update-helper"))
		source := filepath.Join(t.TempDir(), "disabled.go")
		replacementFile(t, source, []byte(`package main
import ("os";"fmt")
func main(){ if len(os.Args)!=2 || os.Args[1]!="config" { os.Exit(1) }; fmt.Print("{\"status\":\"disabled\",\"reason\":\"not_configured\"}") }`))
		if out, err := exec.CommandContext(t.Context(), filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-o", helper, source).CombinedOutput(); err != nil {
			t.Fatalf("build unconfigured helper: %s %v", out, err)
		}
	}
	t.Run("unchanged installed cluster", func(t *testing.T) {
		cfg, paths := artifactOnlyFixture(t)
		installDisabledHelper(t, paths)
		entries, _ := installedReplacementSource(t, paths, []string{"cluster"}, false)
		replacementFile(t, filepath.Join(paths.StateDir, "cluster-component-app-version"), []byte("1.0.0"))
		cfg.MaintenanceMode = installerWarmupMaintenanceMode
		if err := prepareDesktopPythonComponents(t.Context(), cfg, paths); err != nil {
			t.Fatal(err)
		}
		site := filepath.Join(paths.RuntimeRoot, "deps", "python-components", "cluster", entries["cluster"].Revision, "site-packages")
		if !slices.Equal(pythonComponentSites(paths), []string{site}) {
			t.Fatal("compatible installed cluster was discarded on manual cover")
		}
		if _, err := os.Stat(filepath.Join(paths.StateDir, "cluster-install")); !os.IsNotExist(err) {
			t.Fatal("requested a new download despite an unchanged installed cluster")
		}
	})
	t.Run("previous v2 RAG selection", func(t *testing.T) {
		cfg, paths := artifactOnlyFixture(t)
		installDisabledHelper(t, paths)
		entries, raw := installedReplacementSource(t, paths, []string{"rag"}, false)
		revision := entries["rag"].Revision
		previous := update.SelectedComponents{ReleaseID: "old", TransactionID: "1234567890abcdef1234567890abcdef",
			ComponentsSHA256: hexDigest(raw), Wanted: []string{"rag"}, VerifiedComponents: map[string]string{"rag": revision}}
		if err := update.SaveSelectedComponents(paths.RuntimeRoot, previous); err != nil {
			t.Fatal(err)
		}
		request := filepath.Join(paths.StateDir, "cluster-install")
		if runtime.GOOS == "windows" {
			replacementFile(t, request, []byte("1.1.0"))
		}
		cfg.MaintenanceMode = installerWarmupMaintenanceMode
		if err := prepareDesktopPythonComponents(t.Context(), cfg, paths); err != nil {
			t.Fatal(err)
		}
		next, err := update.ReadSelectedComponents(paths.RuntimeRoot)
		if err != nil || next == nil || next.ReleaseID == previous.ReleaseID || next.TransactionID == previous.TransactionID ||
			!slices.Equal(next.Wanted, previous.Wanted) || len(next.VerifiedComponents) != 0 ||
			!slices.Contains(next.RetiredRevisions["rag"], revision) || len(pythonComponentSites(paths)) != 0 {
			t.Fatalf("old proof must be retained for revalidation, not reused: %+v %v", next, err)
		}
		if raw, err := os.ReadFile(request); err != nil || string(raw) != "1.1.0" {
			t.Fatalf("missing cluster request on manual cover: %s %v", raw, err)
		}
	})
}

func TestFullInstallWithoutUpdateMetadataDefersCluster(t *testing.T) {
	cfg, paths := artifactOnlyFixture(t)
	installedReplacementSource(t, paths, nil, false)
	request := filepath.Join(paths.StateDir, "cluster-install")
	if runtime.GOOS == "windows" {
		replacementFile(t, request, []byte("1.1.0"))
	}
	runner := &fakeRunner{t: t}
	manager := NewRuntimeManager(runner, "test")
	for i, mode := range []string{installerWarmupMaintenanceMode, "", ""} {
		cfg.MaintenanceMode = mode
		if err := prepareDesktopPythonComponents(t.Context(), cfg, paths); err != nil {
			t.Fatal(err)
		}
		manager.prepareDesktopCluster(t.Context(), cfg, paths)
		if len(runner.calls) != 0 {
			t.Fatal("full installer downloaded before normal startup was ready")
		}
		if i < 2 {
			if raw, err := os.ReadFile(request); err != nil || string(raw) != "1.1.0" {
				t.Fatalf("missing first-start request: %s %v", raw, err)
			}
			if i == 1 {
				if err := os.Remove(request); err != nil {
					t.Fatal(err)
				}
			}
		} else if _, err := os.Stat(request); !os.IsNotExist(err) {
			t.Fatal("ordinary restart created another request")
		}
	}
}

func TestMacFullInstallQueuesClusterOnlyDuringManualWarmup(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS runs installation warmup on first launch")
	}
	for _, scenario := range []string{"fresh", "manual cover", "ordinary restart", "after OTA", "already installed"} {
		t.Run(scenario, func(t *testing.T) {
			f, _ := newCommittedStorageFixture(t)
			cfg, paths := f.cfg, f.paths
			if scenario == "fresh" {
				if err := os.Remove(paths.StateFile); err != nil {
					t.Fatal(err)
				}
			}
			if scenario != "ordinary restart" {
				cfg.MaintenanceMode = installerWarmupMaintenanceMode
			}
			var installed []string
			if scenario == "already installed" {
				installed = []string{"cluster"}
			}
			installedReplacementSource(t, paths, installed, false)
			pub, _, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			identity := pythonPayloadIdentityConfig("official", pub)
			identity.Platform, identity.Arch = runtime.GOOS, runtime.GOARCH
			if scenario == "after OTA" {
				state, err := readRuntimeState(paths.StateFile)
				if err != nil {
					t.Fatal(err)
				}
				identity.ReleaseID = state.Config.NativeCommittedReleaseID
			}
			t.Setenv(desktopAppVersionEnvVar, identity.Version)
			replacementFile(t, filepath.Join(filepath.Dir(paths.ResourcesRoot), "app-update.yml"),
				replacementJSON(t, map[string]any{"lazymind": map[string]string{"releaseId": identity.ReleaseID}}))
			installPythonPayloadIdentityProbe(t, paths.ResourcesRoot, identity)
			if err := prepareDesktopPythonComponents(t.Context(), cfg, paths); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join(paths.StateDir, "cluster-install"))
			if scenario == "fresh" || scenario == "manual cover" {
				if err != nil || string(raw) != identity.Version {
					t.Fatalf("missing version-bound background request: %q, %v", raw, err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatalf("unexpected cluster request: %q, %v", raw, err)
			}
		})
	}
}

// A full package can replace a desktop which previously completed an OTA.
// Only the user's choices survive as authority, never the old activation proof.
func TestCDCManualCoverSelectedCluster(t *testing.T) {
	for _, scenario := range []string{"changed catalog", "same catalog", "pending", "identity mismatch", "busy", "same release", "invalid receipt"} {
		t.Run(scenario, func(t *testing.T) {
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			f, _ := newCommittedStorageFixture(t)
			cfg, paths := f.cfg, f.paths
			state, err := readRuntimeState(paths.StateFile)
			check(err)
			storage, err := committedRuntimeStorage(cfg, paths, state)
			if err != nil || storage == nil || storage.Version != 2 || cfg.UpdateBootstrap != nil {
				t.Fatalf("expected an ordinary restart with committed v2 storage: %v", err)
			}
			old, raw := installedReplacementSource(t, paths, []string{"cluster", "rag"}, false)
			rev := old["cluster"].Revision
			prior := update.SelectedComponents{
				ReleaseID: state.Config.NativeCommittedReleaseID, ComponentsSHA256: hexDigest(raw), TransactionID: state.Config.NativeCommittedTx,
				Wanted: []string{"cluster"}, SourceRevisions: map[string]string{"cluster": rev},
				VerifiedComponents: map[string]string{"cluster": rev},
			}
			if scenario == "pending" {
				prior.VerifiedComponents = nil
			}
			state.Config.Algorithm.RAGDisabled = true
			check(writeRuntimeState(paths.StateFile, state))
			check(update.SaveSelectedComponents(paths.RuntimeRoot, prior))
			receipt := filepath.Join(paths.RuntimeRoot, "deps", "python-components", "selected-update.json")
			if scenario == "invalid receipt" {
				replacementFile(t, receipt, []byte("{"))
			}
			before, err := os.ReadFile(receipt)
			check(err)
			if scenario != "same catalog" {
				_, raw = replacementCatalog(t, "B", "cp311")
				replacementFile(t, filepath.Join(paths.ResourcesRoot, "config", "python-components.json"), raw)
			}
			pub, _, err := ed25519.GenerateKey(rand.Reader)
			check(err)
			identity := pythonPayloadIdentityConfig("official", pub)
			identity.Platform, identity.Arch = runtime.GOOS, runtime.GOARCH
			if runtime.GOOS == "windows" {
				identity.Mode = "windows-policy"
			}
			identity.ReleaseID, identity.Version = "new", "0.5.59"
			if scenario == "same release" {
				identity.ReleaseID = prior.ReleaseID
			}
			t.Setenv(desktopAppVersionEnvVar, identity.Version)
			replacementFile(t, filepath.Join(filepath.Dir(paths.ResourcesRoot), "app-update.yml"),
				replacementJSON(t, map[string]any{"lazymind": map[string]string{"releaseId": identity.ReleaseID}}))
			if scenario == "identity mismatch" {
				identity.Version = "0.5.58"
			}
			probe := installPythonPayloadIdentityProbe(t, paths.ResourcesRoot, identity)
			if scenario == "busy" {
				lock, err := update.NativeComponentLock(paths.RuntimeRoot)
				check(err)
				defer update.ReleaseNativeLock(lock)
			}
			check(prepareDesktopPythonComponents(t.Context(), cfg, paths))
			after, err := os.ReadFile(receipt)
			check(err)
			if len(pythonComponentSites(paths)) != 0 {
				t.Fatal("activated an unverified overlay")
			}
			if _, err := os.Stat(filepath.Join(paths.RuntimeRoot, "deps", "python-components", "cluster", rev, ".ready")); err != nil {
				t.Fatal("removed prior cluster before verified cutover", err)
			}
			switch scenario {
			case "identity mismatch", "busy", "same release", "invalid receipt":
				if !bytes.Equal(before, after) {
					t.Fatal("overwrote protected selection")
				}
				return
			}
			next, err := update.ReadSelectedComponents(paths.RuntimeRoot)
			check(err)
			if next == nil || next.ReleaseID != identity.ReleaseID || next.ComponentsSHA256 != hexDigest(raw) ||
				next.TransactionID == prior.TransactionID || !slices.Equal(next.Wanted, prior.Wanted) ||
				next.SourceRevisions["cluster"] != rev || len(next.VerifiedComponents) != 0 {
				t.Fatalf("expected only cluster pending for new release, got %+v", next)
			}
			check(os.Remove(probe)) // The installed identity was verified before rebinding.
			check(prepareDesktopPythonComponents(t.Context(), cfg, paths))
			restarted, err := os.ReadFile(receipt)
			check(err)
			if !bytes.Equal(after, restarted) {
				t.Fatal("ordinary restart reset pending work")
			}
			if scenario == "same catalog" {
				// Stand in for Core having re-probed the unchanged overlay.
				next.VerifiedComponents = map[string]string{"cluster": rev}
				check(update.SaveSelectedComponents(paths.RuntimeRoot, *next))
				check(prepareDesktopPythonComponents(t.Context(), cfg, paths))
				env := pythonComponentEnvironment(paths, true)
				if !slices.Contains(env, "LAZYMIND_CLUSTER_ENABLED=1") || len(pythonComponentSites(paths)) != 1 {
					t.Fatal("verified cluster did not survive an ordinary restart")
				}
			}
		})
	}
}
