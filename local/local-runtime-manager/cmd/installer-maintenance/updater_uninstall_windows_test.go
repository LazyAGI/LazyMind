package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/teststorage"
	"golang.org/x/sys/windows"
)

func TestStorageStandaloneUninstallRemovesAdministratorOwnedUpdater(t *testing.T) {
	administrator, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	for _, choice := range []struct {
		name  string
		purge bool
	}{{name: "keep data"}, {name: "purge data", purge: true}} {
		t.Run(choice.name, func(t *testing.T) {
			f := newUninstallRecoveryFixture(t)
			native := filepath.Join(f.updater, "native-v2")
			if err := os.Mkdir(native, 0700); err != nil {
				t.Fatal(err)
			}
			lock := filepath.Join(native, "state.lock")
			writeStorageFile(t, lock, "")
			for _, path := range []string{f.updater, native, lock} {
				err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, administrator, nil, nil, nil)
				if path == f.updater && (errors.Is(err, windows.ERROR_INVALID_OWNER) || errors.Is(err, windows.ERROR_ACCESS_DENIED)) {
					t.Skipf("setting Administrators as owner requires an elevated Windows token: %v", err)
				}
				if err != nil {
					t.Fatalf("set fixture owner for %s: %v", path, err)
				}
			}
			if err := f.remove(t, choice.purge, nil); err != nil {
				t.Fatalf("remove program: %v", err)
			}
			if err := unregisterUninstall(commandOptions{InstallDir: f.app, StageDir: f.uninstallStage(t)}); err != nil {
				t.Fatalf("unregister uninstall: %v", err)
			}
			if err := verifyUninstalled(); err != nil {
				t.Fatalf("complete uninstall: %v", err)
			}
			requireRecoveryPathAbsent(t, f.updater)
			requireRecoveryPathAbsent(t, filepath.Join(f.app, "LazyMind.exe"))
			f.requireUninstallData(t, choice.purge)
		})
	}
}

func TestStorageUpdaterCleanupRejectsOverlappingDirectories(t *testing.T) {
	f := newUninstallRecoveryFixture(t)
	for _, path := range []string{f.updater, filepath.Join(f.updater, "Retained", "Data"), filepath.Dir(f.updater)} {
		if _, err := disjointUpdaterRoot(f.app, path); err == nil || !strings.Contains(err.Error(), "overlaps") {
			t.Fatalf("updater cleanup accepted overlapping path %q: %v", path, err)
		}
	}
	if got, err := disjointUpdaterRoot(f.app, f.data); err != nil || !samePath(got, f.updater) {
		t.Fatalf("valid standalone install refused: %q, %v", got, err)
	}
	if _, err := os.Stat(f.updater); err != nil {
		t.Fatalf("checking placement changed the updater directory: %v", err)
	}
	f.requirePreservedData(t)
}

func TestStorageStandaloneUninstallWithSharedUpdaterRoot(t *testing.T) {
	for _, tc := range []struct {
		name  string
		purge bool
	}{{name: "keep data"}, {name: "purge data", purge: true}} {
		t.Run(tc.name, func(t *testing.T) {
			helperDir := t.TempDir()
			f := newUninstallRecoveryFixture(t)
			app, data := filepath.Join(f.updater, "App"), filepath.Join(f.updater, "Data")
			for _, paths := range [][2]string{{f.app, app}, {f.data, data}} {
				if err := os.Rename(paths[0], paths[1]); err != nil {
					t.Fatal(err)
				}
			}
			f.root, f.app, f.data = f.updater, app, data
			f.registry.SetString(teststorage.InstallKey, "InstallLocation", app)
			f.registry.SetString(teststorage.DataKey, "DataRoot", data)
			command := recoveryUninstallCommand(app)
			f.registry.SetString(teststorage.UninstallKey, "UninstallString", command)
			f.registry.SetString(teststorage.UninstallKey, "QuietUninstallString", command+" /S")
			// A known download and an unknown file share the same cache partition.
			cache := filepath.Join(f.updater, "downloads", strings.Repeat("a", 64))
			cachedPackage := filepath.Join(cache, strings.Repeat("b", 64)+".guarded.exe")
			unknown := filepath.Join(cache, "personal.txt")
			if err := os.MkdirAll(cache, 0o700); err != nil {
				t.Fatal(err)
			}
			writeStorageFile(t, cachedPackage, "cached package")
			writeStorageFile(t, filepath.Join(f.root, "neighbor.txt"), "neighboring user file")
			if !tc.purge {
				writeStorageFile(t, unknown, "unrelated user file")
			}

			if err := f.remove(t, tc.purge, nil); err != nil {
				t.Fatal(err)
			}
			if tc.purge {
				// The neighboring user file is not covered by the data purge.
				requireRecoveryFile(t, filepath.Join(f.root, "neighbor.txt"), "neighboring user file")
				if err := os.Remove(filepath.Join(f.root, "neighbor.txt")); err != nil {
					t.Fatal(err)
				}
			}
			// remove-program moved this test process into the shared root.
			// NSIS starts unregister-uninstall in a new helper from $PLUGINSDIR.
			if err := os.Chdir(helperDir); err != nil {
				t.Fatal(err)
			}
			stage := f.uninstallStage(t)
			if err := unregisterUninstall(commandOptions{InstallDir: app, StageDir: stage}); err != nil {
				t.Fatal(err)
			}
			if err := verifyUninstalled(); err != nil {
				t.Fatal(err)
			}
			requireRecoveryPathAbsent(t, cachedPackage)
			requireRecoveryPathAbsent(t, filepath.Join(f.updater, "native-v2"))
			requireRecoveryPathAbsent(t, filepath.Join(f.updater, ".install-tmp"))
			requireRecoveryPathAbsent(t, app)
			if tc.purge {
				requireRecoveryPathAbsent(t, f.updater)
			} else {
				f.requirePreservedData(t)
				requireRecoveryFile(t, unknown, "unrelated user file")
			}
		})
	}
}
