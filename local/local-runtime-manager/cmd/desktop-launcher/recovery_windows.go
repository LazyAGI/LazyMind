package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"golang.org/x/sys/windows"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

// The installed launcher needs its own trusted configuration because an
// interrupted update cannot execute the new installation's identity helper.
var embeddedConfig string

var errWindowsResumeStarted = errors.New("Windows update recovery started")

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
	installation := filepath.Join(filepath.Dir(launcher), "resources", "runtime")
	if (strings.HasSuffix(r.PackagePath, ".delta.zip") || strings.HasSuffix(r.PackagePath, ".guarded.exe")) && r.TargetActor == nil && len(r.Activation) == 0 && r.RepairTarget == nil && (config.ReleaseID == r.SourceReleaseID || config.ReleaseID == r.TargetReleaseID) {
		worker, unpin, verifyErr := desktopupdate.WindowsDeltaRecoveryWorker(ctx, root, installation, config, r)
		if verifyErr == nil {
			defer unpin()
			cmd := exec.Command(worker, "windows-delta-resume", r.TransactionID)
			cmd.Dir = filepath.Dir(worker)
			cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP}
			if err := cmd.Start(); err != nil {
				return err
			}
			_ = cmd.Process.Release()
			return errWindowsResumeStarted
		}
		// A manually installed complete target still has its established
		// recovery route if the source cache disappeared or has expired.
		if config.ReleaseID == r.SourceReleaseID {
			return verifyErr
		}
		// A manually repaired install must already have the matching NSIS
		// registration before complete-manifest recovery can admit it.
		_, closeRegistration, regErr := desktopupdate.WindowsDeltaRegistration(filepath.Dir(launcher), config.Version, config.Version)
		if regErr != nil {
			return verifyErr
		}
		closeRegistration()
	}
	boot, bootErr := readLauncherWindowsBootID(ctx)
	if bootErr != nil {
		return bootErr
	}
	if repairErr := desktopupdate.RecoverWindowsPolicyInstallationWithRefresh(ctx, root, installation, r.TransactionID, config, boot, nil, time.Now); repairErr != nil {
		return repairErr
	}
	return checkPendingDesktopUpdate(launcher)
}

func installerWarmup() bool {
	return slices.Contains(os.Args[1:], "--installer-warmup")
}
