package systemdeps

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func clusterInstallVersion(root string) string {
	raw, _ := componentFileBytes(filepath.Join(root, "state", "cluster-install"), 128)
	return string(raw)
}

// Artifact-only packages have no updater identity. Bind their local choices
// to both the desktop version and the exact packaged catalog. Never use this
// path as a fallback after a configured package fails verification.
func (env *PythonComponentMaintenanceContext) ResolveComponentRelease(ctx context.Context) error {
	version := strings.TrimSpace(os.Getenv("LAZYMIND_DESKTOP_APP_VERSION"))
	_, appErr := os.Lstat(filepath.Join(filepath.Dir(env.ResourcesRoot), "app-update.yml"))
	_, recipeErr := os.Lstat(filepath.Join(env.ResourcesRoot, "config", "update-format-v2.json"))
	if version == "" || !os.IsNotExist(appErr) || !os.IsNotExist(recipeErr) {
		return env.VerifyInstalledRelease(ctx)
	}
	output, err := env.componentHelperOutput(ctx, "config")
	var config struct{ Status, Reason string }
	if err != nil || len(output) > 1024*1024 || json.Unmarshal(output, &config) != nil ||
		config.Status != "disabled" || config.Reason != "not_configured" {
		return errors.New("component_state_unknown")
	}
	raw, err := componentFileBytes(filepath.Join(env.ResourcesRoot, "config", "python-components.json"), 1024*1024)
	if err != nil {
		return err
	}
	env.InstalledVersion = version
	env.UpdaterProtocol = 0
	env.ReleaseID = fmt.Sprintf("artifact-%x", sha256.Sum256(append([]byte(version+"\n"), raw...)))
	env.artifactOnly = true
	return nil
}

// The installer supplies a version only. The current desktop package supplies
// the catalog, and the existing recovery worker owns download and activation.
func (env *PythonComponentMaintenanceContext) registerClusterInstall(ctx context.Context, version string) error {
	request := filepath.Join(env.RuntimeRoot, "state", "cluster-install")
	if (!env.artifactOnly && env.UpdaterProtocol != 2) || version != env.InstalledVersion {
		return os.Remove(request)
	}
	if !env.componentCutoverReady() {
		return errors.New("component_runtime_not_ready")
	}
	state, err := componentMaintenanceStateLock(ctx, env.UpdaterRoot)
	if err != nil {
		return err
	}
	defer releaseComponentLock(state)
	if _, err := os.Lstat(filepath.Join(env.UpdaterRoot, "native-v2", "active.json")); !os.IsNotExist(err) {
		return errors.New("update_transaction_busy")
	}
	writer, err := acquireComponentWriter(env.RuntimeRoot)
	if err != nil {
		return err
	}
	defer releaseComponentLock(writer)
	_, statErr := os.Lstat(selectionFile(env.RuntimeRoot))
	if _, _, err := env.selectForInstall("cluster", os.IsNotExist(statErr)); err != nil {
		return err
	}
	// Keep the request across interruption until selection is durable.
	return os.Remove(request)
}
