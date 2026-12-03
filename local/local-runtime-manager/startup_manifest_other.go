//go:build !windows

package main

import (
	"context"
	"errors"
)

func pinStartupManifest(context.Context, RuntimePaths, string) (func(), error) {
	return nil, errors.ErrUnsupported
}

func startupManifestBusy(error) bool { return false }
