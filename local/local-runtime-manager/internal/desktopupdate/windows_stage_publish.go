package desktopupdate

import (
	"context"
	"errors"
	"syscall"
	"time"
)

// StagePublishError describes a failed final Windows stage rename. Retries
// counts additional rename attempts, excluding the first. The displayed error
// contains no filesystem path, even when the underlying error does.
type StagePublishError struct {
	Win32Code uint32
	Retries   int
	cause     error
}

func (*StagePublishError) Error() string   { return "publish_delta_stage" }
func (e *StagePublishError) Unwrap() error { return e.cause }

func publishDeltaStage(ctx context.Context, checkSource, rename func() error) error {
	const accessDenied, sharingViolation = syscall.Errno(5), syscall.Errno(32)
	for retries := 0; ; retries++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := checkSource(); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		err := rename()
		if err == nil {
			return nil
		}
		var code syscall.Errno
		if !errors.As(err, &code) {
			return err
		}
		if retries == 4 || (code != accessDenied && code != sharingViolation) {
			return &StagePublishError{Win32Code: uint32(code), Retries: retries, cause: err}
		}
		if err := waitForRetry(ctx, (100*time.Millisecond)<<retries); err != nil {
			return err
		}
	}
}
