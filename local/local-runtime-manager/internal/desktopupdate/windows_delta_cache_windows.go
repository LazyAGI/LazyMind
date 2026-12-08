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
	for _, extension := range []string{".delta.zip", ".guarded.exe"} {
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

func windowsDeltaStageName(name string) bool {
	for _, suffix := range []string{".delta.zip.stage", ".delta.zip.preparing", ".guarded.exe.stage", ".guarded.exe.preparing"} {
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
	for p, s := range map[string]string{".trust-": ".tmp", ".delta-": ".part"} {
		if strings.HasPrefix(name, p) && strings.HasSuffix(name, s) {
			digits := name[len(p) : len(name)-len(s)]
			return len(digits) > 0 && len(digits) <= 20 && strings.Trim(digits, "0123456789") == ""
		}
	}
	return false
}

// The caller holds the channel download lock. Pin both directory chains, and
// unlink only ordinary files in the updater's flat, digest-named namespace.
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
	for _, file := range files {
		if !windowsStageFileName(file.Name()) || !file.Type().IsRegular() {
			return failure("cache_stage_unknown", nil)
		}
	}
	for _, file := range files {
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
func pruneWindowsDeltaStages(root string, c Config, keep string) error {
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
	entries, err := os.ReadDir(cache)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() || !windowsDeltaStageName(e.Name()) {
			continue
		}
		stage := filepath.Join(cache, e.Name())
		if stage == windowsDeltaStage(keep) || active != nil && stage == windowsDeltaStage(active.PackagePath) {
			continue
		}
		if err := removeWindowsDeltaStage(cache, stage); err != nil && ErrorCode(err) != "cache_stage_unknown" {
			return err
		}
	}
	return nil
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
	stage := windowsDeltaStage(r.PackagePath)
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
	stage := windowsDeltaStage(r.PackagePath)
	marker, err := readInstallProofManifest(ctx, stage, "transaction", int64(len(r.TransactionID)))
	if err != nil || string(marker) != r.TransactionID {
		return
	}
	_ = removeWindowsDeltaStage(cache, stage)
}
