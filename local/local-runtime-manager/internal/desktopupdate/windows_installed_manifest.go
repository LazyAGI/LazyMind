package desktopupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// MaxInstalledManifestBytes bounds the signed file list of a packaged Windows application.
const MaxInstalledManifestBytes = 4 << 20

type installedManifestEntry struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

type installedFileIdentity struct {
	Volume uint64
	ID     [16]byte
}

type windowsInstalledManifest struct {
	SchemaVersion int                      `json:"schemaVersion"`
	Kind          string                   `json:"kind"`
	TrustDomain   string                   `json:"trustDomain"`
	Audience      string                   `json:"audience"`
	Channel       string                   `json:"channel"`
	ReleaseID     string                   `json:"releaseId"`
	Version       string                   `json:"version"`
	Platform      string                   `json:"platform"`
	Arch          string                   `json:"arch"`
	Files         []installedManifestEntry `json:"files"`
}

// VerifyWindowsInstalledManifest verifies the installed files against the
// update policy's already validated target, or against the local build identity
// when checking an offline installation without a pending update. The caller
// is responsible for binding root to the selected installation.
func VerifyWindowsInstalledManifest(ctx context.Context, root string, raw []byte, c Config, target *Release) error {
	files, err := windowsManifestFiles(raw, c, target)
	if err != nil {
		return err
	}
	if err := verifyWindowsInstalledFiles(ctx, root, files); err != nil {
		return failure("installed_manifest_file", err)
	}
	return nil
}

// VerifyWindowsStartupProvider authenticates the launcher reporting a pinned
// installation. This is not a substitute for the launcher's full verification.
func VerifyWindowsStartupProvider(ctx context.Context, app string, raw []byte, c Config, expected string) error {
	if digestBytes(raw) != expected {
		return failure("build_identity_mismatch", nil)
	}
	files, err := windowsManifestFiles(raw, c, nil)
	if err != nil {
		return err
	}
	// The signed list admits folded spellings. A case-sensitive directory
	// may contain a different file under the name used by the launcher.
	var launcher installedManifestEntry
	for _, name := range []string{
		"LazyMind.exe", "LazyMindApp.exe",
		"resources/runtime/bin/local-runtime-manager.exe", "resources/runtime/bin/lazymind-update-helper.exe",
	} {
		i := slices.IndexFunc(files, func(e installedManifestEntry) bool { return strings.EqualFold(e.Path, name) })
		if i < 0 {
			return failure("build_identity_mismatch", nil)
		}
		signed := files[i].Path
		if signed != name && !SameWindowsStartupFile(filepath.Join(app, filepath.FromSlash(signed)), filepath.Join(app, filepath.FromSlash(name))) {
			return failure("build_identity_mismatch", nil)
		}
		if name == "LazyMind.exe" {
			launcher = files[i]
		}
	}
	return verifyWindowsInstalledFiles(ctx, app, []installedManifestEntry{launcher})
}

// SameWindowsStartupFile compares open file identities while the signed tree
// is pinned. A matching path alone cannot authenticate a running image.
func SameWindowsStartupFile(actual, expected string) bool {
	if !strings.EqualFold(actual, expected) {
		return false
	}
	a, err := os.Open(actual)
	if err != nil {
		return false
	}
	defer a.Close()
	b, err := os.Open(expected)
	if err != nil {
		return false
	}
	defer b.Close()
	left, err := a.Stat()
	if err != nil {
		return false
	}
	right, err := b.Stat()
	return err == nil && left.Mode().IsRegular() && os.SameFile(left, right)
}

func windowsManifestFiles(raw []byte, c Config, target *Release) ([]installedManifestEntry, error) {
	if err := ValidateConfig(c); err != nil {
		return nil, err
	}
	if c.Mode != "windows-policy" {
		return nil, failure("configuration_invalid", nil)
	}
	payload, err := decodeSignedPayload(raw, c, MaxInstalledManifestBytes)
	if err != nil {
		return nil, failure("installed_manifest_invalid", err)
	}
	releaseID, version := c.ReleaseID, c.Version
	if target != nil {
		artifact := target.InstalledManifest
		hash := sha256.Sum256(raw)
		if artifact == nil || artifact.Size != int64(len(raw)) || artifact.SHA256 != hex.EncodeToString(hash[:]) ||
			target.Platform != c.Platform || target.Arch != c.Arch || target.SigningIdentity != c.SigningIdentity ||
			target.UpdaterProtocol != c.UpdaterProtocol || !identifier.MatchString(target.ID) {
			return nil, failure("installed_manifest_invalid", nil)
		}
		releaseID, version = target.ID, target.Version
	}
	var manifest windowsInstalledManifest
	if err := decodeStrict(payload, &manifest); err != nil {
		return nil, failure("installed_manifest_invalid", err)
	}
	if manifest.SchemaVersion != 1 || manifest.Kind != "windows-installed-manifest" ||
		manifest.TrustDomain != c.TrustDomain || manifest.Audience != c.Audience || manifest.Channel != c.Channel ||
		manifest.Platform != c.Platform || manifest.Arch != c.Arch || manifest.ReleaseID != releaseID || manifest.Version != version {
		return nil, failure("installed_manifest_invalid", nil)
	}
	if err := validateWindowsFileList(manifest.Files); err != nil {
		return nil, failure("installed_manifest_file", err)
	}
	return manifest.Files, nil
}

func validateWindowsFileList(files []installedManifestEntry) error {
	seen := make(map[string]bool, len(files))
	for _, entry := range files {
		if !fs.ValidPath(entry.Path) || entry.Path == "." || strings.ContainsAny(entry.Path, "\\:<>\"|?*\x00") ||
			entry.Size < 0 || !digestPattern.MatchString(entry.SHA256) {
			return errors.New("invalid installed file entry")
		}
		for _, part := range strings.Split(entry.Path, "/") {
			if strings.TrimRight(part, " .") != part {
				return errors.New("noncanonical installed file entry")
			}
		}
		folded := strings.ToUpper(entry.Path)
		if seen[folded] {
			return errors.New("duplicate installed file entry")
		}
		seen[folded] = true
	}
	for _, required := range []string{
		"LazyMind.exe", "LazyMindApp.exe", "resources/app.asar",
		"resources/runtime/bin/lazymind-update-helper.exe",
		"resources/runtime/bin/local-runtime-manager.exe",
		"resources/runtime/config/python-components.json",
	} {
		if !seen[strings.ToUpper(required)] {
			return errors.New("required installed file entry is missing")
		}
	}
	return nil
}

func verifyWindowsInstalledFiles(ctx context.Context, directory string, files []installedManifestEntry) error {
	if !filepath.IsAbs(directory) || filepath.Clean(directory) != directory {
		return errors.New("invalid installation directory")
	}
	if info, err := os.Lstat(directory); err != nil || !info.IsDir() {
		return errors.New("installation directory is unavailable or aliased")
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer root.Close()
	identities := make(map[installedFileIdentity]bool, len(files))
	for _, entry := range files {
		if err := verifyWindowsInstalledFile(ctx, root, entry, identities); err != nil {
			return err
		}
	}
	return nil
}

func verifyWindowsInstalledFile(ctx context.Context, root *os.Root, entry installedManifestEntry, identities map[installedFileIdentity]bool) error {
	hash, err := hashWindowsInstalledFile(ctx, root, entry.Path, entry.Size, identities)
	if err != nil {
		return err
	}
	if hash != entry.SHA256 {
		return errors.New("installed file does not match its signed entry")
	}
	return nil
}

func hashWindowsInstalledFile(ctx context.Context, root *os.Root, path string, size int64, identities map[installedFileIdentity]bool) (string, error) {
	name, err := filepath.Localize(path)
	if err != nil {
		return "", err
	}
	for parent := filepath.Dir(name); parent != "."; parent = filepath.Dir(parent) {
		if info, err := root.Lstat(parent); err != nil || !info.IsDir() {
			return "", errors.New("installed file parent is unavailable or aliased")
		}
	}
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() != size {
		return "", errors.New("installed file is unavailable or has an unexpected size or type")
	}
	return hashInstalledLeaf(ctx, root, name, info, size, identities)
}

func hashInstalledLeaf(ctx context.Context, root *os.Root, name string, info os.FileInfo, size int64, identities map[installedFileIdentity]bool) (string, error) {
	file, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Size() != size {
		return "", errors.New("installed file changed before verification")
	}
	identity, err := readInstalledFileIdentity(file, opened)
	if err != nil {
		return "", err
	}
	if identities[identity] {
		return "", errors.New("installed file aliases another signed entry")
	}
	identities[identity] = true
	hash := sha256.New()
	reader := contextReader{ctx: ctx, reader: file}
	n, err := io.Copy(hash, io.LimitReader(reader, size))
	if err != nil {
		return "", err
	}
	var extra [1]byte
	_, end := reader.Read(extra[:])
	if end != nil && !errors.Is(end, io.EOF) {
		return "", end
	}
	if end == nil || n != size {
		return "", errors.New("installed file does not match its signed entry")
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
