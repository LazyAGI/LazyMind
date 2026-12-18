//go:build windows && lazymind_manual_installer_repair

package main

import (
	"errors"
	"slices"
	"testing"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

func TestWindowsStartupPrefersCompleteTargetOfPreparedCDC(t *testing.T) {
	unproven := errors.New("target has not been fully installed")
	cacheMissing := errors.New("cached worker unavailable")
	cannotStart := errors.New("cached worker could not start")
	for _, tc := range []struct {
		name, file, release             string
		preparedErr, resumeErr, wantErr error
		attempted                       bool
		wantCalls                       []string
	}{
		{"CDC source resumes in-flight transaction", "offer.cdc-manifest.json.gz", "source", nil, errWindowsResumeStarted, errWindowsResumeStarted, true, []string{"resume"}},
		{"CDC prepared target", "offer.cdc-manifest.json.gz", "target", nil, errWindowsResumeStarted, nil, true, []string{"prepared"}},
		{"CDC target still incomplete", "offer.cdc-manifest.json.gz", "target", unproven, errWindowsResumeStarted, errWindowsResumeStarted, true, []string{"prepared", "resume"}},
		{"CDC cannot relaunch worker", "offer.cdc-manifest.json.gz", "target", unproven, cannotStart, cannotStart, true, []string{"prepared", "resume"}},
		{"no cache allows full recovery", "offer.cdc-manifest.json.gz", "target", unproven, cacheMissing, nil, false, []string{"prepared", "resume", "full"}},
		{"retired archive cannot resume a file switch", "offer.delta.zip", "source", nil, errWindowsResumeStarted, nil, true, []string{"full"}},
		{"guarded installer keeps recovery order", "offer.guarded.exe", "target", nil, cacheMissing, nil, false, []string{"resume", "full"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &desktopupdate.NativeRecord{PackagePath: tc.file, SourceReleaseID: "source", TargetReleaseID: "target"}
			var calls []string
			err := recoverWindowsStartup(r, tc.release, func() error {
				calls = append(calls, "prepared")
				return tc.preparedErr
			}, func() (bool, error) {
				calls = append(calls, "resume")
				return tc.attempted, tc.resumeErr
			}, func() error {
				calls = append(calls, "full")
				return nil
			})
			if err != tc.wantErr || !slices.Equal(calls, tc.wantCalls) {
				t.Fatalf("recovery calls %v, error %v; want %v, %v", calls, err, tc.wantCalls, tc.wantErr)
			}
		})
	}
}
