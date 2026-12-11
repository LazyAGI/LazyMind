package storagepath

import (
	"context"
	"errors"
	"runtime"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	InstallRecoveryKey           = `Software\LazyMind\DesktopInstallRecovery`
	UninstallRecoveryKey         = `Software\LazyMind\DesktopUninstallRecovery`
	InstallRecoveryPending       = "Pending"
	InstallRecoveryLegacyUpgrade = "ProtectedLegacyUpgrade"
)

var errInstallerActive = errors.New("another LazyMind setup operation is active")

// InstallerMutationSlotName is also sent to NSIS in the prepare layout.
// The process holding this named object may write the installed program.
func InstallerMutationSlotName() (string, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	return "Global\\LazyMindProgramMutation-" + user.User.Sid.String(), nil
}

func ReserveInstallerMutationSlot() (func(), error) {
	name, err := InstallerMutationSlotName()
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateMutex(nil, false, windows.StringToUTF16Ptr(name))
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		windows.CloseHandle(handle)
		return nil, errInstallerActive
	}
	if err != nil {
		return nil, err
	}
	return func() { windows.CloseHandle(handle) }, nil
}

// AcquireInstallerRecoveryLock serializes program changes for the current SID,
// including across sessions. Release must run on the acquiring goroutine.
func AcquireInstallerRecoveryLock(ctx context.Context) (func(), error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	name := "Global\\LazyMindInstallRecovery-" + user.User.Sid.String()
	handle, err := windows.CreateMutex(nil, false, windows.StringToUTF16Ptr(name))
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return nil, err
	}
	wait, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	runtime.LockOSThread()
	closeHandle := func() {
		windows.CloseHandle(handle)
		runtime.UnlockOSThread()
	}
	for wait.Err() == nil {
		state, err := windows.WaitForSingleObject(handle, 100)
		if err != nil {
			closeHandle()
			return nil, err
		}
		if state == windows.WAIT_OBJECT_0 || state == windows.WAIT_ABANDONED {
			return func() {
				windows.ReleaseMutex(handle)
				closeHandle()
			}, nil
		}
	}
	closeHandle()
	return nil, errors.Join(errInstallerActive, ctx.Err())
}

// CheckInstallerRecoveryIdle is called under the mutex. NSIS can be between
// helper invocations while a journaled installer or uninstaller is still active.
func CheckInstallerRecoveryIdle() error {
	for _, pending := range []struct{ path, value string }{
		{InstallRecoveryKey, InstallRecoveryPending},
		{InstallRecoveryKey, InstallRecoveryLegacyUpgrade},
		{UninstallRecoveryKey, InstallRecoveryPending},
	} {
		key, err := registry.OpenKey(registry.CURRENT_USER, pending.path, registry.QUERY_VALUE|registry.WOW64_64KEY)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		_, _, err = key.GetValue(pending.value, nil)
		key.Close()
		if err == nil {
			return errInstallerActive
		}
		if !errors.Is(err, registry.ErrNotExist) {
			return err
		}
	}
	return nil
}
