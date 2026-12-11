package main

import (
	"archive/zip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/pythonpayload"
	"golang.org/x/sys/windows"
)

const legacyRuntime = "resources/runtime/"
const legacyPythonArchive = legacyRuntime + "python-runtime.zip"

func isLegacyPythonConfig(name string) bool {
	switch name {
	case legacyRuntime + "deps/python/algorithm/pyvenv.cfg",
		legacyRuntime + "deps/python/auth-service/pyvenv.cfg",
		legacyRuntime + "deps/python/channel-gateway/pyvenv.cfg":
		return true
	}
	return false
}

func protectedProgramManifest(extracted string, payload []payloadFile) (payloadManifest, error) {
	manifest := payloadManifest{Version: 1, Files: slices.Clone(payload)}
	manifest.PythonConfigs = make(map[string][]byte)
	for _, expected := range payload {
		if !isLegacyPythonConfig(expected.Path) {
			continue
		}
		if expected.Size > 64<<10 {
			return manifest, fmt.Errorf("oversized bundled Python configuration: %s", expected.Path)
		}
		file, err := openVerifiedFreshFile(filepath.Join(extracted, filepath.FromSlash(expected.Path)), expected, windows.GENERIC_READ)
		if err != nil {
			return manifest, err
		}
		data, err := io.ReadAll(io.NewSectionReader(file, 0, expected.Size))
		closeErr := file.Close()
		if err := errors.Join(err, closeErr); err != nil {
			return manifest, err
		}
		manifest.PythonConfigs[expected.Path] = data
	}
	index := slices.IndexFunc(payload, func(entry payloadFile) bool { return entry.Path == legacyPythonArchive })
	if index < 0 {
		return manifest, nil
	}
	expected := payload[index]
	file, err := openVerifiedFreshFile(filepath.Join(extracted, filepath.FromSlash(expected.Path)), expected, windows.GENERIC_READ)
	if err != nil {
		return manifest, err
	}
	defer file.Close()
	archive, err := zip.NewReader(file, expected.Size)
	if err != nil {
		return manifest, err
	}
	seen := make(map[string]bool, len(payload))
	for _, entry := range payload {
		seen[strings.ToLower(entry.Path)] = true
	}
	for _, entry := range archive.File {
		rel := strings.TrimSuffix(entry.Name, "/")
		if !fs.ValidPath(rel) || strings.ContainsAny(rel, "\\:\x00") ||
			!(rel == "deps/python" || strings.HasPrefix(rel, "deps/python/") || rel == "runtimes/python" || strings.HasPrefix(rel, "runtimes/python/")) {
			return manifest, fmt.Errorf("invalid bundled Python entry: %s", entry.Name)
		}
		if entry.FileInfo().IsDir() {
			continue
		}
		name := legacyRuntime + rel
		key := strings.ToLower(name)
		if !entry.Mode().IsRegular() || !legacyProgramEntry(filepath.FromSlash(name)) || seen[key] {
			return manifest, fmt.Errorf("invalid or duplicate bundled Python file: %s", name)
		}
		body, err := entry.Open()
		if err != nil {
			return manifest, err
		}
		hash := sha256.New()
		var size int64
		if isLegacyPythonConfig(name) {
			var raw []byte
			raw, err = io.ReadAll(io.LimitReader(body, (64<<10)+1))
			if len(raw) > 64<<10 {
				err = errors.New("oversized bundled Python configuration")
			}
			manifest.PythonConfigs[name] = raw
			size = int64(len(raw))
			_, _ = hash.Write(raw)
		} else {
			size, err = io.Copy(hash, body)
		}
		closeErr := body.Close()
		if err != nil || closeErr != nil || uint64(size) != entry.UncompressedSize64 {
			return manifest, errors.Join(fmt.Errorf("read bundled Python entry: %s", name), err, closeErr)
		}
		manifest.Files = append(manifest.Files, payloadFile{Path: name, Size: size, SHA256: fmt.Sprintf("%x", hash.Sum(nil))})
		seen[key] = true
	}
	return manifest, nil
}

func legacyPythonAlternatives(app string, manifest payloadManifest) ([]payloadFile, error) {
	known := make(map[string]payloadFile, len(manifest.Files))
	for _, entry := range manifest.Files {
		known[entry.Path] = entry
	}
	files := manifest.Files
	for cfg, raw := range manifest.PythonConfigs {
		expected, exists := known[cfg]
		if !exists || !isLegacyPythonConfig(cfg) || !legacyProgramEntry(filepath.FromSlash(cfg)) ||
			int64(len(raw)) != expected.Size || fmt.Sprintf("%x", sha256.Sum256(raw)) != expected.SHA256 {
			return nil, fmt.Errorf("invalid bundled Python configuration proof: %s", cfg)
		}
		content, home, err := pythonpayload.RelocatedWindowsConfig(raw, filepath.Join(app, "resources", "runtime", "runtimes", "python"))
		if err != nil {
			continue
		}
		files = append(files, payloadFile{Path: cfg, Size: int64(len(content)), SHA256: fmt.Sprintf("%x", sha256.Sum256(content))})
		bin := legacyRuntime + "runtimes/python/" + filepath.Base(home)
		for _, entry := range manifest.Files {
			base := path.Base(entry.Path)
			if path.Dir(entry.Path) == bin && (base == "python.exe" || base == "pythonw.exe" || strings.HasSuffix(strings.ToLower(base), ".dll")) {
				entry.Path = path.Join(path.Dir(cfg), "Scripts", base)
				files = append(files, entry)
			}
		}
	}
	archive, hasArchive := known[legacyPythonArchive]
	if !hasArchive {
		return files, nil
	}
	marker := legacyRuntime + ".python-runtime-ready"
	name := filepath.Join(app, filepath.FromSlash(marker))
	if err := noReparsePath(name); err != nil {
		return nil, err
	}
	file, err := os.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return files, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, 128))
	if err != nil {
		return nil, err
	}
	sizeText, timeText, ok := strings.Cut(strings.TrimSuffix(string(raw), "\n"), ":")
	size, sizeErr := strconv.ParseInt(sizeText, 10, 64)
	stamp, timeErr := strconv.ParseInt(timeText, 10, 64)
	if ok && sizeErr == nil && timeErr == nil && size == archive.Size && stamp > 0 && len(raw) < 128 {
		files = append(files, payloadFile{Path: marker, Size: int64(len(raw)), SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))})
	}
	return files, nil
}

// Warmup publishes fresh Python roots. Reject any unowned contents before
// moving the old program and remove only the verified empty directories later.
func legacyPythonDirectories(app string, payload []payloadFile, owned []uninstallObject) ([]uninstallObject, error) {
	if !slices.ContainsFunc(payload, func(entry payloadFile) bool { return entry.Path == legacyPythonArchive }) {
		return nil, nil
	}
	known := make(map[string]bool, len(owned))
	for _, entry := range owned {
		known[strings.ToLower(entry.Name)] = true
	}
	var dirs []uninstallObject
	for _, relative := range []string{legacyRuntime + "deps/python", legacyRuntime + "runtimes/python"} {
		root := filepath.Join(app, filepath.FromSlash(relative))
		err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
			if err != nil {
				if name == root && errors.Is(err, fs.ErrNotExist) {
					return fs.SkipAll
				}
				return err
			}
			rel, err := filepath.Rel(app, name)
			if err != nil {
				return err
			}
			if !entry.IsDir() {
				if name != root && known[strings.ToLower(rel)] {
					return nil
				}
				return fmt.Errorf("existing file prevents safely replacing the bundled Python runtime: %s", name)
			}
			id, err := directoryIdentity(name)
			if err != nil {
				return err
			}
			dirs = append(dirs, uninstallObject{Name: rel, ID: id, Dir: true})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	slices.Reverse(dirs)
	return dirs, nil
}
