package assistantbridge

import (
	"strings"
	"testing"

	"lazymind/agentconnector/internal/connectorconfig"
)

func TestDetachedServiceDoesNotInheritForegroundLauncherJob(t *testing.T) {
	t.Setenv("LAZYMIND_CONNECTOR_LAUNCHER_JOB", "1")
	t.Setenv("LAZYMIND_CONNECTOR_CONFIG", "")
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", "")
	t.Setenv("LAZYMIND_KEEP_TEST_VALUE", "kept")
	deploymentID := "local-" + strings.Repeat("a", 64)
	t.Setenv(connectorconfig.DeploymentIDEnv, deploymentID)
	keys := []string{
		"LAZYMIND_RUNTIME_ROOT", "LAZYMIND_RUNTIME_OWNER_TOKEN", "LAZYMIND_DESKTOP_OWNER_PID",
		"LAZYMIND_AGENT_RUN_ID", "LAZYMIND_WORKFLOW_RUN_ID", "LAZYMIND_ASSISTANT_ORIGIN",
		"LAZYMIND_ASSISTANT_BRIDGE_URL", "LAZYMIND_BRIDGE_UPGRADE_PENDING", bridgeLaunchEnv,
	}
	for _, key := range keys {
		t.Setenv(key, "inherited")
	}
	t.Setenv("LAZYMIND_SERVER_URL", "http://127.0.0.1:8111")
	kept, origin, deployment := false, "", ""
	for _, value := range bridgeEnvironment(t.TempDir(), "http://127.0.0.1:8090") {
		key, _, _ := strings.Cut(value, "=")
		if strings.EqualFold(key, "LAZYMIND_CONNECTOR_LAUNCHER_JOB") {
			t.Fatal("background service inherited foreground job ownership")
		}
		for _, forbidden := range keys {
			if strings.EqualFold(key, forbidden) {
				t.Fatalf("background service inherited %s", forbidden)
			}
		}
		if key == "LAZYMIND_SERVER_URL" {
			origin = value
		}
		if key == connectorconfig.DeploymentIDEnv {
			deployment = value
		}
		kept = kept || value == "LAZYMIND_KEEP_TEST_VALUE=kept"
	}
	if !kept || origin != "LAZYMIND_SERVER_URL=http://127.0.0.1:8090" {
		t.Fatalf("unrelated environment or the selected runtime origin was lost: %q", origin)
	}
	if deployment != connectorconfig.DeploymentIDEnv+"="+deploymentID {
		t.Fatal("background service lost its deployment identity")
	}
}
