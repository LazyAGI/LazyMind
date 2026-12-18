package desktopupdate

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// The native release's allocated app size excludes ZIP-only AppleDouble records.
const MacArchiveMetadataAllowance = 64 << 20

func ExtractMacInstallZIP(ctx context.Context, archive, destination string, limit int64) error {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer z.Close()
	if err := validateMacArchive(ctx, z.File, limit, nil); err != nil {
		return err
	}
	return exec.CommandContext(ctx, "/usr/bin/ditto", "-x", "-k", archive, destination).Run()
}

// When requested, collect only files materialized by ditto. AppleDouble
// metadata belongs to its owner and is not a separate file in the bundle.
func validateMacArchive(ctx context.Context, entries []*zip.File, limit int64, payload map[string]*zip.File) error {
	invalid := errors.New("invalid Mac install ZIP")
	if limit <= 0 {
		return invalid
	}
	const root = "LazyMind.app"
	fold := cases.Fold()
	keyFor := func(name string) string { return norm.NFD.String(fold.String(name)) }
	seen := map[string]bool{}
	links := map[string]string{}
	owners := map[string]bool{}
	var size uint64
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := strings.TrimSuffix(entry.Name, "/")
		key := keyFor(name)
		if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00") ||
			seen[key] || entry.UncompressedSize64 > uint64(limit)-size {
			return invalid
		}
		seen[key] = true
		size += entry.UncompressedSize64
		side := strings.HasPrefix(name, "__MACOSX/") || name == "__MACOSX"
		appPath := strings.TrimPrefix(name, "__MACOSX/")
		inApp := appPath == root || strings.HasPrefix(appPath, root+"/")
		if side && entry.Mode().Type() == os.ModeDir && entry.UncompressedSize64 == 0 && (name == "__MACOSX" || inApp) {
			continue
		}
		base := filepath.Base(appPath)
		if strings.HasPrefix(base, "._") && entry.Mode().IsRegular() {
			r, err := entry.Open()
			if err != nil {
				return err
			}
			var magic [4]byte
			_, err = io.ReadFull(r, magic[:])
			_ = r.Close()
			if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
				return err
			}
			if magic == [4]byte{0, 5, 0x16, 7} {
				// ditto applies sidecars to the owner, including those outside
				// the app under __MACOSX or next to the application root.
				plain := strings.TrimPrefix(base, "._")
				if plain == "" || plain == "." || plain == ".." {
					return invalid
				}
				owner := filepath.Join(filepath.Dir(appPath), plain)
				if owner != root && !strings.HasPrefix(owner, root+"/") || owners[keyFor(owner)] {
					return invalid
				}
				owners[keyFor(owner)] = true
				continue
			}
		}
		if side || !inApp {
			return invalid
		}
		if payload != nil {
			payload[norm.NFD.String(name)] = entry
		}
		if entry.Mode()&os.ModeSymlink != 0 {
			r, err := entry.Open()
			if err != nil {
				return err
			}
			raw, err := io.ReadAll(io.LimitReader(r, 4097))
			_ = r.Close()
			target := string(raw)
			if err != nil || target == "" || len(raw) > 4096 || !utf8.Valid(raw) || filepath.IsAbs(target) || strings.ContainsAny(target, "\\:\x00") {
				return invalid
			}
			links[key] = keyFor(target)
		} else if !entry.FileInfo().IsDir() && !entry.Mode().IsRegular() {
			return invalid
		}
	}
	for owner := range owners {
		if !seen[owner] {
			return invalid
		}
	}
	for name := range seen {
		for parent := filepath.Dir(name); parent != "."; parent = filepath.Dir(parent) {
			if _, isLink := links[parent]; isLink {
				return invalid
			}
		}
	}
	for name := range links {
		if !internalLink(name, keyFor(root), links) {
			return invalid
		}
	}
	return nil
}

func internalLink(name, root string, links map[string]string) bool {
	pending := strings.Split(name, "/")
	var stack []string
	hops := 0
	for len(pending) > 0 {
		part := pending[0]
		pending = pending[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			if len(stack) <= 1 {
				return false
			}
			stack = stack[:len(stack)-1]
			continue
		}
		stack = append(stack, part)
		if stack[0] != root {
			return false
		}
		if target, ok := links[strings.Join(stack, "/")]; ok {
			hops++
			if hops > 64 {
				return false
			}
			stack = stack[:len(stack)-1]
			pending = append(strings.Split(target, "/"), pending...)
		}
	}
	return len(stack) != 0
}
