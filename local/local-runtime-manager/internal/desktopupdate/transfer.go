package desktopupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type Progress struct {
	Status          string `json:"status"`
	DownloadedBytes int64  `json:"downloadedBytes"`
	TotalBytes      int64  `json:"totalBytes"`
}

// NetworkBytes counts artifact response bodies actually read, including retries
// and the optional feed. Cache hits, policy requests and HTTP headers are excluded.
type DownloadStats struct {
	NetworkBytes int64 `json:"networkBytes"`
	ElapsedMs    int64 `json:"elapsedMs"`
}

type DownloadReceipt struct {
	TransferStats         *DownloadStats    `json:"transferStats,omitempty"`
	Status                string            `json:"status"`
	ReleaseID             string            `json:"releaseId"`
	Version               string            `json:"version"`
	PolicySequence        uint64            `json:"policySequence"`
	PolicyDigest          string            `json:"policyDigest"`
	PackagePath           string            `json:"packagePath,omitempty"`
	FileDelta             *FileDeltaReceipt `json:"fileDelta,omitempty"`
	FeedPath              string            `json:"feedPath"`
	ComponentsPath        string            `json:"componentsPath"`
	InstalledManifestPath string            `json:"installedManifestPath,omitempty"`
}

func Discover(ctx context.Context, c Config, state LocalState, root string, client *http.Client, now time.Time) (Decision, error) {
	if err := ValidateConfig(c); err != nil {
		return Decision{}, err
	}
	started := time.Now()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var envelope []byte
	err := withHTTP(ctx, c, client, c.PolicyURL, func(_ context.Context, response *http.Response) error {
		if response.ContentLength > MaxEnvelopeBytes {
			return failure("policy_too_large", nil)
		}
		var err error
		envelope, err = io.ReadAll(io.LimitReader(response.Body, MaxEnvelopeBytes+1))
		if err != nil {
			return failure("network_unavailable", err)
		}
		if len(envelope) > MaxEnvelopeBytes {
			return failure("policy_too_large", nil)
		}
		return nil
	})
	if err != nil {
		return Decision{}, err
	}
	// Policy time advances during retries; a policy that expired while fetching
	// cannot be accepted using the older timestamp captured at command startup.
	return Check(ctx, envelope, c, state, root, false, now.Add(time.Since(started)))
}

// DownloadCacheDirectory returns the cache partition for the configured update channel.
func DownloadCacheDirectory(root string, c Config) string {
	partition := sha256.Sum256([]byte(c.TrustDomain + "\x00" + c.Audience + "\x00" + c.Channel))
	return filepath.Join(root, "downloads", hex.EncodeToString(partition[:]))
}

func Download(ctx context.Context, c Config, state LocalState, root, expectedReleaseID string, client *http.Client, now time.Time, progress func(Progress)) (DownloadReceipt, error) {
	return DownloadForInstallation(ctx, c, state, root, expectedReleaseID, client, now, progress, false)
}

// DownloadForInstallation selects a file delta only for an installer that can consume it.
func DownloadForInstallation(ctx context.Context, c Config, state LocalState, root, expectedReleaseID string, client *http.Client, now time.Time, progress func(Progress), supportsDelta bool) (DownloadReceipt, error) {
	return downloadWithStage(ctx, c, state, root, expectedReleaseID, client, now, progress, supportsDelta, "", nil)
}

// DownloadForDesktop additionally prepares a platform-installable payload using
// this signed client's packaged runtime resources while the old app is running.
func DownloadForDesktop(ctx context.Context, c Config, state LocalState, root, releaseID string, client *http.Client, now time.Time, progress func(Progress), supportsDelta bool, runtimeResources string) (DownloadReceipt, error) {
	if c.Mode == "windows-policy" && runtimeResources == "" {
		return DownloadReceipt{}, failure("windows_source_inventory_unknown", nil)
	}
	return downloadWithStage(ctx, c, state, root, releaseID, client, now, progress, supportsDelta, runtimeResources, stageDesktopDelivery)
}

type desktopDeliveryPreparer func(context.Context, Config, Decision, string, string, DownloadReceipt) (string, error)

func stageDesktopDelivery(ctx context.Context, c Config, d Decision, cache, installation string, receipt DownloadReceipt) (string, error) {
	if c.Mode == "windows-policy" && runtime.GOOS != "windows" {
		return "", failure("native_install_unavailable", nil)
	}
	return stagePlatformFileDelta(ctx, c, d, cache, installation, receipt)
}

func downloadWithStage(ctx context.Context, c Config, state LocalState, root, expectedReleaseID string, client *http.Client, now time.Time, progress func(Progress), supportsDelta bool, runtimeResources string, prepare desktopDeliveryPreparer) (DownloadReceipt, error) {
	started := time.Now()
	if err := ValidateWindowsPolicyDownloadCache(root, c); err != nil {
		return DownloadReceipt{}, err
	}
	decision, err := Discover(ctx, c, state, root, client, now)
	if err != nil {
		return DownloadReceipt{}, err
	}
	if (decision.Status != "direct" && decision.Status != "bridge") || decision.Next == nil || decision.Next.ID != expectedReleaseID {
		return DownloadReceipt{}, failure("offer_changed", nil)
	}
	target := decision.Next
	dir := DownloadCacheDirectory(root, c)
	if err := ValidateWindowsPolicyDownloadCache(root, c); err != nil {
		return DownloadReceipt{}, err
	}
	if err := ensureDirectory(dir); err != nil {
		return DownloadReceipt{}, failure("cache_write", err)
	}
	if err := ValidateWindowsPolicyDownloadCache(root, c); err != nil {
		return DownloadReceipt{}, err
	}
	release, err := acquireDownloadLock(ctx, dir)
	if err != nil {
		return DownloadReceipt{}, err
	}
	defer release()
	// Only this holder can own partial files in this namespace. This also cleans
	// a helper terminated by Windows after its graceful cancellation timed out.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return DownloadReceipt{}, failure("cache_read", err)
	}
	for _, entry := range entries {
		if c.Platform == "darwin" && entry.IsDir() && strings.HasPrefix(entry.Name(), ".verify-app-") {
			// All Mac staging uses the same cache lock, including signature checking.
			if err := removeMacVerificationDir(filepath.Join(dir, entry.Name())); err != nil {
				return DownloadReceipt{}, failure("cache_write", err)
			}
			continue
		}
		if strings.HasPrefix(entry.Name(), ".download-") && strings.HasSuffix(entry.Name(), ".part") && !entry.IsDir() {
			if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil {
				return DownloadReceipt{}, failure("cache_write", err)
			}
		}
	}
	receipt := DownloadReceipt{Status: "downloaded", ReleaseID: target.ID, Version: target.Version, PolicySequence: decision.PolicySequence, PolicyDigest: decision.PolicyDigest}
	packageExtension := ".zip"
	if target.Platform == "windows" {
		packageExtension = ".exe"
	}
	guardWindows := c.Mode == "windows-policy" && runtimeResources != ""
	if guardWindows {
		packageExtension = ".guarded.exe"
	}
	full := downloadArtifact{target.Package, packageExtension, &receipt.PackagePath}
	artifacts := []downloadArtifact{full}
	// In-place Windows deltas cannot move files across volumes. On a split
	// installation, download only the guarded full package when required.
	deltaCanInstall := !guardWindows || strings.EqualFold(filepath.VolumeName(dir), filepath.VolumeName(runtimeResources))
	if supportsDelta && c.UpdaterProtocol == 2 && deltaCanInstall {
		receipt.TransferStats = &DownloadStats{}
		delta, feedPath, err := selectFileDelta(ctx, c, decision, dir, client, receipt.TransferStats)
		if err != nil {
			return DownloadReceipt{}, err
		}
		if delta != nil && (runtimeResources == "" || (c.Platform == "windows" && delta.WindowsInstall) || (c.Platform == "darwin" && delta.MacPackage != nil)) {
			receipt.FileDelta = delta
			receipt.FeedPath = feedPath
			artifacts[0] = downloadArtifact{delta.Artifact, ".delta.zip", &delta.Path}
		}
	}
	// V2 Electron builds generate their feed locally from the verified package.
	if c.UpdaterProtocol == 1 {
		artifacts = append(artifacts, downloadArtifact{target.Feed, ".yml", &receipt.FeedPath})
	}
	artifacts = append(artifacts, downloadArtifact{target.Components, ".json", &receipt.ComponentsPath})
	if c.Mode == "windows-policy" {
		artifacts = append(artifacts, downloadArtifact{*target.InstalledManifest, ".json", &receipt.InstalledManifestPath})
	}
	guardedPath := filepath.Join(dir, target.Package.SHA256+".guarded.exe")
	retainStage := false
	if guardWindows {
		keep := guardedPath
		if receipt.FileDelta != nil {
			keep = filepath.Join(dir, receipt.FileDelta.Artifact.SHA256+".delta.zip")
		}
		if err := pruneWindowsDeltaStages(root, c, keep); err != nil {
			return DownloadReceipt{}, err
		}
		defer func() {
			if !retainStage || ctx.Err() != nil {
				_ = pruneWindowsDeltaStages(root, c, "")
			}
		}()
		if decision.Source == nil || decision.Source.InstalledManifest == nil {
			return DownloadReceipt{}, failure("windows_source_inventory_unknown", nil)
		}
		feed := decision.Source.Feed
		if feed.Size <= 0 || feed.Size > MaxEnvelopeBytes {
			return DownloadReceipt{}, failure("windows_source_inventory_unknown", nil)
		}
		_, err := cacheDownloadArtifact(ctx, c, client, dir, feed, ".feed.json", func(int64) {}, receipt.TransferStats)
		if ErrorCode(err) == "release_missing" {
			return DownloadReceipt{}, failure("windows_source_inventory_unknown", err)
		}
		if err != nil {
			return DownloadReceipt{}, err
		}
	}
	// NSIS owns the complete old installation even when there is no usable
	// target feed, delta index, or archive. Prove the source before requesting
	// installer bytes and keep the native stage for the same admitted hop.
	prepareGuardedFull := func() error {
		path, err := prepare(ctx, c, decision, dir, runtimeResources, receipt)
		if err != nil {
			return err
		}
		if path != guardedPath {
			return failure("windows_source_inventory_unknown", nil)
		}
		receipt.PackagePath = path
		return nil
	}
	if guardWindows && receipt.FileDelta == nil {
		if err := prepareGuardedFull(); err != nil {
			return DownloadReceipt{}, err
		}
	}
	failed, err := downloadArtifacts(ctx, c, dir, client, artifacts, progress, receipt.TransferStats)
	if err != nil && receipt.FileDelta != nil && failed == 0 && ErrorCode(err) == "release_missing" {
		receipt.FileDelta, receipt.FeedPath = nil, ""
		if guardWindows {
			if err := prepareGuardedFull(); err != nil {
				return DownloadReceipt{}, err
			}
		}
		artifacts[0] = full
		_, err = downloadArtifacts(ctx, c, dir, client, artifacts, progress, receipt.TransferStats)
	}
	if err != nil {
		return DownloadReceipt{}, err
	}
	if receipt.FileDelta != nil {
		if err := verifyDeltaHeader(ctx, receipt.FileDelta, target); err != nil {
			return DownloadReceipt{}, err
		}
	}
	if receipt.FileDelta != nil && runtimeResources != "" {
		receipt.PackagePath, err = prepare(ctx, c, decision, dir, runtimeResources, receipt)
		guardedFull := guardWindows && err == nil && receipt.PackagePath == guardedPath
		macFull := c.Platform == "darwin" && err != nil && (ErrorCode(err) == "delta_base_unavailable" || ErrorCode(err) == "native_space_insufficient")
		if ctx.Err() == nil && (guardedFull || macFull) {
			receipt.FileDelta, receipt.FeedPath = nil, ""
			artifacts[0] = full
			if guardedFull {
				if e := pruneWindowsDeltaStages(root, c, guardedPath); e != nil {
					return DownloadReceipt{}, e
				}
			}
			_, err = downloadArtifacts(ctx, c, dir, client, artifacts, progress, receipt.TransferStats)
		}
		if err != nil {
			return DownloadReceipt{}, err
		}
	}
	if receipt.TransferStats != nil {
		receipt.TransferStats.ElapsedMs = time.Since(started).Milliseconds()
	}
	if err := ctx.Err(); err != nil {
		return DownloadReceipt{}, err
	}
	retainStage = receipt.FileDelta != nil || strings.HasSuffix(receipt.PackagePath, ".guarded.exe")
	return receipt, nil
}

// A signed bundle may contain nonempty 0555 directories. Grant the owner
// traversal/removal rights only inside our disposable tree, never through
// bundle symlinks. This also handles a verification interrupted on last launch.
func removeMacVerificationDir(name string) error {
	err := os.RemoveAll(name)
	if !errors.Is(err, fs.ErrPermission) {
		return err
	}
	root, err := os.OpenRoot(name)
	if err != nil {
		return err
	}
	err = fs.WalkDir(root.FS(), ".", func(relative string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return root.Chmod(relative, 0700)
		}
		return nil
	})
	closeErr := root.Close()
	if err != nil || closeErr != nil {
		return errors.Join(err, closeErr)
	}
	return os.RemoveAll(name)
}

type downloadArtifact struct {
	Artifact
	extension string
	path      *string
}

func downloadArtifacts(ctx context.Context, c Config, dir string, client *http.Client, artifacts []downloadArtifact, progress func(Progress), stats *DownloadStats) (int, error) {
	var total, completed, reported int64
	var lastSent time.Time
	var lastDelivered int64
	for _, a := range artifacts {
		if a.Size > 9007199254740991-total {
			return -1, failure("artifact_size", nil)
		}
		total += a.Size
	}
	report := func(current int64) {
		value := completed + current
		if value < reported {
			value = reported
		}
		if value > total {
			value = total
		}
		reported = value
		if progress != nil {
			if !lastSent.IsZero() && !(lastDelivered == 0 && value > 0) && value != total && time.Since(lastSent) < 250*time.Millisecond {
				return
			}
			lastSent = time.Now()
			lastDelivered = value
			progress(Progress{Status: "downloading", DownloadedBytes: value, TotalBytes: total})
		}
	}
	report(0)
	for i, a := range artifacts {
		if err := ctx.Err(); err != nil {
			return i, err
		}
		destination, err := cacheDownloadArtifact(ctx, c, client, dir, a.Artifact, a.extension, report, stats)
		if err != nil {
			return i, err
		}
		*a.path = destination
		completed += a.Size
		report(0)
	}
	return -1, ctx.Err()
}

func cacheDownloadArtifact(ctx context.Context, c Config, client *http.Client, dir string, a Artifact, extension string, report func(int64), stats *DownloadStats) (string, error) {
	destination := filepath.Join(dir, a.SHA256+extension)
	valid, err := verifyCachedArtifact(ctx, destination, a)
	if err != nil {
		return "", failure("cache_read", err)
	}
	if !valid {
		if err := os.Remove(destination); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", failure("cache_write", err)
		}
		free, err := downloadSpaceAvailable(dir)
		if err != nil {
			return "", failure("native_space_unknown", err)
		}
		if free < uint64(a.Size) {
			return "", failure("native_space_insufficient", nil)
		}
		if err := withHTTP(ctx, c, client, a.URL, func(attempt context.Context, r *http.Response) error {
			return writeArtifact(attempt, r, a, destination, report, stats)
		}); err != nil {
			return "", err
		}
	}
	return destination, nil
}

func verifyCachedArtifact(ctx context.Context, name string, a Artifact) (bool, error) {
	info, err := os.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() != a.Size {
		return false, nil
	}
	f, err := os.Open(name)
	if err != nil {
		return false, err
	}
	defer f.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(contextReader{ctx: ctx, reader: f}, a.Size+1))
	if err != nil {
		return false, err
	}
	return n == a.Size && hex.EncodeToString(hash.Sum(nil)) == a.SHA256, nil
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(buffer []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(buffer)
}

func writeArtifact(ctx context.Context, response *http.Response, a Artifact, destination string, progress func(int64), stats *DownloadStats) error {
	if response.ContentLength >= 0 && response.ContentLength != a.Size {
		return failure("artifact_size", nil)
	}
	f, err := os.CreateTemp(filepath.Dir(destination), ".download-*.part")
	if err != nil {
		return failure("cache_write", err)
	}
	temporary := f.Name()
	defer os.Remove(temporary)
	defer f.Close()
	hash := sha256.New()
	reader := io.LimitReader(response.Body, a.Size+1)
	buffer := make([]byte, 128*1024)
	var received int64
	for {
		n, readErr := reader.Read(buffer)
		if n > 0 {
			received += int64(n)
			if stats != nil {
				stats.NetworkBytes += int64(n)
			}
			if received > a.Size {
				return failure("artifact_size", nil)
			}
			if _, err := f.Write(buffer[:n]); err != nil {
				return failure("cache_write", err)
			}
			_, _ = hash.Write(buffer[:n])
			progress(received)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return failure("network_unavailable", readErr)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if received != a.Size {
		return failure("artifact_size", nil)
	}
	if hex.EncodeToString(hash.Sum(nil)) != a.SHA256 {
		return failure("artifact_hash", nil)
	}
	if err := f.Sync(); err != nil {
		return failure("cache_write", err)
	}
	if err := f.Close(); err != nil {
		return failure("cache_write", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := replaceFile(temporary, destination); err != nil {
		return failure("cache_write", err)
	}
	return nil
}

func acquireDownloadLock(ctx context.Context, dir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dir, "download.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, failure("cache_lock", err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		if err := waitCtx.Err(); err != nil {
			_ = f.Close()
			return nil, failure("download_busy", err)
		}
		locked, err := tryLock(f)
		if err != nil {
			_ = f.Close()
			return nil, failure("cache_lock", err)
		}
		if locked {
			return func() { unlock(f); _ = f.Close() }, nil
		}
		if err := waitForRetry(waitCtx, 20*time.Millisecond); err != nil {
			_ = f.Close()
			return nil, failure("download_busy", err)
		}
	}
}

func VerifyArtifact(ctx context.Context, filename string, artifact Artifact) error {
	ok, err := verifyCachedArtifact(ctx, filename, artifact)
	if err != nil {
		return failure("artifact_hash", err)
	}
	if !ok {
		return failure("artifact_hash", nil)
	}
	return nil
}
