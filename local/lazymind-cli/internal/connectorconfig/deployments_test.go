package connectorconfig

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagedDeploymentHomeIgnoresPortAndDesktop(t *testing.T) {
	t.Setenv(EnvironmentKey, "")
	t.Setenv("LAZYMIND_HOME", t.TempDir())
	local := "local-" + strings.Repeat("a", 64)
	firstCompose := "compose-" + strings.Repeat("b", 64)
	secondCompose := "compose-" + strings.Repeat("c", 64)
	var homes []string
	for _, entry := range []struct{ profile, id, origin string }{
		{LocalBridgeProfile, local, "http://localhost:8090"},
		{"desktop", "", "http://localhost:8090"},
		{LocalBridgeProfile, local, "http://localhost:8991"},
		{ComposeBridgeProfile, firstCompose, "http://localhost:8991"},
		{ComposeBridgeProfile, secondCompose, "http://localhost:8991"},
		{ComposeBridgeProfile, firstCompose, "http://localhost:8992"},
	} {
		t.Setenv("LAZYMIND_RUNTIME_PROFILE", entry.profile)
		t.Setenv(DeploymentIDEnv, entry.id)
		t.Setenv("LAZYMIND_ASSISTANT_ORIGIN", entry.origin)
		home, err := Home()
		if err != nil {
			t.Fatal(err)
		}
		if id := DeploymentID(home); id != entry.id {
			t.Fatalf("%s ID = %q; want %q", entry.profile, id, entry.id)
		}
		homes = append(homes, home)
	}
	if homes[0] != homes[2] || homes[3] != homes[5] || homes[0] == homes[1] ||
		homes[0] == homes[3] || homes[3] == homes[4] {
		t.Fatalf("unexpected deployment homes: %q", homes)
	}
}

func TestManagedDeploymentSelectionLeavesHistoricalFilesAlone(t *testing.T) {
	t.Setenv(EnvironmentKey, "")
	root := t.TempDir()
	t.Setenv("LAZYMIND_HOME", root)
	origin := "http://localhost:8090"
	t.Setenv("LAZYMIND_ASSISTANT_ORIGIN", origin)
	historic := map[string][]byte{
		"credentials.json":     []byte(`{"server_url":"http://localhost:8090"}`),
		"bridge-endpoint.json": []byte(`{"url":"http://localhost:19092","broker":"http://localhost:19091"}`),
	}
	for name, content := range historic {
		if err := os.WriteFile(filepath.Join(root, name), content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, mode := range []string{"local", "compose"} {
		t.Setenv("LAZYMIND_RUNTIME_PROFILE", mode+"-bridge")
		id := mode + "-" + strings.Repeat("a", 64)
		t.Setenv(DeploymentIDEnv, id)
		home, err := DeveloperEnvironmentHome(origin)
		if want := filepath.Join(root, mode+"-bridge", id); err != nil || home != want {
			t.Fatalf("home = %q, %v; want %q", home, err, want)
		}
		if _, err := os.Stat(home); !os.IsNotExist(err) {
			t.Fatalf("resolving the home wrote data: %v", err)
		}
	}
	for name, content := range historic {
		body, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || !bytes.Equal(body, content) {
			t.Fatalf("selection changed historic file %s: %v", name, err)
		}
	}
}
