package desktopupdate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/winfile"
	"golang.org/x/sys/windows"
)

// WithWindowsUninstallRemoval retires the update record only after the selected
// program and data removal succeeds. A waiting recovery worker cannot claim it.
func WithWindowsUninstallRemoval(ctx context.Context, root, installationRoot, runtimeRoot string, remove func() error) error {
	return withWindowsUninstallPurge(ctx, root, installationRoot, runtimeRoot, WindowsBootID, true, remove)
}

// WithWindowsUpdaterUninstall excludes a recovery worker until the caller has
// removed the program or cleared the active record and its updater files.
func WithWindowsUpdaterUninstall(ctx context.Context, root, installationRoot, runtimeRoot string, action func() error) error {
	return withWindowsUninstallState(ctx, root, installationRoot, runtimeRoot, WindowsBootID, true, func(*NativeRecord) error {
		return action()
	})
}

// Pin the two directories that control state path replacement. Inside the
// state lock, check the actual lock handle and the files used as authority.
func pinWindowsUninstallAuthority(root string) (func(*os.File) error, func(), error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, nil, err
	}
	sid := user.User.Sid.String()
	pinRoot, err := PinWindowsUpdatePath(root, true)
	if err != nil {
		return nil, nil, err
	}
	defer pinRoot()
	const securityInfo = windows.OWNER_SECURITY_INFORMATION | windows.DACL_SECURITY_INFORMATION
	checkPath := func(path string) error {
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, securityInfo)
		if err != nil {
			return err
		}
		return winfile.CheckStorageACL(sd, path, sid, true)
	}
	if err := checkPath(root); err != nil {
		return nil, nil, err
	}
	stateDir := filepath.Dir(NativeRecordPath(root))
	if err := ensureDirectory(stateDir); err != nil {
		return nil, nil, err
	}
	pinState, err := PinWindowsUpdatePath(stateDir, true)
	if err != nil {
		return nil, nil, err
	}
	if err := checkPath(stateDir); err != nil {
		pinState()
		return nil, nil, err
	}
	checkLockedState := func(lock *os.File) error {
		sd, err := windows.GetSecurityInfo(windows.Handle(lock.Fd()), windows.SE_FILE_OBJECT, securityInfo)
		if err != nil {
			return err
		}
		if err := winfile.CheckStorageACL(sd, lock.Name(), sid, true); err != nil {
			return err
		}
		// On Windows the boot ID used by uninstall is part of active.json.
		for _, path := range []string{NativeRecordPath(root), windowsDeltaSwitchPath(root)} {
			unpin, err := PinWindowsUpdatePath(path, false)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			err = checkPath(path)
			unpin()
			if err != nil {
				return err
			}
		}
		return nil
	}
	return checkLockedState, pinState, nil
}

// IsWindowsUpdaterCacheEntry identifies the Windows updater's reserved names
// when a legacy installation shares the root with application or user files.
// Directories are visited selectively; unknown children are left in place.
func IsWindowsUpdaterCacheEntry(relative string, directory bool) bool {
	parts := strings.Split(filepath.ToSlash(relative), "/")
	name := parts[len(parts)-1]
	if len(parts) == 1 {
		if directory {
			switch name {
			case "downloads", "native-v2", "startup", "trust":
				return true
			}
			return false
		}
		return name == "admission.lock" || name == "windows-update-worker.exe" || numberedUpdaterTemp(name, "windows-update-worker-", ".exe")
	}
	switch parts[0] {
	case "native-v2":
		if directory || len(parts) != 2 {
			return false
		}
		switch name {
		case "active.json", "state.lock", "windows-delta-switch", "windows-delta-stopped.json",
			"windows-install-handoff-failure.json", "windows-install-resume-failure.json":
			return true
		}
		return validID(strings.TrimSuffix(name, ".boot-session.json")) && strings.HasSuffix(name, ".boot-session.json") ||
			strings.HasPrefix(name, "uninstalled-") && strings.HasSuffix(name, ".json") && validID(strings.TrimSuffix(strings.TrimPrefix(name, "uninstalled-"), ".json")) ||
			numberedUpdaterTemp(name, ".trust-", ".tmp")
	case "startup", "trust":
		if parts[1] != "v1" {
			return false
		}
		if len(parts) == 2 {
			return directory
		}
		if parts[0] == "startup" {
			return len(parts) == 3 && !directory && (digestUpdaterArtifact(name, ".json") || numberedUpdaterTemp(name, ".trust-", ".tmp"))
		}
		if !digestPattern.MatchString(parts[2]) {
			return false
		}
		if len(parts) == 3 {
			return directory
		}
		return len(parts) == 4 && !directory && (name == "ledger.json" || name == "initialized" || name == "ledger.lock" || numberedUpdaterTemp(name, ".trust-", ".tmp"))
	case "downloads":
		if !digestPattern.MatchString(parts[1]) {
			return false
		}
		if len(parts) == 2 {
			return directory
		}
		if len(parts) == 3 {
			if directory {
				return windowsDeltaStageName(name)
			}
			return name == "download.lock" || numberedUpdaterTemp(name, ".download-", ".part") ||
				digestUpdaterArtifact(name, ".exe", ".guarded.exe", cdcManifestSuffix, ".json", ".feed.json")
		}
		return len(parts) == 4 && !directory && windowsStageFileName(name)
	}
	return false
}

func digestUpdaterArtifact(name string, extensions ...string) bool {
	for _, extension := range extensions {
		if digest, ok := strings.CutSuffix(name, extension); ok && digestPattern.MatchString(digest) {
			return true
		}
	}
	return false
}

func numberedUpdaterTemp(name, prefix, suffix string) bool {
	digits, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return false
	}
	digits, ok = strings.CutSuffix(digits, suffix)
	return ok && len(digits) > 0 && len(digits) <= 20 && strings.Trim(digits, "0123456789") == ""
}
