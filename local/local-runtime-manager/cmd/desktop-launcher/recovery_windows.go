package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

// The installed launcher needs its own trusted configuration because an
// interrupted update cannot execute the new installation's identity helper.
var embeddedConfig string

var readLauncherWindowsBootID = desktopupdate.WindowsBootID

func checkWindowsDesktopStartup(launcher string) error {
	err := checkPendingDesktopUpdate(launcher)
	if err == nil || desktopupdate.ErrorCode(err) != "update_in_progress" || embeddedConfig == "" || installerWarmup() {
		return err
	}
	raw, decodeErr := base64.StdEncoding.DecodeString(embeddedConfig)
	var config desktopupdate.Config
	if decodeErr != nil || json.Unmarshal(raw, &config) != nil || config.Mode != "windows-policy" || desktopupdate.ValidateConfig(config) != nil {
		return err
	}
	root, rootErr := resolveLauncherUpdaterRoot()
	if rootErr != nil {
		return rootErr
	}
	r, recordErr := desktopupdate.ReadNativeRecord(root)
	if recordErr != nil {
		return recordErr
	}
	if r == nil || r.Mode != config.Mode || r.WindowsInstallVerified {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	boot, bootErr := readLauncherWindowsBootID(ctx)
	if bootErr != nil {
		return bootErr
	}
	installation := filepath.Join(filepath.Dir(launcher), "resources", "runtime")
	if repairErr := desktopupdate.RecoverWindowsPolicyInstallationWithRefresh(ctx, root, installation, r.TransactionID, config, boot, nil, time.Now); repairErr != nil {
		return repairErr
	}
	return checkPendingDesktopUpdate(launcher)
}

func installerWarmup() bool {
	return slices.Contains(os.Args[1:], "--installer-warmup")
}
