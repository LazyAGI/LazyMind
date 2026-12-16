package desktopupdate

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

func planWindowsCDC(before, after windowsDeltaTree, m *CDCManifest) (*windowsDeltaPlan, error) {
	if m == nil || m.Platform != "windows" || len(m.Files) != len(after.files) {
		return nil, failure("delta_index_invalid", nil)
	}
	p := &windowsDeltaPlan{before: before, after: after, cdc: true}
	for _, file := range m.Files {
		entry := after.files[file.Path]
		if entry.Path != file.Path || entry.Size != file.Size || entry.SHA256 != file.SHA256 {
			return nil, failure("delta_index_invalid", nil)
		}
		if before.files[file.Path] != entry {
			p.write = append(p.write, file.Path)
		}
	}
	for name := range before.files {
		if _, ok := after.files[name]; !ok {
			p.unlink = append(p.unlink, name)
		}
	}
	for name := range after.dirs {
		if !before.dirs[name] {
			p.mkdir = append(p.mkdir, name)
		}
	}
	for name := range before.dirs {
		if !after.dirs[name] {
			p.rmdir = append(p.rmdir, name)
		}
	}
	p.classifySwitch()
	// A CDC handoff has no installer executable. Do not reinterpret an index as NSIS.
	if p.requiresFull || p.pythonChanged() && (before.files[windowsPythonArchive].Path == "" || after.files[windowsPythonArchive].Path == "") {
		return nil, failure("native_install_unavailable", nil)
	}
	sort.Strings(p.write)
	sort.Strings(p.unlink)
	return p, nil
}

func (p *windowsDeltaPlan) pythonChanged() bool {
	return p.cdc && p.before.files[windowsPythonArchive] != p.after.files[windowsPythonArchive]
}

func (p *windowsDeltaPlan) stageWindowsCDC(ctx context.Context, store, stage string) error {
	root, err := os.OpenRoot(store)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, name := range p.write {
		e := p.after.files[name]
		file, err := OpenCDCFile(root, e.SHA256)
		if err != nil {
			return err
		}
		err = writeWindowsDeltaFile(ctx, file, stagedWindowsFile(stage, "new-", name), e)
		if err = errors.Join(err, file.Close()); err != nil {
			return err
		}
	}
	if !p.pythonChanged() {
		return nil
	}
	if err := p.readCDCPython(ctx, stagedWindowsFile(stage, "new-", windowsPythonArchive), filepath.Join(stage, "python")); err != nil {
		return err
	}
	return savePythonProof(stage, p.targetPythonPin, p.python)
}

const pythonRuntimePrefix = "resources/runtime/"
const pythonMarker = ".python-runtime-ready"

var cdcPythonRoots = []string{"runtimes/python", "deps/python"}

type cdcPythonTree struct {
	Archive installedManifestEntry
	Files   map[string]installedManifestEntry
	Dirs    map[string]bool
	Configs map[string][]byte
}

// A digest in the signed feed authenticates the derived inventory, including
// the ZIP identity and venv templates. Unpinned releases use archive verification.
func CDCPythonDigest(root *os.Root, item CDCFile) (string, error) {
	f, err := OpenCDCFile(root, item.Path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := zip.NewReader(f, item.Size); err != nil {
		return "", nil // No inventory optimization for opaque payloads.
	}
	tree, err := readPythonZip(context.Background(), f, installedManifestEntry{item.Path, item.Size, item.SHA256}, "")
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(tree)
	if err != nil || len(data) > MaxCDCJSONBytes {
		return "", failure("delta_archive_invalid", err)
	}
	return CDCDigest(data), nil
}

func savePythonProof(stage, digest string, tree *cdcPythonTree) error {
	if digest == "" {
		return nil
	}
	raw, err := json.Marshal(tree)
	if err != nil || CDCDigest(raw) != digest || len(raw) > MaxCDCJSONBytes {
		return failure("artifact_hash", err)
	}
	return atomicWrite(stagedWindowsFile(stage, "new-", "python-proof-"+digest), raw)
}

func loadPythonProof(ctx context.Context, stage, digest string, archive installedManifestEntry) *cdcPythonTree {
	if !digestPattern.MatchString(digest) {
		return nil
	}
	file := stagedWindowsFile(stage, "new-", "python-proof-"+digest)
	info, err := os.Lstat(file)
	if err != nil || info.Size() <= 0 || info.Size() > MaxCDCJSONBytes {
		return nil
	}
	raw, err := readInstallProofManifest(ctx, stage, filepath.Base(file), info.Size())
	var tree cdcPythonTree
	if err != nil || CDCDigest(raw) != digest || json.Unmarshal(raw, &tree) != nil || tree.Archive != archive ||
		!tree.Dirs[cdcPythonRoots[0]] || !tree.Dirs[cdcPythonRoots[1]] {
		return nil
	}
	return &tree
}

func (p *windowsDeltaPlan) readCDCPython(ctx context.Context, archive, extract string) error {
	entry := p.after.files[windowsPythonArchive]
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	p.python, err = readPythonZip(ctx, f, entry, extract)
	if err != nil {
		return err
	}
	for _, name := range cdcPythonRoots {
		if !p.python.Dirs[name] {
			return failure("delta_archive_invalid", nil)
		}
	}
	return nil
}

func readPythonZip(ctx context.Context, f *os.File, entry installedManifestEntry, extract string) (*cdcPythonTree, error) {
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != entry.Size {
		return nil, failure("artifact_size", err)
	}
	if _, err = readInstalledFileIdentity(f, info); err != nil {
		return nil, err
	}
	h := sha256.New()
	if _, err = io.Copy(h, contextReader{ctx, f}); err != nil || hex.EncodeToString(h.Sum(nil)) != entry.SHA256 {
		return nil, failure("artifact_hash", err)
	}
	z, err := zip.NewReader(f, info.Size())
	if err != nil {
		return nil, failure("delta_archive_invalid", err)
	}
	tree := &cdcPythonTree{Archive: entry, Files: map[string]installedManifestEntry{}, Dirs: map[string]bool{}, Configs: map[string][]byte{}}
	var dst *os.Root
	if extract != "" {
		free, err := downloadSpaceAvailable(filepath.Dir(extract))
		if err != nil {
			return nil, failure("native_space_unknown", err)
		}
		for _, member := range z.File {
			if free < member.UncompressedSize64 {
				return nil, failure("native_space_insufficient", nil)
			}
			free -= member.UncompressedSize64
		}
		if err = os.Mkdir(extract, 0700); err != nil {
			return nil, err
		}
		dst, err = os.OpenRoot(filepath.Dir(extract))
		if err != nil {
			return nil, err
		}
		defer dst.Close()
	}
	names := map[string]string{}
	for _, member := range z.File {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rel := strings.TrimSuffix(member.Name, "/")
		dir := member.FileInfo().IsDir()
		if !fs.ValidPath(rel) || strings.ContainsAny(rel, "\\:\x00") ||
			(!strings.HasPrefix(rel, "deps/python/") && !strings.HasPrefix(rel, "runtimes/python/") && !(dir && (rel == "deps/python" || rel == "runtimes/python"))) ||
			!dir && !member.Mode().IsRegular() {
			return nil, failure("delta_archive_invalid", nil)
		}
		local, err := filepath.Localize(rel)
		if err != nil {
			return nil, err
		}
		for part := rel; part != "."; part = path.Dir(part) {
			key := strings.ToUpper(part)
			if old, ok := names[key]; ok && (old != part || !tree.Dirs[part] || part == rel && !dir) {
				return nil, failure("delta_archive_invalid", nil)
			}
			names[key] = part
			if part != rel || dir {
				tree.Dirs[part] = true
			}
		}
		if dst != nil {
			local = filepath.Join(filepath.Base(extract), local)
			parent := filepath.Dir(local)
			if dir {
				parent = local
			}
			if err = dst.MkdirAll(parent, 0755); err != nil {
				return nil, err
			}
		}
		if dir {
			continue
		}
		in, err := member.Open()
		if err != nil {
			return nil, err
		}
		h.Reset()
		var writer io.Writer = h
		var out *os.File
		if dst != nil {
			// An interrupted member stays in the updater's flat partial namespace.
			out, err = dst.OpenFile(".delta-0.part", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
			if err != nil {
				in.Close()
				return nil, err
			}
			writer = io.MultiWriter(h, out)
		}
		var cfg strings.Builder
		config := rel == "deps/python/algorithm/pyvenv.cfg" || rel == "deps/python/auth-service/pyvenv.cfg" || rel == "deps/python/channel-gateway/pyvenv.cfg"
		if config {
			if member.UncompressedSize64 > 64<<10 {
				if out != nil {
					out.Close()
				}
				in.Close()
				return nil, failure("delta_archive_invalid", nil)
			}
			writer = io.MultiWriter(writer, &cfg)
		}
		n, err := io.Copy(writer, contextReader{ctx, in})
		err = errors.Join(err, in.Close())
		if out != nil {
			err = errors.Join(err, out.Close())
		}
		if err != nil || uint64(n) != member.UncompressedSize64 {
			return nil, failure("delta_archive_invalid", err)
		}
		if dst != nil {
			if err = dst.Rename(".delta-0.part", local); err != nil {
				return nil, err
			}
		}
		tree.Files[rel] = installedManifestEntry{rel, n, hex.EncodeToString(h.Sum(nil))}
		if config {
			tree.Configs[pythonRuntimePrefix+rel] = []byte(cfg.String())
		}
	}
	return tree, nil
}
