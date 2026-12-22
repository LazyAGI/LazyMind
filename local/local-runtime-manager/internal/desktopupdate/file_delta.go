package desktopupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

type PreparedMacPackage struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type deliveryFeed struct {
	MacInstall    *PreparedMacPackage `json:"macInstall"`
	RetiredDelta  json.RawMessage     `json:"fileDelta"`
	CDC           json.RawMessage     `json:"cdc"`
	WindowsCDC    json.RawMessage     `json:"windowsCDC"`
	WindowsPython json.RawMessage     `json:"windowsPythonSHA256"`
}

// Normalize only after authenticating the original feed. Older Windows
// helpers ignore the extension and follow their guarded full-install path.
func (f *deliveryFeed) normalize(platform string) (string, error) {
	if len(f.RetiredDelta) != 0 {
		return "", failure("delta_index_invalid", nil)
	}
	if len(f.WindowsCDC) != 0 {
		if platform != "windows" || len(f.CDC) != 0 || len(f.WindowsPython) != 0 || f.MacInstall != nil {
			return "", failure("delta_index_invalid", nil)
		}
		var ext struct {
			Index  json.RawMessage `json:"index"`
			Python json.RawMessage `json:"pythonSHA256"`
		}
		if err := decodeStrict(f.WindowsCDC, &ext); err != nil || len(ext.Index) == 0 {
			return "", failure("delta_index_invalid", err)
		}
		f.CDC, f.WindowsPython = ext.Index, ext.Python
	}
	if len(f.CDC) != 0 {
		if _, err := cdcPin(f.CDC); err != nil {
			return "", err
		}
	}
	var python string
	if len(f.WindowsPython) != 0 {
		if err := json.Unmarshal(f.WindowsPython, &python); err != nil || platform != "windows" || len(f.CDC) == 0 || !digestPattern.MatchString(python) {
			return "", failure("delta_index_invalid", err)
		}
	}
	return python, nil
}

func selectDeliveryFeed(ctx context.Context, c Config, d Decision, dir string, client *http.Client, stats *DownloadStats) (deliveryFeed, string, error) {
	if d.Next.Feed.Size > MaxEnvelopeBytes {
		return deliveryFeed{}, "", nil
	}
	name, err := cacheDownloadArtifact(ctx, c, client, dir, d.Next.Feed, ".feed.json", func(int64) {}, stats)
	if ErrorCode(err) == "release_missing" {
		return deliveryFeed{}, "", nil
	}
	if err != nil {
		return deliveryFeed{}, "", err
	}
	feed, err := readDeliveryFeed(c, d, name)
	return feed, name, err
}

// The policy pins the exact bytes for either delivery format. A cached feed
// must pass the same edge and digest checks on every handoff.
func readDeliveryFeed(c Config, d Decision, name string) (deliveryFeed, error) {
	if d.Next == nil || d.Next.Feed.Size <= 0 || d.Next.Feed.Size > MaxEnvelopeBytes {
		return deliveryFeed{}, failure("delta_index_invalid", nil)
	}
	if (d.Status != "direct" && d.Status != "bridge") || d.Source == nil || d.Edge == nil ||
		d.Source.ID != c.ReleaseID || d.Edge.SourceID != d.Source.ID || d.Edge.TargetID != d.Next.ID {
		return deliveryFeed{}, failure("offer_changed", nil)
	}
	before, err := os.Lstat(name)
	if err != nil || !before.Mode().IsRegular() || before.Size() != d.Next.Feed.Size {
		return deliveryFeed{}, failure("cache_read", err)
	}
	file, err := os.Open(name)
	if err != nil {
		return deliveryFeed{}, failure("cache_read", err)
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return deliveryFeed{}, failure("cache_read", err)
	}
	raw, err := io.ReadAll(io.LimitReader(file, d.Next.Feed.Size+1))
	if err != nil {
		return deliveryFeed{}, failure("cache_read", err)
	}
	digest := sha256.Sum256(raw)
	if int64(len(raw)) != d.Next.Feed.Size || hex.EncodeToString(digest[:]) != d.Next.Feed.SHA256 {
		return deliveryFeed{}, failure("artifact_hash", nil)
	}
	var feed deliveryFeed
	if bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		if err := json.Unmarshal(raw, &feed); err != nil {
			return deliveryFeed{}, failure("delta_index_invalid", err)
		}
		if _, err := feed.normalize(c.Platform); err != nil {
			return deliveryFeed{}, err
		}
	}
	return feed, nil
}

// IsFileDeltaDelivery identifies prepared deliveries bound to the native
// transaction path, including a guarded full installer on Windows.
func IsFileDeltaDelivery(path string) bool {
	return strings.HasSuffix(path, ".mac.zip") || IsWindowsFileSwitch(path) || strings.HasSuffix(path, ".guarded.exe")
}

// DeliveryArtifact resolves the payload exclusively from an already verified decision
// and its pinned feed. A locally stored transaction or Electron receipt cannot choose a digest.
func DeliveryArtifact(root string, c Config, d Decision, path string) (Artifact, error) {
	if d.Next == nil {
		return Artifact{}, failure("offer_changed", nil)
	}
	if strings.HasSuffix(path, ".delta.zip") {
		return Artifact{}, failure("offer_changed", nil)
	}
	cache := DownloadCacheDirectory(root, c)
	if c.Mode == "windows-policy" {
		if d.Source == nil || d.Edge == nil || (d.Status != "direct" && d.Status != "bridge") || d.Source.ID != c.ReleaseID || d.Edge.SourceID != c.ReleaseID || d.Edge.TargetID != d.Next.ID {
			return Artifact{}, failure("offer_changed", nil)
		}
		if path == filepath.Join(cache, d.Next.Package.SHA256+".guarded.exe") {
			return d.Next.Package, nil
		}
		// A plain NSIS file has no source-inventory handoff. Old transactions
		// already dispatched to NSIS use the existing installation proof.
		if !IsWindowsFileSwitch(path) {
			return Artifact{}, failure("windows_source_inventory_unknown", nil)
		}
	}
	if !IsFileDeltaDelivery(path) {
		return d.Next.Package, nil
	}
	feed, err := readDeliveryFeed(c, d, filepath.Join(cache, d.Next.Feed.SHA256+".feed.json"))
	if err != nil {
		return Artifact{}, err
	}
	return cdcDeliveryArtifact(cache, c, d, feed, path)
}

func VerifyDelivery(ctx context.Context, root string, c Config, d Decision, path string) error {
	artifact, err := DeliveryArtifact(root, c, d, path)
	if err != nil {
		return err
	}
	return VerifyArtifact(ctx, path, artifact)
}
