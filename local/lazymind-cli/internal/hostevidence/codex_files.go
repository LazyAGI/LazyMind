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
)

var rolloutName = regexp.MustCompile(`^rollout-.*-([0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12})(?:_[0-9a-f-]{36})?\.jsonl$`)
var dateDirectory = regexp.MustCompile(`^\d{2,4}$`)

// Inspect current filenames before accepting unique native evidence. Directory
// modification times are not reliable change tokens on every filesystem. This
// bounded lookup never opens unrelated transcripts; their contents are not read.
// Resumed transcripts may live on a different date than their logical UUID.
func rolloutPaths(ctx context.Context, profile, id string) ([]string, error) {
	if !nativeThreadID.MatchString(id) {
		return nil, errors.New("native UUIDv7 thread identity is required")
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
		for _, file := range entries {
			if !file.Type().IsRegular() {
				continue
			}
			match := rolloutName.FindStringSubmatch(file.Name())
			if match != nil && match[1] == id {
				paths = append(paths, filepath.Join(path, file.Name()))
			}
		}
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
