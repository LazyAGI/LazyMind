package connectorconfig

import (
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const DeploymentIDEnv = "LAZYMIND_ASSISTANT_DEPLOYMENT_ID"

func validDeploymentID(id, profile string) bool {
	mode := strings.TrimSuffix(profile, "-bridge")
	digest, found := strings.CutPrefix(id, mode+"-")
	if !found || len(digest) != 64 || strings.ToLower(digest) != digest {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}

// DeploymentID also works when a Connector is launched with only its saved
// absolute configuration. Historical homes remain separate from managed ones.
func DeploymentID(home string) string {
	profile, id := filepath.Base(filepath.Dir(home)), filepath.Base(home)
	if filepath.IsAbs(home) &&
		(profile == LocalBridgeProfile || profile == ComposeBridgeProfile) && validDeploymentID(id, profile) {
		return id
	}
	return ""
}

func deploymentHome(home, profile string) (string, error) {
	id := os.Getenv(DeploymentIDEnv)
	if profile == "bridge" {
		if DeploymentID(home) != id {
			return "", errors.New("Assistant Bridge home belongs to another deployment")
		}
		return home, nil
	}
	if !validDeploymentID(id, profile) {
		return "", errors.New("Assistant Bridge requires a valid deployment identity")
	}
	if current := DeploymentID(home); current != "" {
		if current != id {
			return "", errors.New("Assistant Bridge home belongs to another deployment")
		}
		return home, nil
	}
	root, err := RootHome(home)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, profile, id), nil
}

// DeveloperLegacyHomes identifies old Local roots for read-only process checks.
// Their files did not record a durable deployment ID or a Compose project.
func DeveloperLegacyHomes(home string) ([]string, error) {
	if os.Getenv("LAZYMIND_RUNTIME_PROFILE") == ComposeBridgeProfile {
		return nil, nil
	}
	root, err := configuredHome()
	if err != nil {
		return nil, err
	}
	root, err = RootHome(root)
	if err != nil {
		return nil, err
	}
	var roots []string
	for _, candidate := range []string{root, filepath.Join(root, LocalBridgeProfile)} {
		if candidate != home {
			roots = append(roots, candidate)
		}
	}
	return roots, nil
}
