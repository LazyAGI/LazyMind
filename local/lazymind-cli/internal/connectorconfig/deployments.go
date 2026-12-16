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

func managedDeploymentHome() (string, error) {
	id := os.Getenv(DeploymentIDEnv)
	if id == "" || os.Getenv(EnvironmentKey) != "" {
		return "", nil
	}
	profile := os.Getenv("LAZYMIND_RUNTIME_PROFILE")
	child := profile == "bridge"
	if child {
		profile = os.Getenv("LAZYMIND_BRIDGE_SCOPE") + "-bridge"
	}
	if profile != LocalBridgeProfile && profile != ComposeBridgeProfile {
		return "", nil
	}
	if !validDeploymentID(id, profile) {
		return "", errors.New("invalid Assistant Bridge deployment identity")
	}
	home, err := configuredHome()
	if err != nil {
		return "", err
	}
	// A detached process inherits the already resolved home.
	current := DeploymentID(home)
	if child || current != "" {
		if current != id {
			return "", errors.New("Assistant Bridge home belongs to another deployment")
		}
		return home, nil
	}
	home, err = RootHome(home)
	if err != nil {
		return "", err
	}
	return filepath.Join(home, profile, id), nil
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
