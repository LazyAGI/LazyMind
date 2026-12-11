package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
	"golang.org/x/sys/windows"
)

// Each byte is one cross-process verification slot. The handles deny deletion,
// and the kernel releases their locks on close or process exit. Never remove
// this fixed, empty lock file or infer identity/authorization from its contents.
func acquireWindowsStartupSlot(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, err := resolveRuntimeRecoveryRoot()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, "native-v2")
	unpin, err := desktopupdate.PinWindowsUpdatePath(identityNativePath(dir), true)
	if err != nil {
		return nil, err
	}
	name, err := windows.UTF16PtrFromString(identityNativePath(filepath.Join(dir, "identity-verify.lock")))
	if err != nil {
		unpin()
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_ALWAYS, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		unpin()
		return nil, err
	}
	closeFile := func() { windows.CloseHandle(h); unpin() }
	var info windows.ByHandleFileInformation
	err = windows.GetFileInformationByHandle(h, &info)
	if err != nil {
		closeFile()
		return nil, err
	}
	if info.NumberOfLinks != 1 || info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		closeFile()
		return nil, os.ErrInvalid
	}
	poll := time.NewTicker(50 * time.Millisecond)
	defer poll.Stop()
	for {
		if err := ctx.Err(); err != nil {
			closeFile()
			return nil, err
		}
		for i := uint32(0); i < 2; i++ {
			offset := windows.Overlapped{Offset: i}
			err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &offset)
			if err == nil {
				return func() { _ = windows.UnlockFileEx(h, 0, 1, 0, &offset); closeFile() }, nil
			}
			if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
				closeFile()
				return nil, err
			}
		}
		select {
		case <-ctx.Done():
			closeFile()
			return nil, ctx.Err()
		case <-poll.C:
		}
	}
}

func verifyWindowsStartupIndependently(ctx context.Context, paths RuntimePaths, digest, reason string) (desktopupdate.Config, error) {
	var empty desktopupdate.Config
	if len(digest) != sha256.Size*2 {
		return empty, updateStateFailure("native_install_unavailable")
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return empty, updateStateFailure("native_install_unavailable")
	}
	started := time.Now()
	fmt.Fprintf(os.Stderr, "Windows startup identity: phase=independent_queue reason=%s\n", reason)
	release, err := acquireWindowsStartupSlot(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return empty, ctx.Err()
		}
		fmt.Fprintln(os.Stderr, "Windows startup identity: phase=independent_queue outcome=unavailable")
		return empty, updateStateFailure("native_install_unavailable")
	}
	defer release()
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	fmt.Fprintf(os.Stderr, "Windows startup identity: phase=independent_verify waited=%s\n", time.Since(started).Round(time.Millisecond))
	cfg, err := readInstalledUpdateConfiguration(ctx, paths, "verify-identity", digest)
	if ctx.Err() != nil {
		return empty, ctx.Err()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Windows startup identity: phase=independent_verify outcome=failed")
		var classified *desktopupdate.Failure
		if errors.As(err, &classified) {
			return empty, err
		}
		return empty, updateStateFailure("native_install_unavailable")
	}
	if cfg.Mode != "windows-policy" {
		return empty, updateStateFailure("native_install_unavailable")
	}
	return cfg, nil
}
