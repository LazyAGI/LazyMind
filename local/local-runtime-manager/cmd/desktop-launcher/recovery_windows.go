package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
	"golang.org/x/sys/windows"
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
	readBoot := sync.OnceValues(func() (string, error) { return readLauncherWindowsBootID(ctx) })
	verifyPrepared := func() error {
		boot, err := readBoot()
		if err != nil {
			return err
		}
		return desktopupdate.RecoverPreparedWindowsDeltaInstallation(ctx, root, installation, r.TransactionID, config, boot, time.Now())
	}
	verifyFull := func() error {
		boot, err := readBoot()
		if err != nil {
			return err
		}
		return desktopupdate.RecoverWindowsPolicyInstallationWithRefresh(ctx, root, installation, r.TransactionID, config, boot, nil, time.Now)
	}
	resume := func() (bool, error) {
		worker, unpin, err := desktopupdate.WindowsDeltaRecoveryWorker(ctx, root, installation, config, r)
		if err != nil {
			return false, err
		}
		defer unpin()
		cmd := exec.Command(worker, "windows-delta-resume", r.TransactionID)
		cmd.Dir = filepath.Dir(worker)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP}
		if err := cmd.Start(); err != nil {
			return true, err
		}
		_ = cmd.Process.Release()
		return true, errWindowsResumeStarted
	}
	if err := recoverWindowsStartup(r, config.ReleaseID, verifyPrepared, resume, verifyFull); err != nil {
		return err
	}
	return checkPendingDesktopUpdate(launcher)
}

func recoverWindowsStartup(r *desktopupdate.NativeRecord, release string, verifyPrepared func() error, resume func() (bool, error), verifyFull func() error) error {
	plainDelta := desktopupdate.IsWindowsFileSwitch(r.PackagePath)
	if (plainDelta || strings.HasSuffix(r.PackagePath, ".guarded.exe")) && r.TargetActor == nil &&
		len(r.Activation) == 0 && r.RepairTarget == nil && (release == r.SourceReleaseID || release == r.TargetReleaseID) {
		if plainDelta && release == r.TargetReleaseID && verifyPrepared() == nil {
			return nil
		}
		attempted, err := resume()
		if attempted || release == r.SourceReleaseID {
			return err
		}
	}
	return verifyFull()
}

func installerWarmup() bool {
	return slices.Contains(os.Args[1:], "--installer-warmup")
}
