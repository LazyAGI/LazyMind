package main

import (
	"context"
	"fmt"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func localUpdateSystemVersion(ctx context.Context) (string, error) {
	if ctx.Err() != nil {
		return "", updateStateFailure("system_unknown")
	}
	v := windows.RtlGetVersion()
	return fmt.Sprintf("%d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber), nil
}

// Keep the updater's process group and the child's standard pipes intact.
func hideUpdateConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, HideWindow: true}
}
