//go:build !windows && !darwin

package desktopupdate

import "context"

func stagePlatformFileDelta(context.Context, Config, Decision, string, string, DownloadReceipt) (string, error) {
	return "", failure("delta_base_unavailable", nil)
}
