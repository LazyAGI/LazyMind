package desktopupdate

import (
	"context"
	"errors"
	"os"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func TestWindowsDeltaStageRenameRetry(t *testing.T) {
	for _, tc := range []struct {
		name      string
		codes     []syscall.Errno
		wantCalls int
		wait      time.Duration
	}{
		{"sharing clears", []syscall.Errno{32, 0}, 2, 100 * time.Millisecond},
		{"access denied clears", []syscall.Errno{5, 0}, 2, 100 * time.Millisecond},
		{"locks persist", []syscall.Errno{5, 32, 5, 32, 32}, 5, 1500 * time.Millisecond},
		{"target exists after retry", []syscall.Errno{32, 183}, 2, 100 * time.Millisecond},
		{"file exists", []syscall.Errno{80}, 1, 0},
		{"directory not empty", []syscall.Errno{145}, 1, 0},
		{"lock violation", []syscall.Errno{33}, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				var calls, checks int
				var last error
				err := publishDeltaStage(t.Context(), func() error { checks++; return nil }, func() error {
					if calls >= len(tc.codes) {
						t.Fatal("unexpected extra rename")
					}
					code := tc.codes[calls]
					calls++
					if code == 0 {
						return nil
					}
					last = &os.LinkError{Op: "rename", Old: "private-source", New: "private-destination", Err: code}
					return last
				})
				if calls != tc.wantCalls || checks != calls || time.Since(start) != tc.wait {
					t.Fatalf("calls=%d identity checks=%d wait=%s", calls, checks, time.Since(start))
				}
				code := tc.codes[calls-1]
				if code == 0 {
					if err != nil {
						t.Fatal(err)
					}
					return
				}
				outer := failure("cache_write", err)
				var diagnostic *StagePublishError
				if ErrorCode(outer) != "cache_write" || !errors.As(outer, &diagnostic) || diagnostic.Win32Code != uint32(code) || diagnostic.Retries != calls-1 || diagnostic.Error() != "publish_delta_stage" || !errors.Is(outer, last) {
					t.Fatalf("bad final error: %#v", diagnostic)
				}
			})
		})
	}
}

func TestWindowsDeltaStageRenameCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		timer := time.AfterFunc(25*time.Millisecond, cancel)
		defer timer.Stop()
		attempts := 0
		start := time.Now()
		err := publishDeltaStage(ctx, func() error { return nil }, func() error { attempts++; return syscall.Errno(32) })
		var diagnostic *StagePublishError
		if attempts != 1 || !errors.Is(err, context.Canceled) || errors.As(err, &diagnostic) || time.Since(start) != 25*time.Millisecond {
			t.Fatalf("rename after cancellation: attempts=%d err=%v", attempts, err)
		}
		err = publishDeltaStage(ctx, func() error { t.Fatal("checked after cancellation"); return nil }, func() error { t.Fatal("renamed after cancellation"); return nil })
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}

func TestWindowsDeltaStageRenameDoesNotRetryChangedIdentity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := 0
		changed := failure("path_invalid", nil)
		err := publishDeltaStage(t.Context(), func() error {
			if attempts != 0 {
				return changed
			}
			return nil
		}, func() error { attempts++; return syscall.Errno(5) })
		if err != changed || attempts != 1 {
			t.Fatalf("new directory passed rename: attempts=%d, err=%v", attempts, err)
		}
	})
}
