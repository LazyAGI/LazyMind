package desktopupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/pythonpayload"
)

// The Windows caller pins the source ZIP and its directory chain while deriving
// this inventory. The caller then checks every actual file against its entry.
// No file is owned merely by lying inside a Python directory.
func windowsPythonOwnership(ctx context.Context, app string, expected installedManifestEntry) (windowsDeltaTree, error) {
	bad := func(err error) (windowsDeltaTree, error) {
		return windowsDeltaTree{}, failure("windows_source_inventory_unknown", err)
	}
	if expected.Path != windowsPythonArchive || expected.Size <= 0 || !digestPattern.MatchString(expected.SHA256) {
		return bad(nil)
	}
	root, err := os.OpenRoot(app)
	if err != nil {
		return bad(err)
	}
	defer root.Close()
	file, err := root.Open(expected.Path)
	if err != nil {
		return bad(err)
	}
	defer file.Close()
	raw, err := readPythonZip(ctx, file, expected, "")
	if err != nil {
		return bad(err)
	}
	info, err := file.Stat()
	if err != nil {
		return bad(err)
	}
	return pythonOwnershipFromTree(ctx, app, root, info, raw)
}

func pythonOwnershipFromTree(ctx context.Context, app string, root *os.Root, info os.FileInfo, raw *cdcPythonTree) (windowsDeltaTree, error) {
	tree := windowsDeltaTree{files: map[string]installedManifestEntry{}, dirs: map[string]bool{}, names: map[string]string{}}
	bad := func(err error) (windowsDeltaTree, error) {
		return windowsDeltaTree{}, failure("windows_source_inventory_unknown", err)
	}
	const prefix = pythonRuntimePrefix
	configs := raw.Configs
	// add records canonical Windows spelling for implicit and explicit parents.
	add := func(name string, dir bool) error {
		for name != "." {
			key := strings.ToUpper(name)
			if existing, ok := tree.names[key]; ok {
				if existing != name || !dir || !tree.dirs[name] {
					return fs.ErrInvalid
				}
				break
			}
			tree.names[key] = name
			if dir {
				tree.dirs[name] = true
			}
			name = path.Dir(name)
			dir = true
		}
		return nil
	}

	for dir := range raw.Dirs {
		if err := add(prefix+dir, true); err != nil {
			return bad(err)
		}
	}
	for _, entry := range raw.Files {
		entry.Path = prefix + entry.Path
		if err := add(entry.Path, false); err != nil {
			return bad(err)
		}
		tree.files[entry.Path] = entry
	}
	// Relocation may add optional Scripts binaries. Every original ZIP member
	// must still exist when a recovery validates already expanded directories.
	tree.requiredPython = maps.Clone(tree.files)
	// A venv may still contain the extracted bytes, or the exact replacement
	// produced for this installation. Select between those two proofs only.
	addRelocated := func(entry installedManifestEntry) error {
		if original, ok := tree.files[entry.Path]; ok {
			if original == entry || verifyWindowsInstalledFile(ctx, root, original, map[installedFileIdentity]bool{}) == nil {
				return nil
			}
		} else if e := add(entry.Path, false); e != nil {
			return e
		}
		tree.files[entry.Path] = entry
		return nil
	}
	for cfg, raw := range configs {
		content, home, e := pythonpayload.RelocatedWindowsConfig(raw, filepath.Join(app, "resources", "runtime", "runtimes", "python"))
		if e != nil {
			return bad(e)
		}
		bin := prefix + "runtimes/python/" + filepath.Base(home)
		if _, ok := tree.files[bin+"/python.exe"]; !ok {
			return bad(nil)
		}
		sum := sha256.Sum256(content)
		if e := addRelocated(installedManifestEntry{cfg, int64(len(content)), hex.EncodeToString(sum[:])}); e != nil {
			return bad(e)
		}
		for name, entry := range tree.files {
			base := path.Base(name)
			if path.Dir(name) == bin && (base == "python.exe" || base == "pythonw.exe" || strings.HasSuffix(strings.ToLower(base), ".dll")) {
				entry.Path = path.Join(path.Dir(cfg), "Scripts", base)
				if e := addRelocated(entry); e != nil {
					return bad(e)
				}
			}
		}
	}
	marker := []byte(fmt.Sprintf("%d:%d\n", info.Size(), info.ModTime().UTC().UnixNano()))
	markerName := prefix + ".python-runtime-ready"
	sum := sha256.Sum256(marker)
	if e := add(markerName, false); e != nil {
		return bad(e)
	}
	tree.files[markerName] = installedManifestEntry{markerName, int64(len(marker)), hex.EncodeToString(sum[:])}
	return tree, ctx.Err()
}

func verifyPythonSubtree(ctx context.Context, base, rel string, files map[string]installedManifestEntry, dirs map[string]bool, required map[string]installedManifestEntry) error {
	dir := filepath.Join(base, filepath.FromSlash(rel))
	release, err := pinPythonDirectory(dir)
	if required == nil && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer release()
	root, err := os.OpenRoot(base)
	if err != nil {
		return err
	}
	defer root.Close()
	identities := map[installedFileIdentity]bool{}
	count := 0
	err = fs.WalkDir(root.FS(), rel, func(name string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := root.Lstat(filepath.FromSlash(name))
		if err != nil || policyCacheDirectoryIsReparsePoint(info) {
			return failure(windowsUnownedContent, err)
		}
		if d.IsDir() && dirs[name] {
			return nil
		}
		e, ok := files[name]
		if !ok || !info.Mode().IsRegular() {
			return failure(windowsUnownedContent, nil)
		}
		// WalkDir checked every ancestor while descending. Reuse this leaf's
		// non-following stat and still verify its open file ID and content.
		hash, err := hashInstalledLeaf(ctx, root, filepath.FromSlash(name), info, e.Size, identities)
		if err != nil || hash != e.SHA256 {
			return failure("installed_manifest_file", err)
		}
		if _, ok := required[name]; ok {
			count++
		}
		return nil
	})
	if err != nil {
		return err
	}
	if required != nil {
		for name := range required {
			if strings.HasPrefix(name, rel+"/") {
				count--
			}
		}
		if count != 0 {
			return failure("installed_manifest_file", nil)
		}
	}
	return nil
}

// Recovery may be running from a complete manual repair with no cache.
// Trust only the currently accepted installed manifest and its actual archive.
func verifyRecoveredPython(ctx context.Context, app string, files []installedManifestEntry) error {
	var archive installedManifestEntry
	for _, e := range files {
		if e.Path == windowsPythonArchive {
			archive = e
			break
		}
	}
	absent := 0
	for _, rel := range []string{cdcPythonRoots[0], cdcPythonRoots[1], pythonMarker} {
		_, err := os.Lstat(filepath.Join(app, pythonRuntimePrefix, rel))
		if errors.Is(err, os.ErrNotExist) {
			absent++
		} else if err != nil {
			return err
		}
	}
	// A fresh full repair expands the signed ZIP at startup.
	if absent == 3 {
		return nil
	}
	tree, err := pinnedWindowsPythonOwnership(ctx, app, archive)
	if err != nil {
		return err
	}
	for _, rel := range cdcPythonRoots {
		if err := verifyPythonSubtree(ctx, app, pythonRuntimePrefix+rel, tree.files, tree.dirs, tree.requiredPython); err != nil {
			return err
		}
	}
	marker := tree.files[pythonRuntimePrefix+pythonMarker]
	if _, err := os.Lstat(filepath.Join(app, marker.Path)); !errors.Is(err, os.ErrNotExist) {
		return verifyWindowsInstalledFiles(ctx, app, []installedManifestEntry{marker})
	}
	return nil
}
