package desktopupdate

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWindowsDeltaStageRenameWaitsForDirectoryHandle(t *testing.T) {
	cache := t.TempDir()
	stage, canonical := filepath.Join(cache, "payload.preparing"), filepath.Join(cache, "payload.stage")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	original, err := windowsStageInfo(stage)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := PinWindowsUpdatePath(stage, true)
	if err != nil {
		t.Fatal(err)
	}
	release := sync.OnceFunc(pin)
	defer release()
	var first error
	var timer *time.Timer
	attempts := 0
	err = publishDeltaStage(t.Context(), func() error { return sameWindowsStage(stage, original) }, func() error {
		attempts++
		err := moveWindowsFile(stage, canonical, windows.MOVEFILE_WRITE_THROUGH)
		if attempts == 1 {
			first = err
			timer = time.AfterFunc(400*time.Millisecond, release)
		}
		return err
	})
	if timer != nil {
		timer.Stop()
	}
	if err != nil || attempts < 2 || !(errors.Is(first, windows.ERROR_SHARING_VIOLATION) || errors.Is(first, windows.ERROR_ACCESS_DENIED)) {
		t.Fatalf("first=%v attempts=%d result=%v", first, attempts, err)
	}
	if err := sameWindowsStage(canonical, original); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	if err := sameWindowsStage(stage, original); ErrorCode(err) != "path_invalid" {
		t.Fatalf("replacement directory accepted: %v", err)
	}
}
