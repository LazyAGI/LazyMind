//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsStartupLockDistinguishesOpenWriterFromAbandonedFile(t *testing.T) {
	t.Run("open writer", func(t *testing.T) {
		name := filepath.Join(t.TempDir(), "up.lock")
		writer, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = writer.Close() })
		if alive, err := startupUpLockProcessAlive(name); err != nil || !alive {
			t.Fatalf("new lock with an open writer must block another startup: alive=%t, err=%v", alive, err)
		}
		if _, err := fmt.Fprintln(writer, os.Getpid()); err != nil {
			t.Fatal(err)
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		if alive, err := startupUpLockProcessAlive(name); err != nil || !alive {
			t.Fatalf("published lock must still protect its live PID: alive=%t, err=%v", alive, err)
		}
	})
	t.Run("abandoned empty file", func(t *testing.T) {
		name := filepath.Join(t.TempDir(), "up.lock")
		if err := os.WriteFile(name, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if alive, err := startupUpLockProcessAlive(name); err != nil || alive {
			t.Fatalf("empty lock with no writer must be recoverable: alive=%t, err=%v", alive, err)
		}
	})
}
