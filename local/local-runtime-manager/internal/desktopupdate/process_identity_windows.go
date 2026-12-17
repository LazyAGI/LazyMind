package desktopupdate

import (
	"context"
	"errors"
	"strings"

	"golang.org/x/sys/windows"
)

func processStamp(pid int) (uint64, error) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(handle)
	var code uint32
	if err = windows.GetExitCodeProcess(handle, &code); err != nil {
		return 0, err
	}
	if code != 259 {
		return 0, nil
	} // STILL_ACTIVE
	var creation, exit, kernel, user windows.Filetime
	if err = windows.GetProcessTimes(handle, &creation, &exit, &kernel, &user); err != nil {
		return 0, err
	}
	return uint64(creation.HighDateTime)<<32 | uint64(creation.LowDateTime), nil
}

// OpenWindowsHandoffProcess binds the wait to the expected process, even if a PID is reused.
func OpenWindowsHandoffProcess(actor ProcessIdentity, filename string) (windows.Handle, error) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(actor.PID))
	if err != nil {
		return 0, failure("process_identity", err)
	}
	var creation, exit, kernel, user windows.Filetime
	err = windows.GetProcessTimes(handle, &creation, &exit, &kernel, &user)
	if err == nil && uint64(creation.HighDateTime)<<32|uint64(creation.LowDateTime) == actor.StartID {
		buffer := make([]uint16, 32768)
		length := uint32(len(buffer))
		err = windows.QueryFullProcessImageName(handle, 0, &buffer[0], &length)
		if err == nil && strings.EqualFold(windows.UTF16ToString(buffer[:length]), filename) {
			return handle, nil
		}
	}
	_ = windows.CloseHandle(handle)
	return 0, failure("process_identity", err)
}

// WaitWindowsHandoffProcess waits for a confirmed exit without signaling the process.
func WaitWindowsHandoffProcess(ctx context.Context, handle windows.Handle) error {
	for {
		if err := ctx.Err(); err != nil {
			return failure("native_handoff_unknown", err)
		}
		state, err := windows.WaitForSingleObject(handle, 100)
		if err != nil {
			return failure("native_handoff_unknown", err)
		}
		switch state {
		case windows.WAIT_OBJECT_0:
			return nil
		case uint32(windows.WAIT_TIMEOUT):
		default:
			return failure("native_handoff_unknown", nil)
		}
	}
}
