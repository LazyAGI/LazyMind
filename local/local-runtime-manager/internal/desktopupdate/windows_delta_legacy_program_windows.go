package desktopupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/storagepath"
)

type legacyProgramTransition struct {
	source, target installedManifestEntry
	ready          string
}

// Change the installed ownership receipt within the existing file switch. The
// old receipt is saved in the transaction stage before the first program write,
// so replay can rebuild the same target even if the registry still has its old digest.
func (p *windowsDeltaPlan) prepareLegacyProgramInventory(ctx context.Context, app, stage string, replay bool) (*legacyProgramTransition, error) {
	live, digest, err := readBoundLegacyInventory(ctx, app, stage)
	if err != nil {
		return nil, failure(windowsUnownedContent, err)
	}
	if digest == "" {
		return nil, nil
	}
	snapshot := stagedWindowsFile(stage, "old-", storagepath.LegacyProgramManifest)
	old := live
	liveDigest := legacyDeltaDigest(live)
	if liveDigest != digest {
		if !replay {
			return nil, failure(windowsUnownedContent, errors.New("the installed program inventory does not match the registered digest"))
		}
		old, err = readLegacyDeltaInventory(ctx, snapshot)
		if err != nil || legacyDeltaDigest(old) != digest {
			return nil, failure(windowsUnownedContent, errors.Join(errors.New("the source program inventory could not be authenticated for replay"), err))
		}
	}
	target, err := p.targetLegacyProgramInventory(ctx, app, old)
	if err != nil {
		return nil, err
	}
	targetDigest := legacyDeltaDigest(target)
	if liveDigest != digest && liveDigest != targetDigest {
		return nil, failure(windowsUnownedContent, errors.New("the installed program inventory changed during the delta"))
	}
	transition := &legacyProgramTransition{
		source: installedManifestEntry{storagepath.LegacyProgramManifest, int64(len(old)), digest},
		target: installedManifestEntry{storagepath.LegacyProgramManifest, int64(len(target)), targetDigest},
	}
	if liveDigest == targetDigest {
		return transition, nil
	}
	if err := windowsDeltaSpace(stage, uint64(len(old)+len(target))); err != nil {
		return nil, err
	}
	if err := writeWindowsDeltaFile(ctx, bytes.NewReader(old), snapshot, transition.source); err != nil {
		return nil, err
	}
	transition.ready = stagedWindowsFile(stage, "new-", storagepath.LegacyProgramManifest)
	if err := writeWindowsDeltaFile(ctx, bytes.NewReader(target), transition.ready, transition.target); err != nil {
		return nil, err
	}
	return transition, nil
}

func (t *legacyProgramTransition) publish(ctx context.Context, app string) error {
	if t == nil {
		return nil
	}
	name := filepath.Join(app, storagepath.LegacyProgramManifest)
	live, err := readLegacyDeltaInventory(ctx, name)
	if err != nil {
		return err
	}
	digest := legacyDeltaDigest(live)
	if digest == t.target.SHA256 {
		return nil
	}
	if digest != t.source.SHA256 {
		return failure(windowsUnownedContent, errors.New("the installed program inventory changed before publication"))
	}
	staged, err := readLegacyDeltaInventory(ctx, t.ready)
	if err != nil || legacyDeltaDigest(staged) != t.target.SHA256 {
		return failure("artifact_hash", errors.Join(errors.New("the staged program inventory changed"), err))
	}
	// The flushed replacement is already in the private, same-volume stage.
	// A write-through rename leaves no temporary file in the program directory.
	return replaceFile(t.ready, name)
}

func (t *legacyProgramTransition) commit(ctx context.Context, app string) error {
	if t == nil {
		return nil
	}
	name := filepath.Join(app, storagepath.LegacyProgramManifest)
	pin, err := PinWindowsUpdatePath(name, false)
	if err != nil {
		return err
	}
	defer pin()
	if err := VerifyArtifact(ctx, name, Artifact{Size: t.target.Size, SHA256: t.target.SHA256}); err != nil {
		return err
	}
	if err := storagepath.SyncLegacyProgramDigest(app, t.source.SHA256, t.target.SHA256); err != nil {
		return failure("native_install_registration", err)
	}
	return nil
}

func (p *windowsDeltaPlan) verifyLegacyProgramInventory(ctx context.Context, app, stage string) error {
	live, err := verifiedBoundLegacyInventory(ctx, app, stage)
	if err != nil || live == nil {
		return err
	}
	if p.requiresFull {
		return failure("offer_changed", nil)
	}
	target, err := p.targetLegacyProgramInventory(ctx, app, live)
	if err != nil || !bytes.Equal(live, target) {
		return failure("native_install_registration", errors.Join(errors.New("the program inventory does not describe the delta target"), err))
	}
	return nil
}

// Older installers had neither a receipt nor a registry digest. A receipt or
// staged transition is evidence of a protected installation even if the
// registration was removed. Check both before treating the proof as optional.
func readBoundLegacyInventory(ctx context.Context, app, stage string) ([]byte, string, error) {
	digest, err := storagepath.LegacyProgramDigestForApp(app)
	if err != nil {
		return nil, "", err
	}
	name := filepath.Join(app, storagepath.LegacyProgramManifest)
	if digest != "" {
		raw, err := readLegacyDeltaInventory(ctx, name)
		return raw, digest, err
	}
	paths := []string{name}
	if stage != "" {
		paths = append(paths, stagedWindowsFile(stage, "old-", storagepath.LegacyProgramManifest),
			stagedWindowsFile(stage, "new-", storagepath.LegacyProgramManifest))
	}
	for _, path := range paths {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return nil, "", errors.Join(errors.New("the protected program inventory has no registered digest"), err)
		}
	}
	return nil, "", nil
}

func verifiedBoundLegacyInventory(ctx context.Context, app, stage string) ([]byte, error) {
	live, digest, err := readBoundLegacyInventory(ctx, app, stage)
	if err != nil || digest != "" && legacyDeltaDigest(live) != digest {
		return nil, failure("native_install_registration", errors.Join(errors.New("the program inventory is not registered"), err))
	}
	return live, nil
}

// Manual full-package repair may legitimately replace the uninstaller and
// regenerate the receipt. Authenticate the receipt against the installed
// release rather than requiring the original update receipt bytes.
func verifyWindowsRecoveryInventory(ctx context.Context, app string, r *NativeRecord, target *Release, files []installedManifestEntry) error {
	var stage string
	if IsWindowsFileSwitch(r.PackagePath) {
		stage = windowsDeliveryStage(r.PackagePath, r.InstallationRoot)
	}
	if isWindowsDeltaHandoff(r.PackagePath) {
		_, release, err := windowsRegistrationHandles(app, target.Version, target.Version, false)
		if err != nil {
			return failure("native_install_registration", err)
		}
		defer release()
	}
	live, err := verifiedBoundLegacyInventory(ctx, app, stage)
	if err != nil || live == nil {
		return err
	}
	manifest, err := storagepath.DecodeProgramManifest(bytes.NewReader(live))
	if err != nil {
		return failure("native_install_registration", err)
	}
	byName := make(map[string]storagepath.ProgramFile, len(manifest.Files))
	for _, entry := range manifest.Files {
		byName[strings.ToLower(entry.Path)] = entry
	}
	check := func(path string, size int64, digest string) error {
		entry := byName[strings.ToLower(path)]
		if entry.Size != size || entry.SHA256 != digest {
			return failure("native_install_registration", fmt.Errorf("the program inventory does not match the recovered file: %s", path))
		}
		return nil
	}
	for _, file := range files {
		if err := check(file.Path, file.Size, file.SHA256); err != nil {
			return err
		}
	}
	if err := check(windowsManifestName, target.InstalledManifest.Size, target.InstalledManifest.SHA256); err != nil {
		return err
	}
	if err := verifyLegacyProgramUninstaller(ctx, app, byName[strings.ToLower(windowsUninstallerName)]); err != nil {
		return failure("native_install_registration", err)
	}
	return nil
}

func (p *windowsDeltaPlan) targetLegacyProgramInventory(ctx context.Context, app string, raw []byte) ([]byte, error) {
	previous, err := storagepath.DecodeProgramManifest(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	files := make(map[string]storagepath.ProgramFile, len(p.after.files))
	for _, entry := range p.after.files {
		key := strings.ToLower(entry.Path)
		first, _, _ := strings.Cut(key, "/")
		if key == storagepath.LegacyProgramManifest || first == "app" || first == "data" {
			return nil, failure("delta_archive_invalid", fmt.Errorf("target overlaps reserved legacy path: %s", entry.Path))
		}
		files[key] = storagepath.ProgramFile(entry)
	}
	var retainedUninstaller storagepath.ProgramFile
	for _, entry := range previous.Files {
		key := strings.ToLower(entry.Path)
		switch {
		case key == strings.ToLower(windowsUninstallerName):
			retainedUninstaller = entry
			if signed, ok := files[key]; ok && signed != entry {
				return nil, failure("delta_archive_invalid", errors.New("CDC update would change the retained uninstaller"))
			}
			files[key] = entry
		case strings.HasPrefix(key, "resources/runtime/runtimes/python/"), strings.HasPrefix(key, "resources/runtime/deps/python/"):
			if _, signed := files[key]; !signed && !p.pythonChanged() {
				files[key] = entry
			}
		}
	}
	if err := verifyLegacyProgramUninstaller(ctx, app, retainedUninstaller); err != nil {
		return nil, err
	}
	manifest := storagepath.ProgramManifest{Version: 1, PythonConfigs: previous.PythonConfigs, Files: make([]storagepath.ProgramFile, 0, len(files))}
	if p.pythonChanged() {
		if p.python == nil {
			return nil, failure("delta_archive_invalid", nil)
		}
		manifest.PythonConfigs = p.python.Configs
		for _, entry := range p.python.Files {
			entry.Path = pythonRuntimePrefix + entry.Path
			files[strings.ToLower(entry.Path)] = storagepath.ProgramFile(entry)
		}
	}
	for _, file := range files {
		manifest.Files = append(manifest.Files, file)
	}
	sort.Slice(manifest.Files, func(i, j int) bool { return manifest.Files[i].Path < manifest.Files[j].Path })
	encoded, err := json.Marshal(manifest)
	if len(encoded) > storagepath.MaxProgramManifestBytes {
		return nil, failure("delta_archive_invalid", errors.New("target program inventory is oversized"))
	}
	return encoded, err
}

func verifyLegacyProgramUninstaller(ctx context.Context, app string, entry storagepath.ProgramFile) error {
	if entry.Path == "" {
		return failure(windowsUnownedContent, errors.New("the registered inventory has no retained uninstaller proof"))
	}
	name := filepath.Join(app, filepath.FromSlash(entry.Path))
	pin, err := PinWindowsUpdatePath(name, false)
	if err != nil {
		return err
	}
	defer pin()
	return VerifyArtifact(ctx, name, Artifact{Size: entry.Size, SHA256: entry.SHA256})
}

func readLegacyDeltaInventory(ctx context.Context, name string) ([]byte, error) {
	pin, err := PinWindowsUpdatePath(name, false)
	if err != nil {
		return nil, err
	}
	defer pin()
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if info.Size() > storagepath.MaxProgramManifestBytes {
		return nil, failure("artifact_hash", errors.New("legacy program inventory is oversized"))
	}
	return readInstallProofManifest(ctx, filepath.Dir(name), filepath.Base(name), info.Size())
}

func legacyDeltaDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
