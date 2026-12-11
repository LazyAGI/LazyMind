//go:build windows && lazymind_manual_installer_repair

package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/teststorage"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func TestStorageManualRepairRetainsNestedDataDuringUpgradeAndRollback(t *testing.T) {
	t.Run("partial publication", func(t *testing.T) {
		exerciseManualRepairLegacy(t, "partial publication")
	})
	t.Run("unattributed destination", func(t *testing.T) {
		exerciseManualRepairLegacy(t, "unattributed destination")
	})
}

func TestStorageManualRepairLegacyUninstallPreservesUnattributedFiles(t *testing.T) {
	for _, choice := range []string{"keep data", "purge data"} {
		t.Run(choice, func(t *testing.T) {
			exerciseManualRepairLegacy(t, choice)
		})
	}
}

func exerciseManualRepairLegacy(t *testing.T, scenario string) {
	t.Helper()
	collision := scenario == "unattributed destination"
	registration := teststorage.New(t)
	layout := legacyRecoverySession(t)
	if err := os.RemoveAll(layout.Stage); err != nil {
		t.Fatal(err)
	}
	sid := teststorage.SID(t)
	retained := filepath.Join(layout.App, "Data")
	for _, path := range []string{layout.App, layout.Data, retained} {
		if _, err := createDirectoryWithPrivateACL(path, sid); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.RemoveAll(path); err != nil {
				t.Errorf("remove disposable fixture %q: %v", path, err)
			}
		})
	}
	if err := writeFreshMarker(filepath.Join(retained, teststorage.OwnerMarker), sid, sid+"\n"); err != nil {
		t.Fatal(err)
	}
	app := filepath.Join(layout.App, "LazyMind.exe")
	legacyDataFile := filepath.Join(layout.Data, "legacy.txt")
	retainedDataFile := filepath.Join(retained, "retained.txt")
	const previousExecutable = "original program"
	const replacementExecutable = "verified replacement program"
	const secondFile = "resources/late.dat"
	const secondContents = "verified resource to publish second"
	writeStorageFile(t, app, previousExecutable)
	notes := filepath.Join(layout.App, "resources", "personal.txt")
	if err := os.Mkdir(filepath.Dir(notes), 0o700); err != nil {
		t.Fatal(err)
	}
	writeStorageFile(t, notes, "unrelated personal file")
	const oldResource = "resources/old-program.dat"
	writeStorageFile(t, filepath.Join(layout.App, filepath.FromSlash(oldResource)), "old resource")
	receipt := filepath.Join(layout.App, ".lazymind-installed-payload.json")
	receiptHash := writeRepairPayloadManifest(t, receipt, []payloadFile{
		repairPayloadFile("LazyMind.exe", previousExecutable),
		repairPayloadFile(freshUninstaller, recoveryUninstaller),
		repairPayloadFile(oldResource, "old resource"),
	})
	writeStorageFile(t, filepath.Join(layout.App, freshUninstaller), recoveryUninstaller)
	if collision {
		writeStorageFile(t, filepath.Join(layout.App, filepath.FromSlash(secondFile)), "unattributed original")
	}
	writeStorageFile(t, legacyDataFile, "active legacy data")
	writeStorageFile(t, retainedDataFile, "retained test data")
	registration.SetString(teststorage.InstallKey, "InstallLocation", layout.App)
	registration.SetString(teststorage.InstallKey, "ProtectedProgramManifestSHA256", receiptHash)
	registration.SetString(teststorage.DataKey, "DataRoot", retained)
	uninstall := recoveryUninstallCommand(layout.App)
	registration.SetString(teststorage.UninstallKey, "UninstallString", uninstall)
	registration.SetString(teststorage.UninstallKey, "QuietUninstallString", uninstall+" /S")
	registration.SetString(teststorage.UninstallKey, "DisplayVersion", "0.5.1")

	requireOriginal := func() {
		t.Helper()
		requireRecoveryFile(t, app, previousExecutable)
		requireRecoveryFile(t, filepath.Join(layout.App, filepath.FromSlash(oldResource)), "old resource")
		requireRecoveryFile(t, notes, "unrelated personal file")
		receiptBytes, err := os.ReadFile(receipt)
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(receiptBytes)) != receiptHash {
			t.Fatalf("the original program receipt was not restored: %v", err)
		}
		requireRecoveryFile(t, filepath.Join(layout.App, freshUninstaller), recoveryUninstaller)
		requireRecoveryFile(t, legacyDataFile, "active legacy data")
		requireRecoveryFile(t, retainedDataFile, "retained test data")
		requireRecoveryRegistryValue(t, teststorage.InstallKey, "InstallLocation", layout.App)
		requireRecoveryRegistryValue(t, teststorage.InstallKey, "ProtectedProgramManifestSHA256", receiptHash)
		requireRecoveryRegistryValue(t, teststorage.DataKey, "DataRoot", retained)
		requireRecoveryRegistryValue(t, teststorage.UninstallKey, "DisplayVersion", "0.5.1")
		requireRecoveryRegistryValue(t, teststorage.UninstallKey, "UninstallString", uninstall)
		requireRecoveryRegistryValue(t, teststorage.UninstallKey, "QuietUninstallString", uninstall+" /S")
	}
	if scenario == "keep data" || scenario == "purge data" {
		purge := scenario == "purge data"
		completeManualRepairLegacyUninstall(t, layout, purge)
		requireRecoveryPathAbsent(t, app)
		requireRecoveryPathAbsent(t, filepath.Join(layout.App, freshUninstaller))
		requireRecoveryPathAbsent(t, filepath.Join(layout.App, filepath.FromSlash(oldResource)))
		requireRecoveryPathAbsent(t, receipt)
		requireRecoveryRegistryValue(t, teststorage.InstallKey, "InstallLocation", "")
		requireRecoveryRegistryValue(t, teststorage.UninstallKey, "UninstallString", "")
		requireRecoveryRegistryValue(t, teststorage.UninstallKey, "QuietUninstallString", "")
		requireRecoveryFile(t, notes, "unrelated personal file")
		requireRecoveryFile(t, retainedDataFile, "retained test data")
		requireRecoveryRegistryValue(t, teststorage.DataKey, "DataRoot", retained)
		if purge {
			requireRecoveryPathAbsent(t, layout.Data)
		} else {
			requireRecoveryFile(t, legacyDataFile, "active legacy data")
		}
		return
	}

	temp := t.TempDir()
	manifest := filepath.Join(temp, "payload.json")
	writeRepairPayloadManifest(t, manifest, []payloadFile{
		repairPayloadFile("LazyMind.exe", replacementExecutable),
		repairPayloadFile(secondFile, secondContents),
	})
	uninstaller := filepath.Join(temp, "uninstaller.exe")
	writeStorageFile(t, uninstaller, recoveryUninstaller)
	opts := commandOptions{
		InstallDir: layout.App, TempDir: temp, Output: filepath.Join(temp, "layout.ini"),
		MinimumFreeSpaceMB: 1, MaximumRelativeLength: 16,
		Manifest: manifest, Uninstaller: uninstaller,
	}
	if err := prepareInstallation(opts); err != nil {
		t.Fatalf("prepare an in-place upgrade with retained test data: %v", err)
	}
	prepared := readRepairLayout(t, opts.Output)
	if !samePath(prepared["app"], layout.App) || !samePath(prepared["data"], layout.Data) {
		t.Fatalf("expected the existing legacy layout in the NSIS result: %v", prepared)
	}
	opts.StageDir = prepared["stage"]
	if !filepath.IsAbs(opts.StageDir) || !samePath(filepath.Dir(opts.StageDir), filepath.Dir(layout.Stage)) {
		t.Fatalf("installer staged outside the disposable fixture: %q", opts.StageDir)
	}
	opts.Upgrade = true
	stop := func(data, app string) ([]runningProcess, error) {
		if !samePath(data, layout.Data) || !samePath(app, layout.App) {
			t.Fatalf("upgrade tried to stop a different installation: app=%q data=%q", app, data)
		}
		return nil, nil
	}
	stageErr := runInstallerRemoval(opts, stop, nil)
	if collision {
		conflict := filepath.Join(layout.App, filepath.FromSlash(secondFile))
		if stageErr == nil || !strings.Contains(strings.ToLower(stageErr.Error()), strings.ToLower(conflict)) {
			t.Fatalf("expected preflight to identify the conflicting path %s: %v", conflict, stageErr)
		}
		requireRecoveryFile(t, conflict, "unattributed original")
		requireOriginal()
	} else if stageErr != nil {
		t.Fatalf("stage only the previous program: %v", stageErr)
	}
	if !collision {
		requireRecoveryPathAbsent(t, app)
		requireRecoveryPathAbsent(t, filepath.Join(layout.App, filepath.FromSlash(oldResource)))
	}
	requireRecoveryFile(t, notes, "unrelated personal file")
	requireRecoveryFile(t, legacyDataFile, "active legacy data")
	requireRecoveryFile(t, retainedDataFile, "retained test data")

	if !collision {
		// The NSIS upgrade uninstaller unregisters the old program after moving it.
		for _, key := range []string{teststorage.InstallKey, teststorage.UninstallKey} {
			if err := registry.DeleteKey(registry.CURRENT_USER, key); err != nil {
				t.Fatalf("remove the old program registration at %q: %v", key, err)
			}
		}
		requireRecoveryRegistryValue(t, teststorage.InstallKey, "InstallLocation", "")
		requireRecoveryRegistryValue(t, teststorage.UninstallKey, "DisplayVersion", "")

		if err := markInstallation(opts); err != nil {
			t.Fatalf("prepare payload staging: %v", err)
		}
		opts.PayloadDir = filepath.Join(opts.StageDir, "7z-out")
		firstSource := filepath.Join(opts.PayloadDir, "LazyMind.exe")
		secondSource := filepath.Join(opts.PayloadDir, filepath.FromSlash(secondFile))
		if err := os.MkdirAll(filepath.Dir(secondSource), 0o700); err != nil {
			t.Fatal(err)
		}
		writeStorageFile(t, firstSource, replacementExecutable)
		writeStorageFile(t, secondSource, secondContents)
		if err := verifyPayload(opts); err != nil {
			t.Fatalf("verify the staged replacement: %v", err)
		}
		firstID, isDir, err := uninstallObjectIdentity(firstSource)
		if err != nil || isDir {
			t.Fatalf("read the verified first source identity: %v", err)
		}
		handle, err := windows.CreateFile(windows.StringToUTF16Ptr(secondSource), windows.GENERIC_READ,
			windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
		if err != nil {
			t.Fatalf("block moving the second staged file: %v", err)
		}
		publishErr := publishInstallPayload(opts)
		if err := windows.CloseHandle(handle); err != nil {
			t.Fatalf("release the staged file: %v", err)
		}
		if !errors.Is(publishErr, windows.ERROR_SHARING_VIOLATION) {
			t.Fatalf("publication must fail on the locked staged source: %v", publishErr)
		}
		requireRecoveryFile(t, app, replacementExecutable)
		targetID, isDir, err := uninstallObjectIdentity(app)
		if err != nil || isDir || targetID != firstID {
			t.Fatalf("the verified first file must be the object published to App: %v", err)
		}
		requireRecoveryPathAbsent(t, firstSource)
		requireRecoveryPathAbsent(t, filepath.Join(layout.App, filepath.FromSlash(secondFile)))
	}
	opts.Command = "rollback-install"
	if err := runInstallerRollback(opts); err != nil {
		t.Fatalf("roll back the incomplete program replacement: %v", err)
	}
	requireOriginal()
	if collision {
		requireRecoveryFile(t, filepath.Join(layout.App, filepath.FromSlash(secondFile)), "unattributed original")
	}
}

func completeManualRepairLegacyUninstall(t *testing.T, layout installLayout, purge bool) {
	t.Helper()
	base, err := desktopupdate.RecoveryBase()
	if err != nil {
		t.Fatal(err)
	}
	updater := installerTempName(base, "LazyMindUpdater-test-", "")
	if _, err := createDirectoryWithPrivateACL(updater, teststorage.SID(t)); err != nil {
		t.Fatal(err)
	}
	namespace := desktopupdate.StateNamespace
	desktopupdate.StateNamespace = filepath.Base(updater)
	t.Cleanup(func() {
		desktopupdate.StateNamespace = namespace
		if err := os.RemoveAll(updater); err != nil {
			t.Errorf("remove the isolated updater fixture: %v", err)
		}
	})
	if resolved, err := desktopupdate.UpdaterRoot(); err != nil || !samePath(resolved, updater) {
		t.Fatalf("updater fixture not isolated: %q, %v", resolved, err)
	}
	opts := commandOptions{
		InstallDir: layout.App, Output: filepath.Join(t.TempDir(), "layout.ini"), Purge: purge,
	}
	if err := runInstallerRemoval(opts, func(data, app string) ([]runningProcess, error) {
		if !samePath(data, layout.Data) || !samePath(app, layout.App) {
			t.Fatalf("uninstall tried to stop a different installation: app=%q data=%q", app, data)
		}
		return nil, nil
	}, nil); err != nil {
		t.Fatalf("uninstall the registered legacy program: %v", err)
	}
	opts.StageDir = readRepairLayout(t, opts.Output)["stage"]
	if !filepath.IsAbs(opts.StageDir) || !samePath(filepath.Dir(opts.StageDir), filepath.Dir(layout.Stage)) {
		t.Fatalf("uninstall staged outside the disposable fixture: %q", opts.StageDir)
	}
	if err := unregisterUninstall(opts); err != nil {
		t.Fatalf("remove the program registration: %v", err)
	}
	if err := verifyUninstalled(); err != nil {
		t.Fatalf("finish the legacy uninstall: %v", err)
	}
}

func repairPayloadFile(name, content string) payloadFile {
	return payloadFile{Path: name, Size: int64(len(content)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(content)))}
}

func writeRepairPayloadManifest(t *testing.T, name string, files []payloadFile) string {
	t.Helper()
	content, err := json.Marshal(payloadManifest{Version: 1, Files: files})
	if err != nil {
		t.Fatalf("encode installer payload manifest: %v", err)
	}
	writeStorageFile(t, name, string(content))
	return fmt.Sprintf("%x", sha256.Sum256(content))
}

func readRepairLayout(t *testing.T, path string) map[string]string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil || len(content) < 2 || len(content)%2 != 0 || binary.LittleEndian.Uint16(content) != 0xfeff {
		t.Fatalf("read UTF-16 installation result: %v", err)
	}
	units := make([]uint16, (len(content)-2)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(content[2+i*2:])
	}
	result := make(map[string]string)
	for _, line := range strings.Split(windows.UTF16ToString(units), "\r\n") {
		if name, value, ok := strings.Cut(line, "="); ok {
			result[name] = value
		}
	}
	return result
}

func TestStorageManualRepairFullUninstallRemovesOnlyAnEmptyStorageRoot(t *testing.T) {
	for _, scenario := range []string{"empty root", "root with other data"} {
		t.Run(scenario, func(t *testing.T) {
			f := newUninstallRecoveryFixture(t)
			f.output = filepath.Join(t.TempDir(), "layout.ini")
			neighbor := filepath.Join(f.root, "neighbor.txt")
			if scenario == "empty root" {
				if err := os.Remove(neighbor); err != nil {
					t.Fatal(err)
				}
			}
			parent := filepath.Dir(f.root)
			outside := filepath.Join(parent, "outside.txt")
			writeStorageFile(t, outside, "outside the installation")
			unrelatedRoot := filepath.Join(parent, "Another LazyMind")
			if err := os.Mkdir(unrelatedRoot, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := f.remove(t, true, nil); err != nil {
				t.Fatalf("remove program and data: %v", err)
			}
			stage := f.uninstallStage(t)
			if err := unregisterUninstall(commandOptions{InstallDir: f.app, StageDir: stage}); err != nil {
				t.Fatalf("remove the program registration: %v", err)
			}
			if err := verifyUninstalled(); err != nil {
				t.Fatalf("finish the confirmed full uninstall: %v", err)
			}
			requireRecoveryPathAbsent(t, f.app)
			requireRecoveryPathAbsent(t, f.data)
			requireRecoveryRegistryValue(t, teststorage.DataKey, "DataRoot", "")
			requireRecoveryFile(t, outside, "outside the installation")
			if dir, err := os.Stat(unrelatedRoot); err != nil || !dir.IsDir() {
				t.Fatalf("uninstall touched an unrelated empty directory: %s, %v", unrelatedRoot, err)
			}
			if scenario == "empty root" {
				requireRecoveryPathAbsent(t, f.root)
			} else {
				requireRecoveryFile(t, neighbor, "neighboring user file")
			}
		})
	}
}
