package desktopupdate

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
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
	tree := windowsDeltaTree{files: map[string]installedManifestEntry{}, dirs: map[string]bool{}, names: map[string]string{}}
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
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != expected.Size {
		return bad(err)
	}
	if _, err = readInstalledFileIdentity(file, info); err != nil {
		return bad(err)
	}
	hash := sha256.New()
	if n, err := io.Copy(hash, contextReader{ctx, file}); err != nil || n != expected.Size || hex.EncodeToString(hash.Sum(nil)) != expected.SHA256 {
		return bad(err)
	}
	z, err := zip.NewReader(file, info.Size())
	if err != nil {
		return bad(err)
	}
	const prefix = "resources/runtime/"
	configs := map[string][]byte{}
	validConfig := map[string]bool{}
	for _, svc := range []string{"algorithm", "auth-service", "channel-gateway"} {
		validConfig[prefix+"deps/python/"+svc+"/pyvenv.cfg"] = true
	}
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
	for _, member := range z.File {
		if err := ctx.Err(); err != nil {
			return tree, err
		}
		rel := strings.TrimSuffix(member.Name, "/")
		if !fs.ValidPath(rel) || strings.ContainsAny(rel, "\\:\x00") ||
			!(rel == "runtimes/python" || strings.HasPrefix(rel, "runtimes/python/") || rel == "deps/python" || strings.HasPrefix(rel, "deps/python/")) {
			return bad(nil)
		}
		if _, e := filepath.Localize(rel); e != nil {
			return bad(e)
		}
		name := prefix + rel
		if err := add(name, member.FileInfo().IsDir()); err != nil {
			return bad(err)
		}
		if member.FileInfo().IsDir() {
			continue
		}
		if !member.Mode().IsRegular() {
			return bad(nil)
		}
		body, e := member.Open()
		if e != nil {
			return bad(e)
		}
		hash.Reset()
		var size int64
		if validConfig[name] {
			var raw []byte
			raw, e = io.ReadAll(io.LimitReader(contextReader{ctx, body}, (64<<10)+1))
			if len(raw) > 64<<10 {
				e = fs.ErrInvalid
			}
			configs[name] = raw
			size = int64(len(raw))
			hash.Write(raw)
		} else {
			size, e = io.Copy(hash, contextReader{ctx, body})
		}
		body.Close()
		if e != nil || uint64(size) != member.UncompressedSize64 {
			return bad(e)
		}
		tree.files[name] = installedManifestEntry{name, size, hex.EncodeToString(hash.Sum(nil))}
	}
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
