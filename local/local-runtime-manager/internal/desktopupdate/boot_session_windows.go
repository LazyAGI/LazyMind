package desktopupdate

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// WindowsBootID uses the same decimal UTC FILETIME digest as native receipts.
func WindowsBootID(ctx context.Context) (string, error) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	path := filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe")
	command := exec.CommandContext(ctx, path, "-NoProfile", "-NonInteractive", "-Command", "(Get-CimInstance Win32_OperatingSystem).LastBootUpTime.ToFileTimeUtc()")
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, HideWindow: true}
	raw, err := command.Output()
	if err != nil || len(raw) > 4096 {
		return "", failure("handoff_state_unknown", err)
	}
	raw = bytes.TrimSpace(raw)
	stamp, err := strconv.ParseUint(string(raw), 10, 64)
	if err != nil || stamp == 0 || strconv.FormatUint(stamp, 10) != string(raw) {
		return "", failure("handoff_state_unknown", err)
	}
	return digestBytes(raw), nil
}
