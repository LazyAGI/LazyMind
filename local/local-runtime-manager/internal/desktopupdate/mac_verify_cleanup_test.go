//go:build darwin

package desktopupdate

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveMacVerificationDirWithReadOnlyBundle(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "keep"), []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(outside, 0750); err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(t.TempDir(), ".verify-app-123")
	sealed := filepath.Join(work, "LazyMind.app", "Contents", "sealed")
	if err := os.MkdirAll(sealed, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(sealed, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sealed, "resource"), []byte("sealed"), 0444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sealed, 0555); err != nil {
		t.Fatal(err)
	}
	if err := removeMacVerificationDir(work); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(work); !os.IsNotExist(err) {
		t.Fatalf("verification directory survived: %v", err)
	}
	info, err := os.Stat(outside)
	if err != nil || info.Mode().Perm() != 0750 {
		t.Fatalf("external directory permissions changed: %v %v", info, err)
	}
	if raw, err := os.ReadFile(filepath.Join(outside, "keep")); err != nil || string(raw) != "unchanged" {
		t.Fatal("external file changed", err)
	}
}
