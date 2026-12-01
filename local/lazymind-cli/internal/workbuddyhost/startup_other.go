//go:build !darwin && !windows

package workbuddyhost

import "context"

// WorkBuddy desktop integration is supported on macOS and Windows.
func configureDesktopStartup(context.Context, string, int, bool) error { return nil }

func checkDesktopStartup(context.Context, string, int) error { return nil }

func prepareDesktopStartup(context.Context, string, string, int) (func(context.Context) error, error) {
	return nil, nil
}

func readDesktopStartupPort(context.Context) (string, error) { return "", nil }
