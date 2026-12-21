//go:build !windows

package main

import (
	"context"
	"errors"
	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

func pinStartupManifest(context.Context, RuntimePaths, string) (func(), error) {
	return nil, errors.ErrUnsupported
}

func startupManifestBusy(error) bool { return false }

func readPinnedWindowsIdentity(context.Context, RuntimePaths, *desktopupdate.NativeRecord, string) (desktopupdate.Config, error) {
	return desktopupdate.Config{}, errors.ErrUnsupported
}

func verifyWindowsStartupIndependently(context.Context, RuntimePaths, string, string) (desktopupdate.Config, error) {
	return desktopupdate.Config{}, errors.ErrUnsupported
}
