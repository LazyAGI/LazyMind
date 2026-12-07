package desktopupdate

import (
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
)

// Pin every directory and the leaf through the checked process creation. The
// share mode permits reads but prevents leaf updates and path redirection.
func PinWindowsUpdatePath(filename string, directory bool) (release func(), err error) {
	if !filepath.IsAbs(filename) || filepath.Clean(filename) != filename {
		return nil, failure("path_invalid", nil)
	}
	var handles []windows.Handle
	cleanup := func() {
		for _, handle := range handles {
			_ = windows.CloseHandle(handle)
		}
	}
	defer func() {
		if err != nil {
			cleanup()
		}
	}()
	paths := []string{filename}
	for parent := filepath.Dir(filename); parent != filepath.Dir(parent); parent = filepath.Dir(parent) {
		paths = append(paths, parent)
	}
	for i := len(paths) - 1; i >= 0; i-- {
		name, err := windows.UTF16PtrFromString(paths[i])
		if err != nil {
			return nil, failure("path_invalid", err)
		}
		isDir := i > 0 || directory
		access, share := uint32(windows.GENERIC_READ), uint32(windows.FILE_SHARE_READ)
		if isDir {
			access, share = windows.FILE_LIST_DIRECTORY|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE
		}
		handle, err := windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err != nil {
			return nil, failure("path_invalid", err)
		}
		handles = append(handles, handle)
		var info windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(handle, &info); err != nil ||
			info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || (!isDir && info.NumberOfLinks != 1) || (info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != isDir {
			return nil, failure("path_invalid", err)
		}
	}
	return cleanup, nil
}

// Stat an open, non-following directory handle. Windows path-based Lstat can
// defer the file-ID lookup until SameFile, by which time the name may be reused.
func windowsStageInfo(path string) (os.FileInfo, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || policyCacheDirectoryIsReparsePoint(info) {
		return nil, failure("path_invalid", nil)
	}
	return info, nil
}

func sameWindowsStage(path string, original os.FileInfo) error {
	current, err := windowsStageInfo(path)
	if err != nil {
		return err
	}
	if !os.SameFile(original, current) {
		return failure("path_invalid", nil)
	}
	return nil
}
