//go:build !windows

package winfile

func IsSharingViolation(error) bool {
	return false
}

func retryableFilesystemError(error) bool {
	return false
}
