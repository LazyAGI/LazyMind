//go:build windows

package main

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// Resolve both symbolic links and directory junctions to their final filesystem path.
func resolveExistingFilesystemPath(path string) (string, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", err
	}
	handle, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(handle)
	buffer := make([]uint16, windows.MAX_PATH)
	for {
		n, err := windows.GetFinalPathNameByHandle(handle, &buffer[0], uint32(len(buffer)), 0)
		if err != nil {
			return "", err
		}
		if int(n) < len(buffer) {
			resolved := windows.UTF16ToString(buffer[:n])
			if share, ok := strings.CutPrefix(resolved, `\\?\UNC\`); ok {
				return `\\` + share, nil
			}
			return strings.TrimPrefix(resolved, `\\?\`), nil
		}
		buffer = make([]uint16, n+1)
	}
}

func directoryLinkTarget(path string) (string, bool) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", false
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil || attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		return "", false
	}
	target, err := resolveExistingFilesystemPath(path)
	if err != nil {
		return "", false
	}
	return filepath.Clean(target), true
}

func createDirectoryLink(target, link string) error {
	cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", link, target)
	configureChildProcess(cmd, false)
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("mklink /J failed: %w (%s)", err, strings.TrimSpace(string(output)))
	}
	return nil
}
