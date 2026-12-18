package desktopupdate

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/storagepath"
)

const windowsUninstallerName = "Uninstall LazyMind.exe"

// NSIS removes the complete installation, including directories unchanged by
// the update. Inventory actual entries before a guarded fallback and again
// under the handoff locks before authorizing the installer process.
func (p *windowsDeltaPlan) checkWindowsGuardedFiles(ctx context.Context, app string) error {
	info, err := os.Lstat(app)
	if err != nil || !info.IsDir() || policyCacheDirectoryIsReparsePoint(info) {
		return failure(windowsUnownedContent, err)
	}
	root, err := os.OpenRoot(app)
	if err != nil {
		return err
	}
	defer root.Close()
	var python *windowsDeltaTree
	seen := map[string]bool{}
	identities := map[installedFileIdentity]bool{}
	err = fs.WalkDir(root.FS(), ".", func(name string, _ fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return failure(windowsUnownedContent, walkErr)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		actual, err := root.Lstat(filepath.FromSlash(name))
		if err != nil {
			return failure(windowsUnownedContent, err)
		}
		if policyCacheDirectoryIsReparsePoint(actual) || (!actual.IsDir() && !actual.Mode().IsRegular()) {
			return failure(windowsUnownedContent, nil)
		}
		if p.storageMarker != "" && strings.EqualFold(name, p.storageMarker) {
			if actual.IsDir() || actual.Size() != 0 || seen[p.storageMarker] {
				return failure(windowsUnownedContent, nil)
			}
			if _, err := hashWindowsInstalledFile(ctx, root, name, 0, identities); err != nil {
				return failure(windowsUnownedContent, err)
			}
			seen[p.storageMarker] = true
			return nil
		}
		tree := &p.before
		canonical := tree.names[strings.ToUpper(name)]
		if canonical == "" && strings.EqualFold(name, storagepath.LegacyProgramManifest) {
			digest, err := storagepath.LegacyProgramDigestForApp(app)
			if err != nil || digest == "" || actual.IsDir() || actual.Size() > storagepath.MaxProgramManifestBytes || seen[storagepath.LegacyProgramManifest] {
				return failure(windowsUnownedContent, err)
			}
			hash, err := hashWindowsInstalledFile(ctx, root, name, actual.Size(), identities)
			if err != nil || hash != digest {
				return failure(windowsUnownedContent, err)
			}
			seen[storagepath.LegacyProgramManifest] = true
			return nil
		}
		if strings.EqualFold(name, windowsUninstallerName) {
			if actual.IsDir() || seen[windowsUninstallerName] || p.registeredUninstaller == nil {
				return failure(windowsUnownedContent, nil)
			}
			unpin, err := p.registeredUninstaller(app, p.sourceVersion)
			if err != nil {
				return failure(windowsUnownedContent, err)
			}
			defer unpin()
			if name != windowsUninstallerName {
				pinInfo, err := root.Lstat(windowsUninstallerName)
				if err != nil || !os.SameFile(pinInfo, actual) {
					return failure(windowsUnownedContent, err)
				}
			}
			hash, err := hashWindowsInstalledFile(ctx, root, name, actual.Size(), identities)
			if err != nil {
				return failure(windowsUnownedContent, err)
			}
			measured := installedManifestEntry{windowsUninstallerName, actual.Size(), hash}
			signed := tree.files[canonical]
			proven := signed.Path != "" && signed.Size == measured.Size && signed.SHA256 == hash || p.uninstaller != nil && *p.uninstaller == measured
			if !proven && p.historicalUninstaller != nil {
				proven, err = p.historicalUninstaller(ctx, measured)
				if err != nil {
					return failure(windowsUnownedContent, err)
				}
			}
			if !proven {
				return failure(windowsUnownedContent, nil)
			}
			seen[windowsUninstallerName] = true
			if canonical != "" {
				seen[canonical] = true
			}
			return nil
		}
		if canonical == "" && mayBeInstalledWindowsPython(name) {
			if python == nil {
				archive, ok := p.before.files[windowsPythonArchive]
				if !ok {
					return failure(windowsUnownedContent, nil)
				}
				derived, err := pinnedWindowsPythonOwnership(ctx, app, archive)
				if err != nil {
					return failure(windowsUnownedContent, err)
				}
				python = &derived
			}
			tree = python
			canonical = tree.names[strings.ToUpper(name)]
		}
		if canonical == "" || seen[canonical] {
			return failure(windowsUnownedContent, nil)
		}
		if canonical != name {
			exp, err := root.Lstat(filepath.FromSlash(canonical))
			if err != nil || !os.SameFile(exp, actual) {
				return failure(windowsUnownedContent, err)
			}
		}
		seen[canonical] = true
		if actual.IsDir() {
			if !tree.dirs[canonical] {
				return failure(windowsUnownedContent, nil)
			}
			return nil
		}
		entry, ok := tree.files[canonical]
		if !ok {
			return failure(windowsUnownedContent, nil)
		}
		if err := verifyWindowsInstalledFile(ctx, root, entry, identities); err != nil {
			return failure(windowsUnownedContent, err)
		}
		return nil
	})
	if err != nil {
		return err
	}
	// A missing installed file makes the provided source inventory incomplete.
	for name := range p.before.files {
		if !seen[name] {
			return failure(windowsUnownedContent, errors.New("missing signed source file"))
		}
	}
	if !seen[windowsUninstallerName] || (p.storageMarker != "" && !seen[p.storageMarker]) {
		return failure(windowsUnownedContent, nil)
	}
	return ctx.Err()
}

func mayBeInstalledWindowsPython(name string) bool {
	name = strings.ToLower(name)
	const rt = "resources/runtime/"
	return name == rt+".python-runtime-ready" || name == rt+"deps" || name == rt+"runtimes" ||
		name == rt+"deps/python" || strings.HasPrefix(name, rt+"deps/python/") || name == rt+"runtimes/python" || strings.HasPrefix(name, rt+"runtimes/python/")
}

// CDC file switches keep the last full install's NSIS uninstaller. A retained
// executable can therefore match an earlier release instead of the current
// one. Only a locally cached feed pinned by the current verified policy, on
// an unrevoked route reaching the installed source profile, can establish its bytes.
func authorizedHistoricalWindowsUninstaller(ctx context.Context, cache string, c Config, d Decision, actual installedManifestEntry, now time.Time) (bool, error) {
	if d.Source == nil || d.Edge == nil || len(d.Edge.SourceDataProfiles) != 1 {
		return false, failure("offer_changed", nil)
	}
	env, err := ReadAcceptedEnvelope(c, filepath.Dir(filepath.Dir(cache)))
	if err != nil {
		return false, err
	}
	p, _, err := decodeSigned(env, c)
	if err != nil {
		return false, err
	}
	if err := validatePolicy(&p, c, now); err != nil {
		return false, err
	}
	if p.SchemaVersion != 2 || p.MinUpdaterProtocol > c.UpdaterProtocol {
		return false, nil
	}
	eligible := map[string]*Release{}
	for i := range p.Releases {
		release := &p.Releases[i]
		if release.Platform == c.Platform && release.Arch == c.Arch && release.SigningIdentity == c.SigningIdentity && !slices.Contains(p.Revoked, release.ID) {
			eligible[release.ID] = release
		}
	}
	current := eligible[d.Source.ID]
	if current == nil || current.ID != c.ReleaseID || current.Version != c.Version || current.Package.SHA256 != d.Source.Package.SHA256 || current.Feed.SHA256 != d.Source.Feed.SHA256 {
		return false, failure("offer_changed", nil)
	}
	type releaseProfile struct{ id, profile string }
	predecessors := map[releaseProfile][]releaseProfile{}
	for _, edge := range p.Edges {
		if !validV2Migration(edge) || eligible[edge.TargetID] == nil || eligible[edge.SourceID] == nil {
			continue
		}
		target := releaseProfile{edge.TargetID, edge.TargetDataProfile}
		predecessors[target] = append(predecessors[target], releaseProfile{edge.SourceID, edge.SourceDataProfiles[0]})
	}
	installed := releaseProfile{current.ID, d.Edge.SourceDataProfiles[0]}
	seen := map[releaseProfile]bool{installed: true}
	queue := []releaseProfile{installed}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		for _, older := range predecessors[id] {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			if seen[older] {
				continue
			}
			seen[older] = true
			queue = append(queue, older)
			inventory, err := signedWindowsDeltaInventory(ctx, cache, eligible[older.id])
			if err == nil && inventory.uninstaller != nil && *inventory.uninstaller == actual {
				return true, nil
			}
		}
	}
	return false, ctx.Err()
}
