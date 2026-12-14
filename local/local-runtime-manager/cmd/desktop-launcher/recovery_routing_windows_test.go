//go:build windows && lazymind_manual_installer_repair

package main

import (
	"errors"
	"slices"
	"testing"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

func TestWindowsStartupPrefersCompleteTargetOfPreparedDelta(t *testing.T) {
	unproven := errors.New("target has not been fully installed")
	cacheMissing := errors.New("cached worker unavailable")
	cannotStart := errors.New("cached worker could not start")
	for _, tc := range []struct {
		name, file, release             string
		preparedErr, resumeErr, wantErr error
		attempted                       bool
		wantCalls                       []string
	}{
		{"verified target with usable worker", "offer.delta.zip", "target", nil, errWindowsResumeStarted, nil, true, []string{"prepared"}},
		{"incomplete target resumes delta", "offer.delta.zip", "target", unproven, errWindowsResumeStarted, errWindowsResumeStarted, true, []string{"prepared", "resume"}},
		{"source resumes delta", "offer.delta.zip", "source", nil, errWindowsResumeStarted, errWindowsResumeStarted, true, []string{"resume"}},
		{"no cache allows full recovery", "offer.delta.zip", "target", unproven, cacheMissing, nil, false, []string{"prepared", "resume", "full"}},
		{"failed worker launch stays visible", "offer.delta.zip", "target", unproven, cannotStart, cannotStart, true, []string{"prepared", "resume"}},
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
