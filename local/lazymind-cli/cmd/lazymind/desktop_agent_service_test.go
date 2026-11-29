package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lazymind/agentconnector/internal/assistantbridge"
	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/credentials"
	"lazymind/agentconnector/internal/localfile"
	"lazymind/agentconnector/internal/workflowconnector"
	"lazymind/agentconnector/internal/workflowconnector/connectortest"
	"lazymind/agentconnector/internal/workflowhost"
)

func desktopServiceCommand() *exec.Cmd {
	return exec.Command(os.Args[0], "assistant", "serve", "--desktop", "--owner-pid", strconv.Itoa(os.Getpid()))
}

// The process fixture keeps its stdin write end open until it is killed. Its
// Go child's monitor needs to exit even if the owner runs no cleanup.
func waitAsDesktopOwner() error {
	cmd := desktopServiceCommand()
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer stdin.Close()
	return cmd.Run()
}

func desktopServiceEnvironment(t *testing.T) string {
	t.Helper()
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("USERPROFILE", user)
	t.Setenv("LAZYMIND_HOST_HOME", "")
	t.Setenv("LAZYMIND_HOME", t.TempDir())
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", "desktop")
	t.Setenv("LAZYMIND_COEXISTENCE_TEST_HELPER", "1")
	t.Setenv(connectorconfig.EnvironmentKey, "")
	t.Setenv("LAZYMIND_DESKTOP_OWNER_PID", "")
	t.Setenv("LAZYMIND_DESKTOP_OWNER_ORIGIN", "")
	t.Setenv("LAZYMIND_ASSISTANT_BRIDGE_URL", "")
	t.Setenv("LAZYMIND_RUNTIME_RESOURCES_ROOT", "")
	home, err := connectorconfig.Home()
	if err != nil {
		t.Fatal(err)
	}
	return home
}

func awaitDesktopService(t *testing.T, home string) connectorconfig.DesktopBridgeEndpoint {
	t.Helper()
	pollDesktopService(t, func() bool {
		endpoint, err := connectorconfig.ReadDesktopBridgeEndpoint(home)
		if err != nil {
			return false
		}
		health, err := assistantbridge.Health(t.Context(), strings.TrimPrefix(endpoint.URL, "http://"))
		return err == nil && health["scope"] == "desktop" && health["home"] == home &&
			health["pid"] == float64(endpoint.PID) && health["isolated"] == true
	})
	endpoint, err := connectorconfig.ReadDesktopBridgeEndpoint(home)
	if err != nil {
		t.Fatal(err)
	}
	return endpoint
}

func pollDesktopService(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !check() {
		if time.Now().After(deadline) {
			t.Fatal("Desktop Agent service did not reach the expected state")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func startDesktopService(t *testing.T, cmd *exec.Cmd) (io.WriteCloser, <-chan error) {
	t.Helper()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	log, err := os.CreateTemp(t.TempDir(), "desktop-agent-service-")
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = log
	if err := cmd.Start(); err != nil {
		_ = log.Close()
		t.Fatal(err)
	}
	done := make(chan error, 1)
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		done <- cmd.Wait()
		_ = log.Close()
	}()
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		<-exited
		if t.Failed() {
			value, _ := os.ReadFile(log.Name())
			t.Logf("Desktop Agent service diagnostics: %s", value)
		}
	})
	return stdin, done
}

func stopDesktopService(t *testing.T, stdin io.WriteCloser, done <-chan error) {
	t.Helper()
	_ = stdin.Close()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Desktop service stayed alive after its owner closed the pipe")
	}
}

func TestDesktopAgentServiceUsesExistingPairingAfterRestart(t *testing.T) {
	home := desktopServiceEnvironment(t)
	var bindings atomic.Int32
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/core/workflow-sessions/run-1/host-binding" {
			http.NotFound(w, r)
			return
		}
		var input map[string]string
		if r.Header.Get("Authorization") != "Bearer desktop-token" ||
			json.NewDecoder(r.Body).Decode(&input) != nil || input["provider"] != "codex" ||
			input["driver_session_id"] != "native-1" || input["credential"] == "" {
			http.Error(w, "invalid binding", http.StatusBadRequest)
			return
		}
		bindings.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"run_id":"run-1","driver_session_id":"native-1"}`)
	}))
	defer core.Close()
	t.Setenv("LAZYMIND_DESKTOP_OWNER_ORIGIN", core.URL)
	store, err := credentials.NewStore(home, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(credentials.Credentials{ServerURL: core.URL, AccessToken: "desktop-token", RefreshToken: "refresh", ExpiresIn: 3600, LocalRuntimeID: "desktop-isolation"}); err != nil {
		t.Fatal(err)
	}
	account, err := store.AccountScope()
	if err != nil {
		t.Fatal(err)
	}
	profile := filepath.Join(t.TempDir(), "codex")
	pair, err := workflowhost.EnsureForProvider(home, "codex", profile, account)
	if err != nil {
		t.Fatal(err)
	}
	pairFile := filepath.Join(home, "workflow-hosts", pair.ConnectorID+".json")
	configFile, err := connectorconfig.Save(connectorconfig.Config{
		Home: home, Provider: "codex", HostID: "desktop", Profile: profile, PairingFile: pairFile, Controlled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	legacyHits := atomic.Int32{}
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		legacyHits.Add(1)
		fmt.Fprint(w, `{"ok":true,"version":"v9","platform":"legacy","executable":"legacy-bridge"}`)
	}))
	defer legacy.Close()
	legacyEndpoint := connectorconfig.BridgeEndpoint{URL: legacy.URL, Broker: legacy.URL}
	if err := connectorconfig.WriteBridgeEndpoint(home, legacyEndpoint); err != nil {
		t.Fatal(err)
	}
	bind := func(base, origin, token string, expected int) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+"/v1/workflow-host/bind",
			strings.NewReader(`{"run_id":"run-1","driver_session_id":"native-1"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-LazyMind-Connector-Id", pair.ConnectorID)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Origin", origin)
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != expected {
			value, _ := io.ReadAll(response.Body)
			t.Fatalf("binding status %d, want %d: %s", response.StatusCode, expected, value)
		}
	}
	checkConnection := func(expectedURL string) {
		t.Helper()
		cmd := exec.Command(os.Args[0], "internal", "connection", "resolve")
		cmd.Env = append(os.Environ(), connectorconfig.EnvironmentKey+"="+configFile)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("installed connection did not resolve: %v, %s", err, out)
		}
		var resolved map[string]string
		if json.Unmarshal(out, &resolved) != nil || resolved["bridgeUrl"] != expectedURL || resolved["pairingFile"] != pairFile {
			t.Fatalf("resolved connection = %s", out)
		}
	}
	stdin, done := startDesktopService(t, desktopServiceCommand())
	first := awaitDesktopService(t, home)
	if first.URL == legacy.URL {
		t.Fatal("Desktop used the legacy endpoint")
	}
	checkConnection(first.URL)
	bind(first.URL, "http://127.0.0.1:1", pair.Token, http.StatusForbidden)
	bind(first.URL, core.URL, "unpaired", http.StatusForbidden)
	bind(first.URL, core.URL, pair.Token, http.StatusOK)

	stopDesktopService(t, stdin, done)
	if _, err := connectorconfig.ReadDesktopBridgeEndpoint(home); !errors.Is(err, connectorconfig.ErrDesktopBridgeUnavailable) {
		t.Fatalf("Desktop endpoint did not go offline: %v", err)
	}
	if _, err := assistantbridge.Start(t.Context(), strings.TrimPrefix(legacy.URL, "http://")); err == nil || !strings.Contains(err.Error(), "separate LAZYMIND_HOME") {
		t.Fatalf("Local ignored Desktop ownership: %v", err)
	}
	replacement := desktopServiceCommand()
	_, crashed := startDesktopService(t, replacement)
	second := awaitDesktopService(t, home)
	if second.PID == first.PID {
		t.Fatal("Desktop service did not restart")
	}
	checkConnection(second.URL)
	if err := replacement.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-crashed
	cmd := exec.Command(os.Args[0], "internal", "connection", "resolve")
	cmd.Env = append(os.Environ(), connectorconfig.EnvironmentKey+"="+configFile)
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "open LazyMind Desktop") {
		t.Fatalf("crashed endpoint still resolved: %v, %s", err, out)
	}
	_, _ = startDesktopService(t, desktopServiceCommand())
	third := awaitDesktopService(t, home)
	checkConnection(third.URL)
	bind(third.URL, "", pair.Token, http.StatusOK)
	if bindings.Load() != 2 || legacyHits.Load() != 0 {
		t.Fatalf("bindings=%v, legacy requests=%v", bindings.Load(), legacyHits.Load())
	}
	if current, err := connectorconfig.ReadBridgeEndpoint(home); err != nil || current != legacyEndpoint {
		t.Fatalf("legacy endpoint changed: %+v, %v", current, err)
	}
}

func TestDesktopAgentServiceExitsAfterOwnerCrash(t *testing.T) {
	home := desktopServiceEnvironment(t)
	cmd := exec.Command(os.Args[0], "desktop-owner")
	_, done := startDesktopService(t, cmd)
	endpoint := awaitDesktopService(t, home)
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-done
	pollDesktopService(t, func() bool {
		_, err := connectorconfig.ReadDesktopBridgeEndpoint(home)
		return errors.Is(err, connectorconfig.ErrDesktopBridgeUnavailable)
	})
	if _, err := assistantbridge.Health(t.Context(), strings.TrimPrefix(endpoint.URL, "http://")); err == nil {
		t.Fatal("listener survived the Desktop owner")
	}
	_, _ = startDesktopService(t, desktopServiceCommand())
	if next := awaitDesktopService(t, home); next.PID == endpoint.PID {
		t.Fatal("reopening Desktop did not start a new service")
	}
}

func TestCodexWorkflowMCPDoesNotStartOrAcquireBridge(t *testing.T) {
	home := desktopServiceEnvironment(t)
	var legacyRequests atomic.Int32
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		legacyRequests.Add(1)
		fmt.Fprint(w, `{"ok":true,"version":"v9","platform":"legacy","executable":"old"}`)
	}))
	defer legacy.Close()
	if err := connectorconfig.WriteBridgeEndpoint(home, connectorconfig.BridgeEndpoint{URL: legacy.URL, Broker: legacy.URL}); err != nil {
		t.Fatal(err)
	}
	conn, err := connectorconfig.Save(connectorconfig.Config{Home: home, Provider: "codex", HostID: "desktop", Controlled: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(connectorconfig.EnvironmentKey, conn)
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", "")
	out, err := exec.Command(os.Args[0], "mcp", "codex-workflow").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "not logged in to LazyMind") {
		t.Fatalf("stdio entry did not reach the normal MCP startup path: %v, %s", err, out)
	}
	if legacyRequests.Load() != 0 {
		t.Fatalf("Codex MCP used the legacy Bridge: %d requests", legacyRequests.Load())
	}
	if _, err := os.Stat(filepath.Join(home, "bridge-clients.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Codex MCP changed Bridge ownership: %v", err)
	}
}

func TestOptionalComposeBridgeLeavesDesktopAndLegacyServicesAlone(t *testing.T) {
	home := desktopServiceEnvironment(t)
	_, _ = startDesktopService(t, desktopServiceCommand())
	desktop := awaitDesktopService(t, home)
	store, err := credentials.NewStore(home, "")
	if err != nil {
		t.Fatal(err)
	}
	desktopSession := credentials.Credentials{ServerURL: "http://127.0.0.1:10241", AccessToken: "desktop", RefreshToken: "refresh", LocalRuntimeID: "desktop"}
	if err := store.Save(desktopSession); err != nil {
		t.Fatal(err)
	}
	var legacyMutations atomic.Int32
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			legacyMutations.Add(1)
		}
		fmt.Fprint(w, `{"ok":true,"version":"v9","platform":"legacy","executable":"old"}`)
	}))
	defer legacy.Close()
	if err := connectorconfig.WriteBridgeEndpoint(home, connectorconfig.BridgeEndpoint{URL: legacy.URL, Broker: legacy.URL}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", connectorconfig.ComposeBridgeProfile)
	t.Setenv("LAZYMIND_ASSISTANT_BRIDGE_URL", legacy.URL)
	composeHome, err := connectorconfig.Home()
	if err != nil {
		t.Fatal(err)
	}
	const origin = "http://127.0.0.1:28090"
	client := assistantbridge.ClientOptions{ID: "compose-test", ServerURL: origin}
	// This explicit invocation preserves an incompatible listener even when it
	// is selected as the preferred address. An arbitrary occupied address fails.
	if _, err := assistantbridge.StartWithClient(t.Context(), strings.TrimPrefix(legacy.URL, "http://"), client); err == nil {
		t.Fatal("Compose took over the legacy Bridge")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = assistantbridge.ReleaseClient(ctx, client)
	})
	status, err := assistantbridge.StartWithClient(t.Context(), address, client)
	if err != nil || status["scope"] != "compose" || status["home"] != composeHome || status["executable"] == os.Args[0] {
		t.Fatalf("Compose start = %+v, %v", status, err)
	}
	body := `{"server_url":"` + origin + `","access_token":"compose","refresh_token":"compose-refresh"}`
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+address+"/v1/session", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", origin)
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("Compose browser handoff = %d", response.StatusCode)
	}
	for directory, want := range map[string]string{composeHome: "compose", home: "desktop"} {
		got, err := os.ReadFile(filepath.Join(directory, "credentials.json"))
		if err != nil || !bytes.Contains(got, []byte(`"access_token": "`+want+`"`)) {
			t.Fatalf("%s credentials = %v", want, err)
		}
	}
	if err := assistantbridge.ReleaseClient(t.Context(), client); err != nil {
		t.Fatal(err)
	}
	if _, err := assistantbridge.Health(t.Context(), address); err == nil {
		t.Fatal("Compose listener survived release")
	}
	if _, err := assistantbridge.Health(t.Context(), strings.TrimPrefix(desktop.URL, "http://")); err != nil || legacyMutations.Load() != 0 {
		t.Fatalf("Compose changed another service: Desktop error %v, legacy mutations %d", err, legacyMutations.Load())
	}
}

func TestDesktopAgentServiceIsolatesDamagedPackagesAndKeepsSelectedRelease(t *testing.T) {
	for _, damaged := range []string{"codex", "workbuddy"} {
		t.Run(damaged, func(t *testing.T) {
			home := desktopServiceEnvironment(t)
			payload, err := os.ReadFile(os.Args[0])
			if err != nil {
				t.Fatal(err)
			}
			distribution := func() string {
				executable := filepath.Join(t.TempDir(), "lazymind")
				if runtime.GOOS == "windows" {
					executable += ".exe"
				}
				if err := localfile.Write(executable, payload, 0700); err != nil {
					t.Fatal(err)
				}
				return executable
			}
			boot := func(executable string) (io.WriteCloser, <-chan error) {
				cmd := desktopServiceCommand()
				cmd.Path, cmd.Args[0] = executable, executable
				stdin, done := startDesktopService(t, cmd)
				_ = awaitDesktopService(t, home)
				return stdin, done
			}
			selected := func(host, release string) workflowconnector.Installation {
				t.Helper()
				got, err := workflowconnector.Resolve(home, host)
				if err != nil || got.Release != release {
					t.Fatalf("%s selected release %q, want %q: %v", host, got.Release, release, err)
				}
				return got
			}
			healthy := "codex"
			if damaged == healthy {
				healthy = "workbuddy"
			}
			pack := func(executable, host, version, text string) workflowconnector.Manifest {
				return connectortest.WritePackage(t, executable, host, version, map[string]string{
					"main.mjs": text, "adapter.mjs": "", "presentation.mjs": "",
				})
			}
			first := distribution()
			old := pack(first, damaged, "0.1.0", "// retained")
			pack(first, healthy, "0.1.0", "// old")
			if err := workflowconnector.Provision(t.Context(), home, first, false); err != nil {
				t.Fatal(err)
			}
			active := selected(damaged, old.Release)
			if err := os.WriteFile(active.EntryPath(), []byte("// local repair"), 0600); err != nil {
				t.Fatal(err)
			}
			stdin, done := boot(first)
			if body, err := os.ReadFile(selected(damaged, old.Release).EntryPath()); err != nil || string(body) != "// local repair" {
				t.Fatalf("first Desktop startup discarded the local repair: %v", err)
			}
			stopDesktopService(t, stdin, done)

			upgraded := distribution()
			other := pack(upgraded, healthy, "0.2.0", "// healthy")
			next := pack(upgraded, damaged, "0.2.0", "// new")
			if err := os.WriteFile(filepath.Join(filepath.Dir(upgraded), "workflow-connectors", damaged, next.Entry), []byte("// corrupted"), 0600); err != nil {
				t.Fatal(err)
			}
			stdin, done = boot(upgraded)
			selected(damaged, old.Release)
			selected(healthy, other.Release)
			stopDesktopService(t, stdin, done)

			pack(upgraded, damaged, "0.2.0", "// new")
			_, _ = boot(upgraded)
			selected(damaged, next.Release)
			selected(healthy, other.Release)
		})
	}
}
