package desktopupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// A replay may find the signed archive already moved. Never derive file
// ownership from a mutable sidecar or from the ready marker alone.
func (p *windowsDeltaPlan) ensureTargetPython(ctx context.Context, stage, app string) error {
	if !p.pythonChanged() || p.python != nil {
		return nil
	}
	if proof := loadPythonProof(ctx, stage, p.targetPythonPin, p.after.files[windowsPythonArchive]); proof != nil {
		p.python = proof
		return nil
	}
	name := stagedWindowsFile(stage, "new-", windowsPythonArchive)
	if _, err := os.Lstat(name); errors.Is(err, os.ErrNotExist) && app != "" {
		name = filepath.Join(app, windowsPythonArchive)
	}
	release, err := PinWindowsUpdatePath(name, false)
	if err != nil {
		return err
	}
	defer release()
	return p.readCDCPython(ctx, name, "")
}

func pinPythonDirectory(dir string) (func(), error) { return PinWindowsUpdatePath(dir, true) }

// Used only for reclaiming the private cache. The installer always derives
// ownership independently from the signed manifests and archives.
type pythonCacheInventory struct {
	Archive  installedManifestEntry
	Previous map[string]installedManifestEntry
	Dirs     map[string]bool
}

func (p *windowsDeltaPlan) checkSourcePython(ctx context.Context, app string, roots []string, inventory *pythonCacheInventory) error {
	old, err := p.sourceOwnership(ctx, app)
	if err != nil {
		return failure(windowsUnownedContent, err)
	}
	for _, rel := range roots {
		if err := verifyPythonSubtree(ctx, app, pythonRuntimePrefix+rel, old.files, old.dirs, nil); err != nil {
			return failure(windowsUnownedContent, err)
		}
	}
	if inventory != nil {
		*inventory = pythonCacheInventory{p.after.files[windowsPythonArchive], old.files, old.dirs}
	}
	e := old.files[pythonRuntimePrefix+pythonMarker]
	if _, err := os.Lstat(filepath.Join(app, e.Path)); !errors.Is(err, os.ErrNotExist) {
		if err := verifyWindowsInstalledFiles(ctx, app, []installedManifestEntry{e}); err != nil {
			return failure(windowsUnownedContent, err)
		}
	}
	return nil
}

func (p *windowsDeltaPlan) verifyCDCPython(ctx context.Context, root string) error {
	for _, rel := range cdcPythonRoots {
		if err := verifyPythonSubtree(ctx, root, rel, p.python.Files, p.python.Dirs, p.python.Files); err != nil {
			return failure("artifact_hash", err)
		}
	}
	return nil
}

// All staging and backup directories share the application volume. Each
// rename is non-replacing. A crash leaves either the staged tree or the exact
// target tree at its final location, so replay needs no previous process state.
func (p *windowsDeltaPlan) switchCDCPython(ctx context.Context, app, stage string, replay bool, mutated *bool) error {
	if err := p.ensureTargetPython(ctx, stage, app); err != nil {
		return err
	}
	runtime := filepath.Join(app, pythonRuntimePrefix)
	prepared := filepath.Join(stage, "python")
	// Refuse to move a tree that changed while another subtree was checked.
	var watches []windows.Handle
	for _, dir := range []string{runtime, prepared} {
		release, err := PinWindowsUpdatePath(dir, true)
		if err != nil {
			return err
		}
		defer release()
		changes := uint32(windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_DIR_NAME | windows.FILE_NOTIFY_CHANGE_SIZE | windows.FILE_NOTIFY_CHANGE_LAST_WRITE | windows.FILE_NOTIFY_CHANGE_ATTRIBUTES)
		watch, err := windows.FindFirstChangeNotification(dir, true, changes)
		if err != nil {
			return err
		}
		defer windows.FindCloseChangeNotification(watch)
		watches = append(watches, watch)
	}
	var pending []string
	for _, rel := range cdcPythonRoots {
		base := prepared
		if _, err := os.Lstat(filepath.Join(base, rel)); errors.Is(err, os.ErrNotExist) && replay {
			base = runtime
		} else if err != nil {
			return err
		} else {
			release, err := PinWindowsUpdatePath(filepath.Dir(filepath.Join(prepared, rel)), true)
			if err != nil {
				return err
			}
			defer release()
			pending = append(pending, rel)
		}
		if err := verifyPythonSubtree(ctx, base, rel, p.python.Files, p.python.Dirs, p.python.Files); err != nil {
			return failure("artifact_hash", err)
		}
	}
	if len(pending) == 0 {
		return nil
	}
	if p.sourcePython == nil {
		p.sourcePython = loadPythonProof(ctx, stage, p.sourcePythonPin, p.before.files[windowsPythonArchive])
	}
	var source pythonCacheInventory
	if err := p.checkSourcePython(ctx, app, pending, &source); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, watch := range watches {
		if state, err := windows.WaitForSingleObject(watch, 0); err != nil || state != uint32(windows.WAIT_TIMEOUT) {
			return failure(windowsUnownedContent, err)
		}
	}
	move := func(src, dst string) error {
		original, err := windowsStageInfo(src)
		if err != nil {
			return err
		}
		if err := moveWindowsFile(src, dst, windows.MOVEFILE_WRITE_THROUGH); err != nil {
			return err
		}
		*mutated = true
		return sameWindowsStage(dst, original)
	}
	marker := filepath.Join(runtime, pythonMarker)
	if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
		file, err := openWindowsDeltaFile(marker)
		if err != nil {
			return err
		}
		defer file.Close()
		if err := checkWindowsDeltaHandle(ctx, file, source.Previous[pythonRuntimePrefix+pythonMarker]); err != nil {
			return failure(windowsUnownedContent, err)
		}
		if err := renameWindowsDeltaHandle(file, stagedWindowsFile(stage, "old-", pythonMarker), false); err != nil {
			return err
		}
		*mutated = true
	}
	for _, rel := range pending {
		dst := filepath.Join(runtime, rel)
		if err := os.Mkdir(filepath.Dir(dst), 0755); err == nil {
			*mutated = true
		} else if !errors.Is(err, os.ErrExist) {
			return err
		}
		release, err := PinWindowsUpdatePath(filepath.Dir(dst), true)
		if err != nil {
			return err
		}
		defer release()
		if _, err := os.Lstat(dst); !errors.Is(err, os.ErrNotExist) {
			if err := move(dst, filepath.Join(stage, "previous-"+filepath.Dir(rel))); err != nil {
				return err
			}
		}
		if err := move(filepath.Join(prepared, rel), dst); err != nil {
			return err
		}
	}
	return nil
}

func finishCDCPython(ctx context.Context, app, stage string, mutated *bool) error {
	info, err := os.Lstat(filepath.Join(app, windowsPythonArchive))
	if err != nil {
		return err
	}
	raw := []byte(fmt.Sprintf("%d:%d\n", info.Size(), info.ModTime().UTC().UnixNano()))
	marker := filepath.Join(app, pythonRuntimePrefix, pythonMarker)
	if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
		if err := VerifyArtifact(ctx, marker, Artifact{Size: int64(len(raw)), SHA256: CDCDigest(raw)}); err != nil {
			return failure(windowsUnownedContent, err)
		}
		return nil
	}
	tmp := stagedWindowsFile(stage, "new-", pythonMarker)
	if err := atomicWrite(tmp, raw); err != nil {
		return err
	}
	if err := moveWindowsFile(tmp, marker, windows.MOVEFILE_WRITE_THROUGH); err != nil {
		return err
	}
	*mutated = true
	return nil
}

// The caller pins stage. Descend only into the three reserved trees, pinning
// each parent. Delete the exact handle whose content matched the inventory.
func removePythonStage(stage string, trees []string) error {
	const metadata = "python-cache.json"
	release, err := PinWindowsUpdatePath(filepath.Join(stage, metadata), false)
	if err != nil {
		return err
	}
	defer release()
	info, err := os.Stat(filepath.Join(stage, metadata))
	if err != nil || info.Size() > MaxCDCJSONBytes {
		return failure("cache_stage_unknown", err)
	}
	ctx := context.Background()
	raw, err := readInstallProofManifest(ctx, stage, metadata, info.Size())
	var index pythonCacheInventory
	if err != nil || json.Unmarshal(raw, &index) != nil || index.Archive.Path != windowsPythonArchive {
		return failure("cache_stage_unknown", err)
	}
	target := &windowsDeltaPlan{after: windowsDeltaTree{files: map[string]installedManifestEntry{windowsPythonArchive: index.Archive}}, cdc: true}
	var clean func(string, string, bool) error
	clean = func(dir, rel string, previous bool) error {
		release, err := PinWindowsUpdatePath(dir, true)
		if err != nil {
			return err
		}
		defer func() { release() }()
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, item := range entries {
			name := filepath.ToSlash(filepath.Join(rel, item.Name()))
			child := filepath.Join(dir, item.Name())
			files, dirs := index.Previous, index.Dirs
			if !previous {
				// After both moves only the two empty parents remain.
				if (name == "deps" || name == "runtimes") && item.IsDir() {
					if err := clean(child, name, false); err != nil {
						return err
					}
					continue
				}
				if err := target.ensureTargetPython(ctx, stage, ""); err != nil {
					return err
				}
				files, dirs = target.python.Files, target.python.Dirs
			}
			if item.IsDir() && dirs[name] {
				if err := clean(child, name, previous); err != nil {
					return err
				}
				continue
			}
			e, ok := files[name]
			if !ok || e.Path != name || !item.Type().IsRegular() {
				return failure("cache_stage_unknown", nil)
			}
			f, err := openWindowsDeltaFile(child)
			if err != nil {
				return err
			}
			if err = checkWindowsDeltaHandle(ctx, f, e); err == nil {
				remove := byte(1)
				err = windows.SetFileInformationByHandle(windows.Handle(f.Fd()), windows.FileDispositionInfo, &remove, 1)
			}
			f.Close()
			if err != nil {
				return err
			}
		}
		release()
		release = func() {}
		return removeEmptyWindowsDeltaDirectory(dir)
	}
	for _, tree := range trees {
		rel := ""
		if tree != "python" {
			rel = pythonRuntimePrefix + strings.TrimPrefix(tree, "previous-") + "/python"
		}
		if err := clean(filepath.Join(stage, tree), rel, tree != "python"); err != nil {
			return err
		}
	}
	return nil
}

func readSourcePython(ctx context.Context, app string, archive installedManifestEntry) (*cdcPythonTree, error) {
	name := filepath.Join(app, archive.Path)
	release, err := PinWindowsUpdatePath(name, false)
	if err != nil {
		return nil, err
	}
	defer release()
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readPythonZip(ctx, f, archive, "")
}

func (p *windowsDeltaPlan) sourceOwnership(ctx context.Context, app string) (windowsDeltaTree, error) {
	entry := p.before.files[windowsPythonArchive]
	if p.sourcePython == nil {
		return pinnedWindowsPythonOwnership(ctx, app, entry)
	}
	name := filepath.Join(app, entry.Path)
	release, err := PinWindowsUpdatePath(name, false)
	if err != nil {
		return windowsDeltaTree{}, err
	}
	defer release()
	if err := VerifyArtifact(ctx, name, Artifact{Size: entry.Size, SHA256: entry.SHA256}); err != nil {
		return windowsDeltaTree{}, err
	}
	info, err := os.Stat(name)
	if err != nil || info.Size() != entry.Size {
		return windowsDeltaTree{}, failure("artifact_size", err)
	}
	root, err := os.OpenRoot(app)
	if err != nil {
		return windowsDeltaTree{}, err
	}
	defer root.Close()
	return pythonOwnershipFromTree(ctx, app, root, info, p.sourcePython)
}
