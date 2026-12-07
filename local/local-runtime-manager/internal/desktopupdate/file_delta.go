package desktopupdate

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

type PreparedMacPackage struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type FileDeltaReceipt struct {
	WindowsInstall      bool                `json:"-"`
	MacPackage          *PreparedMacPackage `json:"macPackage,omitempty"`
	Path                string              `json:"path"`
	SourceReleaseID     string              `json:"sourceReleaseId"`
	SourcePackageSHA256 string              `json:"sourcePackageSHA256"`
	TargetPackageSHA256 string              `json:"targetPackageSHA256"`
	Artifact            Artifact            `json:"artifact"`
}

type fileDeltaIndex struct {
	WindowsInstall      int      `json:"windowsFileDelta,omitempty"`
	Version             int      `json:"version"`
	TargetReleaseID     string   `json:"targetReleaseId"`
	TargetPackageSHA256 string   `json:"targetPackageSHA256"`
	EmptyDirectories    []string `json:"emptyDirectories,omitempty"`
	Sources             map[string]struct {
		MacPackage          *PreparedMacPackage `json:"macPackage,omitempty"`
		SourcePackageSHA256 string              `json:"sourcePackageSHA256"`
		SHA256              string              `json:"sha256"`
		Size                int64               `json:"size"`
	} `json:"sources"`
}

// The verified policy pins the feed. Older clients ignore the optional index
// and the caller still needs a compatible direct edge or first bridge hop.
func fileDeltaForFeed(c Config, decision Decision, raw []byte) (*FileDeltaReceipt, error) {
	source, target := decision.Source, decision.Next
	if (decision.Status != "direct" && decision.Status != "bridge") || source == nil || target == nil || decision.Edge == nil ||
		source.ID != c.ReleaseID || decision.Edge.SourceID != source.ID || decision.Edge.TargetID != target.ID {
		return nil, failure("offer_changed", nil)
	}
	digest := sha256.Sum256(raw)
	if int64(len(raw)) != target.Feed.Size || hex.EncodeToString(digest[:]) != target.Feed.SHA256 {
		return nil, failure("artifact_hash", nil)
	}
	if !bytes.HasPrefix(bytes.TrimSpace(raw), []byte("{")) {
		return nil, nil
	} // legacy YAML feed
	var feed struct {
		FileDelta json.RawMessage `json:"fileDelta"`
	}
	if err := json.Unmarshal(raw, &feed); err != nil {
		return nil, failure("delta_index_invalid", err)
	}
	if len(feed.FileDelta) == 0 {
		return nil, nil
	}
	var index fileDeltaIndex
	if err := decodeStrict(feed.FileDelta, &index); err != nil || index.Version != 1 || index.TargetReleaseID != target.ID || index.TargetPackageSHA256 != target.Package.SHA256 || index.Sources == nil {
		return nil, failure("delta_index_invalid", err)
	}
	entry, ok := index.Sources[source.ID]
	if !ok {
		return nil, nil
	}
	if entry.SourcePackageSHA256 != source.Package.SHA256 || !digestPattern.MatchString(entry.SHA256) || entry.Size <= 0 || entry.Size >= target.Package.Size {
		return nil, failure("delta_index_invalid", nil)
	}
	base, err := ResolveURL(c, target.Feed.URL)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(base)
	if err != nil || u.RawQuery != "" || !strings.HasSuffix(u.Path, "/releases/"+target.ID+"/feed.json") {
		return nil, failure("delta_index_invalid", err)
	}
	address := u.ResolveReference(&url.URL{Path: "deltas/" + source.ID + ".zip"}).String()
	if entry.MacPackage != nil && (target.Platform != "darwin" || !digestPattern.MatchString(entry.MacPackage.SHA256) || entry.MacPackage.Size <= 0 || entry.MacPackage.Size > target.Package.UnpackedBytes+(128<<20)) {
		return nil, failure("delta_index_invalid", nil)
	}
	return &FileDeltaReceipt{WindowsInstall: index.WindowsInstall == 1, MacPackage: entry.MacPackage, SourceReleaseID: source.ID, SourcePackageSHA256: source.Package.SHA256, TargetPackageSHA256: target.Package.SHA256, Artifact: Artifact{URL: address, SHA256: entry.SHA256, Size: entry.Size}}, nil
}

func selectFileDelta(ctx context.Context, c Config, d Decision, dir string, client *http.Client, stats *DownloadStats) (*FileDeltaReceipt, string, error) {
	if d.Next.Feed.Size > MaxEnvelopeBytes {
		return nil, "", nil
	}
	name, err := cacheDownloadArtifact(ctx, c, client, dir, d.Next.Feed, ".feed.json", func(int64) {}, stats)
	if ErrorCode(err) == "release_missing" {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	delta, err := readFileDeltaFeed(c, d, name)
	return delta, name, err
}

func readFileDeltaFeed(c Config, d Decision, name string) (*FileDeltaReceipt, error) {
	if d.Next == nil || d.Next.Feed.Size <= 0 || d.Next.Feed.Size > MaxEnvelopeBytes {
		return nil, failure("delta_index_invalid", nil)
	}
	before, err := os.Lstat(name)
	if err != nil || !before.Mode().IsRegular() || before.Size() != d.Next.Feed.Size {
		return nil, failure("cache_read", err)
	}
	file, err := os.Open(name)
	if err != nil {
		return nil, failure("cache_read", err)
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return nil, failure("cache_read", err)
	}
	raw, err := io.ReadAll(io.LimitReader(file, d.Next.Feed.Size+1))
	if err != nil {
		return nil, failure("cache_read", err)
	}
	return fileDeltaForFeed(c, d, raw)
}

func verifyDeltaHeader(ctx context.Context, receipt *FileDeltaReceipt, target *Release) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	archive, err := zip.OpenReader(receipt.Path)
	if err != nil {
		return failure("delta_archive_invalid", err)
	}
	defer archive.Close()
	var header *zip.File
	for _, member := range archive.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		if member.Name == "delta.json" {
			if header != nil || member.UncompressedSize64 > 32<<20 {
				return failure("delta_archive_invalid", nil)
			}
			header = member
		}
	}
	if header == nil {
		return failure("delta_archive_invalid", nil)
	}
	reader, err := header.Open()
	if err != nil {
		return failure("delta_archive_invalid", err)
	}
	defer reader.Close()
	raw, err := io.ReadAll(io.LimitReader(contextReader{ctx: ctx, reader: reader}, (32<<20)+1))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || uint64(len(raw)) != header.UncompressedSize64 {
		return failure("delta_archive_invalid", err)
	}
	var identity struct {
		SchemaVersion                                                                              int
		Platform, Arch, SourceReleaseID, TargetReleaseID, SourcePackageSHA256, TargetPackageSHA256 string
	}
	if json.Unmarshal(raw, &identity) != nil || identity.SchemaVersion != 1 || identity.Platform != target.Platform ||
		identity.Arch != target.Arch || identity.SourceReleaseID != receipt.SourceReleaseID || identity.SourcePackageSHA256 != receipt.SourcePackageSHA256 ||
		identity.TargetReleaseID != target.ID || identity.TargetPackageSHA256 != target.Package.SHA256 {
		return failure("delta_archive_invalid", nil)
	}
	return nil
}

func IsFileDeltaDelivery(path string) bool {
	return strings.HasSuffix(path, ".mac.zip") || strings.HasSuffix(path, ".delta.zip") || strings.HasSuffix(path, ".guarded.exe")
}

// DeliveryArtifact resolves the payload exclusively from an already verified decision
// and its pinned feed. A locally stored transaction or Electron receipt cannot choose a digest.
func DeliveryArtifact(root string, c Config, d Decision, path string) (Artifact, error) {
	if d.Next == nil {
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
		if !strings.HasSuffix(path, ".delta.zip") {
			return Artifact{}, failure("windows_source_inventory_unknown", nil)
		}
	}
	if !IsFileDeltaDelivery(path) {
		return d.Next.Package, nil
	}
	delta, err := readFileDeltaFeed(c, d, filepath.Join(cache, d.Next.Feed.SHA256+".feed.json"))
	if err != nil {
		return Artifact{}, err
	}
	if delta != nil {

		if c.Mode == "windows-policy" && delta.WindowsInstall && path == filepath.Join(cache, delta.Artifact.SHA256+".delta.zip") {
			return delta.Artifact, nil
		}
		if c.Platform == "darwin" && delta.MacPackage != nil && path == filepath.Join(cache, delta.MacPackage.SHA256+".mac.zip") {
			return Artifact{SHA256: delta.MacPackage.SHA256, Size: delta.MacPackage.Size}, nil
		}
	}
	return Artifact{}, failure("offer_changed", nil)
}

func VerifyDelivery(ctx context.Context, root string, c Config, d Decision, path string) error {
	artifact, err := DeliveryArtifact(root, c, d, path)
	if err != nil {
		return err
	}
	return VerifyArtifact(ctx, path, artifact)
}
