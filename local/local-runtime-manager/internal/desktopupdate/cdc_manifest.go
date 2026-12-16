package desktopupdate

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"golang.org/x/text/unicode/norm"
)

const (
	MaxCDCIndexBytes = 32 << 20
	MaxCDCPackBytes  = 4 << 20
	MaxCDCJSONBytes  = 128 << 20
)

// CDCManifest describes a complete target, independent of the source release.
// The signed policy pins the feed, which pins the compressed manifest bytes.
type CDCManifest struct {
	Version             int                `json:"version"`
	TargetReleaseID     string             `json:"targetReleaseId"`
	TargetPackageSHA256 string             `json:"targetPackageSHA256"`
	Platform            string             `json:"platform"`
	Arch                string             `json:"arch"`
	Files               []CDCFile          `json:"files"`
	Chunks              map[string]CDCSpan `json:"chunks"`
}

type CDCFile struct {
	Path   string   `json:"path"`
	Size   int64    `json:"size"`
	SHA256 string   `json:"sha256"`
	Chunks []string `json:"chunks"`
}

// A span is one independent zlib stream. Its map key hashes the raw bytes.
type CDCSpan struct {
	Pack     string `json:"pack"`
	PackSize int64  `json:"packSize"`
	Offset   int64  `json:"offset"`
	Length   int64  `json:"length"`
	Size     int64  `json:"size"`
}

func CDCDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ValidateInventory also runs before the publisher opens any listed file.
func (m *CDCManifest) ValidateInventory() (int64, error) {
	if m.Version != 1 || !identifier.MatchString(m.TargetReleaseID) || !digestPattern.MatchString(m.TargetPackageSHA256) ||
		!(m.Platform == "darwin" && (m.Arch == "arm64" || m.Arch == "amd64") || m.Platform == "windows" && m.Arch == "amd64") ||
		len(m.Files) == 0 {
		return 0, errors.New("invalid CDC target")
	}
	var size int64
	seen := make(map[string]bool, len(m.Files))
	bodies := make(map[string]CDCFile)
	for _, f := range m.Files {
		key := strings.ToUpper(norm.NFC.String(f.Path))
		if _, err := filepath.Localize(f.Path); err != nil || f.Path == "." || len(f.Path) > 4096 ||
			strings.ContainsAny(f.Path, "\\:\x00") || seen[key] || f.Size < 0 || f.Size > (1<<40)-size ||
			!digestPattern.MatchString(f.SHA256) || (f.Size == 0 && f.SHA256 != CDCDigest(nil)) {
			return 0, errors.New("invalid CDC file")
		}
		if m.Platform == "windows" {
			for _, part := range strings.Split(key, "/") {
				base, _, _ := strings.Cut(part, ".")
				base = strings.TrimRight(base, " ")
				device := len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9'
				if device || base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" ||
					strings.TrimRight(part, " .") != part || strings.ContainsAny(part, "<>\"|?*") {
					return 0, errors.New("invalid Windows CDC path")
				}
			}
		}
		if prior, ok := bodies[f.SHA256]; ok && (prior.Size != f.Size || !slices.Equal(prior.Chunks, f.Chunks)) {
			return 0, errors.New("inconsistent CDC file description")
		}
		bodies[f.SHA256] = f
		seen[key] = true
		size += f.Size
	}
	for key := range seen {
		for dir := path.Dir(key); dir != "."; dir = path.Dir(dir) {
			if seen[dir] {
				return 0, errors.New("CDC file used as directory")
			}
		}
	}
	return size, nil
}

func (m *CDCManifest) Validate() (int64, error) {
	size, err := m.ValidateInventory()
	if err != nil {
		return 0, err
	}
	used := make(map[string]bool)
	for _, f := range m.Files {
		left := f.Size
		for _, id := range f.Chunks {
			s, ok := m.Chunks[id]
			if !ok || s.Size <= 0 || s.Size > 128<<10 || s.Size > left {
				return 0, errors.New("invalid CDC chunk reference")
			}
			used[id] = true
			left -= s.Size
		}
		if left != 0 {
			return 0, errors.New("incomplete CDC file")
		}
	}
	if len(used) != len(m.Chunks) {
		return 0, errors.New("unreferenced CDC chunks")
	}
	packs := make(map[string][]CDCSpan)
	for id, s := range m.Chunks {
		if !digestPattern.MatchString(id) || !digestPattern.MatchString(s.Pack) || s.PackSize <= 0 || s.PackSize > MaxCDCPackBytes ||
			s.Offset < 0 || s.Length <= 0 || s.Length > s.Size+1024 || s.Offset > s.PackSize-s.Length {
			return 0, errors.New("invalid CDC pack span")
		}
		packs[s.Pack] = append(packs[s.Pack], s)
	}
	for _, spans := range packs {
		sort.Slice(spans, func(i, j int) bool { return spans[i].Offset < spans[j].Offset })
		var end int64
		for _, s := range spans {
			if s.PackSize != spans[0].PackSize || s.Offset < end {
				return 0, errors.New("inconsistent CDC pack")
			}
			end = s.Offset + s.Length
		}
	}
	return size, nil
}

func readCDCMetadata(name string, size int64, digest string) ([]byte, error) {
	info, err := os.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || size <= 0 || size > MaxCDCIndexBytes || info.Size() != size {
		return nil, errors.New("invalid CDC manifest file")
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, errors.New("CDC manifest replaced")
	}
	compressed, err := io.ReadAll(io.LimitReader(f, size+1))
	if err != nil || int64(len(compressed)) != size || CDCDigest(compressed) != digest {
		return nil, errors.New("CDC manifest digest mismatch")
	}
	z, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, err
	}
	defer z.Close()
	raw, err := io.ReadAll(io.LimitReader(z, MaxCDCJSONBytes+1))
	if err != nil || len(raw) > MaxCDCJSONBytes {
		return nil, errors.New("invalid compressed CDC manifest")
	}
	return raw, nil
}

func ReadCDCManifest(name string, size int64, digest string) (*CDCManifest, int64, error) {
	raw, err := readCDCMetadata(name, size, digest)
	if err != nil {
		return nil, 0, err
	}
	var m CDCManifest
	if err := decodeStrict(raw, &m); err != nil {
		return nil, 0, err
	}
	total, err := m.Validate()
	return &m, total, err
}

var errCDCShape = errors.New("CDC file and directory layout differs")

// OpenCDCFile reads only regular, single-link files below an already chosen
// application root. Never follow a bundle alias into data outside the inventory.
func OpenCDCFile(root *os.Root, relative string) (*os.File, error) {
	name, err := filepath.Localize(relative)
	if err != nil {
		return nil, err
	}
	// Walk from the root down. A former file can block several new levels,
	// and a link must be rejected before looking up anything below it.
	for i, ch := range name {
		if ch != filepath.Separator {
			continue
		}
		info, err := root.Lstat(name[:i])
		if err != nil {
			return nil, err
		}
		if info.Mode().IsRegular() && !policyCacheDirectoryIsReparsePoint(info) {
			return nil, errCDCShape
		}
		if !info.IsDir() || policyCacheDirectoryIsReparsePoint(info) {
			return nil, errors.New("aliased CDC parent")
		}
	}
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if info.IsDir() && !policyCacheDirectoryIsReparsePoint(info) {
		return nil, errCDCShape
	}
	if !info.Mode().IsRegular() || policyCacheDirectoryIsReparsePoint(info) {
		return nil, errors.New("unexpected CDC file type")
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		f.Close()
		return nil, errors.New("CDC file replaced")
	}
	if _, err := readInstalledFileIdentity(f, opened); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}
