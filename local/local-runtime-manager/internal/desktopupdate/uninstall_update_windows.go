package desktopupdate

import "context"

// WithWindowsUninstallPurge is for the explicit data-clear uninstall path.
// The installer-maintenance caller validates both roots against Local AppData.
func WithWindowsUninstallPurge(ctx context.Context, installationRoot, runtimeRoot string, purge func() error) error {
	root, err := UpdaterRoot()
	if err != nil {
		return err
	}
	return withWindowsUninstallPurge(ctx, root, installationRoot, runtimeRoot, WindowsBootID, purge)
}
