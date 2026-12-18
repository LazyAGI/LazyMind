//go:build windows && lazymind_manual_installer_repair

package desktopupdate

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/storagepath"
	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/teststorage"
	"golang.org/x/sys/windows"
)

func TestMain(m *testing.M) { os.Exit(teststorage.Run(m)) }

func TestWindowsDeltaManualRefreshesLegacyProgramInventory(t *testing.T) {
	for _, scenario := range []string{
		"success", "resume after switching the files", "resume after replacing the inventory",
		"resume after synchronizing the digest", "reject unrecognized inventory",
		"missing digest before writes", "missing digest after switching the files", "only staged inventory remains",
	} {
		t.Run(scenario, func(t *testing.T) {
			registry := teststorage.New(t)
			base := t.TempDir()
			app, stage := filepath.Join(base, "program"), filepath.Join(base, "stage")
			put := func(name string, contents []byte) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(name, contents, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			asar := "resources/app.asar"
			obsolete := "resources/obsolete.bin"
			added := "resources/added.bin"
			config := "resources/runtime/deps/python/algorithm/pyvenv.cfg"
			receipt := filepath.Join(app, storagepath.LegacyProgramManifest)
			oldFiles := []installedManifestEntry{
				deltaTestEntry(asar, "source program"),
				deltaTestEntry(obsolete, "source only"),
				deltaTestEntry(windowsManifestName, "source signed manifest"),
			}
			newFiles := []installedManifestEntry{
				deltaTestEntry(asar, "target program"),
				deltaTestEntry(added, "target only"),
				deltaTestEntry(windowsManifestName, "target signed manifest"),
			}
			uninstaller := deltaTestEntry(windowsUninstallerName, "retained uninstaller")
			pythonConfig := deltaTestEntry(config, "original Python configuration")
			inventory := struct {
				Version       int
				Files         []installedManifestEntry
				PythonConfigs map[string][]byte
			}{1, append(append([]installedManifestEntry{}, oldFiles...), uninstaller, pythonConfig), map[string][]byte{config: []byte("original Python configuration")}}
			original, err := json.Marshal(inventory)
			if err != nil {
				t.Fatal(err)
			}
			for _, pair := range []struct{ path, body string }{
				{asar, "source program"}, {obsolete, "source only"}, {windowsManifestName, "source signed manifest"},
				{windowsUninstallerName, "retained uninstaller"}, {config, "installed Python configuration"}, {"resources/notes.txt", "user file"},
			} {
				put(filepath.Join(app, filepath.FromSlash(pair.path)), []byte(pair.body))
			}
			for _, pair := range []struct{ path, body string }{
				{asar, "target program"}, {added, "target only"}, {windowsManifestName, "target signed manifest"},
			} {
				put(stagedWindowsFile(stage, "new-", pair.path), []byte(pair.body))
			}
			put(receipt, original)
			registry.SetString(storagepath.InstallKey, "InstallLocation", app)
			oldDigest := fmt.Sprintf("%x", sha256.Sum256(original))
			registry.SetString(storagepath.InstallKey, storagepath.LegacyProgramDigestValue, oldDigest)
			makePlan := func() *windowsDeltaPlan {
				plan := &windowsDeltaPlan{
					before: windowsDeltaTree{files: map[string]installedManifestEntry{}},
					after:  windowsDeltaTree{files: map[string]installedManifestEntry{}},
					write:  []string{asar, added, windowsManifestName}, unlink: []string{obsolete},
				}
				for _, entry := range oldFiles {
					plan.before.files[entry.Path] = entry
				}
				for _, entry := range newFiles {
					plan.after.files[entry.Path] = entry
				}
				return plan
			}
			plan := makePlan()
			assertMissingDigestRejected := func(replay bool) {
				t.Helper()
				registry.DeleteValue(storagepath.InstallKey, storagepath.LegacyProgramDigestValue)
				if _, err := plan.prepareLegacyProgramInventory(t.Context(), app, stage, replay); ErrorCode(err) != windowsUnownedContent {
					t.Fatalf("prepared a protected delta without its registered digest: %v", err)
				}
				if err := plan.verifyLegacyProgramInventory(t.Context(), app, stage); ErrorCode(err) != "native_install_registration" {
					t.Fatalf("verified a protected delta without its registered digest: %v", err)
				}
			}
			if scenario == "missing digest before writes" {
				assertMissingDigestRejected(false)
				assertDeltaLegacyFile(t, receipt, string(original))
				assertDeltaLegacyFile(t, filepath.Join(app, filepath.FromSlash(asar)), "source program")
				return
			}
			if scenario == "reject unrecognized inventory" {
				put(receipt, []byte("unrecognized file"))
				if _, err := plan.prepareLegacyProgramInventory(t.Context(), app, stage, false); err == nil {
					t.Fatal("accepted an unrecognized ownership inventory before publication")
				}
				assertDeltaLegacyFile(t, receipt, "unrecognized file")
				assertDeltaLegacyFile(t, filepath.Join(app, filepath.FromSlash(asar)), "source program")
				return
			}
			if err := plan.verifyLegacyProgramInventory(t.Context(), app, stage); err == nil {
				t.Fatal("the source inventory was accepted as target proof")
			}
			install := func(plan *windowsDeltaPlan, replay bool) *legacyProgramTransition {
				t.Helper()
				transition, err := plan.prepareLegacyProgramInventory(t.Context(), app, stage, replay)
				if err != nil || transition == nil {
					t.Fatalf("prepare the legacy inventory: %v", err)
				}
				if err := plan.checkWindowsDestinations(t.Context(), app, replay); err != nil {
					t.Fatal(err)
				}
				if err := plan.installWindowsFiles(t.Context(), app, stage, replay, new(bool)); err != nil {
					t.Fatal(err)
				}
				return transition
			}
			transition := install(plan, false)
			if scenario == "only staged inventory remains" || scenario == "missing digest after switching the files" {
				if scenario == "only staged inventory remains" {
					if err := os.Remove(receipt); err != nil {
						t.Fatal(err)
					}
				}
				assertMissingDigestRejected(true)
				assertDeltaLegacyFile(t, filepath.Join(app, filepath.FromSlash(asar)), "target program")
				return
			}
			if scenario == "resume after switching the files" {
				assertDeltaLegacyFile(t, receipt, string(original))
				assertDeltaLegacyFile(t, filepath.Join(app, filepath.FromSlash(asar)), "target program")
				transition = install(makePlan(), true)
			}
			if err := transition.publish(t.Context(), app); err != nil {
				t.Fatal(err)
			}
			if scenario == "resume after synchronizing the digest" {
				if err := transition.commit(t.Context(), app); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "resume after replacing the inventory" {
				if err := makePlan().verifyLegacyProgramInventory(t.Context(), app, stage); err == nil {
					t.Fatal("published inventory was accepted before its digest was registered")
				}
			}
			if scenario == "resume after replacing the inventory" || scenario == "resume after synchronizing the digest" {
				published, err := os.Stat(receipt)
				if err != nil {
					t.Fatal(err)
				}
				value, err := storagepath.LegacyProgramDigestForApp(app)
				if err != nil || (value == oldDigest) != (scenario == "resume after replacing the inventory") {
					t.Fatalf("unexpected digest at interruption: %q, %v", value, err)
				}
				transition = install(makePlan(), true)
				if err := transition.publish(t.Context(), app); err != nil {
					t.Fatal(err)
				}
				replayed, err := os.Stat(receipt)
				if err != nil || !os.SameFile(published, replayed) {
					t.Fatalf("recovery unnecessarily replaced the published receipt: %v", err)
				}
			}
			if err := transition.commit(t.Context(), app); err != nil {
				t.Fatal(err)
			}
			if err := makePlan().verifyLegacyProgramInventory(t.Context(), app, stage); err != nil {
				t.Fatalf("the next installer cannot authenticate the target inventory: %v", err)
			}
			actual, err := os.ReadFile(receipt)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(actual, &inventory); err != nil {
				t.Fatal(err)
			}
			byName := make(map[string]installedManifestEntry)
			for _, entry := range inventory.Files {
				byName[entry.Path] = entry
			}
			for _, expected := range append(newFiles, uninstaller, pythonConfig) {
				if byName[expected.Path] != expected {
					t.Errorf("incorrect program proof for %q", expected.Path)
				}
			}
			if len(byName) != len(newFiles)+2 || string(inventory.PythonConfigs[config]) != "original Python configuration" {
				t.Fatal("target inventory included unauthorized paths or lost the Python relocation proof")
			}
			assertDeltaLegacyFile(t, filepath.Join(app, "resources", "notes.txt"), "user file")
			assertDeltaLegacyFile(t, filepath.Join(app, windowsUninstallerName), "retained uninstaller")
			assertDeltaLegacyFile(t, filepath.Join(app, filepath.FromSlash(config)), "installed Python configuration")
		})
	}
}

func TestWindowsDeltaExcludesInstallerRecovery(t *testing.T) {
	registry := teststorage.New(t)
	root := t.TempDir()
	expected := &NativeRecord{PackagePath: filepath.Join(root, "offer.cdc-manifest.json.gz")}
	tryDelta := func(ctx context.Context) error {
		return ApplyWindowsDelta(ctx, root, Config{}, expected, ProcessIdentity{}, false, nil, nil, nil)
	}
	assertNoStateAccess := func() {
		t.Helper()
		if _, err := os.Stat(filepath.Dir(NativeRecordPath(root))); !os.IsNotExist(err) {
			t.Fatalf("delta accessed native state while excluded: %v", err)
		}
	}
	func() {
		// Use the same kind of Win32 handle as NSIS, including the global
		// namespace. Leave the installer recovery mutex and registry idle.
		name := "Global\\LazyMindProgramMutation-" + teststorage.SID(t)
		handle, err := windows.CreateMutex(nil, false, windows.StringToUTF16Ptr(name))
		if err != nil {
			t.Fatal(err)
		}
		defer windows.CloseHandle(handle)
		if err := tryDelta(t.Context()); ErrorCode(err) != "handoff_state_unknown" {
			t.Fatalf("delta did not honor the SID-scoped NSIS program slot: %v", err)
		}
		assertNoStateAccess()
	}()
	func() {
		// NSIS owns this session mutex even if a modern App/Data upgrade
		// is between helpers and has no legacy recovery record.
		handle, err := windows.CreateMutex(nil, false, windows.StringToUTF16Ptr(storagepath.InstallerAppGUID))
		if err != nil {
			t.Fatal(err)
		}
		defer windows.CloseHandle(handle)
		if err := tryDelta(t.Context()); ErrorCode(err) != "handoff_state_unknown" {
			t.Fatalf("delta did not honor the active NSIS installer: %v", err)
		}
		assertNoStateAccess()
	}()
	func() {
		release, err := storagepath.AcquireInstallerRecoveryLock(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		result := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
			defer cancel()
			result <- tryDelta(ctx)
		}()
		if err := <-result; ErrorCode(err) != "handoff_state_unknown" {
			t.Fatalf("delta did not wait for the installer mutex: %v", err)
		}
		assertNoStateAccess()
	}()

	for _, pending := range []struct{ key, value string }{
		{storagepath.InstallRecoveryKey, storagepath.InstallRecoveryLegacyUpgrade},
		{storagepath.InstallRecoveryKey, storagepath.InstallRecoveryPending},
		{storagepath.UninstallRecoveryKey, storagepath.InstallRecoveryPending},
	} {
		registry.SetString(pending.key, pending.value, "pending")
		if err := tryDelta(t.Context()); ErrorCode(err) != "handoff_state_unknown" {
			t.Fatalf("delta did not honor %s\\%s: %v", pending.key, pending.value, err)
		}
		assertNoStateAccess()
		registry.DeleteValue(pending.key, pending.value)
	}
	if err := tryDelta(t.Context()); ErrorCode(err) != "update_transaction_conflict" {
		t.Fatalf("delta should reach native state validation after setup finishes: %v", err)
	}
}

func assertDeltaLegacyFile(t *testing.T, name, expected string) {
	t.Helper()
	contents, err := os.ReadFile(name)
	if err != nil || string(contents) != expected {
		t.Fatalf("unexpected file at %q: %q, %v", name, contents, err)
	}
}
