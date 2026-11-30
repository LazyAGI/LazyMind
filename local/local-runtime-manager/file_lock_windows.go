//go:build windows

package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func lockFile(f *os.File) error {
	var overlapped windows.Overlapped
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, &overlapped)
}

func unlockFile(f *os.File) error {
	var overlapped windows.Overlapped
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &overlapped)
}

func startupUpLockProcessAlive(lockFile string) (bool, error) {
	name := lockFile
	if len(name) >= 248 && !strings.HasPrefix(name, `\\?\`) && !strings.HasPrefix(name, `\\.\`) {
		absolute, err := filepath.Abs(name)
		if err != nil {
			return false, err
		}
		if serverPath, unc := strings.CutPrefix(absolute, `\\`); unc {
			name = `\\?\UNC\` + serverPath
		} else {
			name = `\\?\` + absolute
		}
	}
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return false, err
	}
	// An Up worker publishes the PID after creating the file. A reader that
	// denies write sharing can only read it once that writer has closed.
	handle, err := windows.CreateFile(path, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	file := os.NewFile(uintptr(handle), lockFile)
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, os.ErrInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(file, 64))
	if err != nil {
		return false, err
	}
	return pidFileProcessAlive(raw), nil
}

func replaceRuntimeState(from, to string) error {
	source, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	target, err := windows.UTF16PtrFromString(to)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(source, target, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}
