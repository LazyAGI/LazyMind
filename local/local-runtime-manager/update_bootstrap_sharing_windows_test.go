package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
	"golang.org/x/sys/windows"
)

func TestBootstrapStartupRetriesSharingViolation(t *testing.T) {
	f := newUpdateStateFixture(t)
	state, err := readRuntimeState(f.paths.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	actor, err := desktopupdate.CurrentProcessIdentity()
	if err != nil {
		t.Fatal(err)
	}
	expected := &RuntimeUpdateBootstrap{TransactionID: strings.Repeat("a", 32), Owner: state.OwnerToken, ReleaseID: "target", Actor: &actor}
	state.Config.UpdateBootstrap = expected
	state.OverallStatus = "ready"
	if err := writeRuntimeState(f.paths.StateFile, state); err != nil {
		t.Fatal(err)
	}

	name, err := windows.UTF16PtrFromString(f.paths.StateFile)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if handle != windows.InvalidHandle {
			_ = windows.CloseHandle(handle)
		}
	}()
	if _, err := readRuntimeState(f.paths.StateFile); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("exclusive handle did not block the state read: %v", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	diagnostics, report := io.Pipe()
	defer diagnostics.Close()
	done := make(chan error, 1)
	go func() {
		defer report.Close()
		got, err := waitForBootstrapStartup(ctx, f.paths, expected, report)
		if err == nil && (got == nil || got.OverallStatus != "ready") {
			err = fmt.Errorf("startup did not return the ready snapshot: %+v", got)
		}
		done <- err
	}()
	// The waiting message confirms the reader reached the conflict before the
	// test releases the handle. A premature return closes the pipe instead.
	if _, err := bufio.NewReader(diagnostics).ReadString('\n'); err != nil {
		t.Fatalf("startup did not wait for the sharing conflict: %v", <-done)
	}
	if err := windows.CloseHandle(handle); err != nil {
		t.Fatal(err)
	}
	handle = windows.InvalidHandle
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
