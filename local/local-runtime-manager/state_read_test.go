package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRuntimeStateReaderAllowsAtomicReplacement(t *testing.T) {
	for _, longPath := range []bool{false, true} {
		name := "ordinary path"
		if longPath {
			name = "long path"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if longPath {
				for range 6 {
					dir = filepath.Join(dir, strings.Repeat("nested", 7))
				}
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(dir, "runtime-state.json")
			before := RuntimeState{OverallStatus: "ready"}
			if err := writeRuntimeState(path, before); err != nil {
				t.Fatal(err)
			}
			reader, err := openRuntimeStateFile(path)
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			if err := writeRuntimeState(path, RuntimeState{OverallStatus: "stopped"}); err != nil {
				t.Fatalf("open state reader blocked atomic replacement: %v", err)
			}
			current, err := readRuntimeState(path)
			if err != nil || current.OverallStatus != "stopped" {
				t.Fatalf("state after replacement = %q, %v", current.OverallStatus, err)
			}
			raw, err := io.ReadAll(reader)
			if err != nil {
				t.Fatal(err)
			}
			var snapshot RuntimeState
			if err := json.Unmarshal(raw, &snapshot); err != nil || snapshot.OverallStatus != before.OverallStatus {
				t.Fatalf("open reader lost its original state snapshot: %q, %v", snapshot.OverallStatus, err)
			}
		})
	}
}
