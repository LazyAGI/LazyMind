//go:build windows && lazymind_manual_installer_repair

package main

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unsafe"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/teststorage"
	"golang.org/x/sys/windows"
)

func TestStorageManualUninstallLegacyDataOwner(t *testing.T) {
	sid := teststorage.SID(t)
	if os.Getenv("LAZYMIND_TEST_DISPOSABLE_ACCOUNT_SID") != sid {
		t.Skip("requires a disposable Windows test account")
	}
	process := windows.GetCurrentProcessToken()
	if !process.IsElevated() {
		t.Fatal("run the test elevated to create the Administrators-owned fixture")
	}
	limited, err := process.GetLinkedToken()
	if err != nil {
		t.Fatalf("get the non-elevated token: %v", err)
	}
	defer limited.Close()
	user, err := limited.GetTokenUser()
	if err != nil || limited.IsElevated() || user.User.Sid.String() != sid {
		t.Fatalf("expected the same account's non-elevated token: %v", err)
	}
	var impersonation windows.Token
	if err := windows.DuplicateTokenEx(limited, windows.TOKEN_IMPERSONATE|windows.TOKEN_QUERY, nil,
		windows.SecurityImpersonation, windows.TokenImpersonation, &impersonation); err != nil {
		t.Fatal(err)
	}
	defer impersonation.Close()
	administrators, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name               string
		purge              bool
		denyOwner          bool
		otherOwner         bool
		foreignRead        bool
		invalidEntry       bool
		unverifiedLauncher bool
		wantError          string
	}{
		{name: "keep data"},
		{name: "purge and retry without WRITE_OWNER", purge: true, denyOwner: true},
		{name: "third-party owner with a private DACL", purge: true, otherOwner: true, wantError: "path is not owned by the current user"},
		{name: "foreign access", purge: true, foreignRead: true, wantError: "another user has access to storage"},
		{name: "invalid registration", purge: true, invalidEntry: true, wantError: "invalid registered uninstall command"},
		{name: "unverified launcher", purge: true, unverifiedLauncher: true, wantError: "installed uninstaller is missing or was replaced"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := teststorage.New(t)
			data, err := localAppDataRoot()
			if err != nil {
				t.Fatal(err)
			}
			app := legacyProgramDirectory(data)
			programs := filepath.Dir(app)
			stageParent := filepath.Join(programs, ".install-tmp")
			for _, name := range []string{app, data, stageParent} {
				if err := noReparsePath(name); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Mkdir(programs, 0700); err == nil {
				t.Cleanup(func() {
					if err := os.Remove(programs); err != nil {
						t.Errorf("remove Programs created by the test: %v", err)
					}
				})
			} else if !os.IsExist(err) {
				t.Fatal(err)
			}
			if _, err := createDirectoryWithPrivateACL(app, sid); err != nil {
				t.Fatal(err)
			}
			cleanTestUninstallDirectory(t, app)
			if _, err := createDirectoryWithPrivateACL(stageParent, sid); err != nil {
				t.Fatal(err)
			}
			cleanTestUninstallDirectory(t, stageParent)
			dacl := "D:P"
			if tc.denyOwner {
				dacl += "(D;;WO;;;" + sid + ")"
			}
			dacl += "(A;OICI;FA;;;" + sid + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
			if tc.foreignRead {
				dacl += "(A;;GR;;;BU)"
			}
			sd, err := windows.SecurityDescriptorFromString("O:BA" + dacl)
			if err != nil {
				t.Fatal(err)
			}
			attributes := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
			if err := windows.CreateDirectory(windows.StringToUTF16Ptr(data), &attributes); err != nil {
				t.Fatalf("create Administrators-owned data: %v", err)
			}
			cleanTestUninstallDirectory(t, data)
			const witnessName, witnessContents = "legacy.txt", "existing data"
			witness := filepath.Join(data, witnessName)
			file, err := createPrivateStorageFile(witness, sid)
			if err != nil {
				t.Fatal(err)
			}
			_, writeErr := file.WriteString(witnessContents)
			if err := errors.Join(writeErr, file.Close()); err != nil {
				t.Fatal(err)
			}
			wantDataOwner := administrators
			if tc.otherOwner {
				wantDataOwner, err = windows.CreateWellKnownSid(windows.WinLocalSystemSid)
				if err != nil {
					t.Fatal(err)
				}
				setTestUninstallDataOwner(t, data, wantDataOwner)
			}
			dataOwner, dataACL := ownerRepairSecurity(t, data)
			fileOwner, fileACL := ownerRepairSecurity(t, witness)
			if dataOwner != wantDataOwner.String() {
				t.Fatalf("data owner = %s, want %s", dataOwner, wantDataOwner)
			}
			if fileOwner != sid {
				t.Fatalf("child file owner = %s, want %s", fileOwner, sid)
			}
			const executable = "verified program"
			writeStorageFile(t, filepath.Join(app, "LazyMind.exe"), executable)
			writeStorageFile(t, filepath.Join(app, freshUninstaller), recoveryUninstaller)
			digest := writeRepairPayloadManifest(t, filepath.Join(app, legacyProgramManifest), []payloadFile{
				repairPayloadFile("LazyMind.exe", executable),
				repairPayloadFile(freshUninstaller, recoveryUninstaller),
			})
			if tc.unverifiedLauncher {
				writeStorageFile(t, filepath.Join(app, freshUninstaller), "replacement not in the verified inventory")
			}
			registry.SetString(teststorage.InstallKey, "InstallLocation", app)
			registry.SetString(teststorage.InstallKey, legacyProgramDigestValue, digest)
			command := recoveryUninstallCommand(app)
			registry.SetString(teststorage.UninstallKey, "UninstallString", command)
			quiet := command + " /S"
			if tc.invalidEntry {
				quiet += " --unexpected"
			}
			registry.SetString(teststorage.UninstallKey, "QuietUninstallString", quiet)

			cwd, err := os.Getwd()
			if err != nil {
				t.Fatal(err)
			}
			isolateTestUninstallUpdater(t, sid)
			fixture := uninstallRecoveryFixture{app: app, data: data, output: filepath.Join(t.TempDir(), "layout.ini"), cwd: cwd}
			runAsUser := func(run func() error) error {
				runtime.LockOSThread()
				defer runtime.UnlockOSThread()
				if err := windows.SetThreadToken(nil, impersonation); err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := windows.RevertToSelf(); err != nil {
						t.Fatalf("restore the thread token: %v", err)
					}
				}()
				return run()
			}
			writeOwnerErr := runAsUser(func() error {
				handle, err := windows.CreateFile(windows.StringToUTF16Ptr(data), windows.WRITE_OWNER,
					windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
					windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
				if err != nil {
					return err
				}
				return windows.CloseHandle(handle)
			})
			if (tc.denyOwner && !errors.Is(writeOwnerErr, windows.ERROR_ACCESS_DENIED)) || (!tc.denyOwner && writeOwnerErr != nil) {
				t.Fatalf("fixture WRITE_OWNER check = %v, want denied = %t", writeOwnerErr, tc.denyOwner)
			}
			finish := func() {
				stage := readRepairLayout(t, fixture.output)["stage"]
				if !samePath(filepath.Dir(stage), stageParent) {
					t.Fatalf("unexpected uninstall stage %q", stage)
				}
				if err := runAsUser(func() error {
					if err := unregisterUninstall(commandOptions{InstallDir: app, StageDir: stage}); err != nil {
						return err
					}
					return verifyUninstalled()
				}); err != nil {
					t.Fatalf("finish legacy uninstall: %v", err)
				}
				requireRecoveryPathAbsent(t, stage)
			}
			if !tc.purge || tc.wantError != "" {
				err := runAsUser(func() error { return fixture.remove(t, tc.purge, rejectUnexpectedPurge(t)) })
				switch {
				case !tc.purge:
					if err != nil {
						t.Fatalf("remove program while keeping data: %v", err)
					}
					finish()
				case err == nil || !strings.Contains(err.Error(), tc.wantError):
					t.Fatalf("expected %q: %v", tc.wantError, err)
				}
				if owner, acl := ownerRepairSecurity(t, data); owner != dataOwner || acl != dataACL {
					t.Fatal("uninstall changed permissions on data that must be kept")
				}
				requireRecoveryFile(t, witness, witnessContents)
				if tc.purge {
					requireRecoveryFile(t, filepath.Join(app, "LazyMind.exe"), executable)
					requireRecoveryRegistryValue(t, teststorage.UninstallKey, "UninstallString", command)
					requireRecoveryPathAbsent(t, fixture.output)
				}
				return
			}

			purgeErr := runAsUser(func() error {
				return fixture.remove(t, true, func(quarantine string) error {
					if owner, acl := ownerRepairSecurity(t, quarantine); owner != dataOwner || acl != dataACL {
						t.Fatal("quarantine must retain the original owner and ACL")
					}
					file := filepath.Join(quarantine, witnessName)
					if owner, acl := ownerRepairSecurity(t, file); owner != fileOwner || acl != fileACL {
						t.Fatal("uninstall changed a child object's owner or ACL")
					}
					requireRecoveryFile(t, file, witnessContents)
					return errUninstallTestInterrupted
				})
			})
			if !errors.Is(purgeErr, errUninstallTestInterrupted) {
				t.Fatalf("uninstall must reach the verified quarantine: %v", purgeErr)
			}
			if err := runAsUser(func() error { return fixture.remove(t, true, nil) }); err != nil {
				t.Fatalf("retry must finish purging the quarantine: %v", err)
			}
			finish()
			requireRecoveryPathAbsent(t, data)
		})
	}
}

func TestStorageManualUninstallRejectsOtherProfile(t *testing.T) {
	sid := teststorage.SID(t)
	if os.Getenv("LAZYMIND_TEST_DISPOSABLE_ACCOUNT_SID") != sid {
		t.Skip("requires a disposable Windows test account")
	}
	registry := teststorage.New(t)
	isolateTestUninstallUpdater(t, sid)
	currentData, err := localAppDataRoot()
	if err != nil {
		t.Fatal(err)
	}
	otherData := filepath.Join(t.TempDir(), appDataLeaf)
	otherApp := legacyProgramDirectory(otherData)
	if err := os.MkdirAll(otherApp, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(otherData, 0700); err != nil {
		t.Fatal(err)
	}
	otherProgram := filepath.Join(otherApp, "LazyMind.exe")
	otherWitness := filepath.Join(otherData, "legacy.txt")
	writeStorageFile(t, otherProgram, "other program")
	writeStorageFile(t, otherWitness, "other data")
	registry.SetString(teststorage.InstallKey, "InstallLocation", legacyProgramDirectory(currentData))
	output := filepath.Join(t.TempDir(), "layout.ini")
	opts := commandOptions{InstallDir: otherApp, Output: output, Purge: true}
	err = runInstallerRemoval(opts, func(string, string) ([]runningProcess, error) {
		t.Fatal("uninstall tried to stop processes for another installation")
		return nil, nil
	}, rejectUnexpectedPurge(t))
	if err == nil || !strings.Contains(err.Error(), "untrusted legacy installation directory") {
		t.Fatalf("expected the other installation path to be rejected: %v", err)
	}
	requireRecoveryFile(t, otherProgram, "other program")
	requireRecoveryFile(t, otherWitness, "other data")
	requireRecoveryPathAbsent(t, output)
}

func isolateTestUninstallUpdater(t *testing.T, sid string) {
	t.Helper()
	previousNamespace := desktopupdate.StateNamespace
	desktopupdate.StateNamespace = installerTempName("", "LazyMindUpdater-test-", "")
	t.Cleanup(func() { desktopupdate.StateNamespace = previousNamespace })
	updater, err := desktopupdate.UpdaterRoot()
	if err != nil {
		t.Fatal(err)
	}
	if err := noReparsePath(updater); err != nil {
		t.Fatal(err)
	}
	if _, err := createDirectoryWithPrivateACL(updater, sid); err != nil {
		t.Fatal(err)
	}
	cleanTestUninstallDirectory(t, updater)
}

func setTestUninstallDataOwner(t *testing.T, name string, owner *windows.SID) {
	t.Helper()
	// Enable restore privilege only on the fixture setup thread's temporary token.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.ImpersonateSelf(windows.SecurityImpersonation); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := windows.RevertToSelf(); err != nil {
			t.Fatalf("restore the fixture setup thread token: %v", err)
		}
	}()
	var token windows.Token
	if err := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, true, &token); err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	var privilege windows.LUID
	if err := windows.LookupPrivilegeValue(nil, windows.StringToUTF16Ptr("SeRestorePrivilege"), &privilege); err != nil {
		t.Fatal(err)
	}
	state := windows.Tokenprivileges{PrivilegeCount: 1, Privileges: [1]windows.LUIDAndAttributes{{Luid: privilege, Attributes: windows.SE_PRIVILEGE_ENABLED}}}
	if err := windows.AdjustTokenPrivileges(token, false, &state, 0, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(name, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, owner, nil, nil, nil); err != nil {
		t.Fatalf("set the third-party owner on the disposable test directory: %v", err)
	}
}

func cleanTestUninstallDirectory(t *testing.T, name string) {
	t.Helper()
	t.Cleanup(func() {
		if err := os.RemoveAll(name); err != nil {
			t.Errorf("remove test fixture %q: %v", name, err)
		}
	})
}
