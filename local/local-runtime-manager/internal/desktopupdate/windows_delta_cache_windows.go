package desktopupdate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

func windowsDeltaCache(c Config, root string, r *NativeRecord) (string, bool) {
	archive := r.PackagePath
	cache := DownloadCacheDirectory(root, c)
	for _, extension := range []string{".guarded.exe", cdcManifestSuffix} {
		digest, ok := strings.CutSuffix(filepath.Base(archive), extension)
		if extension == ".guarded.exe" && digest != r.PackageSHA256 {
			continue
		}
		if c.Mode == "windows-policy" && ok && digestPattern.MatchString(digest) && filepath.Join(cache, digest+extension) == archive {
			return cache, true
		}
	}
	return cache, false
}

// WindowsDeltaStagingRoot is reserved for verified update material in Data.
func WindowsDeltaStagingRoot(data string) string {
	return filepath.Join(data, "tmp", "lazymind-update")
}

func windowsDeltaStageDirectory(cache, installation string) string {
	if installation == "" || strings.EqualFold(filepath.VolumeName(cache), filepath.VolumeName(installation)) {
		return cache
	}
	app := filepath.Dir(filepath.Dir(installation))
	data := filepath.Join(filepath.Dir(app), "Data")
	return filepath.Join(WindowsDeltaStagingRoot(data), filepath.Base(cache))
}

func windowsDeliveryStage(delivery, installation string) string {
	if !IsWindowsFileSwitch(delivery) {
		return windowsDeltaStage(delivery)
	}
	dir := windowsDeltaStageDirectory(filepath.Dir(delivery), installation)
	return windowsDeltaStage(filepath.Join(dir, filepath.Base(delivery)))
}

// Create each child while pinning its parent, so staging never follows a
// redirected temporary directory. WindowsUpdateApp has already verified Data.
func prepareWindowsDeltaStageDirectory(data, directory string) error {
	pin, err := PinWindowsUpdatePath(data, true)
	if err != nil {
		return err
	}
	defer func() { pin() }()
	for _, child := range []string{filepath.Join(data, "tmp"), WindowsDeltaStagingRoot(data), directory} {
		if err := os.Mkdir(child, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return failure("cache_write", err)
		}
		childPin, err := PinWindowsUpdatePath(child, true)
		if err != nil {
			return err
		}
		pin()
		pin = childPin
	}
	return nil
}

func windowsDeltaStageName(name string) bool {
	for _, suffix := range []string{".guarded.exe.stage", ".guarded.exe.preparing", cdcManifestSuffix + ".stage", cdcManifestSuffix + ".preparing"} {
		if digest, ok := strings.CutSuffix(name, suffix); ok && digestPattern.MatchString(digest) {
			return true
		}
	}
	return false
}

func windowsStageFileName(name string) bool {
	switch name {
	case "transaction", "worker.exe", "source.json":
		return true
	}
	prefix, suffix, ok := strings.Cut(name, "-")
	if ok && (prefix == "new" || prefix == "old") && digestPattern.MatchString(suffix) {
		return true
	}
	// These are the two CreateTemp patterns used by atomicWrite and by
	// writeWindowsDeltaFile when a process is terminated between operations.
	return numberedUpdaterTemp(name, ".trust-", ".tmp") || numberedUpdaterTemp(name, ".delta-", ".part")
}

// The caller holds the channel download lock. Pin both directory chains, and
// limit traversal to the authenticated Python payload and flat stage files.
func removeWindowsDeltaStage(cache, stage string) error {
	if filepath.Dir(stage) != cache || !windowsDeltaStageName(filepath.Base(stage)) {
		return failure("path_invalid", nil)
	}
	pinCache, err := PinWindowsUpdatePath(cache, true)
	if err != nil {
		return err
	}
	defer pinCache()
	pinStage, err := PinWindowsUpdatePath(stage, true)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { pinStage() }()
	files, err := os.ReadDir(stage)
	if err != nil {
		return err
	}
	var trees []string
	cdc := strings.Contains(filepath.Base(stage), cdcManifestSuffix+".")
	for _, file := range files {
		name := file.Name()
		if cdc && file.IsDir() && (name == "python" || name == "previous-runtimes" || name == "previous-deps") {
			trees = append(trees, name)
			continue
		}
		if (!windowsStageFileName(name) && !(cdc && name == "python-cache.json")) || !file.Type().IsRegular() {
			return failure("cache_stage_unknown", nil)
		}
	}
	if len(trees) != 0 {
		if err := removePythonStage(stage, trees); err != nil {
			return failure("cache_stage_unknown", err)
		}
	}
	for _, file := range files {
		if file.IsDir() {
			continue
		}
		if err := os.Remove(filepath.Join(stage, file.Name())); err != nil {
			return err
		}
	}
	pinStage()
	pinStage = func() {}
	name, err := windows.UTF16PtrFromString(stage)
	if err != nil {
		return err
	}
	return windows.RemoveDirectory(name)
}

// Called under the download lock. Windows transaction creation also holds
// this lock when it publishes its active record. Reading the atomic record
// here never inverts the state→download lock order.
func pruneWindowsDeltaStages(root string, c Config, installation, keep string) error {
	if c.Mode != "windows-policy" {
		return nil
	}
	if err := ValidateWindowsPolicyDownloadCache(root, c); err != nil {
		return err
	}
	cache := DownloadCacheDirectory(root, c)
	active, err := ReadNativeRecord(root)
	if err != nil {
		return err
	}
	keepStage := windowsDeliveryStage(keep, installation)
	var activeStage string
	if active != nil {
		activeStage = windowsDeliveryStage(active.PackagePath, active.InstallationRoot)
	}
	if err := pruneWindowsStagesIn(cache, keepStage, activeStage); err != nil {
		return err
	}
	if dir := windowsDeltaStageDirectory(cache, installation); dir != cache {
		// A copied or unregistered helper must not prune its sibling Data.
		// A missing staging directory has nothing to remove.
		if _, err := os.Lstat(dir); err != nil {
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, windows.ERROR_INVALID_DRIVE) {
				return nil
			}
			return err
		}
		if _, owned, err := WindowsUpdateApp(root, installation); err != nil {
			return err
		} else if !owned {
			return failure("native_install_location_mismatch", nil)
		}
		if err := pruneWindowsStagesIn(dir, keepStage, activeStage); err != nil {
			return err
		}
		_ = removeEmptyWindowsDeltaParents(dir)
	}
	return nil
}

func removeEmptyWindowsDeltaDirectory(path string) error {
	pin, err := PinWindowsUpdatePath(filepath.Dir(path), true)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, windows.ERROR_INVALID_DRIVE) {
		return nil
	}
	if err != nil {
		return err
	}
	defer pin()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(name, windows.DELETE|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, windows.ERROR_INVALID_DRIVE) {
		return nil
	}
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != windows.FILE_ATTRIBUTE_DIRECTORY {
		return failure("path_invalid", nil)
	}
	remove := byte(1)
	if err := windows.SetFileInformationByHandle(handle, windows.FileDispositionInfo, &remove, 1); !errors.Is(err, windows.ERROR_DIR_NOT_EMPTY) {
		return err
	}
	return nil
}

func removeEmptyWindowsDeltaParents(channel string) error {
	if err := removeEmptyWindowsDeltaDirectory(channel); err != nil {
		return err
	}
	return removeEmptyWindowsDeltaDirectory(filepath.Dir(channel))
}

func pruneWindowsStagesIn(dir, keepStage, activeStage string) error {
	pin, err := PinWindowsUpdatePath(dir, true)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, windows.ERROR_INVALID_DRIVE) {
		return nil
	}
	if err != nil {
		return err
	}
	defer pin()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() || !windowsDeltaStageName(e.Name()) {
			continue
		}
		stage := filepath.Join(dir, e.Name())
		if strings.EqualFold(stage, keepStage) || strings.EqualFold(stage, activeStage) {
			continue
		}
		if err := removeWindowsDeltaStage(dir, stage); err != nil && ErrorCode(err) != "cache_stage_unknown" {
			return err
		}
	}
	return nil
}

// RemoveWindowsAppDeltaStages removes only the updater's digest-named staging
// files. The standalone uninstaller holds the native state lock and has moved App.
func RemoveWindowsAppDeltaStages(data string) error {
	root := WindowsDeltaStagingRoot(data)
	pin, err := PinWindowsUpdatePath(root, true)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { pin() }()
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.IsDir() || !digestPattern.MatchString(entry.Name()) {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		if err := pruneWindowsStagesIn(dir, "", ""); err != nil {
			return err
		}
		if err := removeEmptyWindowsDeltaDirectory(dir); err != nil {
			return err
		}
	}
	pin()
	pin = func() {}
	return removeEmptyWindowsDeltaDirectory(root)
}

// Claim the complete published stage while the caller still holds the native
// state lock, and retain its cache lock until the pending record is durable.
func claimWindowsDeltaStage(ctx context.Context, root string, r *NativeRecord) (func(), error) {
	nop := func() {}
	if r.Mode != "windows-policy" || !isWindowsDeltaHandoff(r.PackagePath) {
		return nop, nil
	}
	c := Config{Mode: r.Mode, TrustDomain: r.TrustDomain, Audience: r.Audience, Channel: r.Channel}
	cache, ok := windowsDeltaCache(c, root, r)
	if !ok {
		return nil, failure("path_invalid", nil)
	}
	if err := ValidateWindowsPolicyDownloadCache(root, c); err != nil {
		return nil, err
	}
	lock, err := acquireDownloadLock(ctx, cache)
	if err != nil {
		return nil, err
	}
	stage := windowsDeliveryStage(r.PackagePath, r.InstallationRoot)
	pin, err := PinWindowsUpdatePath(stage, true)
	if err != nil {
		lock()
		return nil, err
	}
	for _, name := range []string{"source.json", "worker.exe"} {
		release, err := PinWindowsUpdatePath(filepath.Join(stage, name), false)
		if err != nil {
			pin()
			lock()
			return nil, err
		}
		release()
	}
	err = atomicWrite(filepath.Join(stage, "transaction"), []byte(r.TransactionID))
	if err == nil {
		err = atomicWrite(windowsDeltaSwitchPath(root), []byte(r.TransactionID+" prepared"))
	}
	pin()
	if err != nil {
		lock()
		return nil, err
	}
	return lock, nil
}

func releaseWindowsDeltaStage(ctx context.Context, root string, r *NativeRecord) {
	c := Config{Mode: r.Mode, TrustDomain: r.TrustDomain, Audience: r.Audience, Channel: r.Channel}
	cache, ok := windowsDeltaCache(c, root, r)
	if !ok || ValidateWindowsPolicyDownloadCache(root, c) != nil {
		return
	}
	lock, err := acquireDownloadLock(ctx, cache)
	if err != nil {
		return
	}
	defer lock()
	stage := windowsDeliveryStage(r.PackagePath, r.InstallationRoot)
	marker, err := readInstallProofManifest(ctx, stage, "transaction", int64(len(r.TransactionID)))
	if err != nil || string(marker) != r.TransactionID {
		return
	}
	dir := filepath.Dir(stage)
	if err := removeWindowsDeltaStage(dir, stage); err == nil && !strings.EqualFold(dir, cache) {
		_ = removeEmptyWindowsDeltaParents(dir)
	}
}
