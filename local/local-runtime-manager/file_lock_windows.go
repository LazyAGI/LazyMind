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

func windowsFilePath(name string) (*uint16, error) {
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
	path, err := windowsFilePath(lockFile)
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

func openRuntimeState(name string) (*os.File, error) {
	path, err := windowsFilePath(name)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	// Readers retain a complete snapshot while allowing the writer to replace
	// the published file atomically. os.Open omits FILE_SHARE_DELETE on Windows.
	handle, err := windows.CreateFile(path, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: name, Err: err}
	}
	return os.NewFile(uintptr(handle), name), nil
}

func replaceRuntimeState(from, to string) error {
	dir := filepath.Dir(to)
	source, err := filepath.Rel(dir, from)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	// Go's directory-relative rename uses FILE_RENAME_POSIX_SEMANTICS on
	// Windows: unlike MoveFileEx, it can replace a file with open shared readers.
	// The temporary file's contents were already synced before this publication.
	return root.Rename(source, filepath.Base(to))
}
