package hostevidence

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

var rolloutName = regexp.MustCompile(`^rollout-.*-([0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12})(?:_[0-9a-f-]{36})?\.jsonl$`)
var dateDirectory = regexp.MustCompile(`^\d{2,4}$`)

type rolloutDirectory struct {
	info  os.FileInfo
	paths map[string][]string
}

// Cache directory listings, never trace contents or ownership decisions. Native
// resumes can change the rollout date/path, so UUID timestamps are not locators.
// Stable day directories cost one stat; only changed days enumerate filenames.
type rolloutFileIndex struct {
	mu   sync.Mutex
	days map[string]rolloutDirectory
}

func (idx *rolloutFileIndex) paths(ctx context.Context, profile, id string) ([]string, error) {
	if !nativeThreadID.MatchString(id) {
		return nil, errors.New("native UUIDv7 thread identity is required")
	}
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.days == nil {
		idx.days = map[string]rolloutDirectory{}
	}
	root := filepath.Join(profile, "sessions")
	var paths []string
	visited := 0
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return walkErr
		}
		if path == root {
			return nil
		}
		if !entry.IsDir() {
			return nil
		}
		if !dateDirectory.MatchString(entry.Name()) {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if len(strings.Split(rel, string(filepath.Separator))) < 3 {
			return nil
		}
		visited++
		if visited > 4096 {
			return errors.New("native rollout directory count exceeds lookup limit")
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		day, found := idx.days[path]
		if !found || !os.SameFile(day.info, info) || !day.info.ModTime().Equal(info.ModTime()) {
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			entries, err := f.ReadDir(8193)
			_ = f.Close()
			if err != nil && err != io.EOF {
				return err
			}
			if len(entries) > 8192 {
				return errors.New("native rollout directory exceeds lookup limit")
			}
			day = rolloutDirectory{info: info, paths: map[string][]string{}}
			for _, file := range entries {
				if !file.Type().IsRegular() {
					continue
				}
				match := rolloutName.FindStringSubmatch(file.Name())
				if match != nil {
					day.paths[match[1]] = append(day.paths[match[1]], filepath.Join(path, file.Name()))
				}
			}
			if len(idx.days) >= 4096 && !found {
				// Bounding the cache does not discard evidence: an evicted listing
				// is reconstructed from the host filesystem on the next lookup.
				for key := range idx.days {
					delete(idx.days, key)
					break
				}
			}
			idx.days[path] = day
		}
		paths = append(paths, day.paths[id]...)
		return filepath.SkipDir
	})
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, errors.New("native thread trace is missing")
	}
	return paths, nil
}
