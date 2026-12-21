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
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"lazymind/agentconnector/internal/assistantbridge"
	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/connectorlauncher"
	"lazymind/agentconnector/internal/credentials"
	"lazymind/agentconnector/internal/workflowconnector"
	"lazymind/agentconnector/internal/workflowconnector/connectortest"
)

const isolatedBridgeTestLog = "LAZYMIND_COEXISTENCE_TEST_ISOLATED_BRIDGES"

type isolatedBridgeLaunch struct {
	Address    string
	Executable string
	PID        int
}

// The subprocess executes the real CLI/HTTP server, including detached launch,
// environment routing and shutdown. No Docker or user runtime is required.
func TestMain(m *testing.M) {
	if strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") == dshNativeInstallFixture {
		if err := runDSHNativeInstallFixture(os.Args[1:]); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Getenv("LAZYMIND_COEXISTENCE_TEST_HELPER") == "1" && len(os.Args) > 1 {
		if os.Args[1] == "displaced-bridge-fixture" {
			if err := runDisplacedBridgeFixture(os.Args[2], os.Args[3]); err != nil {
				_, _ = fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			os.Exit(0)
		}
		if path := os.Getenv(isolatedBridgeTestLog); path != "" && os.Getenv("LAZYMIND_BRIDGE_ISOLATED") == "true" &&
			len(os.Args) == 5 && os.Args[1] == "assistant" && os.Args[2] == "serve" && os.Args[3] == "--listen" {
			log, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
			if err == nil {
				err = json.NewEncoder(log).Encode(isolatedBridgeLaunch{Address: os.Args[4], Executable: os.Args[0], PID: os.Getpid()})
				_ = log.Close()
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		}
		if os.Args[1] == "desktop-owner" {
			if err := waitAsDesktopOwner(); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			os.Exit(0)
		}
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
			_, _ = os.Stderr.WriteString(err.Error() + "\n")
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestAssistantStartLeavesOtherServiceRunning(t *testing.T) {
	t.Setenv("LAZYMIND_HOME", t.TempDir())
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", "")
	t.Setenv(connectorconfig.EnvironmentKey, "")
	var mutations atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			mutations.Add(1)
		}
		fmt.Fprint(w, `{"ok":true,"version":"v9"}`)
	}))
	defer other.Close()
	address := strings.TrimPrefix(other.URL, "http://")
	if _, err := assistantbridge.Start(t.Context(), address); err == nil {
		t.Fatal("startup succeeded on a port occupied by another service")
	}
	if _, err := assistantbridge.Health(t.Context(), address); err != nil {
		t.Fatal(err)
	}
	if mutations.Load() != 0 {
		t.Fatalf("unexpected lifecycle requests: %d", mutations.Load())
	}
}

func TestLocalStartupChecksLegacyBridgeOutsidePublishedEndpoint(t *testing.T) {
	for _, mode := range []string{"owner", "alias", "browser", "other", "failed-release", "missing-recovery", "same-home-browser", "unverified", "unresponsive"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("LAZYMIND_HOME", root)
			t.Setenv("LAZYMIND_RUNTIME_PROFILE", connectorconfig.LocalBridgeProfile)
			t.Setenv("LAZYMIND_COEXISTENCE_TEST_HELPER", "1")
			t.Setenv(connectorconfig.EnvironmentKey, "")
			// Keep host Agent discovery and executable probes out of the Bridge shutdown test.
			missing := filepath.Join(root, "not-installed")
			bindings, err := json.Marshal(map[string]any{
				"version": 1,
				"paths":   map[string]string{"codex-cli": missing, "cursor-cli": missing, "workbuddy-desktop": missing},
			})
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "agent-bindings.json"), bindings, 0600); err != nil {
				t.Fatal(err)
			}
			client := assistantbridge.ClientOptions{ID: "local:test:8090", Home: root}
			ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
			defer cancel()
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			address := listener.Addr().String()
			_ = listener.Close()
			current, err := assistantbridge.StartWithClient(ctx, address, client)
			if err != nil {
				t.Fatal(err)
			}
			other := assistantbridge.ClientOptions{ID: "manual:current"}
			if _, err := assistantbridge.StartWithClient(ctx, address, other); err != nil {
				t.Fatal(err)
			}
			if mode == "missing-recovery" {
				released, err := assistantbridge.ReleaseClientStatus(ctx, client)
				if err != nil || !released.Released || !released.Running {
					t.Fatalf("published broker should release the Local client and keep its other client: %+v, %v", released, err)
				}
			}
			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				if err := assistantbridge.ReleaseClient(ctx, other); err != nil {
					t.Error(err)
				}
				if err := assistantbridge.ReleaseClient(ctx, client); err != nil {
					t.Error(err)
				}
			})
			previous := filepath.Join(root, "bridge", "bin", strings.Repeat("b", 64), filepath.Base(os.Args[0]))
			if err := os.MkdirAll(filepath.Dir(previous), 0700); err != nil {
				t.Fatal(err)
			}
			image, err := os.ReadFile(os.Args[0])
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(previous, image, 0700); err != nil {
				t.Fatal(err)
			}
			listener, err = net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			if mode == "unresponsive" {
				_ = listener.Close()
				for port := 19091; port <= 19100; port++ {
					listener, err = net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
					if err == nil {
						break
					}
				}
				if err != nil {
					t.Skip("all standard Local Bridge ports are occupied")
				}
			}
			oldAddress := listener.Addr().String()
			_ = listener.Close()
			_, _ = startDesktopService(t, exec.Command(previous, "displaced-bridge-fixture", oldAddress, mode))
			if mode == "unresponsive" {
				pollDesktopService(t, func() bool {
					connection, err := net.DialTimeout("tcp", oldAddress, 150*time.Millisecond)
					if err != nil {
						return false
					}
					_ = connection.Close()
					return true
				})
				if _, err := assistantbridge.StartWithClient(ctx, address, client); err == nil ||
					!strings.Contains(err.Error(), oldAddress+" without a usable health response") {
					t.Errorf("startup should report the unresponsive staged Bridge at %s: %v", oldAddress, err)
				}
				if _, err := assistantbridge.ReleaseClientStatus(ctx, client); err == nil ||
					!strings.Contains(err.Error(), oldAddress+" without a usable health response") {
					t.Fatalf("shutdown should report the unresponsive staged Bridge at %s: %v", oldAddress, err)
				}
				return
			}
			pollDesktopService(t, func() bool {
				_, err := assistantbridge.Health(ctx, oldAddress)
				return err == nil
			})
			requested := oldAddress
			if mode == "alias" {
				requested = strings.Replace(oldAddress, "127.0.0.1", "localhost", 1)
			}
			status, err := assistantbridge.StartWithClient(ctx, requested, client)
			wantError := map[string]string{
				"other": "still has clients", "failed-release": "simulated persistence failure",
				"missing-recovery":  "could not verify a recoverable Local registration",
				"same-home-browser": "could not verify the displaced instance's same-home browser registrations",
				"unverified":        "ownership could not be verified",
			}[mode]
			if wantError != "" {
				if err == nil || !strings.Contains(err.Error(), wantError) {
					t.Fatalf("startup should report %q, got status=%v err=%v", wantError, status, err)
				}
			} else {
				if err != nil || status["pid"] != current["pid"] {
					t.Fatalf("startup should reuse the published Bridge, got status=%v err=%v", status, err)
				}
				if _, err := assistantbridge.Health(ctx, oldAddress); err == nil {
					t.Fatal("displaced legacy Bridge still responds after startup")
				}
			}
			actions, _ := os.ReadFile(filepath.Join(root, "legacy-actions"))
			expected := map[string]string{
				"owner":          "release local:test:8090\n",
				"alias":          "release local:test:8090\n",
				"browser":        "release local:test:8090\nrelease browser:origin:http://127.0.0.1:8090\n",
				"other":          "release local:test:8090\nacquire local:test:8090\n",
				"failed-release": "release local:test:8090\nacquire local:test:8090\n",
			}[mode]
			if string(actions) != expected {
				t.Fatalf("legacy lifecycle calls = %q, want %q", actions, expected)
			}
			endpoint, err := connectorconfig.ReadBridgeEndpoint(root)
			if err != nil || endpoint.Broker != "http://"+address {
				t.Fatalf("published endpoint changed: %v, %v", endpoint, err)
			}
			data, err := os.ReadFile(filepath.Join(root, "bridge-clients.json"))
			if err != nil {
				t.Fatal(err)
			}
			var registered map[string]assistantbridge.ClientOptions
			if err := json.Unmarshal(data, &registered); err != nil || registered[other.ID].ID != other.ID {
				t.Fatalf("published Bridge registrations were lost: %s, %v", data, err)
			}
			_, localRegistered := registered[client.ID]
			if localRegistered != (mode != "missing-recovery") {
				t.Fatalf("published Bridge Local registration changed: %s", data)
			}
		})
	}
}

func runDisplacedBridgeFixture(address, mode string) error {
	root := os.Getenv("LAZYMIND_HOME")
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	token, err := os.ReadFile(filepath.Join(root, "bridge-control.token"))
	if err != nil {
		return err
	}
	owner := assistantbridge.ClientOptions{ID: "local:test:8090", Home: root}
	clients := map[string]assistantbridge.ClientOptions{owner.ID: owner}
	if mode == "other" {
		clients["manual:legacy"] = assistantbridge.ClientOptions{ID: "manual:legacy", Home: root}
	}
	if mode == "same-home-browser" {
		const id = "browser:origin:http://127.0.0.1:8090"
		clients[id] = assistantbridge.ClientOptions{ID: id, Home: root, ServerURL: "http://127.0.0.1:8090"}
		data, _ := json.Marshal(clients)
		if err := os.WriteFile(filepath.Join(root, "bridge-clients.json"), data, 0600); err != nil {
			return err
		}
	}
	if mode == "browser" {
		const identity = "origin:http://127.0.0.1:8090"
		home, err := connectorconfig.EnvironmentHome(root, identity)
		if err != nil {
			return err
		}
		id := "browser:" + identity
		clients[id] = assistantbridge.ClientOptions{ID: id, Home: home, ServerURL: "http://127.0.0.1:8090"}
	}
	log, err := os.Create(filepath.Join(root, "legacy-actions"))
	if err != nil {
		return err
	}
	defer log.Close()
	server := &http.Server{Addr: address}
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			if mode == "unresponsive" {
				<-r.Context().Done()
				return
			}
			status := map[string]any{"service": "lazymind-assistant-bridge", "home": root, "scope": "local", "platform": runtime.GOOS, "version": "v12", "isolated": false}
			if mode != "unverified" {
				status["pid"], status["executable"] = os.Getpid(), executable
			}
			_ = json.NewEncoder(w).Encode(status)
			return
		}
		action := strings.TrimPrefix(r.URL.Path, "/v1/clients/")
		var client assistantbridge.ClientOptions
		if r.Header.Get("X-LazyMind-Bridge-Control") != strings.TrimSpace(string(token)) ||
			json.NewDecoder(r.Body).Decode(&client) != nil {
			http.Error(w, "unexpected legacy lifecycle request", http.StatusForbidden)
			return
		}
		_, _ = fmt.Fprintln(log, action, client.ID)
		switch action {
		case "release":
			delete(clients, client.ID)
			for id, registered := range clients {
				if strings.HasPrefix(id, "browser:") && registered.Home == client.Home {
					delete(clients, id)
				}
			}
			if mode == "failed-release" || mode == "missing-recovery" {
				http.Error(w, "simulated persistence failure", http.StatusBadRequest)
				return
			}
		case "acquire":
			clients[client.ID] = client
		default:
			http.Error(w, "unexpected legacy lifecycle action", http.StatusBadRequest)
			return
		}
		data, _ := json.Marshal(clients)
		if err := os.WriteFile(filepath.Join(root, "bridge-clients.json"), data, 0600); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"running": len(clients) > 0, "remaining_clients": len(clients)})
		if len(clients) == 0 {
			w.(http.Flusher).Flush()
			go server.Close()
		}
	})
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func TestLocalBridgeRecoversChildAfterBrokerCrashAndPortChange(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LAZYMIND_HOME", root)
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", connectorconfig.LocalBridgeProfile)
	t.Setenv("LAZYMIND_COEXISTENCE_TEST_HELPER", "1")
	t.Setenv(connectorconfig.EnvironmentKey, "")
	client := assistantbridge.ClientOptions{ID: "local:crash-fixture:8090", ServerURL: "http://127.0.0.1:8090"}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	oldAddress := listener.Addr().String()
	_ = listener.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	first, err := assistantbridge.StartWithClient(ctx, oldAddress, client)
	if err != nil {
		t.Fatal(err)
	}
	childURL, err := url.Parse(first["bridge_url"].(string))
	if err != nil {
		t.Fatal(err)
	}
	child, err := assistantbridge.Health(ctx, childURL.Host)
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []map[string]any{first, child} {
		pid := int(status["pid"].(float64))
		p, err := os.FindProcess(pid)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			// Only these fixture listeners, with their original PIDs, may be stopped.
			for _, address := range []string{oldAddress, childURL.Host} {
				if running, err := assistantbridge.Health(context.Background(), address); err == nil && running["pid"] == float64(pid) {
					_ = p.Kill()
				}
			}
			_ = p.Release()
		})
	}
	broker, err := os.FindProcess(int(first["pid"].(float64)))
	if err != nil {
		t.Fatal(err)
	}
	if err := broker.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = broker.Release()
	pollDesktopService(t, func() bool {
		var err error
		listener, err = net.Listen("tcp", oldAddress)
		return err == nil
	})
	blocker := &http.Server{Handler: http.NotFoundHandler()}
	go func(held net.Listener) { _ = blocker.Serve(held) }(listener)
	defer blocker.Close()
	listener, err = net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	newAddress := listener.Addr().String()
	_ = listener.Close()
	t.Cleanup(func() {
		if running, err := assistantbridge.Health(context.Background(), newAddress); err == nil && running["home"] == root {
			if p, err := os.FindProcess(int(running["pid"].(float64))); err == nil {
				_ = p.Kill()
				_ = p.Release()
			}
		}
	})
	restarted, err := assistantbridge.StartWithClient(ctx, newAddress, client)
	if err != nil || restarted["pid"] == first["pid"] || restarted["bridge_url"] != first["bridge_url"] {
		t.Fatalf("root should recover the original child on its replacement port: %v, %v", restarted, err)
	}
	health, err := assistantbridge.Health(ctx, childURL.Host)
	if err != nil || health["pid"] != child["pid"] {
		t.Fatalf("original child was not recovered: %v, %v", health, err)
	}
	endpoint, err := connectorconfig.ReadBridgeEndpoint(child["home"].(string))
	if err != nil || endpoint.Broker != "http://"+newAddress {
		t.Fatalf("recovered endpoint did not publish the new broker: %v, %v", endpoint, err)
	}
	if err := assistantbridge.ReleaseClient(ctx, client); err != nil {
		t.Fatal(err)
	}
	if _, err := assistantbridge.Health(ctx, childURL.Host); err == nil {
		t.Fatal("recovered child remained running after releasing the last client")
	}
}

func strconvQuote(value string) string { body, _ := json.Marshal(value); return string(body) }

type localUpgradeCase struct {
	name          string
	ownership     bool
	desktop       bool
	nestedDesktop bool
	failStartup   bool
	browserRace   bool
	dropStopReply bool
	failEndpoint  bool
}

func TestLocalStartupReplacesRegisteredLegacyBridge(t *testing.T) {
	for _, tc := range []localUpgradeCase{
		{name: "legacy health"},
		{name: "previous checkout binary", ownership: true},
		{name: "Desktop claimed the previous directory", desktop: true},
		{name: "Desktop receipt in a child environment", desktop: true, nestedDesktop: true},
		{name: "replacement startup failure restores the previous Bridge", failStartup: true},
		{name: "browser registration during release leaves Local retryable", browserRace: true},
		{name: "lost stop response restores the previous instance", dropStopReply: true},
		{name: "endpoint publication failure stops the replacement child", failEndpoint: true},
	} {
		t.Run(tc.name, func(t *testing.T) { testLocalStartupUpgrade(t, tc) })
	}
}

func testLocalStartupUpgrade(t *testing.T, tc localUpgradeCase) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("LAZYMIND_HOME", root)
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", connectorconfig.LocalBridgeProfile)
	t.Setenv(connectorconfig.EnvironmentKey, "")
	t.Setenv("LAZYMIND_COEXISTENCE_TEST_HELPER", "1")
	const origin = "http://127.0.0.1:8090"
	const identity = "origin:" + origin
	if tc.nestedDesktop || tc.failEndpoint {
		if _, err := connectorconfig.EnvironmentHome(root, identity); err != nil {
			t.Fatal(err)
		}
	}
	desktopHome, err := connectorconfig.Home()
	if err != nil {
		t.Fatal(err)
	}
	client := assistantbridge.ClientOptions{ID: "local:test:8090", Home: desktopHome}
	browserHome, err := connectorconfig.EnvironmentHome(root, identity)
	if err != nil {
		t.Fatal(err)
	}
	browser := assistantbridge.ClientOptions{ID: "browser:" + identity, Home: browserHome, ServerURL: origin}
	const token = "0000000000000000000000000000000000000000000000000000000000000000"
	if err := os.WriteFile(filepath.Join(root, "bridge-control.token"), []byte(token), 0600); err != nil {
		t.Fatal(err)
	}
	registrations, err := json.Marshal(map[string]assistantbridge.ClientOptions{client.ID: client, browser.ID: browser})
	if err != nil {
		t.Fatal(err)
	}
	registry := filepath.Join(root, "bridge-clients.json")
	rootEndpoint := filepath.Join(root, "bridge-endpoint.json")
	childrenLog := filepath.Join(root, "isolated-bridges.jsonl")
	if tc.failEndpoint {
		t.Setenv(isolatedBridgeTestLog, childrenLog)
	}
	if err := os.WriteFile(registry, registrations, 0600); err != nil {
		t.Fatal(err)
	}
	previous := filepath.Join(root, "bridge", "bin", strings.Repeat("a", 64), filepath.Base(os.Args[0]))
	if err := os.MkdirAll(filepath.Dir(previous), 0700); err != nil {
		t.Fatal(err)
	}
	image, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(previous, image, 0700); err != nil {
		t.Fatal(err)
	}
	var browserReleased, oldStopped atomic.Bool
	var browserRejoined, ownerRestored, browserRestored atomic.Bool
	var legacy *httptest.Server
	legacy = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/health" {
			status := map[string]any{"version": "v12", "scope": "local", "service": "lazymind-assistant-bridge", "home": root, "platform": runtime.GOOS, "isolated": false, "executable": previous}
			if tc.ownership {
				status["desktop_owned_home"] = false
			}
			_ = json.NewEncoder(w).Encode(status)
			return
		}
		var released assistantbridge.ClientOptions
		if r.Header.Get("X-LazyMind-Bridge-Control") != token || json.NewDecoder(r.Body).Decode(&released) != nil {
			http.Error(w, "unexpected lifecycle request", http.StatusForbidden)
			return
		}
		if tc.browserRace && r.URL.Path == "/v1/clients/acquire" && browserRejoined.Load() {
			switch released {
			case client:
				ownerRestored.Store(true)
			case browser:
				browserRestored.Store(true)
			default:
				http.Error(w, "unexpected rollback registration", http.StatusConflict)
				return
			}
			if err := os.WriteFile(registry, registrations, 0600); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			fmt.Fprint(w, `{}`)
			return
		}
		if r.URL.Path != "/v1/clients/release" {
			http.Error(w, "unexpected lifecycle request", http.StatusForbidden)
			return
		}
		if released == browser {
			browserReleased.Store(true)
			fmt.Fprint(w, `{"running":true}`)
			return
		}
		if released != client || !browserReleased.Load() {
			http.Error(w, "wrong client", http.StatusConflict)
			return
		}
		if tc.browserRace && browserRejoined.CompareAndSwap(false, true) {
			body, _ := json.Marshal(map[string]assistantbridge.ClientOptions{browser.ID: browser})
			if err := os.WriteFile(registry, body, 0600); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			fmt.Fprint(w, `{"running":true}`)
			return
		}
		registryAfterRelease := "{}"
		if tc.failStartup {
			registryAfterRelease = "[]"
		}
		if err := os.WriteFile(registry, []byte(registryAfterRelease), 0600); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		oldStopped.Store(true)
		if tc.dropStopReply {
			connection, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Errorf("drop stop response: %v", err)
				return
			}
			_ = legacy.Listener.Close()
			_ = connection.Close()
			return
		}
		if tc.failEndpoint {
			if err := os.Remove(rootEndpoint); err != nil {
				t.Errorf("obstruct endpoint publication: %v", err)
				return
			}
			if err := os.Mkdir(rootEndpoint, 0700); err != nil {
				t.Errorf("obstruct endpoint publication: %v", err)
				return
			}
		}
		fmt.Fprint(w, `{"running":false}`)
		go legacy.Close()
	}))
	legacy.Start()
	defer legacy.Close()
	address := strings.TrimPrefix(legacy.URL, "http://")
	if err := connectorconfig.WriteBridgeEndpoint(root, connectorconfig.BridgeEndpoint{URL: legacy.URL, Broker: legacy.URL}); err != nil {
		t.Fatal(err)
	}
	wantHome := root
	if tc.desktop {
		wantHome = filepath.Join(root, connectorconfig.LocalBridgeProfile)
		if err := connectorconfig.WriteDesktopBridgeEndpoint(desktopHome, connectorconfig.DesktopBridgeEndpoint{}); err != nil {
			t.Fatal(err)
		}
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		address = listener.Addr().String()
		_ = listener.Close()
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if oldStopped.Load() {
			if tc.failEndpoint {
				if info, err := os.Stat(rootEndpoint); err == nil && info.IsDir() {
					_ = os.Remove(rootEndpoint)
				}
				if health, err := assistantbridge.Health(ctx, address); err == nil && health["home"] == root {
					base := "http://" + address
					_ = connectorconfig.WriteBridgeEndpoint(root, connectorconfig.BridgeEndpoint{URL: base, Broker: base})
				}
			}
			_ = assistantbridge.ReleaseClient(ctx, browser)
			_ = assistantbridge.ReleaseClient(ctx, client)
		}
	})
	status, err := assistantbridge.StartWithClient(t.Context(), address, client)
	if tc.failEndpoint {
		var publishErr *os.PathError
		if !errors.As(err, &publishErr) || publishErr.Path != rootEndpoint {
			t.Fatalf("expected endpoint publication failure: %v", err)
		}
		parent, err := assistantbridge.Health(t.Context(), address)
		if err != nil || filepath.Base(filepath.Dir(fmt.Sprint(parent["executable"]))) != strings.Repeat("a", 64) {
			t.Fatalf("previous Bridge was not relaunched: %v", err)
		}
		body, err := os.ReadFile(childrenLog)
		if err != nil {
			t.Fatal(err)
		}
		seen := false
		for _, line := range bytes.Split(bytes.TrimSpace(body), []byte("\n")) {
			var child isolatedBridgeLaunch
			if err := json.Unmarshal(line, &child); err != nil {
				t.Fatal(err)
			}
			if filepath.Base(filepath.Dir(child.Executable)) == strings.Repeat("a", 64) {
				continue // The restored Bridge may start its own child again.
			}
			seen = true
			if health, err := assistantbridge.Health(t.Context(), child.Address); err == nil && health["pid"] == float64(child.PID) {
				t.Fatalf("replacement child PID %d survived rollback", child.PID)
			}
		}
		if !seen {
			t.Fatal("endpoint fault did not reach replacement child startup")
		}
		return
	}
	if tc.browserRace {
		if err == nil || !ownerRestored.Load() || !browserRestored.Load() || oldStopped.Load() {
			t.Fatalf("Local registration was not restored after a client rejoined: %v", err)
		}
		status, err = assistantbridge.StartWithClient(t.Context(), address, client)
	}
	if tc.failStartup || tc.dropStopReply {
		if err == nil || !strings.Contains(err.Error(), "previous instance was restored") {
			t.Fatalf("replacement did not restore its previous Bridge: %v", err)
		}
		contents, readErr := os.ReadFile(registry)
		if readErr != nil || !bytes.Equal(contents, registrations) {
			t.Fatalf("previous registry was not restored: %v", readErr)
		}
		status, err = assistantbridge.StartWithClient(t.Context(), address, client)
	}
	if err != nil || status["desktop_owned_home"] != false || status["home"] != wantHome || !oldStopped.Load() {
		t.Fatalf("Local startup did not replace the owned old Bridge: %+v, %v", status, err)
	}
	if next, err := assistantbridge.StartWithClient(t.Context(), address, client); err != nil || next["pid"] != status["pid"] {
		t.Fatalf("compatible Bridge was not reused: %+v, %v", next, err)
	}
}

func TestAssistantUpgradeDefersAgentHosts(t *testing.T) {
	binary := filepath.Join(t.TempDir(), filepath.Base(os.Args[0]))
	image, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary, image, 0700); err != nil {
		t.Fatal(err)
	}
	connectortest.WritePackage(t, binary, "workbuddy", "0.2.0", map[string]string{
		"main.mjs": "", "adapter.mjs": "", "presentation.mjs": "",
	})
	for _, action := range []string{"commit-upgrade", "abort-upgrade"} {
		t.Run(action, func(t *testing.T) {
			user := t.TempDir()
			root := t.TempDir()
			t.Setenv("HOME", user)
			t.Setenv("USERPROFILE", user)
			t.Setenv("CODEX_HOME", filepath.Join(user, ".codex"))
			t.Setenv("LAZYMIND_HOST_HOME", "")
			t.Setenv("LAZYMIND_HOME", root)
			t.Setenv("LAZYMIND_RUNTIME_PROFILE", "bridge")
			t.Setenv("LAZYMIND_BRIDGE_SCOPE", "local")
			t.Setenv("LAZYMIND_BRIDGE_ISOLATED", "false")
			t.Setenv("LAZYMIND_BRIDGE_UPGRADE_PENDING", "true/test-upgrade")
			t.Setenv("LAZYMIND_COEXISTENCE_TEST_HELPER", "1")
			t.Setenv(connectorconfig.EnvironmentKey, "")

			claims := make(chan string, 12)
			core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/claim") {
					http.NotFound(w, r)
					return
				}
				select {
				case claims <- strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "):
				default:
				}
				select {
				case <-r.Context().Done():
				case <-time.After(150 * time.Millisecond):
					_, _ = fmt.Fprint(w, `{"data":{"run":null}}`)
				}
			}))
			t.Cleanup(core.Close)
			if _, err := connectorconfig.EnvironmentHome(root, "desktop"); err != nil {
				t.Fatal(err)
			}
			childHome, err := connectorconfig.EnvironmentHome(root, "origin:"+core.URL)
			if err != nil {
				t.Fatal(err)
			}
			homes := map[string]string{"broker": root, "child": childHome}
			for token, home := range homes {
				store, err := credentials.NewStore(home, "")
				if err != nil {
					t.Fatal(err)
				}
				err = store.Save(credentials.Credentials{
					ServerURL: core.URL, AccessToken: token, RefreshToken: "test-refresh", ExpiresIn: 3600,
				})
				if err != nil {
					t.Fatal(err)
				}
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			address := listener.Addr().String()
			_ = listener.Close()
			cmd := exec.Command(binary, "assistant", "serve", "--listen", address)
			_, done := startDesktopService(t, cmd)
			pollDesktopService(t, func() bool {
				health, err := assistantbridge.Health(t.Context(), address)
				return err == nil && health["upgrade_pending"] == true && health["pid"] == float64(cmd.Process.Pid)
			})
			control, err := os.ReadFile(filepath.Join(root, "bridge-control.token"))
			if err != nil {
				t.Fatal(err)
			}
			manage := func(ctx context.Context, action string, client assistantbridge.ClientOptions) error {
				body, err := json.Marshal(client)
				if err != nil {
					return err
				}
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+address+"/v1/clients/"+action, bytes.NewReader(body))
				if err != nil {
					return err
				}
				req.Header.Set("X-LazyMind-Bridge-Control", string(control))
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					return err
				}
				defer resp.Body.Close()
				if resp.StatusCode != http.StatusOK {
					message, _ := io.ReadAll(resp.Body)
					return fmt.Errorf("%s returned %d: %s", action, resp.StatusCode, message)
				}
				return nil
			}
			client := assistantbridge.ClientOptions{ID: "local:test-upgrade", Home: childHome, ServerURL: core.URL}
			defer func() {
				ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
				defer cancel()
				_ = manage(ctx, "release", client)
			}()
			if err := manage(t.Context(), "acquire", client); err != nil {
				t.Fatal(err)
			}
			endpoint, err := connectorconfig.ReadBridgeEndpoint(childHome)
			if err != nil {
				t.Fatal(err)
			}
			childAddress := strings.TrimPrefix(endpoint.URL, "http://")
			health, err := assistantbridge.Health(t.Context(), childAddress)
			if err != nil || health["upgrade_pending"] != true {
				t.Fatalf("isolation fixture not awaiting commit: %v, %v", health, err)
			}
			select {
			case who := <-claims:
				t.Fatalf("pending %s contacted Core to claim a task", who)
			case <-time.After(time.Second):
			}
			requireNoInstallation := func() {
				t.Helper()
				for key, home := range homes {
					for _, path := range []string{connectorlauncher.Path(home), workflowconnector.RecordPath(home, "workbuddy")} {
						if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
							t.Fatalf("%s changed its installation before commit: %s: %v", key, path, err)
						}
					}
				}
			}
			requireNoInstallation()
			upgrade := assistantbridge.ClientOptions{ID: client.ID, Home: root, OwnerPID: cmd.Process.Pid}
			if err := manage(t.Context(), action, upgrade); err != nil {
				t.Fatal(err)
			}
			if action == "abort-upgrade" {
				select {
				case err := <-done:
					if err != nil {
						t.Fatal(err)
					}
				case <-time.After(10 * time.Second):
					t.Fatal("aborted Bridge did not exit")
				}
				if current, err := assistantbridge.Health(t.Context(), childAddress); err == nil && current["pid"] == health["pid"] {
					t.Fatalf("aborted child PID %v still serves", health["pid"])
				}
				select {
				case who := <-claims:
					t.Fatalf("aborted %s contacted Core to claim a task", who)
				default:
				}
				requireNoInstallation()
				return
			}
			wait, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			started := map[string]bool{}
			for len(started) < len(homes) {
				select {
				case who := <-claims:
					if _, ok := homes[who]; !ok {
						t.Fatalf("unexpected Core claim source %q", who)
					}
					started[who] = true
				case <-wait.Done():
					t.Fatalf("committed Agent hosts did not contact Core: %v", started)
				}
			}
			for key, home := range homes {
				if _, err := workflowconnector.Read(home, "workbuddy"); err != nil {
					t.Fatalf("%s did not select the packaged connector after commit: %v", key, err)
				}
			}
		})
	}
}

func TestAssistantColdStartWithDamagedConnectorPackage(t *testing.T) {
	for _, tc := range []struct {
		name, damaged, healthy, path, diagnostic string
	}{
		{"missing WorkBuddy manifest", "workbuddy", "codex", "connector.json", "installation record"},
		{"corrupt Codex module", "codex", "workbuddy", "main.mjs", "release digest mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			distribution := t.TempDir()
			t.Setenv("LAZYMIND_HOME", root)
			t.Setenv("LAZYMIND_RUNTIME_PROFILE", "")
			t.Setenv("LAZYMIND_COEXISTENCE_TEST_HELPER", "1")
			t.Setenv(connectorconfig.EnvironmentKey, "")
			t.Setenv("LAZYMIND_BRIDGE_ISOLATED", "")
			self, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			binary := filepath.Join(distribution, filepath.Base(self))
			// Windows cannot remove a hard link to the test image while this
			// process is still running. Give the distribution its own file.
			body, err := os.ReadFile(self)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(binary, body, 0700); err != nil {
				t.Fatal(err)
			}
			connectortest.WriteMinimalPackage(t, binary, tc.damaged)
			healthy := connectortest.WritePackage(t, binary, tc.healthy, "0.2.0", map[string]string{
				"main.mjs": "export const healthy = true;", "adapter.mjs": "", "presentation.mjs": "",
			})
			badPath := filepath.Join(distribution, "workflow-connectors", tc.damaged, tc.path)
			if tc.path == "connector.json" {
				err = os.Remove(badPath)
			} else {
				err = os.WriteFile(badPath, []byte("modified after packaging"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			address := listener.Addr().String()
			_ = listener.Close()
			t.Setenv("LAZYMIND_ASSISTANT_BRIDGE_URL", "http://"+address)
			deployment := httptest.NewServer(http.NotFoundHandler())
			defer deployment.Close()
			browser := httptest.NewServer(http.NotFoundHandler())
			defer browser.Close()
			identity, err := connectorconfig.OriginIdentity(browser.URL)
			if err != nil {
				t.Fatal(err)
			}
			deploymentClient := assistantbridge.ClientOptions{ID: "package-test:" + deployment.URL, ServerURL: deployment.URL}

			t.Cleanup(func() {
				ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
				defer cancel()
				// Release the existing browser lease without starting another client.
				browserClient := assistantbridge.ClientOptions{ID: "browser:" + identity, ServerURL: browser.URL}
				for _, client := range []assistantbridge.ClientOptions{browserClient, deploymentClient} {
					if err := assistantbridge.ReleaseClient(ctx, client); err != nil {
						t.Errorf("release Assistant Bridge client %q: %v", client.ID, err)
					}
				}
				// Releasing the last lease waits for the broker and its children.
				// A release with other leases present leaves the broker running.
				if status, err := assistantbridge.Health(context.Background(), address); err == nil && status["home"] == root {
					t.Errorf("test Assistant Bridge PID %v still running after release", status["pid"])
				}
			})

			ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, "assistant", "start", "--client-id", deploymentClient.ID, "--server-url", deploymentClient.ServerURL)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			diagnostic := stderr.String()
			if err != nil {
				t.Fatalf("cold start: %v\n%s\n%s", err, out, diagnostic)
			}
			wantPath := badPath
			if tc.path != "connector.json" {
				wantPath = filepath.Dir(badPath)
			}
			if !strings.Contains(diagnostic, tc.diagnostic) || !strings.Contains(diagnostic, wantPath) {
				t.Fatalf("diagnostic for damaged connector = %q", diagnostic)
			}

			// The browser origin has no prior CLI registration. Only the
			// staged daemon can seed this newly created isolated environment.
			request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+address+"/v1/session",
				strings.NewReader(`{"server_url":`+strconvQuote(browser.URL)+`,"access_token":"browser","refresh_token":"refresh"}`))
			if err != nil {
				t.Fatal(err)
			}
			request.Header.Set("Origin", browser.URL)
			response, err := http.DefaultClient.Do(request)
			if err != nil {
				t.Fatal(err)
			}
			_ = response.Body.Close()
			if response.StatusCode != http.StatusOK {
				t.Fatalf("browser session: %v", response.Status)
			}
			home, err := connectorconfig.EnvironmentHome(root, identity)
			if err != nil {
				t.Fatal(err)
			}
			installed, err := workflowconnector.Resolve(home, tc.healthy)
			if err != nil {
				t.Fatalf("isolated environment cannot resolve healthy connector: %v", err)
			}
			if revision, err := installed.Revision(); err != nil || revision != healthy.Release {
				t.Fatalf("installed connector revision = %q, want %q (err = %v)", revision, healthy.Release, err)
			}
			if _, err := os.Stat(workflowconnector.RecordPath(home, tc.damaged)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("damaged connector record should be absent: %v", err)
			}
		})
	}
}
