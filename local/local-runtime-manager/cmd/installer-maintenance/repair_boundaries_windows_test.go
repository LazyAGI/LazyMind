//go:build windows && lazymind_manual_installer_repair

package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"unsafe"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/teststorage"
	"golang.org/x/sys/windows"
)

func TestStorageManualRepairUnknownCacheContentPreservesLegacyData(t *testing.T) {
	root := t.TempDir()
	cache := filepath.Join(root, "Cache")
	numba := filepath.Join(cache, "xdg", "numba", "kernels_7dc7c89561f64a55b11b593608755ced14c2d7e2")
	logs := filepath.Join(root, "Logs")
	for _, dir := range []string{numba, filepath.Join(cache, "xdg", "personal"), filepath.Join(logs, "desktop"), filepath.Join(logs, "personal")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	writeStorageFile(t, filepath.Join(numba, "kernel.compute-12.py311.nbi"), "rebuildable index")
	writeStorageFile(t, filepath.Join(numba, "kernel.compute-12.py311.1.nbc"), "rebuildable compiled code")
	writeStorageFile(t, filepath.Join(logs, "core.log"), "rebuildable service log")
	writeStorageFile(t, filepath.Join(logs, "desktop", "desktop-startup.log"), "rebuildable desktop log")
	writeStorageFile(t, filepath.Join(logs, "desktop", "installer-nsis.log"), "rebuildable installer log")
	if meaningful, err := meaningfulLegacyData(root); err != nil || meaningful {
		t.Fatalf("known cache alone must allow setup to choose a location: %v, %v", meaningful, err)
	}
	for _, unknown := range []string{
		filepath.Join(numba, "archive.sqlite"),
		filepath.Join(numba, "archive.nbi"),
		filepath.Join(cache, "xdg", "personal", "archive.body"),
		filepath.Join(logs, "personal", "core.log"),
		filepath.Join(logs, "desktop", "personal.log"),
	} {
		writeStorageFile(t, unknown, "retained witness")
		if meaningful, err := meaningfulLegacyData(root); err != nil || !meaningful {
			t.Fatalf("unrecognized file %q must retain the legacy location: %v, %v", unknown, meaningful, err)
		}
		requireRecoveryFile(t, unknown, "retained witness")
		if err := os.Remove(unknown); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStorageManualRepairProgramInventoryExcludesOtherRootFiles(t *testing.T) {
	app := t.TempDir()
	for _, leaf := range []string{"resources", "Data"} {
		if err := os.Mkdir(filepath.Join(app, leaf), 0o700); err != nil {
			t.Fatal(err)
		}
		writeStorageFile(t, filepath.Join(app, leaf, "witness.txt"), leaf)
	}
	writeStorageFile(t, filepath.Join(app, "notes.txt"), "not part of the installation")
	writeStorageFile(t, filepath.Join(app, "LazyMind.exe"), "belongs to the installation")
	writeStorageFile(t, filepath.Join(app, "resources", "program.dat"), "installed resource")
	program, err := ownedLegacyProgramFiles(app, []payloadFile{
		repairPayloadFile("LazyMind.exe", "belongs to the installation"),
		repairPayloadFile("resources/program.dat", "installed resource"),
		repairPayloadFile("resources/witness.txt", "different package contents"),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"LazyMind.exe", filepath.Join("resources", "program.dat")}
	var actual []string
	for _, entry := range program {
		actual = append(actual, entry.Name)
	}
	if !slices.Equal(actual, want) {
		t.Fatalf("only installed program entries should be selected: got %v, want %v", actual, want)
	}
}

func TestStorageManualRepairRejectsJunctionBeforeScanningLegacyData(t *testing.T) {
	root := filepath.Join(t.TempDir(), "LazyMind")
	target := t.TempDir()
	logs := filepath.Join(target, "Logs", "desktop")
	if err := os.MkdirAll(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(logs, "installer-nsis.log")
	writeStorageFile(t, log, "installer log")
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe"), "/c", "mklink", "/J", root, target)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create fixture junction: %v: %s", err, output)
	}
	t.Cleanup(func() { _ = os.Remove(root) })
	if _, err := meaningfulLegacyData(root); err == nil {
		t.Fatal("a junction should never allow setup to select a new data root")
	}
	requireRecoveryFile(t, log, "installer log")
}

func TestStorageManualRepairRechecksContentsOnBackupHandle(t *testing.T) {
	app := t.TempDir()
	source := filepath.Join(app, "program.txt")
	writeStorageFile(t, source, "original")
	owned, err := ownedLegacyProgramFiles(app, []payloadFile{repairPayloadFile("program.txt", "original")})
	if err != nil || len(owned) != 1 {
		t.Fatalf("verify the original program file: %v", err)
	}
	writeStorageFile(t, source, "changed!")
	id, _, err := uninstallObjectIdentity(source)
	if err != nil || id != owned[0].ID {
		t.Fatalf("fixture did not change the same NTFS object: %v", err)
	}
	backup := t.TempDir()
	backupID, err := directoryIdentity(backup)
	if err != nil {
		t.Fatal(err)
	}
	if err := moveLegacyProgramToBackup(app, backup, backupID, owned, false); !errors.Is(err, errPayloadIdentity) {
		t.Fatalf("backup accepted changed file contents: %v", err)
	}
	requireRecoveryFile(t, source, "changed!")
}

func TestStorageManualRepairKeptLayoutPrefersThePreviousActiveData(t *testing.T) {
	registration := teststorage.New(t)
	legacy := t.TempDir()
	retained := t.TempDir()
	registration.SetString(teststorage.DataKey, "DataRoot", retained)
	session := installSession{Data: legacy, RetainedData: retained, Owner: teststorage.SID(t), Removal: &uninstallState{}}
	if err := rememberKeptLegacyData(session); err != nil {
		t.Fatal(err)
	}
	if kept, err := keptLegacyDataApplies(legacy, retained); err != nil || !kept {
		t.Fatalf("reinstall lost the preserved legacy layout: %v, %v", kept, err)
	}
	if kept, err := keptLegacyDataApplies(t.TempDir(), retained); err != nil || kept {
		t.Fatalf("a different legacy directory used the keep receipt: %v, %v", kept, err)
	}
	registration.SetString(teststorage.InstallKey, "InstallLocation", filepath.Join(filepath.Dir(retained), "App"))
	if kept, err := keptLegacyDataApplies(legacy, retained); err != nil || kept {
		t.Fatalf("an active modern installation used the keep receipt: %v, %v", kept, err)
	}
}

func TestStorageManualRepairUnknownPythonFileBlocksReplacement(t *testing.T) {
	app := t.TempDir()
	rel := "resources/runtime/deps/python/venv/installed.txt"
	destination := filepath.Join(app, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		t.Fatal(err)
	}
	writeStorageFile(t, destination, "packaged Python file")
	owned, err := ownedLegacyProgramFiles(app, []payloadFile{repairPayloadFile(rel, "packaged Python file")})
	if err != nil || len(owned) != 1 {
		t.Fatalf("verify the packaged Python file: %v", err)
	}
	payload := []payloadFile{{Path: legacyPythonArchive}}
	if _, err := legacyPythonDirectories(app, payload, owned); err != nil {
		t.Fatalf("known expanded Python files must allow replacement: %v", err)
	}
	unknown := filepath.Join(filepath.Dir(destination), "personal.txt")
	writeStorageFile(t, unknown, "unrelated file")
	if _, err := legacyPythonDirectories(app, payload, owned); err == nil {
		t.Fatal("setup would allow warmup to replace a directory containing an unrelated file")
	}
	requireRecoveryFile(t, unknown, "unrelated file")
}

func TestStorageManualRepairUsesRefreshedInventoryForNextRemoval(t *testing.T) {
	app := t.TempDir()
	resources := filepath.Join(app, "resources")
	if err := os.Mkdir(resources, 0o700); err != nil {
		t.Fatal(err)
	}
	writeStorageFile(t, filepath.Join(app, "LazyMind.exe"), "unpublished launcher")
	writeStorageFile(t, filepath.Join(resources, "app.asar"), "unpublished delta target")
	writeStorageFile(t, filepath.Join(app, freshUninstaller), "uninstaller retained by delta")
	writeStorageFile(t, filepath.Join(resources, "personal.txt"), "unrelated file")
	receipt := filepath.Join(app, legacyProgramManifest)
	files := []payloadFile{
		repairPayloadFile("LazyMind.exe", "unpublished launcher"),
		repairPayloadFile("resources/app.asar", "previous signed build"),
		repairPayloadFile(freshUninstaller, "uninstaller retained by delta"),
	}
	digest := writeRepairPayloadManifest(t, receipt, files)
	if _, err := legacyProgramInventory(app, digest); err == nil {
		t.Fatal("a stale inventory was accepted for an unpublished delta target")
	}
	files[1] = repairPayloadFile("resources/app.asar", "unpublished delta target")
	digest = writeRepairPayloadManifest(t, receipt, files)
	inventory, err := legacyProgramInventory(app, digest)
	if err != nil {
		t.Fatalf("the common upgrade and uninstall reader rejected the refreshed inventory: %v", err)
	}
	program, err := ownedLegacyProgramFiles(app, inventory)
	if err != nil || len(program) != len(files)+1 {
		t.Fatalf("unexpected program ownership after delta: %v, %v", program, err)
	}
	for _, file := range program {
		if filepath.Base(file.Name) == "personal.txt" {
			t.Fatal("the unrelated file entered the removal inventory")
		}
	}
}

func TestStorageManualRepairNarrowsOnlyTheOriginalUsersDirectDeny(t *testing.T) {
	user, err := windows.StringToSid(teststorage.SID(t))
	if err != nil {
		t.Fatal(err)
	}
	administrators, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}
	deny := func(account *windows.SID, nameType windows.TRUSTEE_TYPE) windows.EXPLICIT_ACCESS {
		return windows.EXPLICIT_ACCESS{
			AccessPermissions: windows.FILE_READ_DATA | windows.FILE_WRITE_DATA,
			AccessMode:        windows.DENY_ACCESS,
			Trustee: windows.TRUSTEE{
				TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeType: nameType,
				TrusteeValue: windows.TrusteeValueFromSID(account),
			},
		}
	}
	dacl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{
		deny(user, windows.TRUSTEE_IS_USER), deny(administrators, windows.TRUSTEE_IS_GROUP),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := clearDirectWriteDenials(dacl, user, windows.FILE_GENERIC_WRITE); err != nil {
		t.Fatal(err)
	}
	want := map[string]windows.ACCESS_MASK{
		user.String(): windows.FILE_READ_DATA, administrators.String(): windows.FILE_READ_DATA | windows.FILE_WRITE_DATA,
	}
	for i := uint32(0); i < uint32(dacl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil {
			t.Fatal(err)
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()
		if expected, ok := want[sid]; !ok || ace.Mask != expected || ace.Header.AceType != windows.ACCESS_DENIED_ACE_TYPE {
			t.Fatalf("unexpected deny ACE after repairing %s: %x", sid, ace.Mask)
		}
		delete(want, sid)
	}
	if len(want) != 0 {
		t.Fatalf("original deny rules disappeared: %v", want)
	}
}
