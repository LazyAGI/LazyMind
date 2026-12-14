//go:build windows

package winfile

import (
	"errors"

	"golang.org/x/sys/windows"
)

// IsSharingViolation reports whether Windows refused access due to another handle's share mode.
func IsSharingViolation(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

func retryableFilesystemError(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		IsSharingViolation(err) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION) ||
		errors.Is(err, windows.ERROR_DIR_NOT_EMPTY) ||
		errors.Is(err, windows.ERROR_ALREADY_EXISTS) ||
		errors.Is(err, windows.ERROR_FILE_EXISTS)
}
