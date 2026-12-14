package main

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/storagepath"
	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/winfile"
)

const (
	pythonPayloadArchiveName = "python-runtime.zip"
	pythonPayloadMarkerName  = ".python-runtime-ready"
	pythonPayloadRenameWait  = 10 * time.Minute
)

var pythonPayloadRoots = []string{
	"runtimes/python",
	"deps/python",
}

type pythonPayloadProgress struct {
	Stage          string
	CompletedFiles int
	TotalFiles     int
	CompletedBytes uint64
	TotalBytes     uint64
	CompletedRoots int
	TotalRoots     int
	RetryAttempt   int
	RetryElapsed   time.Duration
}

type pythonPayloadProgressFunc func(pythonPayloadProgress)

// prepareBundledPythonRuntime expands the Windows installer payload on demand.
// macOS and portable builds continue to ship expanded Python trees, so a
// missing payload archive is intentionally a no-op.
func prepareBundledPythonRuntime(ctx context.Context, paths RuntimePaths, report pythonPayloadProgressFunc) error {
	archivePath := filepath.Join(paths.ResourcesRoot, pythonPayloadArchiveName)
	archiveIdentity, err := pythonPayloadIdentity(archivePath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect bundled Python payload: %w", err)
	}

	keepArchive, err := keepSignedPythonPayload(ctx, paths)
	if err != nil {
		return fmt.Errorf("verify identity before preparing bundled Python payload: %w", err)
	}

	markerPath := filepath.Join(paths.ResourcesRoot, pythonPayloadMarkerName)
	marker, markerErr := os.ReadFile(markerPath)
	if markerErr == nil && strings.TrimSpace(string(marker)) == archiveIdentity && pythonPayloadRootsExist(paths.ResourcesRoot) {
		if !keepArchive {
			_ = os.Remove(archivePath)
		}
		return nil
	}
	if markerErr != nil && !os.IsNotExist(markerErr) {
		return fmt.Errorf("read bundled Python payload marker: %w", markerErr)
	}
	protectedLegacy := false
	if runtime.GOOS == "windows" {
		manifest := filepath.Join(paths.ResourcesRoot, "..", "..", storagepath.LegacyProgramManifest)
		_, err := os.Lstat(manifest)
		if err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("inspect installed program inventory: %w", err)
		}
		protectedLegacy = err == nil
	}
	if report != nil {
		report(pythonPayloadProgress{Stage: "opening"})
	}

	stagingRoot, err := os.MkdirTemp(paths.ResourcesRoot, ".python-runtime-staging-")
	if err != nil {
		return fmt.Errorf("create bundled Python staging directory: %w", err)
	}
	defer os.RemoveAll(stagingRoot)

	progress, err := extractPythonPayload(archivePath, stagingRoot, report)
	if err != nil {
		return err
	}
	progress.Stage = "installing"
	progress.TotalRoots = len(pythonPayloadRoots)
	alreadyPublished := make(map[string]bool)
	if protectedLegacy {
		for _, rel := range pythonPayloadRoots {
			destination := filepath.Join(paths.ResourcesRoot, filepath.FromSlash(rel))
			if err := storagepath.CheckLocalPath(paths.ResourcesRoot, destination); err != nil {
				return fmt.Errorf("inspect bundled Python destination %s: %w", destination, err)
			}
			if _, err := os.Lstat(destination); err == nil {
				if err := verifyPublishedPythonDirectory(filepath.Join(stagingRoot, filepath.FromSlash(rel)), destination); err != nil {
					return err
				}
				alreadyPublished[rel] = true
			} else if !os.IsNotExist(err) {
				return err
			}
		}
	}
	if report != nil {
		report(progress)
	}
	for index, relativeRoot := range pythonPayloadRoots {
		source := filepath.Join(stagingRoot, filepath.FromSlash(relativeRoot))
		destination := filepath.Join(paths.ResourcesRoot, filepath.FromSlash(relativeRoot))
		if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
			return fmt.Errorf("create bundled Python parent directory: %w", err)
		}
		if !protectedLegacy {
			if err := winfile.RetryOperation(ctx, func() error {
				return os.RemoveAll(destination)
			}, pythonPayloadRetryOptions(progress, report)); err != nil {
				return fmt.Errorf("replace bundled Python directory %s: %w", destination, err)
			}
		}
		if !alreadyPublished[relativeRoot] {
			if err := winfile.RetryOperation(ctx, func() error {
				return os.Rename(source, destination)
			}, pythonPayloadRetryOptions(progress, report)); err != nil {
				return fmt.Errorf("install bundled Python directory %s: %w", destination, err)
			}
		}
		progress.Stage = "installing"
		progress.CompletedRoots = index + 1
		progress.RetryAttempt = 0
		progress.RetryElapsed = 0
		if report != nil {
			report(progress)
		}
	}
	if err := writeFileAtomically(ctx, markerPath, []byte(archiveIdentity+"\n"), 0o644, func(attempt int, elapsed time.Duration) {
		if report == nil {
			return
		}
		waiting := progress
		waiting.Stage = "waiting"
		waiting.RetryAttempt = attempt
		waiting.RetryElapsed = elapsed
		report(waiting)
	}); err != nil {
		return fmt.Errorf("write bundled Python payload marker: %w", err)
	}
	if !keepArchive {
		// An antivirus lock can delay cleanup. The marker lets the next launch
		// retry removal without extracting the payload again.
		_ = os.Remove(archivePath)
	}
	return nil
}

// An interrupted warmup can leave one verified root installed. Reuse it only
// when it matches the newly extracted tree, without modifying either tree.
func verifyPublishedPythonDirectory(source, destination string) error {
	want := make(map[string]bool)
	if err := filepath.WalkDir(source, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(source, name)
		if err == nil {
			want[rel] = entry.IsDir()
		}
		return err
	}); err != nil {
		return err
	}
	if err := filepath.WalkDir(destination, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(destination, name)
		if err != nil {
			return err
		}
		dir, ok := want[rel]
		if !ok || dir != entry.IsDir() || (!dir && !entry.Type().IsRegular()) {
			return fmt.Errorf("existing file prevents safely replacing the bundled Python runtime: %s", name)
		}
		delete(want, rel)
		if dir {
			return nil
		}
		actual, err := bundledPythonFileHash(name)
		if err != nil {
			return err
		}
		expected, err := bundledPythonFileHash(filepath.Join(source, rel))
		if err != nil {
			return err
		}
		if actual != expected {
			return fmt.Errorf("existing file prevents safely replacing the bundled Python runtime: %s", name)
		}
		return nil
	}); err != nil {
		return err
	}
	if len(want) != 0 {
		return fmt.Errorf("existing bundled Python directory is incomplete: %s", destination)
	}
	return nil
}

func bundledPythonFileHash(name string) (string, error) {
	file, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	_, err = io.Copy(hash, file)
	return fmt.Sprintf("%x", hash.Sum(nil)), err
}

func keepSignedPythonPayload(ctx context.Context, paths RuntimePaths) (bool, error) {
	helper := filepath.Join(paths.ResourcesRoot, "bin", executableName("lazymind-update-helper"))
	info, err := os.Lstat(helper)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, updateStateFailure("native_install_unavailable")
	}
	config, configErr := readInstalledUpdateConfiguration(ctx, paths, "config")
	if configErr == nil && config.Mode != "windows-policy" {
		return false, nil
	}
	// A formal Windows build needs the full file check even when its manifest
	// is missing. If the mode query failed, only a verified identity may decide.
	identity, err := readNativeConfiguration(ctx, paths)
	if err != nil {
		return false, err
	}
	if configErr == nil && identity.Mode != config.Mode {
		return false, updateStateFailure("build_identity_mismatch")
	}
	return identity.Mode == "windows-policy", nil
}

func pythonPayloadRetryOptions(progress pythonPayloadProgress, report pythonPayloadProgressFunc) winfile.RetryOptions {
	return winfile.RetryOptions{
		MaxWait: pythonPayloadRenameWait,
		OnRetry: func(attempt int, _ error, elapsed time.Duration) {
			if report == nil {
				return
			}
			waiting := progress
			waiting.Stage = "waiting"
			waiting.RetryAttempt = attempt
			waiting.RetryElapsed = elapsed
			report(waiting)
		},
	}
}

func pythonPayloadRootsExist(resourcesRoot string) bool {
	for _, relativeRoot := range pythonPayloadRoots {
		info, err := os.Stat(filepath.Join(resourcesRoot, filepath.FromSlash(relativeRoot)))
		if err != nil || !info.IsDir() {
			return false
		}
	}
	return true
}

func extractPythonPayload(archivePath, stagingRoot string, report pythonPayloadProgressFunc) (pythonPayloadProgress, error) {
	reader, err := zip.OpenReader(archivePath)
	if err != nil {
		return pythonPayloadProgress{}, fmt.Errorf("open bundled Python payload: %w", err)
	}
	defer reader.Close()

	progress := pythonPayloadProgress{Stage: "extracting"}
	for _, entry := range reader.File {
		if entry.FileInfo().IsDir() {
			continue
		}
		progress.TotalFiles++
		progress.TotalBytes += entry.UncompressedSize64
	}
	if report != nil {
		report(progress)
	}

	foundRoot := make(map[string]bool, len(pythonPayloadRoots))
	for _, entry := range reader.File {
		cleanName := path.Clean(strings.ReplaceAll(entry.Name, "\\", "/"))
		if cleanName == "." || strings.HasPrefix(cleanName, "/") || cleanName == ".." || strings.HasPrefix(cleanName, "../") {
			return progress, fmt.Errorf("bundled Python payload contains unsafe path %q", entry.Name)
		}
		allowed := false
		for _, root := range pythonPayloadRoots {
			if cleanName == root || strings.HasPrefix(cleanName, root+"/") {
				allowed = true
				foundRoot[root] = true
				break
			}
		}
		if !allowed {
			return progress, fmt.Errorf("bundled Python payload contains unexpected path %q", entry.Name)
		}

		destination := filepath.Join(stagingRoot, filepath.FromSlash(cleanName))
		if entry.FileInfo().IsDir() {
			if err := os.MkdirAll(destination, 0o755); err != nil {
				return progress, fmt.Errorf("create bundled Python directory: %w", err)
			}
			continue
		}
		if !entry.Mode().IsRegular() {
			return progress, fmt.Errorf("bundled Python payload contains unsupported file %q", entry.Name)
		}
		if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
			return progress, fmt.Errorf("create bundled Python file parent: %w", err)
		}
		if err := extractPythonPayloadFile(entry, destination); err != nil {
			return progress, err
		}
		progress.CompletedFiles++
		progress.CompletedBytes += entry.UncompressedSize64
		if report != nil {
			report(progress)
		}
	}
	for _, root := range pythonPayloadRoots {
		if !foundRoot[root] {
			return progress, fmt.Errorf("bundled Python payload is missing %s", root)
		}
	}
	return progress, nil
}

func extractPythonPayloadFile(entry *zip.File, destination string) error {
	source, err := entry.Open()
	if err != nil {
		return fmt.Errorf("open bundled Python file %s: %w", entry.Name, err)
	}
	defer source.Close()

	mode := entry.Mode().Perm()
	if mode == 0 {
		mode = 0o644
	}
	target, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return fmt.Errorf("create bundled Python file %s: %w", entry.Name, err)
	}
	_, copyErr := io.Copy(target, source)
	closeErr := target.Close()
	if copyErr != nil {
		return fmt.Errorf("extract bundled Python file %s: %w", entry.Name, copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close bundled Python file %s: %w", entry.Name, closeErr)
	}
	return nil
}

func pythonPayloadIdentity(filePath string) (string, error) {
	info, err := os.Stat(filePath)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UTC().UnixNano()), nil
}

func writeFileAtomically(
	ctx context.Context,
	filePath string,
	content []byte,
	mode os.FileMode,
	onRetry func(attempt int, elapsed time.Duration),
) error {
	temp, err := os.CreateTemp(filepath.Dir(filePath), ".python-runtime-marker-")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if _, err := temp.Write(content); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tempPath, mode); err != nil {
		return err
	}
	if err := os.Remove(filePath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return winfile.RetryOperation(ctx, func() error {
		return os.Rename(tempPath, filePath)
	}, winfile.RetryOptions{
		MaxWait: pythonPayloadRenameWait,
		OnRetry: func(attempt int, _ error, elapsed time.Duration) {
			if onRetry != nil {
				onRetry(attempt, elapsed)
			}
		},
	})
}
