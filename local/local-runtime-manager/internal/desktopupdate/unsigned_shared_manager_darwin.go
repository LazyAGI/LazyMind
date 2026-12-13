//go:build darwin && lazymind_unsigned_test && lazymind_shared_manager

package desktopupdate

import (
	"os"
	"os/user"
	"path/filepath"
)

// Only the shared installer's runtime manager uses ordinary runtime paths when
// started outside an installation. Update helpers always use the installed profile.
var UnsignedTestBuild = useInstalledAdhocProfile()

func useInstalledAdhocProfile() bool {
	exe, err := os.Executable()
	if err != nil {
		return true
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return true
	}
	account, err := user.Current()
	if err != nil {
		return true
	}
	return isInstalledAdhocManager(exe, account.HomeDir)
}

func isInstalledAdhocManager(exe, home string) bool {
	relative := filepath.Join("LazyMind.app", "Contents", "Resources", "runtime", "bin", "local-runtime-manager")
	return exe == filepath.Join("/Applications", relative) || exe == filepath.Join(home, "Applications", relative)
}
