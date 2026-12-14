package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestRuntimeStateReplacementWithOpenReader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime-state.json")
	before := RuntimeState{Version: 1, OverallStatus: "starting"}
	after := RuntimeState{Version: 1, OverallStatus: "ready"}
	if err := writeRuntimeState(path, before); err != nil {
		t.Fatal(err)
	}
	reader, err := openRuntimeState(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if err := writeRuntimeState(path, after); err != nil {
		t.Fatalf("replace state while an earlier snapshot is open: %v", err)
	}
	var retained RuntimeState
	if err := json.NewDecoder(reader).Decode(&retained); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(retained, before) {
		t.Fatalf("reader lost its complete snapshot: got %+v, want %+v", retained, before)
	}
	current, err := readRuntimeState(path)
	if err != nil || !reflect.DeepEqual(current, after) {
		t.Fatalf("new reader did not see replacement: got %+v, err %v", current, err)
	}
}

func TestReadRuntimeStatePreservesMissingFileError(t *testing.T) {
	_, err := readRuntimeState(filepath.Join(t.TempDir(), "missing.json"))
	if !os.IsNotExist(err) {
		t.Fatalf("expected missing file error, got %v", err)
	}
}
