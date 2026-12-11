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

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/storagepath"
	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/teststorage"
	"golang.org/x/sys/windows"
)

func TestStorageManualRepairLegacyAppOwner(t *testing.T) {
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
		t.Fatalf("retrieve the non-elevated token for the same account: %v", err)
	}
	defer limited.Close()
	user, err := limited.GetTokenUser()
	if err != nil || limited.IsElevated() || user.User.Sid.String() != sid {
		t.Fatalf("expected the original account's non-elevated token: %v", err)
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
		name       string
		badProgram bool
		denyOwner  bool
	}{
		{name: "same account can recover the owner"},
		{name: "unverified launcher", badProgram: true},
		{name: "current account lacks WRITE_OWNER", denyOwner: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registration := teststorage.New(t)
			data, err := localAppDataRoot()
			if err != nil {
				t.Fatal(err)
			}
			layout := installLayout{App: legacyProgramDirectory(data), Data: data}
			for _, name := range []string{layout.App, layout.Data} {
				if err := noReparsePath(name); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Lstat(name); !os.IsNotExist(err) {
					t.Fatalf("expected a clean disposable account at %s: %v", name, err)
				}
			}
			programs := filepath.Dir(layout.App)
			if err := os.Mkdir(programs, 0700); err == nil {
				t.Cleanup(func() {
					if err := os.Remove(programs); err != nil {
						t.Errorf("remove the Programs directory created by the test: %v", err)
					}
				})
			} else if !os.IsExist(err) {
				t.Fatal(err)
			}
			deny := ""
			if tc.denyOwner {
				deny = "(D;;WO;;;" + sid + ")"
			}
			sd, err := windows.SecurityDescriptorFromString("O:BAD:P" + deny +
				"(A;OICI;FA;;;" + sid + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
			if err != nil {
				t.Fatal(err)
			}
			attributes := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
			if err := windows.CreateDirectory(windows.StringToUTF16Ptr(layout.App), &attributes); err != nil {
				t.Fatalf("create Administrators-owned App with the expected ACL: %v", err)
			}
			t.Cleanup(func() {
				if err := os.RemoveAll(layout.App); err != nil {
					t.Errorf("remove test App: %v", err)
				}
			})
			if _, err := createDirectoryWithPrivateACL(layout.Data, sid); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.RemoveAll(layout.Data); err != nil {
					t.Errorf("remove test Data: %v", err)
				}
			})
			const asar = "resources/app.asar"
			if err := os.Mkdir(filepath.Join(layout.App, "resources"), 0700); err != nil {
				t.Fatal(err)
			}
			launcher := "authenticated launcher"
			if tc.badProgram {
				launcher = "different launcher"
			}
			writeStorageFile(t, filepath.Join(layout.App, "LazyMind.exe"), launcher)
			writeStorageFile(t, filepath.Join(layout.App, filepath.FromSlash(asar)), "installed application")
			retained := filepath.Join(layout.Data, "existing-data.sqlite")
			writeStorageFile(t, retained, "existing data")
			nested := filepath.Join(layout.App, "Data")
			if err := os.Mkdir(nested, 0700); err != nil {
				t.Fatal(err)
			}
			nestedData := filepath.Join(nested, "retained-data.sqlite")
			writeStorageFile(t, nestedData, "retained nested data")
			digest := writeRepairPayloadManifest(t, filepath.Join(layout.App, storagepath.LegacyProgramManifest), []payloadFile{
				repairPayloadFile("LazyMind.exe", "authenticated launcher"),
				repairPayloadFile(asar, "installed application"),
			})
			registration.SetString(teststorage.InstallKey, "InstallLocation", layout.App)
			registration.SetString(teststorage.InstallKey, storagepath.LegacyProgramDigestValue, digest)
			appOwner, appACL := ownerRepairSecurity(t, layout.App)
			protected := make(map[string][2]string)
			for _, name := range []string{layout.Data, retained, nested, nestedData, filepath.Join(layout.App, "resources")} {
				owner, acl := ownerRepairSecurity(t, name)
				protected[name] = [2]string{owner, acl}
			}
			if appOwner != administrators.String() {
				t.Fatalf("fixture App owner = %s, want Administrators", appOwner)
			}

			output := filepath.Join(t.TempDir(), "permissions.ini")
			var requestElevation bool
			var repairErr error
			func() {
				runtime.LockOSThread()
				defer runtime.UnlockOSThread()
				if err := windows.SetThreadToken(nil, impersonation); err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := windows.RevertToSelf(); err != nil {
						t.Errorf("restore the test thread token: %v", err)
					}
				}()
				handle, err := windows.CreateFile(windows.StringToUTF16Ptr(layout.App), windows.WRITE_OWNER,
					windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
					nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
				if err == nil {
					windows.CloseHandle(handle)
				}
				if tc.denyOwner && !errors.Is(err, windows.ERROR_ACCESS_DENIED) || !tc.denyOwner && err != nil {
					t.Fatalf("fixture has unexpected effective WRITE_OWNER access: %v", err)
				}
				requestElevation, repairErr = prepareRegisteredPermissions(layout.App, output)
			}()
			wantOwner := sid
			if tc.badProgram || tc.denyOwner {
				wantOwner = administrators.String()
				if repairErr == nil || requestElevation {
					t.Fatalf("preflight must reject without requesting elevation: elevate=%t, err=%v", requestElevation, repairErr)
				}
				if _, err := os.Lstat(output); !os.IsNotExist(err) {
					t.Fatalf("preflight left an elevation request: %v", err)
				}
			} else if repairErr != nil || requestElevation {
				t.Fatalf("preflight should repair the verified App with the non-elevated token: elevate=%t, err=%v", requestElevation, repairErr)
			}
			if owner, acl := ownerRepairSecurity(t, layout.App); owner != wantOwner || acl != appACL {
				t.Fatalf("App owner = %s, want %s; original permissions preserved = %t", owner, wantOwner, acl == appACL)
			}
			for name, want := range protected {
				if owner, acl := ownerRepairSecurity(t, name); want != [2]string{owner, acl} {
					t.Errorf("preflight changed ownership or permissions of %s", name)
				}
			}
			requireRecoveryFile(t, retained, "existing data")
			requireRecoveryFile(t, nestedData, "retained nested data")
			requireRecoveryFile(t, filepath.Join(layout.App, "LazyMind.exe"), launcher)
		})
	}
}

func ownerRepairSecurity(t *testing.T, name string) (owner, acl string) {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(name, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	sid, _, err := sd.Owner()
	if err != nil || sid == nil {
		t.Fatalf("read %s owner: %v", name, err)
	}
	_, acl, found := strings.Cut(sd.String(), "D:")
	if !found {
		t.Fatalf("read %s discretionary ACL", name)
	}
	return sid.String(), acl
}
