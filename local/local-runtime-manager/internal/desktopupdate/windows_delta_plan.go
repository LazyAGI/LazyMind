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
	"time"
)

const windowsManifestName = "resources/installed-manifest.json"
const windowsPythonArchive = "resources/runtime/python-runtime.zip"
const windowsHelperName = "resources/runtime/bin/lazymind-update-helper.exe"

type windowsDeltaTree struct {
	files map[string]installedManifestEntry
	dirs  map[string]bool
	names map[string]string // case-folded key to the manifest spelling
}

func windowsDeltaTreeFor(files []installedManifestEntry, manifest Artifact, emptyDirs []string) (windowsDeltaTree, error) {
	t := windowsDeltaTree{files: map[string]installedManifestEntry{}, dirs: map[string]bool{}, names: map[string]string{}}
	add := func(name string, dir bool) error {
		if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:<>\"|?*\x00") {
			return failure("delta_archive_invalid", nil)
		}
		if _, err := filepath.Localize(name); err != nil {
			return failure("delta_archive_invalid", err)
		}
		for component := name; component != "."; component = path.Dir(component) {
			if strings.TrimRight(path.Base(component), " .") != path.Base(component) {
				return failure("delta_archive_invalid", nil)
			}
			key := strings.ToUpper(component)
			if previous, ok := t.names[key]; ok && (previous != component || !dir || !t.dirs[component]) {
				return failure("delta_archive_invalid", nil)
			}
			t.names[key] = component
			if dir {
				t.dirs[component] = true
			}
			dir = true
		}
		return nil
	}
	for _, e := range append(append([]installedManifestEntry{}, files...), installedManifestEntry{windowsManifestName, manifest.Size, manifest.SHA256}) {
		if err := add(e.Path, false); err != nil {
			return t, err
		}
		t.files[e.Path] = e
	}
	empty := map[string]bool{}
	for _, name := range emptyDirs {
		for parent := path.Dir(name); parent != "." && parent != path.Dir(parent); parent = path.Dir(parent) {
			if empty[strings.ToUpper(parent)] {
				return t, failure("delta_archive_invalid", nil)
			}
		}
		empty[strings.ToUpper(name)] = true
		if _, ok := t.names[strings.ToUpper(name)]; ok {
			return t, failure("delta_archive_invalid", nil)
		}
		if err := add(name, true); err != nil {
			return t, err
		}
	}
	return t, nil
}

type windowsDeltaPlan struct {
	before, after               windowsDeltaTree
	write, unlink, mkdir, rmdir []string
	members                     map[string]*zip.File
	requiresFull                bool
	replaced                    map[string]string // target path to its authenticated source predecessor
	uninstaller                 *installedManifestEntry
	storageMarker               string
	sourceVersion               string
	registeredUninstaller       func(string, string) (func(), error)
	historicalUninstaller       func(context.Context, installedManifestEntry) (bool, error)
}

func readWindowsDeltaPlan(ctx context.Context, archive *zip.ReadCloser, before, after windowsDeltaTree) (*windowsDeltaPlan, error) {
	p := &windowsDeltaPlan{before: before, after: after, members: map[string]*zip.File{}}
	invalid := failure("delta_archive_invalid", nil)
	var header *zip.File
	for _, member := range archive.File {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !member.Mode().IsRegular() {
			return nil, invalid
		}
		if member.Name == "delta.json" && header == nil {
			header = member
			continue
		}
		name, ok := strings.CutPrefix(member.Name, "files/")
		target, allowed := after.files[name]
		if !ok || !allowed || p.members[name] != nil || target == before.files[name] || member.UncompressedSize64 != uint64(target.Size) {
			return nil, invalid
		}
		p.members[name] = member
	}
	if header == nil || header.UncompressedSize64 > 32<<20 {
		return nil, invalid
	}
	f, err := header.Open()
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(contextReader{ctx, f}, int64(header.UncompressedSize64)+1))
	if err != nil || len(raw) != int(header.UncompressedSize64) {
		return nil, failure("delta_archive_invalid", err)
	}
	var h struct {
		SchemaVersion                                                                              int
		Platform, Arch, SourceReleaseID, SourcePackageSHA256, TargetReleaseID, TargetPackageSHA256 string
		Entries                                                                                    []struct{ Path, Type, SHA256 string }
		Remove                                                                                     []string
	}
	if err := decodeStrict(raw, &h); err != nil {
		return nil, failure("delta_archive_invalid", err)
	}
	seen := map[string]bool{}
	for _, e := range h.Entries {
		if seen[e.Path] {
			return nil, invalid
		}
		seen[e.Path] = true
		switch e.Type {
		case "file":
			t, ok := after.files[e.Path]
			if !ok || e.SHA256 != t.SHA256 || p.members[e.Path] == nil {
				return nil, invalid
			}
			p.write = append(p.write, e.Path)
		case "directory":
			if !after.dirs[e.Path] || before.dirs[e.Path] || e.SHA256 != "" {
				return nil, invalid
			}
			p.mkdir = append(p.mkdir, e.Path)
		default:
			return nil, invalid
		}
	}
	for name, t := range after.files {
		if t != before.files[name] && !seen[name] {
			return nil, invalid
		}
	}
	for name := range after.dirs {
		if !before.dirs[name] && !seen[name] {
			return nil, invalid
		}
	}
	for _, name := range h.Remove {
		if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:<>\"|?*\x00") {
			return nil, invalid
		}
		if _, err := filepath.Localize(name); err != nil {
			return nil, invalid
		}
		if seen[name] || after.dirs[name] || after.files[name].Path != "" {
			return nil, invalid
		}
		seen[name] = true
		if _, ok := before.files[name]; ok {
			p.unlink = append(p.unlink, name)
		} else if before.dirs[name] {
			p.rmdir = append(p.rmdir, name)
		} else {
			// The historical file manifest cannot authorize this removal.
			return nil, failure(windowsUnownedContent, nil)
		}
	}
	for name := range before.files {
		if after.files[name].Path == "" && !seen[name] {
			return nil, invalid
		}
	}
	for name := range before.dirs {
		if !after.dirs[name] && !seen[name] {
			return nil, invalid
		}
	}
	// A case-only rename or a file/directory type change needs NSIS. On a
	// case-insensitive filesystem two logical operations could hit the same path.
	p.replaced = map[string]string{}
	recordReplacement := func(name string, dir bool) {
		old, ok := before.names[strings.ToUpper(name)]
		if ok && (old != name || dir != before.dirs[old]) {
			p.requiresFull = true
			p.replaced[name] = old
		}
	}
	for name := range after.files {
		recordReplacement(name, false)
	}
	for name := range after.dirs {
		recordReplacement(name, true)
	}
	if old, ok := before.files[windowsPythonArchive]; !ok || old != after.files[windowsPythonArchive] {
		p.requiresFull = true
	}
	for _, names := range [][]string{p.write, p.unlink, p.mkdir, p.rmdir} {
		for _, name := range names {
			lower := strings.ToLower(name) + "/"
			if strings.HasPrefix(lower, "resources/runtime/deps/python/") || strings.HasPrefix(lower, "resources/runtime/runtimes/python/") || lower == "resources/runtime/.python-runtime-ready/" || lower == "uninstall lazymind.exe/" {
				p.requiresFull = true
			}
		}
	}
	sort.Strings(p.mkdir)
	sort.Sort(sort.Reverse(sort.StringSlice(p.rmdir)))
	return p, nil
}

func windowsDeltaStage(path string) string { return path + ".stage" }

func stagedWindowsFile(stage, prefix, name string) string {
	digest := sha256.Sum256([]byte(name))
	return filepath.Join(stage, prefix+hex.EncodeToString(digest[:]))
}

// The complete-package proof fixes the transaction edge and target descriptors;
// the delta feed additionally binds the exact source package to this payload.
func windowsDeltaDecision(envelope []byte, c Config, r *NativeRecord, now time.Time) (Decision, error) {
	return windowsDeltaDecisionForSystem(envelope, c, r, now, windowsDeltaSystemVersion())
}

func windowsDeltaDecisionForSystem(envelope []byte, c Config, r *NativeRecord, now time.Time, systemVersion string) (Decision, error) {
	target, err := windowsInstallProofTarget(envelope, c, r, now)
	if err != nil {
		return Decision{}, err
	}
	p, _, err := decodeSigned(envelope, c)
	if err != nil {
		return Decision{}, err
	}
	state := WindowsPolicyRecoverySource(r)
	state.SystemVersion = systemVersion
	// The transaction has already begun. Recheck this exact edge using the
	// ordinary admission rules, even if the publisher now also offers A→C.
	releases := p.Releases
	p.Releases = nil
	for _, release := range releases {
		if release.ID == r.SourceReleaseID || release.ID == r.TargetReleaseID {
			p.Releases = append(p.Releases, release)
		}
	}
	d := decide(p, c, state)
	if (d.Status == "direct" || d.Status == "bridge") && d.Next != nil && d.Next.ID == target.ID && d.Source != nil && d.Source.ID == c.ReleaseID && d.Source.Version == c.Version && d.Source.SigningIdentity == c.SigningIdentity && d.Source.InstalledManifest != nil && d.Edge != nil && d.Edge.TargetDataProfile == r.TargetDataProfile {
		return d, nil
	}
	return Decision{}, failure("offer_changed", nil)
}

type windowsDeltaInventory struct {
	directories []string
	uninstaller *installedManifestEntry
}

func signedWindowsDeltaInventory(ctx context.Context, cache string, release *Release) (windowsDeltaInventory, error) {
	var inventory windowsDeltaInventory
	feed := release.Feed
	if feed.Size <= 0 || feed.Size > MaxEnvelopeBytes {
		return inventory, failure("delta_index_invalid", nil)
	}
	raw, err := readInstallProofManifest(ctx, cache, feed.SHA256+".feed.json", feed.Size)
	if err != nil {
		return inventory, err
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != feed.SHA256 {
		return inventory, failure("artifact_hash", nil)
	}
	var content struct {
		FileDelta          fileDeltaIndex
		WindowsUninstaller *struct {
			Size   int64
			SHA256 string
		}
	}
	if err := json.Unmarshal(raw, &content); err != nil {
		return inventory, failure("delta_index_invalid", err)
	}
	if content.FileDelta.Version != 1 || content.FileDelta.TargetReleaseID != release.ID || content.FileDelta.TargetPackageSHA256 != release.Package.SHA256 || content.FileDelta.EmptyDirectories == nil {
		return inventory, failure("delta_index_invalid", errors.New("missing or mismatched packaged directory proof"))
	}
	inventory.directories = content.FileDelta.EmptyDirectories
	if un := content.WindowsUninstaller; un != nil {
		if un.Size <= 0 || !digestPattern.MatchString(un.SHA256) {
			return inventory, failure("delta_index_invalid", nil)
		}
		inventory.uninstaller = &installedManifestEntry{windowsUninstallerName, un.Size, un.SHA256}
	}
	return inventory, nil
}

// Every surviving child of a directory scheduled for removal must itself
// belong to a signed removal. Missing children are normal during resumption.
func (p *windowsDeltaPlan) checkRemovedDirectories(ctx context.Context, app string) error {
	root, err := os.OpenRoot(app)
	if err != nil {
		return err
	}
	defer root.Close()
	return p.checkDisplacedSources(ctx, root)
}

// Inspect each disappearing directory, including the root of a directory→file
// replacement. The archive lists its descendants' removals but represents the
// root itself as a target entry. A foreign sibling anywhere below it must stop
// the fallback before NSIS can remove it.
func (p *windowsDeltaPlan) checkDisplacedSources(ctx context.Context, root *os.Root) error {
	dirs := map[string]bool{}
	for _, dir := range p.rmdir {
		dirs[dir] = true
	}
	for _, old := range p.replaced {
		if p.before.dirs[old] {
			dirs[old] = true
			continue
		}
		if err := verifyWindowsInstalledFile(ctx, root, p.before.files[old], map[installedFileIdentity]bool{}); err != nil {
			return failure(windowsUnownedContent, err)
		}
	}
	for dir := range dirs {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := filepath.FromSlash(dir)
		info, err := root.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() || policyCacheDirectoryIsReparsePoint(info) {
			return failure(windowsUnownedContent, nil)
		}
		file, err := root.Open(name)
		if err != nil {
			return err
		}
		opened, err := file.Stat()
		if err != nil || !os.SameFile(info, opened) {
			file.Close()
			return failure(windowsUnownedContent, err)
		}
		entries, err := file.ReadDir(-1)
		file.Close()
		if err != nil {
			return err
		}
		identities := map[installedFileIdentity]bool{}
		for _, entry := range entries {
			child := path.Join(dir, entry.Name())
			if canonical := p.before.names[strings.ToUpper(child)]; canonical != "" && canonical != child {
				// Case-sensitive Windows directories can contain two different
				// objects with the same folded name.
				expected, err := root.Lstat(filepath.FromSlash(canonical))
				if err != nil {
					return failure(windowsUnownedContent, err)
				}
				actual, err := entry.Info()
				if err != nil || !os.SameFile(expected, actual) {
					return failure(windowsUnownedContent, err)
				}
				child = canonical
			}
			if entry.IsDir() && p.before.dirs[child] {
				ci, err := entry.Info()
				if err != nil || policyCacheDirectoryIsReparsePoint(ci) {
					return failure(windowsUnownedContent, err)
				}
				continue
			}
			if e := p.before.files[child]; entry.Type().IsRegular() && e.Path != "" {
				if err := verifyWindowsInstalledFile(ctx, root, e, identities); err != nil {
					if p.requiresFull {
						return failure(windowsUnownedContent, err)
					}
					return failure("installed_manifest_file", err)
				}
				continue
			}
			return failure(windowsUnownedContent, errors.New("removed program directory contains unowned content"))
		}
	}
	return ctx.Err()
}

// The apparent occupant of a new name may be the authenticated source
// object itself on a case-insensitive volume. Use filesystem identity so a
// distinct object on a case-sensitive directory never inherits that authority.
func (p *windowsDeltaPlan) occupiedBySource(root *os.Root, name string) (bool, error) {
	for target := name; target != "."; target = path.Dir(target) {
		old, ok := p.replaced[target]
		if !ok || target != name && p.before.files[old].Path == "" {
			continue
		}
		actual, err := root.Lstat(filepath.FromSlash(target))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		source, err := root.Lstat(filepath.FromSlash(old))
		if err != nil {
			return false, failure(windowsUnownedContent, err)
		}
		if !os.SameFile(source, actual) {
			return false, failure(windowsUnownedContent, nil)
		}
		// Descendants cannot occupy a path beneath a proven regular file.
		return true, nil
	}
	return false, nil
}

// Target-only names are unowned until this transaction has crossed its
// write-ahead boundary. On replay, only a verified target file may be reused.
func (p *windowsDeltaPlan) checkWindowsDestinations(ctx context.Context, app string, started bool) error {
	root, err := os.OpenRoot(app)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := p.checkDisplacedSources(ctx, root); err != nil {
		return err
	}
	for _, name := range p.mkdir {
		if err := ctx.Err(); err != nil {
			return err
		}
		if owned, err := p.occupiedBySource(root, name); err != nil {
			return err
		} else if owned {
			continue
		}
		info, err := root.Lstat(filepath.FromSlash(name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !started || !info.IsDir() || policyCacheDirectoryIsReparsePoint(info) {
			return failure(windowsUnownedContent, nil)
		}
		file, err := root.Open(filepath.FromSlash(name))
		if err != nil {
			return err
		}
		entries, err := file.ReadDir(-1)
		file.Close()
		if err != nil {
			return err
		}
		for _, entry := range entries {
			child := path.Join(name, entry.Name())
			if entry.IsDir() && p.after.dirs[child] || entry.Type().IsRegular() && p.after.files[child].Path != "" {
				continue
			}
			return failure(windowsUnownedContent, nil)
		}
	}
	for _, name := range p.write {
		if _, owned := p.before.files[name]; owned {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if owned, err := p.occupiedBySource(root, name); err != nil {
			return err
		} else if owned {
			continue
		}
		_, err := root.Lstat(filepath.FromSlash(name))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !started || verifyWindowsInstalledFile(ctx, root, p.after.files[name], map[installedFileIdentity]bool{}) != nil {
			return failure(windowsUnownedContent, nil)
		}
	}
	return ctx.Err()
}

// Called under the transaction, policy and cache locks after the exact full
// installer and its signed delta have been verified. Record the NSIS boundary
// before process creation: its children can survive a worker crash.
func (p *windowsDeltaPlan) startGuardedWindowsInstaller(ctx context.Context, app string, stop func(error) error, mark, start func() error) error {
	if !p.requiresFull || start == nil {
		return failure("offer_changed", nil)
	}
	if err := p.checkWindowsDestinations(ctx, app, false); err != nil {
		return stop(err)
	}
	if err := p.checkWindowsGuardedFiles(ctx, app); err != nil {
		return stop(err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := mark(); err != nil {
		return err
	}
	return start()
}

func verifyWindowsDeltaSourceBuild(raw []byte, c Config, source *Release) error {
	if _, err := windowsManifestFiles(raw, c, nil); err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	if source.InstalledManifest == nil || int64(len(raw)) != source.InstalledManifest.Size || hex.EncodeToString(sum[:]) != source.InstalledManifest.SHA256 {
		return failure("windows_source_inventory_unknown", nil)
	}
	return nil
}
