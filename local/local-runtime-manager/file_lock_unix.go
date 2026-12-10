//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"syscall"
)

func lockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
}

func unlockFile(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}

func startupUpLockProcessAlive(lockFile string) (bool, error) {
	return upLockProcessAlive(lockFile)
}

func openRuntimeStateFile(path string) (*os.File, error) {
	return os.Open(path)
}

func replaceRuntimeState(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return err
	}
	dir, err := os.Open(filepath.Dir(to))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
