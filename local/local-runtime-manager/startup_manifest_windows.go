package main

import (
	"context"
	"errors"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
	"golang.org/x/sys/windows"
)

func pinStartupManifest(ctx context.Context, paths RuntimePaths, expected string) (func(), error) {
	return desktopupdate.PinWindowsManifest(ctx, paths.ResourcesRoot, expected)
}

func startupManifestBusy(err error) bool { return errors.Is(err, windows.ERROR_SHARING_VIOLATION) }
