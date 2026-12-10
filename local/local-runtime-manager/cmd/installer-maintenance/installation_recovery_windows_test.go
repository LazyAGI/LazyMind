package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/teststorage"
	"golang.org/x/sys/windows/registry"
)

const (
	recoveryExecutable  = "verified packaged application"
	recoveryUninstaller = "verified embedded uninstaller"
)

func TestStorageFreshInstallPublishesVerifiedPayload(t *testing.T) {
	teststorage.New(t)
	sid := teststorage.SID(t)
	base := t.TempDir()
	t.Chdir(".") // Rollback moves the process out of App and into the temporary storage root.
	t.Setenv("LOCALAPPDATA", filepath.Join(base, "Local"))
	root := filepath.Join(base, "storage")
	app, data := filepath.Join(root, "App"), filepath.Join(root, "Data")
	manifest := filepath.Join(base, "payload.json")
	payload := fmt.Sprintf(`{"version":1,"files":[{"path":"LazyMind.exe","size":%d,"sha256":"%x"}]}`,
		len(recoveryExecutable), sha256.Sum256([]byte(recoveryExecutable)))
	writeStorageFile(t, manifest, payload)
	uninstaller := filepath.Join(base, "uninstaller.exe")
	writeStorageFile(t, uninstaller, recoveryUninstaller)
	opts := commandOptions{
		InstallDir: app, TempDir: base, MinimumFreeSpaceMB: 1, MaximumRelativeLength: 16,
		Output: filepath.Join(base, "layout.ini"), Manifest: manifest, Uninstaller: uninstaller,
		InstallerPID: uint32(os.Getpid()), InstallVersion: "1.0.0", ShortcutName: "LazyMind",
		ShippedAppBytes: uint64(len(recoveryExecutable)), ExpandedPythonBytes: 1,
	}
	if err := prepareInstallation(opts); err != nil {
		t.Fatalf("prepare fresh storage: %v", err)
	}
	pending, err := pendingFreshSession()
	if err != nil || pending.Stage == "" {
		t.Fatalf("missing fresh install session: %v", err)
	}
	if err := markInstallation(commandOptions{InstallDir: app, StageDir: pending.Stage}); err != nil {
		t.Fatalf("prepare payload staging: %v", err)
	}
	for _, name := range []string{
		pending.Stage,
		filepath.Join(pending.Stage, "session.json"),
		filepath.Join(pending.Stage, "7z-out"),
		filepath.Join(app, teststorage.AppMarker),
		filepath.Join(data, teststorage.OwnerMarker),
	} {
		if err := privateOwner(name, sid); err != nil {
			t.Errorf("installer-created object must belong to the current user: %v", err)
		}
	}
	source := filepath.Join(pending.Stage, "7z-out", "LazyMind.exe")
	writeStorageFile(t, source, recoveryExecutable)
	opts.StageDir = pending.Stage
	if err := publishInstallPayload(opts); err != nil {
		t.Fatalf("publish extracted files to App: %v", err)
	}
	requireRecoveryPathAbsent(t, source)
	requireRecoveryFile(t, filepath.Join(app, "LazyMind.exe"), recoveryExecutable)
	requireRecoveryFile(t, filepath.Join(app, freshUninstaller), recoveryUninstaller)
	if err := runInstallerRollback(opts); err != nil {
		t.Fatalf("roll back before the installer registers App: %v", err)
	}
	requireRecoveryPathAbsent(t, app)
}

func TestStorageLegacyInstallCreatesOwnedApp(t *testing.T) {
	t.Run("reinstall preflight", func(t *testing.T) {
		teststorage.New(t)
		local := t.TempDir()
		app := filepath.Join(local, "Programs", "LazyMind")
		opts := commandOptions{InstallDir: app, TempDir: local, MinimumFreeSpaceMB: 1, MaximumRelativeLength: 16}
		if err := installerPreflight(opts); err != nil {
			t.Fatalf("preflight for a missing App: %v", err)
		}
		if err := privateOwner(app, teststorage.SID(t)); err != nil {
			t.Fatalf("App created during preflight: %v", err)
		}
	})
	t.Run("after the old App is moved", func(t *testing.T) {
		teststorage.New(t)
		layout := legacyRecoverySession(t)
		if err := markInstallation(commandOptions{InstallDir: layout.App, StageDir: layout.Stage}); err != nil {
			t.Fatalf("prepare replacement App: %v", err)
		}
		if err := privateOwner(layout.App, teststorage.SID(t)); err != nil {
			t.Fatalf("App created before extracting the replacement: %v", err)
		}
	})
}

func TestStorageFreshInstallRecoveryPreservesExistingDirectories(t *testing.T) {
	_, layout := freshRecoverySession(t, true)
	writeStorageFile(t, filepath.Join(layout.Stage, "unfinished-package.7z"), "partial package")

	if err := rollbackRecoverySession(t, layout); err != nil {
		t.Fatalf("roll back interrupted extraction: %v", err)
	}
	requireRecoveryPathAbsent(t, layout.Stage)
	for _, dir := range []string{layout.App, layout.Data} {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 0 {
			t.Errorf("existing directory %s should still be empty: %v, %v", dir, entries, err)
		}
	}
	requireRecoveryRegistryValue(t, teststorage.DataKey, "DataRoot", "")
	requireRecoveryFile(t, filepath.Join(layout.Storage, "personal.txt"), "existing user file")
}

func TestStorageFreshInstallRecoveryClearsPartialRegistration(t *testing.T) {
	r, layout := freshRecoverySession(t, false)
	verifiedRecoveryPayload(t, layout)
	// NSIS emits the uninstaller before it begins writing these values.
	r.SetString(teststorage.InstallKey, "InstallLocation", layout.App)
	r.SetString(teststorage.InstallKey, "KeepShortcuts", "true")
	r.SetString(teststorage.InstallKey, "ShortcutName", "LazyMind")
	r.SetString(teststorage.UninstallKey, "DisplayName", "LazyMind")
	r.SetString(teststorage.UninstallKey, "UninstallString", recoveryUninstallCommand(layout.App))

	if err := rollbackRecoverySession(t, layout); err != nil {
		t.Fatalf("roll back partial program registration: %v", err)
	}
	requireRecoveryPathAbsent(t, layout.Stage)
	requireRecoveryPathAbsent(t, layout.App)
	requireRecoveryPathAbsent(t, layout.Data)
	requireRecoveryRegistryValue(t, teststorage.DataKey, "DataRoot", "")
	requireRecoveryRegistryValue(t, teststorage.InstallKey, "InstallLocation", "")
	requireRecoveryRegistryValue(t, teststorage.InstallKey, "KeepShortcuts", "")
	requireRecoveryRegistryValue(t, teststorage.InstallKey, "ShortcutName", "")
	requireRecoveryRegistryValue(t, teststorage.UninstallKey, "DisplayName", "")
	requireRecoveryRegistryValue(t, teststorage.UninstallKey, "UninstallString", "")
	requireRecoveryFile(t, filepath.Join(layout.Storage, "personal.txt"), "existing user file")
}

func TestStoragePublishedInstallRecoveryKeepsProgramAndData(t *testing.T) {
	r, layout := freshRecoverySession(t, false)
	verifiedRecoveryPayload(t, layout)
	command := recoveryUninstallCommand(layout.App)
	uninstaller := filepath.Join(layout.App, "Uninstall LazyMind.exe")
	r.SetString(teststorage.InstallKey, "InstallLocation", layout.App)
	r.SetString(teststorage.UninstallKey, "DisplayName", "LazyMind")
	r.SetString(teststorage.UninstallKey, "UninstallString", command)
	r.SetString(teststorage.UninstallKey, "QuietUninstallString", command+" /S")
	// Publication reached the registry before the session recorded it.
	r.SetString(teststorage.DataKey, "DataRoot", layout.Data)
	dataFile := filepath.Join(layout.Data, "user-data.txt")
	writeStorageFile(t, dataFile, "data written after publication")

	if err := rollbackRecoverySession(t, layout); err != nil {
		t.Fatalf("recover published installation: %v", err)
	}
	requireRecoveryPathAbsent(t, layout.Stage)
	requireRecoveryFile(t, filepath.Join(layout.App, "LazyMind.exe"), recoveryExecutable)
	requireRecoveryFile(t, uninstaller, recoveryUninstaller)
	requireRecoveryFile(t, dataFile, "data written after publication")
	requireRecoveryRegistryValue(t, teststorage.InstallKey, "InstallLocation", layout.App)
	requireRecoveryRegistryValue(t, teststorage.UninstallKey, "UninstallString", command)
	requireRecoveryRegistryValue(t, teststorage.UninstallKey, "QuietUninstallString", command+" /S")
	requireRecoveryRegistryValue(t, teststorage.DataKey, "DataRoot", layout.Data)
}

func TestStorageInstallRecoveryRejectsUnattributedChanges(t *testing.T) {
	t.Run("unexpected program file", func(t *testing.T) {
		_, layout := freshRecoverySession(t, false)
		verifiedRecoveryPayload(t, layout)
		unknown := filepath.Join(layout.App, "personal.txt")
		writeStorageFile(t, unknown, "file outside the installation payload")

		if err := rollbackRecoverySession(t, layout); err == nil {
			t.Fatal("rollback accepted a file whose ownership it could not prove")
		}
		requireRecoveryFile(t, unknown, "file outside the installation payload")
		if _, err := os.Stat(layout.Stage); err != nil {
			t.Errorf("recovery stage should remain available: %v", err)
		}
	})

	t.Run("program registration points elsewhere", func(t *testing.T) {
		r, layout := freshRecoverySession(t, false)
		other := t.TempDir()
		r.SetString(teststorage.InstallKey, "InstallLocation", other)
		witness := filepath.Join(other, "personal.txt")
		writeStorageFile(t, witness, "file from another directory")

		if err := rollbackRecoverySession(t, layout); err == nil {
			t.Fatal("rollback accepted a conflicting program registration")
		}
		requireRecoveryRegistryValue(t, teststorage.InstallKey, "InstallLocation", other)
		requireRecoveryFile(t, witness, "file from another directory")
		if _, err := os.Stat(layout.Stage); err != nil {
			t.Errorf("recovery stage should remain available: %v", err)
		}
	})
}

func TestStorageUpgradeRecoveryRestoresBackupAndRegistration(t *testing.T) {
	r, _, app, data := storageFixture(t)
	command := recoveryUninstallCommand(app)
	r.SetString(teststorage.UninstallKey, "UninstallString", command)
	r.SetString(teststorage.UninstallKey, "DisplayVersion", "1.0.0")
	writeStorageFile(t, filepath.Join(app, "LazyMind.exe"), "previous program")
	identity := filepath.Join(data, "credential-device.json")
	writeStorageFile(t, identity, "previous device identity")
	layout := recoverySession(t, installLayout{Mode: "installed", App: app, Data: data, Storage: filepath.Dir(app), Registered: true})
	if err := os.Rename(app, filepath.Join(layout.Stage, "old-app")); err != nil {
		t.Fatal(err)
	}
	if err := createPrivateDirectory(app, teststorage.SID(t)); err != nil {
		t.Fatal(err)
	}
	writeStorageFile(t, filepath.Join(app, "LazyMind.exe"), "incomplete upgrade")
	r.SetString(teststorage.UninstallKey, "DisplayVersion", "2.0.0")

	if err := rollbackRecoverySession(t, layout); err != nil {
		t.Fatalf("roll back upgrade: %v", err)
	}
	requireRecoveryPathAbsent(t, layout.Stage)
	requireRecoveryFile(t, filepath.Join(app, "LazyMind.exe"), "previous program")
	requireRecoveryFile(t, identity, "previous device identity")
	requireRecoveryRegistryValue(t, teststorage.DataKey, "DataRoot", data)
	requireRecoveryRegistryValue(t, teststorage.InstallKey, "InstallLocation", app)
	requireRecoveryRegistryValue(t, teststorage.UninstallKey, "UninstallString", command)
	requireRecoveryRegistryValue(t, teststorage.UninstallKey, "DisplayVersion", "1.0.0")
}

func freshRecoverySession(t *testing.T, existingDirectories bool) (*teststorage.Registry, installLayout) {
	t.Helper()
	r := teststorage.New(t)
	sid := teststorage.SID(t)
	root := filepath.Join(t.TempDir(), "storage")
	if err := createPrivateDirectory(root, sid); err != nil {
		t.Fatal(err)
	}
	layout := installLayout{Mode: "new", Storage: root, App: filepath.Join(root, "App"), Data: filepath.Join(root, "Data")}
	writeStorageFile(t, filepath.Join(root, "personal.txt"), "existing user file")
	createDirectories := func() {
		t.Helper()
		for _, dir := range []string{layout.App, layout.Data} {
			if err := createPrivateDirectory(dir, sid); err != nil {
				t.Fatal(err)
			}
		}
	}
	if existingDirectories {
		createDirectories()
	}
	// Record the session before writing any markers or registry values and
	// without consulting the real account's legacy application data.
	layout = recoverySession(t, layout)
	if !existingDirectories {
		createDirectories()
	}
	if err := writeAppFlag(layout.App, sid); err != nil {
		t.Fatal(err)
	}
	if err := writeFreshMarker(filepath.Join(layout.Data, teststorage.OwnerMarker), sid, sid+"\n"); err != nil {
		t.Fatal(err)
	}
	return r, layout
}

func legacyRecoverySession(t *testing.T) installLayout {
	t.Helper()
	// Legacy receipts are tied to the actual Known Folder. CI already opts
	// into a disposable account; the storage-only suite is also run on dev PCs.
	sid := teststorage.SID(t)
	if os.Getenv("LAZYMIND_TEST_DISPOSABLE_ACCOUNT_SID") != sid {
		t.Skip("legacy App creation requires the disposable Windows test account")
	}
	data, err := localAppDataRoot()
	if err != nil {
		t.Fatal(err)
	}
	programs := filepath.Join(filepath.Dir(data), "Programs")
	app := filepath.Join(programs, appDataLeaf)
	for _, path := range []string{app, data} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("expected no existing installation at %s: %v", path, err)
		}
	}
	removeEmpty := func(path string) {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			t.Errorf("remove empty legacy fixture directory %s: %v", path, err)
		}
	}
	if err := os.Mkdir(programs, 0o700); err == nil {
		t.Cleanup(func() { removeEmpty(programs) })
	} else if !os.IsExist(err) {
		t.Fatal(err)
	}
	stageParent := filepath.Join(programs, ".install-tmp")
	if err := noReparsePath(stageParent); err != nil {
		t.Fatal(err)
	}
	if _, err := createDirectoryWithPrivateACL(stageParent, sid); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(stageParent); err != nil {
			t.Errorf("remove legacy stage fixture: %v", err)
		}
	})
	t.Cleanup(func() { removeEmpty(app) })
	return recoverySession(t, installLayout{Mode: "legacy", Storage: app, App: app, Data: data})
}

func recoverySession(t *testing.T, layout installLayout) installLayout {
	t.Helper()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(cwd); err != nil {
			t.Errorf("restore working directory: %v", err)
		}
	})
	sid := teststorage.SID(t)
	stageParent := filepath.Join(filepath.Dir(layout.App), ".install-tmp")
	if err := createPrivateDirectory(stageParent, sid); err != nil {
		t.Fatal(err)
	}
	layout.Stage, err = createPrivateInstallStage(stageParent, sid)
	if err != nil {
		t.Fatal(err)
	}
	if err := createSession(layout); err != nil {
		t.Fatal(err)
	}
	return layout
}

func rollbackRecoverySession(t *testing.T, layout installLayout) error {
	t.Helper()
	opts, err := parseCommandOptions([]string{
		"rollback-install", "--install-dir", layout.App, "--stage-dir", layout.Stage,
	})
	if err != nil {
		t.Fatalf("parse rollback command: %v", err)
	}
	return runInstallerRollback(opts)
}

func verifiedRecoveryPayload(t *testing.T, layout installLayout) {
	t.Helper()
	// The installer knows the bytes of both the packaged executable and the
	// embedded uninstaller it writes before creating the registry entries.
	manifest := payloadManifest{Version: 1}
	for _, file := range []struct{ name, contents string }{
		{"LazyMind.exe", recoveryExecutable},
		{"Uninstall LazyMind.exe", recoveryUninstaller},
	} {
		writeStorageFile(t, filepath.Join(layout.App, file.name), file.contents)
		manifest.Files = append(manifest.Files, payloadFile{
			Path: file.name, Size: int64(len(file.contents)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(file.contents))),
		})
	}
	content, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(t.TempDir(), "payload.json")
	writeStorageFile(t, filename, string(content))
	// The product's verification call must supply the installed App and its
	// private session to persist verified evidence for recovery.
	opts, err := parseCommandOptions([]string{
		"verify-payload", "--payload-dir", layout.App, "--manifest", filename,
		"--install-dir", layout.App, "--stage-dir", layout.Stage,
	})
	if err != nil {
		t.Fatalf("parse payload verification command: %v", err)
	}
	if err := verifyPayload(opts); err != nil {
		t.Fatalf("verify installation payload fixture: %v", err)
	}
	// NSIS plugin files are unavailable when recovering an interrupted run.
	if err := os.Remove(filename); err != nil {
		t.Fatalf("remove transient verification input: %v", err)
	}
}

func recoveryUninstallCommand(app string) string {
	return "\"" + filepath.Join(app, "Uninstall LazyMind.exe") + "\" /currentuser"
}

func requireRecoveryPathAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("path %s should be absent: %v", path, err)
	}
}

func requireRecoveryFile(t *testing.T, path, want string) {
	t.Helper()
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Errorf("file %s = %q, %v; want %q", path, got, err, want)
	}
}

func requireRecoveryRegistryValue(t *testing.T, path, name, want string) {
	t.Helper()
	key, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if want == "" && errors.Is(err, registry.ErrNotExist) {
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	defer key.Close()
	got, kind, err := key.GetStringValue(name)
	if want == "" {
		if !errors.Is(err, registry.ErrNotExist) {
			t.Errorf("registry value %s\\%s should be absent: %q, %v", path, name, got, err)
		}
		return
	}
	if err != nil || got != want || kind != registry.SZ {
		t.Errorf("registry value %s\\%s = %q (kind %d), %v; want REG_SZ %q", path, name, got, kind, err, want)
	}
}
