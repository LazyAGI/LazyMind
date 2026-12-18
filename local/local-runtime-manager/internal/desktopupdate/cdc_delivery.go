package desktopupdate

import (
	"path/filepath"
	"strings"
)

const cdcManifestSuffix = ".cdc-manifest.json.gz"
const cdcMacSuffix = ".cdc-mac-install.json.gz"

type CDCReceipt struct {
	SourceReleaseID     string `json:"sourceReleaseId"`
	TargetPackageSHA256 string `json:"targetPackageSHA256"`
	Manifest            struct {
		SHA256 string `json:"sha256"`
		Size   int64  `json:"size"`
	} `json:"manifest"`
	MacPackage *PreparedMacPackage `json:"macPackage,omitempty"`
	recipe     *macInstallRecipe
}

type macInstallRecipe struct {
	PreparedMacPackage
	Layout []byte `json:"layout"`
	Files  []struct {
		Path     string
		At, Size int64
	} `json:"files"`
}

func readCDCTarget(name string, index Artifact, target *Release) (*CDCManifest, int64, error) {
	m, total, err := ReadCDCManifest(name, index.Size, index.SHA256)
	if err != nil || m.TargetReleaseID != target.ID || m.TargetPackageSHA256 != target.Package.SHA256 ||
		m.Platform != target.Platform || m.Arch != target.Arch || total > target.Package.UnpackedBytes {
		return nil, 0, failure("delta_index_invalid", err)
	}
	return m, total, nil
}

func readCDCMacRecipe(cache string, pin *PreparedMacPackage, target *Release) (*macInstallRecipe, error) {
	if pin == nil || !digestPattern.MatchString(pin.SHA256) {
		return nil, failure("delta_index_invalid", nil)
	}
	raw, err := readCDCMetadata(filepath.Join(cache, pin.SHA256+cdcMacSuffix), pin.Size, pin.SHA256)
	if err != nil {
		return nil, failure("delta_index_invalid", err)
	}
	var recipe macInstallRecipe
	if err := decodeStrict(raw, &recipe); err != nil || !digestPattern.MatchString(recipe.SHA256) || recipe.Size <= 0 ||
		recipe.Size > target.Package.UnpackedBytes+(128<<20) || len(recipe.Files) == 0 || len(recipe.Layout) == 0 {
		return nil, failure("delta_index_invalid", err)
	}
	return &recipe, nil
}

// Re-establish authority from the signed feed even on restart. Local receipts
// and filenames can select neither the target inventory nor the Mac ZIP hash.
func cdcDeliveryArtifact(cache string, c Config, d Decision, feed deliveryFeed, path string) (Artifact, error) {
	index, err := cdcIndex(c, d, feed.CDC)
	if err != nil {
		return Artifact{}, err
	}
	manifestPath := filepath.Join(cache, index.SHA256+cdcManifestSuffix)
	if _, _, err := readCDCTarget(manifestPath, *index, d.Next); err != nil {
		return Artifact{}, err
	}
	if c.Mode == "windows-policy" && path == manifestPath && feed.MacInstall == nil {
		return *index, nil
	}
	if c.Platform == "darwin" {
		recipe, err := readCDCMacRecipe(cache, feed.MacInstall, d.Next)
		if err != nil {
			return Artifact{}, err
		}
		if path == filepath.Join(cache, recipe.SHA256+".mac.zip") {
			return Artifact{Size: recipe.Size, SHA256: recipe.SHA256}, nil
		}
	}
	return Artifact{}, failure("offer_changed", nil)
}

func IsWindowsFileSwitch(path string) bool {
	return strings.HasSuffix(path, cdcManifestSuffix)
}
