//go:build !lazymind_unsigned_test && (darwin || windows)

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	update "github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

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
