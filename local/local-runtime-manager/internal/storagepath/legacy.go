package storagepath

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
)

// LegacyProgramManifest records the verified files of a flat Windows install.
const LegacyProgramManifest = ".lazymind-installed-payload.json"

const LegacyProgramDigestValue = "ProtectedProgramManifestSHA256"

const MaxProgramManifestBytes = 64 << 20

func validProgramDigest(value string) bool {
	hash, err := hex.DecodeString(value)
	return err == nil && len(hash) == sha256.Size && strings.ToLower(value) == value
}

type ProgramFile struct {
	Path   string
	Size   int64
	SHA256 string
}

type ProgramManifest struct {
	Version       int
	Files         []ProgramFile
	PythonConfigs map[string][]byte `json:",omitempty"`
}

func DecodeProgramManifest(input io.Reader) (ProgramManifest, error) {
	var manifest ProgramManifest
	decoder := json.NewDecoder(io.LimitReader(input, MaxProgramManifestBytes+1))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&manifest); err != nil {
		return manifest, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return manifest, errors.New("payload manifest has trailing content")
	}
	if manifest.Version != 1 || len(manifest.Files) == 0 || len(manifest.Files) > 250000 {
		return manifest, errors.New("unsupported payload manifest")
	}
	seen := map[string]bool{}
	for _, entry := range manifest.Files {
		name := entry.Path
		if name == "" || name == "." || name == ".." || path.IsAbs(name) || path.Clean(name) != name || strings.HasPrefix(name, "../") || strings.ContainsAny(name, "\\:\x00\r\n\t") || entry.Size < 0 {
			return manifest, fmt.Errorf("unsafe payload entry: %q", name)
		}
		for _, component := range strings.Split(name, "/") {
			if strings.HasSuffix(component, ".") || strings.HasSuffix(component, " ") {
				return manifest, fmt.Errorf("ambiguous payload entry: %q", name)
			}
		}
		key := strings.ToLower(name)
		if seen[key] {
			return manifest, fmt.Errorf("duplicate payload entry: %q", name)
		}
		seen[key] = true
		if !validProgramDigest(entry.SHA256) {
			return manifest, fmt.Errorf("invalid payload checksum: %q", name)
		}
	}
	return manifest, nil
}
