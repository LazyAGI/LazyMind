package desktopupdate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsUninstallRequiresTrustedTransactionACL(t *testing.T) {
	f, record := newWindowsUninstallFixture(t)
	writeWindowsUninstallFixture(t, f, record)
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	setACL := func(path, rights string) {
		t.Helper()
		sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + user.User.Sid.String() + ")" + rights)
		if err != nil {
			t.Fatal(err)
		}
		dacl, _, err := sd.DACL()
		if err != nil {
			t.Fatal(err)
		}
		if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
			t.Fatal(err)
		}
	}
	setACL(f.root, "(A;OICIIO;FR;;;BU)")
	stateDir := filepath.Dir(f.filename)
	setACL(stateDir, "(A;OICIIO;FR;;;BU)")
	marker := windowsDeltaSwitchPath(f.root)
	if err := os.WriteFile(marker, []byte(record.TransactionID+" prepared"), 0600); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(stateDir, "state.lock")
	if err := os.WriteFile(lockPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	removals := 0
	remove := func() error {
		return WithWindowsUninstallRemoval(t.Context(), f.root, f.installation, f.runtimeRoot, func() error {
			removals++
			return nil
		})
	}
	for _, tc := range []struct{ path, unsafe, safe string }{
		{stateDir, "(A;OICIIO;FW;;;BU)", "(A;OICIIO;FR;;;BU)"},
		{lockPath, "(A;;FW;;;BU)", "(A;;FR;;;BU)"},
		{f.filename, "(A;;FW;;;BU)", "(A;;FR;;;BU)"},
		{marker, "(A;;FW;;;BU)", "(A;;FR;;;BU)"},
	} {
		setACL(tc.path, tc.unsafe)
		if err := remove(); err == nil || !strings.Contains(err.Error(), "another user has access to storage") || removals != 0 {
			t.Fatalf("unsafe ACL at %s allowed removal (%d): %v", filepath.Base(tc.path), removals, err)
		}
		setACL(tc.path, tc.safe)
	}
	if err := remove(); err != nil || removals != 1 {
		t.Fatalf("read-only ACLs blocked removal (%d): %v", removals, err)
	}
}
