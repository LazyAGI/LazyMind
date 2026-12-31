//go:build !windows

package main

import (
	"context"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"
)

func localUpdateSystemVersion(ctx context.Context) (string, error) {
	if runtime.GOOS != "darwin" {
		return "", updateStateFailure("unsupported_storage")
	}
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	raw, err := exec.CommandContext(bounded, "/usr/bin/sw_vers", "-productVersion").Output()
	if err != nil {
		return "", updateStateFailure("system_unknown")
	}
	version := regexp.MustCompile(`[0-9]+\.[0-9]+(?:\.[0-9]+)?`).FindString(string(raw))
	if strings.Count(version, ".") == 1 {
		version += ".0"
	}
	if version == "" {
		return "", updateStateFailure("system_unknown")
	}
	return version, nil
}

func hideUpdateConsole(_ *exec.Cmd) {}
