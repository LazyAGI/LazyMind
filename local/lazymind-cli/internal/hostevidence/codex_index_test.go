package hostevidence

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const indexParent = "01a22fa2-607a-7171-b096-554ecf78ddb2"
const indexChild = "01a24f5a-a281-7330-a08d-0de18a79f8b5"
const indexOther = "01a24f5a-a281-7330-a08d-0de18a79f8b6"

func indexedTraceFixture(t *testing.T) (string, string, string) {
	t.Helper()
	root := t.TempDir()
	var parentDir, childDir string
	for _, id := range []string{indexParent, indexChild} {
		ms, _ := strconv.ParseInt(strings.ReplaceAll(id[:13], "-", ""), 16, 64)
		dir := filepath.Join(root, "sessions", time.UnixMilli(ms).UTC().Format("2006/01/02"))
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if id == indexParent {
			parentDir = dir
		} else {
			childDir = dir
		}
	}
	parent := filepath.Join(parentDir, "rollout-test-"+indexParent+".jsonl")
	child := filepath.Join(childDir, "rollout-test-"+indexChild+".jsonl")
	header := `{"type":"session_meta","payload":{"id":"` + indexParent + `"}}` + "\n"
	if err := os.WriteFile(parent, []byte(header+nativeSpawn(indexChild)), 0600); err != nil {
		t.Fatal(err)
	}
	raw := strings.ReplaceAll(traceFixture(t, indexParent, "attempt", nil, true), `"id":"child"`, `"id":"`+indexChild+`"`)
	if err := os.WriteFile(child, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	return root, parent, child
}
func nativeSpawn(id string) string {
	raw, _ := json.Marshal(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "item_completed", "item": map[string]any{"type": "SubAgentActivity", "kind": "started", "agent_path": "/root/worker", "agent_thread_id": id}}})
	return string(raw) + "\n"
}
func TestIndexedNativeLookupSkipsHistoricalTranscriptsAndRejectsNewAmbiguity(t *testing.T) {
	root, parent, _ := indexedTraceFixture(t)
	old := filepath.Join(root, "sessions", "2020", "01", "01")
	if err := os.MkdirAll(old, 0700); err != nil {
		t.Fatal(err)
	}
	for i := range 1500 {
		if err := os.WriteFile(filepath.Join(old, fmt.Sprintf("unrelated-%d.jsonl", i)), []byte("not metadata\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		e, err := ReadCodex(t.Context(), root, indexParent, "/root/worker", "run", "attempt")
		if err != nil || e.TraceID != indexChild {
			t.Fatalf("lookup: %v %+v", err, e)
		}
	}
	f, err := os.OpenFile(parent, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(nativeSpawn(indexOther))
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReadCodex(t.Context(), root, indexParent, "/root/worker", "run", "attempt"); err == nil {
		t.Fatal("cached alias hid a second native worker")
	}
}
func TestIndexedNativeLookupRejectsReplacedOrUnboundTrace(t *testing.T) {
	for _, kind := range []string{"parent", "registration", "worker", "contract", "continued"} {
		t.Run(kind, func(t *testing.T) {
			root, parent, child := indexedTraceFixture(t)
			if _, err := ReadCodex(t.Context(), root, indexParent, "/root/worker", "run", "attempt"); err != nil {
				t.Fatal(err)
			}
			path := child
			if kind == "parent" || kind == "registration" {
				path = parent
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "parent":
				raw = []byte(strings.ReplaceAll(string(raw), indexParent, indexOther))
			case "registration":
				// A same-inode rewrite followed by growth must not retain the old
				// alias binding just because the incremental offset still fits.
				raw = []byte(strings.ReplaceAll(string(raw), indexChild, indexOther) + `{"type":"event_msg","payload":{"type":"task_complete"}}` + "\n")
			case "worker":
				raw = []byte(strings.ReplaceAll(string(raw), indexChild, indexOther))
			case "contract":
				raw = []byte(strings.ReplaceAll(string(raw), "attempt", "foreign-attempt"))
			case "continued":
				raw = append(raw, []byte(`{"type":"event_msg","payload":{"type":"task_started"}}`+"\n")...)
			}
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := ReadCodex(t.Context(), root, indexParent, "/root/worker", "run", "attempt"); err == nil {
				t.Fatal("stale index accepted mismatched or extended evidence")
			}
		})
	}
}

func TestNativeIndexFindsResumedParentAndRefreshesChangedDirectories(t *testing.T) {
	root, parent, child := indexedTraceFixture(t)
	index := newCodexTraceIndex()
	if _, _, err := index.workerPath(t.Context(), root, indexParent, "/root/worker"); err != nil {
		t.Fatal(err)
	}
	// Codex can retain its logical parent ID while moving the active transcript
	// to a later date with a physical rollout suffix.
	resumedDir := filepath.Join(root, "sessions", "2026", "12", "08")
	if err := os.MkdirAll(resumedDir, 0700); err != nil {
		t.Fatal(err)
	}
	resumed := filepath.Join(resumedDir, "rollout-resumed-"+indexParent+"_"+indexOther+".jsonl")
	raw, err := os.ReadFile(parent)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(resumed, raw, 0600); err != nil {
		t.Fatal(err)
	}
	header := strings.SplitN(string(raw), "\n", 2)[0] + "\n"
	if err := os.WriteFile(parent, []byte(header), 0600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		path, id, err := index.workerPath(t.Context(), root, indexParent, "/root/worker")
		if err != nil || path != child || id != indexChild {
			t.Fatalf("resumed registry lost: %s %v", id, err)
		}
	}
	// A duplicate transcript created after the cache was primed must be noticed.
	childBytes, err := os.ReadFile(child)
	if err != nil {
		t.Fatal(err)
	}
	duplicate := filepath.Join(filepath.Dir(child), "rollout-copy-"+indexChild+".jsonl")
	if err := os.WriteFile(duplicate, childBytes, 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := index.workerPath(t.Context(), root, indexParent, "/root/worker"); err == nil {
		t.Fatal("cached filenames hid an ambiguous native trace")
	}
}

func TestNativeIndexRejectsAmbiguityWithoutDirectoryTimestampChange(t *testing.T) {
	root, _, child := indexedTraceFixture(t)
	index := newCodexTraceIndex()
	if _, _, err := index.workerPath(t.Context(), root, indexParent, "/root/worker"); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(child)
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(child)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rollout-copy-"+indexChild+".jsonl"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	// Directory timestamps are not a portable change token. Reproduce a stale
	// timestamp without a sleep or dependence on filesystem clock resolution.
	if err := os.Chtimes(dir, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := index.workerPath(t.Context(), root, indexParent, "/root/worker"); err == nil {
		t.Fatal("unchanged directory timestamp hid ambiguous native evidence")
	}
}
