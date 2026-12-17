//go:build windows && !lazymind_unsigned_test

package main

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

// The runtime-manager integration test executes this test binary under its
// installed name. TestMain has isolated HKCU before we enter the real launcher.
func TestWindowsUpdateLaunch(t *testing.T) {
	root := os.Getenv("LAZYMIND_TEST_UPDATE_LAUNCH_ROOT")
	if root == "" {
		return
	}
	raw, err := os.ReadFile(filepath.Join(root, "target-config"))
	if err != nil {
		t.Fatal(err)
	}
	embeddedConfig = base64.StdEncoding.EncodeToString(raw)
	resolveLauncherUpdaterRoot = func() (string, error) { return root, nil }
	main()
}
