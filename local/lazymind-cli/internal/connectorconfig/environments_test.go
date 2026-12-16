package connectorconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestDesktopRestartWhilePreviousEndpointIsOpen(t *testing.T) {
	home := t.TempDir()
	first := DesktopBridgeEndpoint{URL: "http://127.0.0.1:19091", PID: 100}
	if err := WriteDesktopBridgeEndpoint(home, first); err != nil {
		t.Fatal(err)
	}
	reader, err := os.Open(filepath.Join(home, desktopBridgeEndpointFile))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	next := DesktopBridgeEndpoint{URL: "http://127.0.0.1:19092", PID: 101}
	synctest.Test(t, func(t *testing.T) {
		time.AfterFunc(25*time.Millisecond, func() { _ = reader.Close() })
		if err := WriteDesktopBridgeEndpoint(home, next); err != nil {
			t.Fatal(err)
		}
	})
	if got, err := ReadDesktopBridgeEndpoint(home); err != nil || got != next {
		t.Fatalf("published endpoint = %+v, want %+v: %v", got, next, err)
	}
}

func TestDesktopKeepsItsEstablishedHome(t *testing.T) {
	for _, fixture := range []struct {
		name, record, contents string
		nested                 bool
	}{
		{"registered desktop", "environments.json", `{"primary":"desktop"}`, false},
		{"registered origin", "environments.json", `{"primary":"origin:http://127.0.0.1:8090"}`, true},
		{"older desktop credentials", "credentials.json", `{"server_url":"http://localhost:8090","local_runtime_id":"desktop-data"}`, false},
		{"older ordinary credentials", "credentials.json", `{"server_url":"http://localhost:8090"}`, true},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv(EnvironmentKey, "")
			t.Setenv("LAZYMIND_RUNTIME_PROFILE", "desktop")
			t.Setenv("LAZYMIND_HOME", root)
			record := filepath.Join(root, fixture.record)
			if err := os.WriteFile(record, []byte(fixture.contents), 0600); err != nil {
				t.Fatal(err)
			}
			want := root
			if fixture.nested {
				want = filepath.Join(root, "environments", environmentID("desktop"))
			}
			for _, configured := range []string{root, want} {
				t.Setenv("LAZYMIND_HOME", configured)
				if home, err := Home(); err != nil || home != want {
					t.Fatalf("home = %q, %v; want %q", home, err, want)
				}
			}
			if body, err := os.ReadFile(record); err != nil || string(body) != fixture.contents {
				t.Fatalf("selection changed %s: %v", record, err)
			}
		})
	}
}

func TestManualHomeIsSeparateAndManagedProfilesRequireIdentity(t *testing.T) {
	t.Setenv(EnvironmentKey, "")
	t.Setenv("LAZYMIND_HOME", "")
	t.Setenv(DeploymentIDEnv, "")
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", "")
	root, err := configuredHome()
	if err != nil {
		t.Fatal(err)
	}
	manual := filepath.Join(root, LocalBridgeProfile, "manual")
	for _, server := range []string{"http://localhost:8090", "http://127.0.0.1:8090", "http://localhost:9090"} {
		origin, _ := OriginIdentity(server)
		if home, err := DeveloperEnvironmentHome(server); err != nil || home != filepath.Join(manual, environmentID(origin)) {
			t.Fatalf("manual home for %s = %q, %v", server, home, err)
		}
	}
	selected := t.TempDir()
	t.Setenv("LAZYMIND_HOME", selected)
	if err := os.WriteFile(filepath.Join(selected, "credentials.json"), []byte(`{"server_url":"http://localhost:8090"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if home, err := DeveloperEnvironmentHome("http://127.0.0.1:8090"); err != nil || home != selected {
		t.Fatalf("explicit manual home = %q, %v", home, err)
	}
	if _, err := DeveloperEnvironmentHome("http://localhost:9090"); err == nil {
		t.Fatal("different origin reused the explicit manual home")
	}
	for _, profile := range []string{LocalBridgeProfile, ComposeBridgeProfile} {
		t.Setenv("LAZYMIND_RUNTIME_PROFILE", profile)
		if _, err := Home(); err == nil || !strings.Contains(err.Error(), "identity") {
			t.Fatalf("%s without deployment identity: %v", profile, err)
		}
	}
}

func TestDesktopReceiptKeepsHomeAfterCredentialChanges(t *testing.T) {
	for _, nested := range []bool{false, true} {
		root := t.TempDir()
		t.Setenv(EnvironmentKey, "")
		t.Setenv("LAZYMIND_RUNTIME_PROFILE", "desktop")
		t.Setenv("LAZYMIND_HOME", root)
		home := root
		if nested {
			home = filepath.Join(root, "environments", environmentID("desktop"))
		}
		if err := WriteDesktopBridgeEndpoint(home, DesktopBridgeEndpoint{}); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "credentials.json"), []byte(`{"server_url":"http://localhost:8090"}`), 0600); err != nil {
			t.Fatal(err)
		}
		if actual, err := Home(); err != nil || actual != home {
			t.Fatalf("desktop home = %q, %v; receipt at %q", actual, err, home)
		}
	}
}

func TestCheckedBridgeURLRejectsMissingOrLegacyEndpoints(t *testing.T) {
	t.Setenv(EnvironmentKey, "")
	const address = "http://127.0.0.1:19100"
	t.Setenv("LAZYMIND_ASSISTANT_BRIDGE_URL", address)
	root := t.TempDir()
	if _, err := CheckedBridgeURL(t.Context(), root); err == nil {
		t.Fatal("used an unregistered address")
	}
	if err := WriteBridgeEndpoint(root, BridgeEndpoint{URL: address, Broker: address}); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckedBridgeURL(t.Context(), root); err == nil {
		t.Fatal("used an obsolete Assistant Bridge")
	}
	if err := WriteBridgeEndpoint(root, BridgeEndpoint{URL: "https://remote.example", Broker: address}); err == nil {
		t.Fatal("accepted nonlocal Assistant Bridge")
	}
}
