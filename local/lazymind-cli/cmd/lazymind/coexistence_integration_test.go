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
	"lazymind/agentconnector/internal/credentials"
	"lazymind/agentconnector/internal/workflowconnector"
	"lazymind/agentconnector/internal/workflowconnector/connectortest"
)

const failedBridgeFixture = "fixture-failing-assistant-bridge"
const bridgeWorkingDirFixture = "LAZYMIND_COEXISTENCE_TEST_WORKING_DIR"

// Exercise the real CLI and detached HTTP service with a temporary user home.
func TestMain(m *testing.M) {
	name := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	if name == dshNativeInstallFixture {
		if err := runDSHNativeInstallFixture(os.Args[1:]); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if os.Getenv("LAZYMIND_COEXISTENCE_TEST_HELPER") == "1" && len(os.Args) > 1 {
		if len(os.Args) > 2 && os.Args[1] == "assistant" && os.Args[2] == "serve" {
			if name == failedBridgeFixture {
				fmt.Fprintln(os.Stderr, "fixture refused to start the new Assistant Bridge build")
				os.Exit(1)
			}
			if path := os.Getenv(bridgeWorkingDirFixture); path != "" {
				dir, err := os.Getwd()
				if err == nil {
					err = os.WriteFile(path, []byte(dir), 0600)
				}
				if err != nil {
					fmt.Fprintln(os.Stderr, err)
					os.Exit(1)
				}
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

func developerBridgeTestEnvironment(t *testing.T, profile string) {
	t.Helper()
	user := t.TempDir()
	t.Setenv("HOME", user)
	t.Setenv("USERPROFILE", user)
	t.Setenv("CODEX_HOME", filepath.Join(user, ".codex"))
	t.Setenv("LAZYMIND_HOST_HOME", "")
	t.Setenv("LAZYMIND_HOME", t.TempDir())
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", profile)
	t.Setenv("LAZYMIND_COEXISTENCE_TEST_HELPER", "1")
	t.Setenv(bridgeWorkingDirFixture, "")
	t.Setenv(connectorconfig.EnvironmentKey, "")
	t.Setenv("LAZYMIND_ASSISTANT_BRIDGE_URL", "")
	t.Setenv("LAZYMIND_ASSISTANT_ORIGIN", "")
	t.Setenv("LAZYMIND_DESKTOP_OWNER_PID", "")
	t.Setenv("LAZYMIND_DESKTOP_OWNER_ORIGIN", "")
	t.Setenv("LAZYMIND_RUNTIME_RESOURCES_ROOT", "")
}

func unusedBridgeTestAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return address
}

func cleanUpBridgeClient(t *testing.T, client assistantbridge.ClientOptions) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := assistantbridge.ReleaseClient(ctx, client); err != nil {
			t.Errorf("release Assistant Bridge owner %q: %v", client.ID, err)
		}
	})
}

func bridgeTestHome(t *testing.T, origin string) string {
	t.Helper()
	home, err := connectorconfig.DeveloperEnvironmentHome(origin)
	if err != nil {
		t.Fatal(err)
	}
	return home
}

func assertDeveloperBridgeHealth(t *testing.T, status map[string]any, base, home, scope, origin string) {
	t.Helper()
	pid, _ := status["pid"].(float64)
	instance, _ := status["instance_id"].(string)
	build, _ := status["build_id"].(string)
	if status["service"] != "lazymind-assistant-bridge" || status["version"] != connectorconfig.DeveloperProtocol ||
		status["scope"] != scope || status["platform"] != runtime.GOOS || status["bridge_url"] != base ||
		status["home"] != home || status["origin"] != origin || status["desktop_owned_home"] != false ||
		status["ready"] != true || pid <= 0 || instance == "" || build == "" {
		t.Fatalf("unexpected Assistant Bridge health: %+v", status)
	}
}

func bridgeBrowserRequest(t *testing.T, method, endpoint, origin string, input any, want int) {
	t.Helper()
	var body io.Reader
	if input != nil {
		value, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		body = bytes.NewReader(value)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Origin", origin)
	if method == http.MethodOptions {
		request.Header.Set("Access-Control-Request-Method", http.MethodPost)
	}
	if input != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != want {
		data, _ := io.ReadAll(response.Body)
		t.Fatalf("%s %s from %s got %d, want %d: %s", method, endpoint, origin, response.StatusCode, want, data)
	}
	if want < 400 && response.Header.Get("Access-Control-Allow-Origin") != origin {
		t.Fatalf("%s %s did not allow browser origin %s", method, endpoint, origin)
	}
}

func bridgeTestLogin(origin, token string) credentials.Credentials {
	return credentials.Credentials{ServerURL: origin, AccessToken: token, RefreshToken: token + "-refresh", ExpiresIn: 3600}
}

func assertBridgeLogin(t *testing.T, home, want string) {
	t.Helper()
	store, err := credentials.NewStore(home, "")
	if err != nil {
		t.Fatal(err)
	}
	token, err := store.AccessToken(t.Context())
	if err != nil || token != want {
		t.Fatalf("Assistant Bridge account at %s did not match the expected login: %v", home, err)
	}
}

func startTestBridge(t *testing.T, address string, client assistantbridge.ClientOptions) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	health, err := assistantbridge.StartWithClient(ctx, address, client)
	if err != nil {
		t.Fatal(err)
	}
	return health
}

func TestDeveloperBridgesIsolateBrowserOrigins(t *testing.T) {
	developerBridgeTestEnvironment(t, connectorconfig.ComposeBridgeProfile)
	coreA := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(coreA.Close)
	coreB := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(coreB.Close)
	clientA := assistantbridge.ClientOptions{ID: "compose-a", ServerURL: coreA.URL}
	clientB := assistantbridge.ClientOptions{ID: "compose-b", ServerURL: coreB.URL}
	cleanUpBridgeClient(t, clientA)
	cleanUpBridgeClient(t, clientB)
	homeA := bridgeTestHome(t, coreA.URL)
	homeB := bridgeTestHome(t, coreB.URL)

	addressA := unusedBridgeTestAddress(t)
	healthA := startTestBridge(t, addressA, clientA)
	addressB := unusedBridgeTestAddress(t)
	healthB := startTestBridge(t, addressB, clientB)
	bridgeA, bridgeB := "http://"+addressA, "http://"+addressB
	assertDeveloperBridgeHealth(t, healthA, bridgeA, homeA, "compose", coreA.URL)
	assertDeveloperBridgeHealth(t, healthB, bridgeB, homeB, "compose", coreB.URL)
	if homeA == homeB || healthA["pid"] == healthB["pid"] || healthA["instance_id"] == healthB["instance_id"] {
		t.Fatal("distinct browser origins shared an Assistant Bridge home or process")
	}
	if _, err := assistantbridge.DeveloperHealthForClient(t.Context(), addressB, clientA); err == nil {
		t.Fatal("status accepted the other deployment's listener")
	}

	// Both pages can discover both services, while business requests remain bound
	// to the browser's actual origin throughout login, reads, and logout.
	loginA, loginB := bridgeTestLogin(coreA.URL, "account-a"), bridgeTestLogin(coreB.URL, "account-b")
	bridgeBrowserRequest(t, http.MethodGet, bridgeB+"/v1/health", coreA.URL, nil, http.StatusOK)
	bridgeBrowserRequest(t, http.MethodOptions, bridgeB+"/v1/session", coreA.URL, nil, http.StatusForbidden)
	bridgeBrowserRequest(t, http.MethodGet, bridgeA+"/v1/bindings", coreB.URL, nil, http.StatusForbidden)
	bridgeBrowserRequest(t, http.MethodPost, bridgeB+"/v1/session", coreA.URL, loginA, http.StatusForbidden)
	bridgeBrowserRequest(t, http.MethodPost, bridgeA+"/v1/session", coreA.URL, loginB, http.StatusForbidden)
	bridgeBrowserRequest(t, http.MethodPost, bridgeA+"/v1/session", coreA.URL, loginA, http.StatusOK)
	bridgeBrowserRequest(t, http.MethodPost, bridgeB+"/v1/session", coreB.URL, loginB, http.StatusOK)
	bridgeBrowserRequest(t, http.MethodDelete, bridgeB+"/v1/session", coreA.URL, credentials.ClearRequest{ExpectedSession: loginA}, http.StatusForbidden)
	assertBridgeLogin(t, homeA, loginA.AccessToken)
	assertBridgeLogin(t, homeB, loginB.AccessToken)

	if err := assistantbridge.ReleaseClient(t.Context(), clientA); err != nil {
		t.Fatal(err)
	}
	if _, err := assistantbridge.Health(t.Context(), addressA); err == nil {
		t.Fatal("a browser login kept its Assistant Bridge running after the final owner released it")
	}
	remaining, err := assistantbridge.DeveloperHealthForClient(t.Context(), "", clientB)
	if err != nil || remaining["instance_id"] != healthB["instance_id"] {
		t.Fatalf("stopping one deployment changed the other: %+v, %v", remaining, err)
	}
	assertBridgeLogin(t, homeB, loginB.AccessToken)
}

func TestAssistantStartLeavesOtherServiceRunning(t *testing.T) {
	developerBridgeTestEnvironment(t, connectorconfig.LocalBridgeProfile)
	var mutations atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			mutations.Add(1)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "version": "v9"})
	}))
	t.Cleanup(other.Close)
	address := strings.TrimPrefix(other.URL, "http://")
	client := assistantbridge.ClientOptions{ID: "local-third-party", ServerURL: other.URL}

	if _, err := assistantbridge.StartWithClient(t.Context(), address, client); err == nil {
		t.Fatal("startup succeeded on a port occupied by another service")
	}
	if err := assistantbridge.ReleaseClient(t.Context(), client); err != nil {
		t.Fatal(err)
	}
	if _, err := assistantbridge.Health(t.Context(), address); err != nil || mutations.Load() != 0 {
		t.Fatalf("changed the unrelated listener: health error %v, lifecycle requests %d", err, mutations.Load())
	}
}

func TestLocalBridgeRestartsOnNewPortAfterCrash(t *testing.T) {
	developerBridgeTestEnvironment(t, connectorconfig.LocalBridgeProfile)
	workingDir := filepath.Join(t.TempDir(), "working-dir")
	t.Setenv(bridgeWorkingDirFixture, workingDir)
	core := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(core.Close)
	client := assistantbridge.ClientOptions{ID: "local-restart", ServerURL: core.URL}
	cleanUpBridgeClient(t, client)
	home := bridgeTestHome(t, core.URL)
	oldAddress := unusedBridgeTestAddress(t)
	original := startTestBridge(t, oldAddress, client)
	assertDeveloperBridgeHealth(t, original, "http://"+oldAddress, home, "local", core.URL)
	login := bridgeTestLogin(core.URL, "restart-account")
	bridgeBrowserRequest(t, http.MethodPost, "http://"+oldAddress+"/v1/session", core.URL, login, http.StatusOK)
	process, err := os.FindProcess(int(original["pid"].(float64)))
	if err != nil {
		t.Fatal(err)
	}
	defer process.Release()
	if err := process.Kill(); err != nil {
		t.Fatal(err)
	}

	// The old port has a listener with legacy Local health, but its process
	// identity does not match the environment's recorded instance.
	deadline := time.Now().Add(10 * time.Second)
	listener, err := net.Listen("tcp", oldAddress)
	for err != nil && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
		listener, err = net.Listen("tcp", oldAddress)
	}
	if err != nil {
		t.Fatal(err)
	}
	var legacyMutations atomic.Int32
	legacy := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			legacyMutations.Add(1)
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"service": "lazymind-assistant-bridge", "version": "v13", "scope": "local", "platform": runtime.GOOS,
			"isolated": true, "home": home, "pid": os.Getpid(), "desktop_owned_home": false,
		})
	}))
	_ = legacy.Listener.Close()
	legacy.Listener = listener
	legacy.Start()
	t.Cleanup(legacy.Close)

	newAddress := unusedBridgeTestAddress(t)
	restarted := startTestBridge(t, newAddress, client)
	assertDeveloperBridgeHealth(t, restarted, "http://"+newAddress, home, "local", core.URL)
	if restarted["instance_id"] == original["instance_id"] || restarted["build_id"] != original["build_id"] {
		t.Fatalf("expected a fresh instance of the same build: %+v", restarted)
	}
	dir, err := os.ReadFile(workingDir)
	if err != nil {
		t.Fatal(err)
	}
	actualDir, actualErr := os.Stat(string(dir))
	expectedDir, expectedErr := os.Stat(home)
	if actualErr != nil || expectedErr != nil || !os.SameFile(actualDir, expectedDir) {
		t.Fatalf("Assistant Bridge started in %q, want %q: %v, %v", dir, home, actualErr, expectedErr)
	}
	assertBridgeLogin(t, home, login.AccessToken)
	if _, err := assistantbridge.StartWithClient(t.Context(), oldAddress, client); err == nil {
		t.Fatal("an occupied legacy port replaced the running Assistant Bridge")
	}
	current, err := assistantbridge.DeveloperHealthForClient(t.Context(), "", client)
	if err != nil || current["instance_id"] != restarted["instance_id"] {
		t.Fatalf("the legacy listener displaced the published Assistant Bridge: %+v, %v", current, err)
	}

	var output bytes.Buffer
	if err := runAssistant(t.Context(), []string{"stop", "--client-id", client.ID, "--server-url", client.ServerURL}, &output, io.Discard); err != nil {
		t.Fatal(err)
	}
	var stopped map[string]any
	if err := json.Unmarshal(output.Bytes(), &stopped); err != nil || stopped["released"] != true ||
		stopped["running"] != false || stopped["remaining_clients"] != float64(0) {
		t.Fatalf("unexpected stop result: %s, %v", output.Bytes(), err)
	}
	if _, err := assistantbridge.Health(t.Context(), newAddress); err == nil {
		t.Fatal("restarted Assistant Bridge survived final release")
	}
	if health, err := assistantbridge.Health(t.Context(), oldAddress); err != nil || health["version"] != "v13" || legacyMutations.Load() != 0 {
		t.Fatalf("legacy listener was managed: %+v, %v, lifecycle requests %d", health, err, legacyMutations.Load())
	}
}

func copyBridgeTestBinary(t *testing.T, name string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if name == "" {
		name = filepath.Base(self)
	} else if strings.HasSuffix(self, ".exe") {
		name += ".exe"
	}
	body, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(binary, body, 0700); err != nil {
		t.Fatal(err)
	}
	return binary
}

func runTestBridgeStart(t *testing.T, binary, address string, client assistantbridge.ClientOptions) (map[string]any, string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "assistant", "start", "--listen", address, "--client-id", client.ID, "--server-url", client.ServerURL)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, stderr.String(), err
	}
	var health map[string]any
	if err := json.Unmarshal(out, &health); err != nil {
		t.Fatalf("decode started Assistant Bridge health: %v", err)
	}
	return health, stderr.String(), nil
}

func TestDeveloperBridgeReusesAndRestoresItsHome(t *testing.T) {
	developerBridgeTestEnvironment(t, connectorconfig.LocalBridgeProfile)
	core := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(core.Close)
	address := unusedBridgeTestAddress(t)
	base := "http://" + address
	first := assistantbridge.ClientOptions{ID: "local-first", ServerURL: core.URL}
	second := assistantbridge.ClientOptions{ID: "local-second", ServerURL: strings.Replace(core.URL, "127.0.0.1", "localhost", 1)}
	home := bridgeTestHome(t, core.URL)
	cleanUpBridgeClient(t, first)
	cleanUpBridgeClient(t, second)

	original := startTestBridge(t, address, first)
	assertDeveloperBridgeHealth(t, original, base, home, "local", core.URL)
	reused := startTestBridge(t, address, second)
	if reused["instance_id"] != original["instance_id"] || reused["pid"] != original["pid"] {
		t.Fatalf("compatible Assistant Bridge was replaced: %+v", reused)
	}
	login := bridgeTestLogin(core.URL, "upgrade-account")
	bridgeBrowserRequest(t, http.MethodPost, base+"/v1/session", core.URL, login, http.StatusOK)

	// Changing a packaged Connector supplies a different build without rewriting
	// the signed executable image on platforms that require its original bytes.
	updatedBinary := copyBridgeTestBinary(t, "")
	installed := connectortest.WritePackage(t, updatedBinary, "codex", "0.2.0", map[string]string{
		"main.mjs": "export const revision = 2;", "adapter.mjs": "", "presentation.mjs": "",
	})
	if _, diagnostic, err := runTestBridgeStart(t, updatedBinary, address, first); err == nil {
		t.Fatalf("a shared Assistant Bridge allowed an upgrade: %s", diagnostic)
	}
	if builds, err := os.ReadDir(filepath.Join(home, "bridge", "bin")); err != nil || len(builds) != 1 {
		t.Fatalf("rejected upgrade left extra staged builds: %v, %v", builds, err)
	}
	active, err := assistantbridge.DeveloperHealthForClient(t.Context(), address, second)
	if err != nil || active["instance_id"] != original["instance_id"] {
		t.Fatalf("a rejected upgrade changed the active Assistant Bridge: %+v, %v", active, err)
	}
	released, err := assistantbridge.ReleaseClientStatus(t.Context(), second)
	if err != nil || !released.Released || !released.Running || released.RemainingClients == nil || *released.RemainingClients != 1 {
		t.Fatalf("release should leave the other owner running: %+v, %v", released, err)
	}
	updated, diagnostic, err := runTestBridgeStart(t, updatedBinary, address, first)
	if err != nil {
		t.Fatalf("upgrade Assistant Bridge: %v\n%s", err, diagnostic)
	}
	assertDeveloperBridgeHealth(t, updated, base, home, "local", core.URL)
	if updated["build_id"] == original["build_id"] || updated["instance_id"] == original["instance_id"] {
		t.Fatalf("Assistant Bridge upgrade did not replace the original: %+v", updated)
	}
	assertBridgeLogin(t, home, login.AccessToken)

	failingBinary := copyBridgeTestBinary(t, failedBridgeFixture)
	connectortest.WritePackage(t, failingBinary, "codex", "0.3.0", map[string]string{
		"main.mjs": "export const revision = 3;", "adapter.mjs": "", "presentation.mjs": "",
	})
	if _, diagnostic, err := runTestBridgeStart(t, failingBinary, address, first); err == nil || !strings.Contains(diagnostic, "was restored") {
		t.Fatalf("failed upgrade did not report restoration: %v\n%s", err, diagnostic)
	}
	restored, err := assistantbridge.DeveloperHealthForClient(t.Context(), address, first)
	if err != nil {
		t.Fatal(err)
	}
	assertDeveloperBridgeHealth(t, restored, base, home, "local", core.URL)
	if restored["build_id"] != updated["build_id"] || restored["instance_id"] == updated["instance_id"] {
		t.Fatalf("Assistant Bridge did not restart the verified previous build: %+v", restored)
	}
	assertBridgeLogin(t, home, login.AccessToken)
	current, err := workflowconnector.Resolve(home, "codex")
	if err != nil || current.Release != installed.Release {
		t.Fatalf("failed upgrade changed the selected Connector: %+v, %v", current, err)
	}

	if err := assistantbridge.ReleaseClient(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	if _, err := assistantbridge.Health(t.Context(), address); err == nil {
		t.Fatal("Assistant Bridge survived its final owner release after restoration")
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
			developerBridgeTestEnvironment(t, connectorconfig.LocalBridgeProfile)
			binary := copyBridgeTestBinary(t, "")
			connectortest.WriteMinimalPackage(t, binary, tc.damaged)
			healthy := connectortest.WritePackage(t, binary, tc.healthy, "0.2.0", map[string]string{
				"main.mjs": "export const healthy = true;", "adapter.mjs": "", "presentation.mjs": "",
			})
			badPath := filepath.Join(filepath.Dir(binary), "workflow-connectors", tc.damaged, tc.path)
			var err error
			if tc.path == "connector.json" {
				err = os.Remove(badPath)
			} else {
				err = os.WriteFile(badPath, []byte("modified after packaging"), 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			deployment := httptest.NewServer(http.NotFoundHandler())
			t.Cleanup(deployment.Close)
			address := unusedBridgeTestAddress(t)
			client := assistantbridge.ClientOptions{ID: "package-test", ServerURL: deployment.URL}
			home := bridgeTestHome(t, deployment.URL)
			cleanUpBridgeClient(t, client)
			status, diagnostic, err := runTestBridgeStart(t, binary, address, client)
			if err != nil {
				t.Fatalf("cold start: %v\n%s", err, diagnostic)
			}
			assertDeveloperBridgeHealth(t, status, "http://"+address, home, "local", deployment.URL)
			wantPath := badPath
			if tc.path != "connector.json" {
				wantPath = filepath.Dir(badPath)
			}
			if !strings.Contains(diagnostic, tc.diagnostic) || !strings.Contains(diagnostic, wantPath) {
				t.Fatalf("diagnostic for damaged Connector = %q", diagnostic)
			}
			login := bridgeTestLogin(deployment.URL, "package-test")
			bridgeBrowserRequest(t, http.MethodPost, "http://"+address+"/v1/session", deployment.URL, login, http.StatusOK)
			assertBridgeLogin(t, home, login.AccessToken)
			installed, err := workflowconnector.Resolve(home, tc.healthy)
			if err != nil || installed.Release != healthy.Release {
				t.Fatalf("healthy Connector revision was not installed: %+v, %v", installed, err)
			}
			if _, err := os.Stat(workflowconnector.RecordPath(home, tc.damaged)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("damaged Connector record should be absent: %v", err)
			}
		})
	}
}
