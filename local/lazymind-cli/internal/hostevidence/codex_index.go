package hostevidence

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"regexp"
	"sync"
)

var codexTraces = newCodexTraceIndex()
var nativeThreadID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

type codexTraceIndex struct {
	mu      sync.Mutex
	parents map[string]*parentTraceIndex
	files   rolloutFileIndex
}
type parentTraceIndex struct {
	gate    chan struct{}
	file    os.FileInfo
	offset  int64
	workers map[string]map[string]traceBinding
}

type traceBinding struct {
	offset int64
	length int
	digest [32]byte
}

func newCodexTraceIndex() *codexTraceIndex {
	return &codexTraceIndex{parents: map[string]*parentTraceIndex{}}
}

// Locate only native parent transcripts, then bind the alias through their
// recorded worker registrations. Resumed/forked parent transcripts can coexist;
// repeated registrations of the same worker are not different workers.
func (idx *codexTraceIndex) workerPath(ctx context.Context, profile, parent, worker string) (string, string, error) {
	paths, err := idx.files.paths(ctx, profile, parent)
	if err != nil {
		return "", "", err
	}
	matches := map[string]bool{}
	for _, path := range paths {
		ids, err := idx.registeredWorkers(ctx, path, parent, worker)
		if err != nil {
			return "", "", err
		}
		for _, id := range ids {
			matches[id] = true
		}
	}
	if len(matches) != 1 {
		return "", "", errors.New("native worker trace is missing or ambiguous")
	}
	for id := range matches {
		paths, err := idx.files.paths(ctx, profile, id)
		if err != nil {
			return "", "", err
		}
		if len(paths) != 1 {
			return "", "", errors.New("native worker trace is missing or ambiguous")
		}
		return paths[0], id, nil
	}
	return "", "", errors.New("native worker trace is unavailable")
}

func (idx *codexTraceIndex) registeredWorkers(ctx context.Context, parentPath, parent, worker string) ([]string, error) {
	idx.mu.Lock()
	cache := idx.parents[parentPath]
	if cache == nil {
		// An evicted entry is rebuilt from native records, never trusted on disk.
		if len(idx.parents) >= 16 {
			for key := range idx.parents {
				delete(idx.parents, key)
				break
			}
		}
		cache = &parentTraceIndex{gate: make(chan struct{}, 1)}
		idx.parents[parentPath] = cache
	}
	idx.mu.Unlock()
	select {
	case cache.gate <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-cache.gate }()
	f, err := os.Open(parentPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > 256<<20 {
		return nil, errors.New("native parent trace exceeds index limit")
	}
	if cache.file == nil || !os.SameFile(cache.file, info) || info.Size() < cache.offset ||
		(info.Size() == cache.offset && !info.ModTime().Equal(cache.file.ModTime())) {
		cache.offset = 0
		cache.workers = map[string]map[string]traceBinding{}
	}
	// Always verify the native parent identity, even on an index hit.
	header, err := bufio.NewReader(io.LimitReader(f, 128<<10)).ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	var first record
	var meta struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(header, &first) != nil || first.Type != "session_meta" || json.Unmarshal(first.Payload, &meta) != nil || meta.ID != parent {
		return nil, errors.New("native parent ownership changed")
	}
	if cache.offset == 0 {
		cache.offset = int64(len(header))
	}
	if _, err = f.Seek(cache.offset, io.SeekStart); err != nil {
		return nil, err
	}
	reader := bufio.NewReader(io.LimitReader(f, info.Size()-cache.offset))
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		line, readErr := reader.ReadBytes('\n')
		if readErr == io.EOF {
			break
		} // The host may still be appending its last record.
		if readErr != nil {
			return nil, readErr
		}
		if len(line) > 16<<20 {
			return nil, errors.New("native parent record exceeds index limit")
		}
		var row record
		if json.Unmarshal(line, &row) != nil {
			return nil, errors.New("invalid native parent record")
		}
		if row.Type == "event_msg" {
			var event struct {
				Type string `json:"type"`
				Item struct {
					Type   string `json:"type"`
					Kind   string `json:"kind"`
					Path   string `json:"agent_path"`
					Thread string `json:"agent_thread_id"`
				} `json:"item"`
			}
			if json.Unmarshal(row.Payload, &event) != nil {
				return nil, errors.New("invalid native parent event")
			}
			if event.Type == "item_completed" && event.Item.Type == "SubAgentActivity" && event.Item.Kind == "started" {
				item := event.Item
				if !nativeThreadID.MatchString(item.Thread) || item.Path == "" {
					return nil, errors.New("invalid native worker identity")
				}
				if cache.workers[item.Path] == nil {
					cache.workers[item.Path] = map[string]traceBinding{}
				}
				cache.workers[item.Path][item.Thread] = traceBinding{offset: cache.offset, length: len(line), digest: sha256.Sum256(line)}
				if len(cache.workers) > 4096 {
					return nil, errors.New("native parent worker index exceeds limit")
				}
			}
		}
		cache.offset += int64(len(line))
	}
	cache.file = info
	matches := map[string]bool{}
	for path, ids := range cache.workers {
		for id, binding := range ids {
			if path == worker || id == worker {
				// The append-only native index is a locator, not evidence. Recheck
				// the selected parent registration as well as the child's full trace.
				line := make([]byte, binding.length)
				if _, err := f.ReadAt(line, binding.offset); err != nil {
					return nil, err
				}
				if sha256.Sum256(line) != binding.digest {
					return nil, errors.New("native worker registration changed")
				}
				matches[id] = true
			}
		}
	}
	ids := make([]string, 0, len(matches))
	for id := range matches {
		ids = append(ids, id)
	}
	return ids, nil
}
