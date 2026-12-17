package desktopupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/storagepath"
)

func windowsDeltaSystemVersion() string {
	v := windows.RtlGetVersion()
	return fmt.Sprintf("%d.%d.%d", v.MajorVersion, v.MinorVersion, v.BuildNumber)
}

// WindowsUpdateApp verifies that the candidate resources belong to the
// registered App/Data layout or to the supported legacy installation.
func WindowsUpdateApp(root, resources string) (app string, installedStorage bool, err error) {
	app = filepath.Dir(filepath.Dir(resources))
	if !filepath.IsAbs(root) || !filepath.IsAbs(app) || !strings.EqualFold(resources, filepath.Join(app, "resources", "runtime")) {
		return "", false, failure("native_install_location_mismatch", nil)
	}
	_, installedStorage, err = storagepath.Resolve(app)
	if err != nil {
		return "", false, failure("native_install_location_mismatch", err)
	}
	if !installedStorage && !strings.EqualFold(app, filepath.Join(filepath.Dir(root), "Programs", "LazyMind")) {
		return "", false, failure("native_install_location_mismatch", nil)
	}
	return app, installedStorage, nil
}

func windowsDeltaManifest(ctx context.Context, dir, name string, c Config, release *Release) ([]installedManifestEntry, error) {
	if release == nil || release.InstalledManifest == nil || release.InstalledManifest.Size <= 0 || release.InstalledManifest.Size > MaxInstalledManifestBytes {
		return nil, failure("installed_manifest_invalid", nil)
	}
	pin, err := PinWindowsUpdatePath(filepath.Join(dir, name), false)
	if err != nil {
		return nil, err
	}
	defer pin()
	raw, err := readInstallProofManifest(ctx, dir, name, release.InstalledManifest.Size)
	if err != nil {
		return nil, err
	}
	return windowsManifestFiles(raw, c, release)
}

// A complete NSIS updater needs only independently authenticated source
// ownership. Its target package is already pinned by the admitted edge.
func windowsFullSourcePlan(ctx context.Context, c Config, d Decision, cache, sourceDir, sourceName string) (*windowsDeltaPlan, error) {
	if d.Source == nil || d.Next == nil || d.Source.InstalledManifest == nil {
		return nil, failure("windows_source_inventory_unknown", nil)
	}
	old, err := windowsDeltaManifest(ctx, sourceDir, sourceName, c, d.Source)
	if err != nil {
		return nil, err
	}
	inventory, err := signedWindowsDeltaInventory(ctx, cache, d.Source)
	if err != nil {
		if ErrorCode(err) == "delta_index_invalid" || errors.Is(err, os.ErrNotExist) {
			return nil, failure("windows_source_inventory_unknown", err)
		}
		return nil, err
	}
	before, err := windowsDeltaTreeFor(old, *d.Source.InstalledManifest, inventory.directories)
	if err != nil {
		return nil, err
	}
	return &windowsDeltaPlan{before: before, sourcePythonPin: inventory.pythonPin, requiresFull: true, sourceVersion: d.Source.Version, uninstaller: inventory.uninstaller,
		registeredUninstaller: pinRegisteredWindowsUninstaller, historicalUninstaller: func(ctx context.Context, actual installedManifestEntry) (bool, error) {
			return authorizedHistoricalWindowsUninstaller(ctx, cache, c, d, actual, time.Now())
		}}, nil
}

type windowsDeliveryPin func()

func (release windowsDeliveryPin) Close() error {
	release()
	return nil
}

// Keep the authenticated index pinned until the caller finishes using the plan.
func loadWindowsDelta(ctx context.Context, c Config, d Decision, cache, manifestPath, sourceDir, sourceName string) (*windowsDeltaPlan, windowsDeliveryPin, error) {
	hold, err := PinWindowsUpdatePath(manifestPath, false)
	if err != nil {
		return nil, nil, err
	}
	if err := VerifyDelivery(ctx, filepath.Dir(filepath.Dir(cache)), c, d, manifestPath); err != nil {
		hold()
		return nil, nil, err
	}
	plan, err := loadWindowsCDC(ctx, c, d, cache, manifestPath, sourceDir, sourceName)
	if err != nil {
		hold()
		return nil, nil, err
	}
	return plan, hold, nil
}

func loadWindowsCDC(ctx context.Context, c Config, d Decision, cache, manifestPath, sourceDir, sourceName string) (*windowsDeltaPlan, error) {
	if d.Source == nil || d.Next == nil || d.Next.InstalledManifest == nil {
		return nil, failure("offer_changed", nil)
	}
	cdcid, isCDC := strings.CutSuffix(filepath.Base(manifestPath), cdcManifestSuffix)
	if !isCDC || !digestPattern.MatchString(cdcid) || filepath.Dir(manifestPath) != cache {
		return nil, failure("path_invalid", nil)
	}
	source, err := windowsFullSourcePlan(ctx, c, d, cache, sourceDir, sourceName)
	if err != nil {
		return nil, err
	}
	newFiles, err := windowsDeltaManifest(ctx, cache, d.Next.InstalledManifest.SHA256+".json", c, d.Next)
	if err != nil {
		return nil, err
	}
	target, err := signedWindowsDeltaInventory(ctx, cache, d.Next)
	if err != nil {
		return nil, err
	}
	after, err := windowsDeltaTreeFor(newFiles, *d.Next.InstalledManifest, target.directories)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(manifestPath)
	if err != nil {
		return nil, err
	}
	manifest, _, err := readCDCTarget(manifestPath, Artifact{Size: info.Size(), SHA256: cdcid}, d.Next)
	if err != nil {
		return nil, err
	}
	plan, err := planWindowsCDC(source.before, after, manifest)
	if err != nil {
		return nil, err
	}
	plan.sourcePythonPin, plan.targetPythonPin = source.sourcePythonPin, target.pythonPin
	plan.sourceVersion, plan.uninstaller = source.sourceVersion, source.uninstaller
	plan.registeredUninstaller, plan.historicalUninstaller = source.registeredUninstaller, source.historicalUninstaller
	return plan, nil
}

func stagePlatformDelivery(ctx context.Context, c Config, d Decision, cache, runtimeRoot string, receipt DownloadReceipt) (string, error) {
	root := filepath.Dir(filepath.Dir(cache))
	app, installedStorage, err := WindowsUpdateApp(root, runtimeRoot)
	if err != nil {
		return "", err
	}
	if d.Source == nil || d.Source.InstalledManifest == nil {
		return "", failure("windows_source_inventory_unknown", nil)
	}
	// A genuine signed source from another build can share the release label.
	// CDC data for that other build cannot authorize an NSIS fallback.
	sourceName := filepath.FromSlash(windowsManifestName)
	holdSource, err := PinWindowsUpdatePath(filepath.Join(app, sourceName), false)
	if err != nil {
		return "", err
	}
	defer holdSource()
	info, err := os.Stat(filepath.Join(app, sourceName))
	if err != nil {
		return "", err
	}
	if info.Size() <= 0 || info.Size() > MaxInstalledManifestBytes {
		return "", failure("installed_manifest_invalid", nil)
	}
	raw, err := readInstallProofManifest(ctx, app, sourceName, info.Size())
	if err != nil {
		return "", err
	}
	if err := verifyWindowsDeltaSourceBuild(raw, c, d.Source); err != nil {
		return "", err
	}
	var p *windowsDeltaPlan
	delivery := receipt.cdcManifestPath
	if receipt.CDC == nil {
		delivery = filepath.Join(cache, d.Next.Package.SHA256+".guarded.exe")
		p, err = windowsFullSourcePlan(ctx, c, d, cache, app, sourceName)
		if err != nil {
			return "", err
		}
	} else {
		var hold windowsDeliveryPin
		p, hold, err = loadWindowsDelta(ctx, c, d, cache, delivery, app, sourceName)
		if err != nil {
			return "", err
		}
		defer hold.Close()
	}
	var pythonCache pythonCacheInventory
	if p.pythonChanged() {
		if p.sourcePythonPin != "" {
			old, err := readSourcePython(ctx, app, p.before.files[windowsPythonArchive])
			if err != nil {
				return "", err
			}
			p.sourcePython = old
		}
		if err := p.checkSourcePython(ctx, app, cdcPythonRoots, &pythonCache); err != nil {
			return "", err
		}
	}
	if err := p.checkWindowsDestinations(ctx, app, false); err != nil {
		return "", err
	}
	if p.requiresFull {
		if installedStorage {
			p.storageMarker = storagepath.AppMarker
		}
		if err := p.checkWindowsGuardedFiles(ctx, app); err != nil {
			return "", err
		}
	} else {
		old := make([]installedManifestEntry, 0, len(p.before.files))
		for _, entry := range p.before.files {
			old = append(old, entry)
		}
		if err := verifyWindowsInstalledFiles(ctx, app, old); err != nil {
			return "", failure("installed_manifest_file", err)
		}
	}
	// The cache lock is held from selection through this publication. Do not
	// touch a staging namespace once it belongs to a live native transaction.
	active, err := ReadNativeRecord(root)
	if err != nil {
		return "", err
	}
	if active != nil && strings.EqualFold(active.PackagePath, delivery) {
		return "", failure("update_transaction_conflict", nil)
	}
	canonical := windowsDeliveryStage(delivery, runtimeRoot)
	stageDirectory := filepath.Dir(canonical)
	if stageDirectory != cache {
		if !installedStorage {
			return "", failure("native_install_location_mismatch", nil)
		}
		data := filepath.Join(filepath.Dir(app), "Data")
		if err := prepareWindowsDeltaStageDirectory(data, stageDirectory); err != nil {
			return "", err
		}
	}
	stageDirectoryPin, err := PinWindowsUpdatePath(stageDirectory, true)
	if err != nil {
		return "", err
	}
	defer stageDirectoryPin()
	// Reuse a fully published but unclaimed receipt for the same digest.
	// Use the signed source and target inventories to check the stage.
	if pin, err := PinWindowsUpdatePath(canonical, true); err == nil {
		matches := verifyWindowsReadyStage(ctx, canonical, p, p.write)
		if matches == nil {
			err = os.Remove(filepath.Join(canonical, "transaction"))
			if errors.Is(err, os.ErrNotExist) {
				err = nil
			}
		}
		pin()
		if matches == nil {
			if err != nil {
				return "", err
			}
			return delivery, nil
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		// No transaction owns this incomplete/corrupt disposable copy. Free
		// its space before reconstructing it from verified content.
		if err := removeWindowsDeltaStage(stageDirectory, canonical); err != nil {
			return "", err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	stage := filepath.Join(stageDirectory, filepath.Base(delivery)+".preparing")
	if err := os.Mkdir(stage, 0700); err != nil {
		return "", failure("cache_write", err)
	}
	var original os.FileInfo
	defer func() {
		if original == nil || sameWindowsStage(stage, original) == nil {
			_ = removeWindowsDeltaStage(stageDirectory, stage)
		}
	}()
	pin, err := PinWindowsUpdatePath(stage, true)
	if err != nil {
		return "", err
	}
	defer func() { pin() }()
	required := uint64(len(raw)) + uint64(p.before.files[windowsHelperName].Size)
	for _, name := range p.write {
		required += uint64(p.after.files[name].Size)
	}
	if err := windowsDeltaSpace(stage, required); err != nil {
		if p.requiresFull {
			return "", failure("cache_write", err)
		}
		return "", err
	}
	if err := atomicWrite(filepath.Join(stage, "source.json"), raw); err != nil {
		return "", err
	}
	if err := copyWindowsDeltaFile(ctx, filepath.Join(app, filepath.FromSlash(windowsHelperName)), filepath.Join(stage, "worker.exe"), p.before.files[windowsHelperName]); err != nil {
		return "", err
	}
	if p.pythonChanged() {
		if err := savePythonProof(stage, p.sourcePythonPin, p.sourcePython); err != nil {
			return "", err
		}
		body, err := json.Marshal(pythonCache)
		if err != nil {
			return "", err
		}
		if err := atomicWrite(filepath.Join(stage, "python-cache.json"), body); err != nil {
			return "", err
		}
	}
	if p.cdc {
		if err := p.stageWindowsCDC(ctx, filepath.Join(cache, receipt.CDC.Manifest.SHA256+".cdc"), stage); err != nil {
			return "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// Bind the publication to the preparing directory's verified identity.
	original, err = windowsStageInfo(stage)
	if err != nil {
		return "", failure("cache_write", err)
	}
	pin()
	pin = func() {}
	if err := removeWindowsDeltaStage(stageDirectory, canonical); err != nil {
		return "", err
	}
	if err := publishDeltaStage(ctx, func() error { return sameWindowsStage(stage, original) }, func() error {
		return moveWindowsFile(stage, canonical, windows.MOVEFILE_WRITE_THROUGH)
	}); err != nil {
		return "", failure("cache_write", err)
	}
	if err := sameWindowsStage(canonical, original); err != nil {
		return "", failure("cache_write", err)
	}
	return delivery, nil
}

func windowsDeltaSpace(directory string, needed uint64) error {
	free, err := downloadSpaceAvailable(directory)
	if err != nil {
		return failure("native_space_unknown", err)
	}
	if free < needed {
		return failure("native_space_insufficient", nil)
	}
	return nil
}

func copyWindowsDeltaFile(ctx context.Context, from, to string, e installedManifestEntry) error {
	pin, err := PinWindowsUpdatePath(from, false)
	if err != nil {
		return err
	}
	defer pin()
	file, err := os.Open(from)
	if err != nil {
		return err
	}
	defer file.Close()
	return writeWindowsDeltaFile(ctx, file, to, e)
}

func verifyWindowsReadyStage(ctx context.Context, stage string, p *windowsDeltaPlan, bodies []string) error {
	check := func(name string, e installedManifestEntry) error {
		pin, err := PinWindowsUpdatePath(name, false)
		if err != nil {
			return err
		}
		defer pin()
		return VerifyArtifact(ctx, name, Artifact{Size: e.Size, SHA256: e.SHA256})
	}
	if err := check(filepath.Join(stage, "source.json"), p.before.files[windowsManifestName]); err != nil {
		return err
	}
	if err := check(filepath.Join(stage, "worker.exe"), p.before.files[windowsHelperName]); err != nil {
		return err
	}
	for _, name := range bodies {
		if err := check(stagedWindowsFile(stage, "new-", name), p.after.files[name]); err != nil {
			return err
		}
	}
	if p.pythonChanged() {
		if err := p.ensureTargetPython(ctx, stage, ""); err != nil {
			return err
		}
		return p.verifyCDCPython(ctx, filepath.Join(stage, "python"))
	}
	return nil
}

func pinnedWindowsPythonOwnership(ctx context.Context, app string, entry installedManifestEntry) (windowsDeltaTree, error) {
	pin, err := PinWindowsUpdatePath(filepath.Join(app, filepath.FromSlash(windowsPythonArchive)), false)
	if err != nil {
		return windowsDeltaTree{}, err
	}
	defer pin()
	return windowsPythonOwnership(ctx, app, entry)
}
