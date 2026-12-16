package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

// Probe the actual dispatcher. Only installWindowsDelta reaches the installation
// location check before opening a package. Stop there without launching a process.
func TestCDCNativeHelperDispatch(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "LazyMind")
	runtime := filepath.Join(base, "Programs", "LazyMind", "resources", "runtime")
	if err := os.MkdirAll(runtime, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(root, strings.Repeat("a", 64)+".cdc-manifest.json.gz")
	if err := os.WriteFile(filename, []byte("not executable"), 0600); err != nil {
		t.Fatal(err)
	}
	r := &desktopupdate.NativeRecord{TransactionID: strings.Repeat("a", 32), InstallationRoot: runtime, PackagePath: filename, PackageSize: 1024, PackageSHA256: strings.Repeat("b", 64)}
	cfg := desktopupdate.Config{Mode: "windows-policy", Platform: "windows", Arch: "amd64"}
	saved := readWindowsPolicyInstallLocation
	t.Cleanup(func() { readWindowsPolicyInstallLocation = saved })
	observed := 0
	witness := errors.New("stop after incremental dispatch")
	readWindowsPolicyInstallLocation = func() (string, error) { observed++; return "", witness }
	invoke := func(path string) error {
		return runWindowsHandoffInstaller(t.Context(), root, cfg, path, nil, r, desktopupdate.ProcessIdentity{})
	}
	if err := invoke(filename + ".changed"); desktopupdate.ErrorCode(err) != "update_transaction_conflict" || observed != 0 {
		t.Fatal("dispatched another path", err)
	}
	if err := invoke(filename); desktopupdate.ErrorCode(err) != "native_install_location_mismatch" || !errors.Is(err, witness) || observed != 1 {
		t.Fatal("CDC did not enter incremental installer", err, observed)
	}
}
