//go:build !windows

package desktopupdate

import (
	"context"
	"os"
	"time"
)

func WindowsUpdateApp(string, string) (string, bool, error) {
	return "", false, failure("native_install_unavailable", nil)
}

func verifyWindowsDeltaResult(context.Context, string, Config, *NativeRecord, []byte, time.Time) error {
	return failure("native_install_unavailable", nil)
}
func lockWindowsInstallerForUpdate(context.Context) (func(), error) { return func() {}, nil }
func verifyWindowsRecoveryInventory(context.Context, string, *NativeRecord, *Release, []installedManifestEntry) error {
	return nil
}
func releaseWindowsDeltaStage(context.Context, string, *NativeRecord) {}
func claimWindowsDeltaStage(context.Context, string, *NativeRecord) (func(), error) {
	return func() {}, nil
}
func pruneWindowsDeltaStages(string, Config, string, string) error { return nil }
func windowsDeltaSystemVersion() string                            { return "" }

func pinRegisteredWindowsUninstaller(string, string) (func(), error) {
	return nil, failure(windowsUnownedContent, nil)
}

func pinnedWindowsPythonOwnership(ctx context.Context, app string, entry installedManifestEntry) (windowsDeltaTree, error) {
	return windowsPythonOwnership(ctx, app, entry)
}

func pinPythonDirectory(dir string) (func(), error) {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return nil, failure("path_invalid", err)
	}
	return func() {}, nil
}
