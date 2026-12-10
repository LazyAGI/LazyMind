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

func nativeWindowsFilePath(name string) (*uint16, error) {
	if len(name) >= 248 && !strings.HasPrefix(name, `\\?\`) && !strings.HasPrefix(name, `\\.\`) {
		absolute, err := filepath.Abs(name)
		if err != nil {
			return nil, err
		}
		if serverPath, unc := strings.CutPrefix(absolute, `\\`); unc {
			name = `\\?\UNC\` + serverPath
		} else {
			name = `\\?\` + absolute
		}
	}
	return windows.UTF16PtrFromString(name)
}

func startupUpLockProcessAlive(lockFile string) (bool, error) {
	path, err := nativeWindowsFilePath(lockFile)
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

func openRuntimeStateFile(path string) (*os.File, error) {
	name, err := nativeWindowsFilePath(path)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	// Runtime monitors must not block the writer's atomic state replacement.
	handle, err := windows.CreateFile(name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(handle), path), nil
}

func replaceRuntimeState(from, to string) error {
	// The temporary state file is created in the destination directory.
	// Root.Rename uses POSIX replacement semantics on Windows, so existing
	// readers keep their snapshot without blocking publication of the new state.
	// MoveFileEx cannot replace an open destination even with delete sharing.
	root, err := os.OpenRoot(filepath.Dir(to))
	if err != nil {
		return err
	}
	defer root.Close()
	return root.Rename(filepath.Base(from), filepath.Base(to))
}
