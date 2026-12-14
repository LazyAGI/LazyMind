package connectorconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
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

func TestEnvironmentHomesPreserveExistingOwnerAndIsolateSecondDeployment(t *testing.T) {
	for _, desktopFirst := range []bool{true, false} {
		t.Run(map[bool]string{true: "desktop-first", false: "compose-first"}[desktopFirst], func(t *testing.T) {
			root := t.TempDir()
			identity, _ := OriginIdentity("http://localhost:8090")
			legacy := map[string]string{"server_url": "http://localhost:8090", "access_token": "keep", "refresh_token": "keep-refresh"}
			first, second := "desktop", identity
			if desktopFirst {
				legacy["local_runtime_id"] = "desktop-data"
			} else {
				first, second = identity, "desktop"
			}
			body, _ := json.Marshal(legacy)
			if err := os.WriteFile(filepath.Join(root, "credentials.json"), body, 0600); err != nil {
				t.Fatal(err)
			}
			home, err := EnvironmentHome(root, second)
			if err != nil {
				t.Fatal(err)
			}
			if home == root {
				t.Fatal("second deployment reused legacy credentials")
			}
			original, err := EnvironmentHome(root, first)
			if err != nil || original != root {
				t.Fatalf("legacy home=%s err=%v", original, err)
			}
			again, err := EnvironmentHome(root, second)
			if err != nil || again != home {
				t.Fatalf("unstable home %s %v", again, err)
			}
			got, _ := os.ReadFile(filepath.Join(root, "credentials.json"))
			if string(got) != string(body) {
				t.Fatal("legacy credentials modified")
			}
			base, err := RootHome(home)
			if err != nil || base != root {
				t.Fatalf("root=%s err=%v", base, err)
			}
		})
	}
}

func TestEnvironmentHomeSurvivesLogoutAndDoesNotReassignPrimary(t *testing.T) {
	root := t.TempDir()
	first, err := EnvironmentHome(root, "desktop")
	if err != nil {
		t.Fatal(err)
	}
	identity, _ := OriginIdentity("http://localhost:8090")
	second, err := EnvironmentHome(root, identity)
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("environments share credentials")
	}
	alias, _ := OriginIdentity("http://127.0.0.1:8090")
	aliased, err := EnvironmentHome(root, alias)
	if err != nil || aliased != second {
		t.Fatal("loopback aliases split the same deployment")
	}
	if _, err := os.Stat(filepath.Join(first, "credentials.json")); !os.IsNotExist(err) {
		t.Fatal("fixture unexpectedly has credentials")
	}
	if got, err := EnvironmentHome(root, "desktop"); err != nil || got != first {
		t.Fatal("logout changed environment ownership")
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

func TestLocalBridgeProfileUsesSeparateHomeOnlyWhenDesktopOwnsIt(t *testing.T) {
	t.Setenv(EnvironmentKey, "")
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", LocalBridgeProfile)
	root := t.TempDir()
	t.Setenv("LAZYMIND_HOME", root)
	if home, err := Home(); err != nil || home != root {
		t.Fatalf("Local without Desktop receipt = %q, %v", home, err)
	}
	if err := WriteDesktopBridgeEndpoint(root, DesktopBridgeEndpoint{}); err != nil {
		t.Fatal(err)
	}
	if home, err := Home(); err != nil || home != filepath.Join(root, LocalBridgeProfile) {
		t.Fatalf("Local with Desktop receipt = %q, %v", home, err)
	}
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", "desktop")
	if home, err := Home(); err != nil || home != root {
		t.Fatalf("Desktop home changed = %q, %v", home, err)
	}
}

func TestDesktopHomeDoesNotReNestAnExplicitEnvironment(t *testing.T) {
	t.Setenv(EnvironmentKey, "")
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", "desktop")
	root := t.TempDir()
	identity, _ := OriginIdentity("http://localhost:8090")
	if _, err := EnvironmentHome(root, identity); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LAZYMIND_HOME", root)
	home, err := Home()
	if err != nil || home == root {
		t.Fatalf("home=%s err=%v", home, err)
	}
	t.Setenv("LAZYMIND_HOME", home)
	if got, err := Home(); err != nil || got != home {
		t.Fatalf("nested environment home=%s err=%v", got, err)
	}
}
