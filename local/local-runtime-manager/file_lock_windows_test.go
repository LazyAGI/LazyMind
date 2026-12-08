package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRuntimeStateReplacementWaitsForReader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime-state.json")
	if err := writeRuntimeState(path, RuntimeState{OverallStatus: "ready"}); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// os.Open on Windows denies delete sharing until the reader closes.
	released := make(chan struct{})
	time.AfterFunc(100*time.Millisecond, func() {
		reader.Close()
		close(released)
	})
	err = writeRuntimeState(path, RuntimeState{OverallStatus: "stopped"})
	<-released
	if err != nil {
		t.Fatal(err)
	}
	state, err := readRuntimeState(path)
	if err != nil || state.OverallStatus != "stopped" {
		t.Fatalf("state after releasing reader: %q, %v", state.OverallStatus, err)
	}
}
