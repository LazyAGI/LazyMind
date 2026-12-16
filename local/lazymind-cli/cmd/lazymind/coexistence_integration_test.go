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

	"lazymind/agentconnector/internal/agentexec"
	"lazymind/agentconnector/internal/assistantbridge"
	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/credentials"
	"lazymind/agentconnector/internal/localfile"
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
	t.Setenv("LAZYMIND_HOME", t.TempDir())
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", profile)
	t.Setenv("LAZYMIND_COEXISTENCE_TEST_HELPER", "1")
	for _, key := range []string{
		bridgeWorkingDirFixture, connectorconfig.EnvironmentKey, "LAZYMIND_HOST_HOME", "LAZYMIND_RUNTIME_RESOURCES_ROOT",
		"LAZYMIND_ASSISTANT_BRIDGE_URL", "LAZYMIND_ASSISTANT_ORIGIN", "LAZYMIND_DESKTOP_OWNER_PID", "LAZYMIND_DESKTOP_OWNER_ORIGIN",
	} {
		t.Setenv(key, "")
	}
	switch profile {
	case connectorconfig.LocalBridgeProfile:
		t.Setenv("LAZYMIND_ASSISTANT_DEPLOYMENT_ID", "local-"+strings.Repeat("a", 64))
	case connectorconfig.ComposeBridgeProfile:
		t.Setenv("LAZYMIND_ASSISTANT_DEPLOYMENT_ID", "compose-"+strings.Repeat("a", 64))
	default:
		t.Setenv("LAZYMIND_ASSISTANT_DEPLOYMENT_ID", "")
	}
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
	deployment := os.Getenv("LAZYMIND_ASSISTANT_DEPLOYMENT_ID")
	t.Cleanup(func() {
		active := os.Getenv("LAZYMIND_ASSISTANT_DEPLOYMENT_ID")
		if err := os.Setenv("LAZYMIND_ASSISTANT_DEPLOYMENT_ID", deployment); err != nil {
			t.Error(err)
			return
		}
		defer os.Setenv("LAZYMIND_ASSISTANT_DEPLOYMENT_ID", active)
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

func newBridgeTestClient(t *testing.T, id string) (assistantbridge.ClientOptions, string) {
	t.Helper()
	core := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(core.Close)
	client := assistantbridge.ClientOptions{ID: id, ServerURL: core.URL}
	cleanUpBridgeClient(t, client)
	home := bridgeTestHome(t, core.URL)
	// Bind absent tools so real startup and shutdown never probe a developer's Agent installations.
	missing := filepath.Join(home, "not-installed")
	bindings, err := json.Marshal(map[string]any{"version": 1, "paths": map[agentexec.BindingTarget]string{
		agentexec.CodexCLI: missing, agentexec.CursorCLI: missing, agentexec.WorkBuddyDesktop: missing,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := localfile.Write(filepath.Join(home, "agent-bindings.json"), bindings, 0600); err != nil {
		t.Fatal(err)
	}
	return client, home
}

func assertDeveloperBridgeHealth(t *testing.T, status map[string]any, base, home, scope, origin string) {
	t.Helper()
	pid, _ := status["pid"].(float64)
	instance, _ := status["instance_id"].(string)
	build, _ := status["build_id"].(string)
	deployment := connectorconfig.DeploymentID(home)
	if status["service"] != "lazymind-assistant-bridge" || status["version"] != connectorconfig.DeveloperProtocol ||
		status["scope"] != scope || status["platform"] != runtime.GOOS || status["bridge_url"] != base ||
		status["home"] != home || status["origin"] != origin || status["desktop_owned_home"] != false ||
		status["deployment_id"] != deployment || status["ready"] != true || pid <= 0 || instance == "" || build == "" {
		t.Fatalf("unexpected Assistant Bridge health: %+v", status)
	}
}

func bridgeBrowserRequest(t *testing.T, method, endpoint, origin string, input any, want int, identities ...map[string]any) {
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
	for _, identity := range identities {
		request.Header.Set("X-LazyMind-Bridge-Instance", identity["instance_id"].(string))
		request.Header.Set("X-LazyMind-Bridge-Deployment", identity["deployment_id"].(string))
	}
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
		t.Fatalf("start Assistant Bridge: %v\n%s", err, bridgeTestLaunchLog(client))
	}
	return health
}

func bridgeTestLaunchLog(client assistantbridge.ClientOptions) string {
	home, err := connectorconfig.DeveloperEnvironmentHome(client.ServerURL)
	if err != nil {
		return ""
	}
	log, err := os.Open(filepath.Join(home, "logs", "assistant-bridge.log"))
	if err != nil {
		return ""
	}
	defer log.Close()
	info, err := log.Stat()
	if err != nil {
		return ""
	}
	const limit = 4096
	if _, err := log.Seek(max(0, info.Size()-limit), io.SeekStart); err != nil {
		return ""
	}
	body, _ := io.ReadAll(io.LimitReader(log, limit))
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	return strings.Join(lines[max(0, len(lines)-8):], "\n")
}

func TestDeveloperBridgesIsolateBrowserOrigins(t *testing.T) {
	developerBridgeTestEnvironment(t, connectorconfig.ComposeBridgeProfile)
	const deploymentKey = "LAZYMIND_ASSISTANT_DEPLOYMENT_ID"
	deploymentA := os.Getenv(deploymentKey)
	deploymentB := "compose-" + strings.Repeat("b", 64)
	clientA, homeA := newBridgeTestClient(t, "compose-a")
	t.Setenv(deploymentKey, deploymentB)
	clientB, homeB := newBridgeTestClient(t, "compose-b")
	originA, originB := clientA.ServerURL, clientB.ServerURL

	t.Setenv(deploymentKey, deploymentA)
	addressA := unusedBridgeTestAddress(t)
	healthA := startBridgeWithDamagedCodex(t, addressA, clientA, homeA)
	t.Setenv(deploymentKey, deploymentB)
	addressB := unusedBridgeTestAddress(t)
	healthB := startTestBridge(t, addressB, clientB)
	bridgeA, bridgeB := "http://"+addressA, "http://"+addressB
	assertDeveloperBridgeHealth(t, healthA, bridgeA, homeA, "compose", originA)
	assertDeveloperBridgeHealth(t, healthB, bridgeB, homeB, "compose", originB)
	if homeA == homeB || healthA["pid"] == healthB["pid"] || healthA["instance_id"] == healthB["instance_id"] {
		t.Fatal("distinct browser origins shared an Assistant Bridge home or process")
	}
	t.Setenv(deploymentKey, deploymentA)
	if _, err := assistantbridge.DeveloperHealthForClient(t.Context(), addressB, clientA); err == nil {
		t.Fatal("status accepted the other deployment's listener")
	}

	// Both pages can discover both services, while business requests remain bound
	// to the browser's actual origin throughout login, reads, and logout.
	loginA, loginB := bridgeTestLogin(originA, "account-a"), bridgeTestLogin(originB, "account-b")
	bridgeBrowserRequest(t, http.MethodGet, bridgeB+"/v1/health", originA, nil, http.StatusOK)
	bridgeBrowserRequest(t, http.MethodOptions, bridgeB+"/v1/session", originA, nil, http.StatusForbidden)
	bridgeBrowserRequest(t, http.MethodGet, bridgeA+"/v1/bindings", originB, nil, http.StatusForbidden)
	bridgeBrowserRequest(t, http.MethodPost, bridgeB+"/v1/session", originA, loginA, http.StatusForbidden)
	bridgeBrowserRequest(t, http.MethodPost, bridgeA+"/v1/session", originA, loginB, http.StatusForbidden, healthA)
	bridgeBrowserRequest(t, http.MethodPost, bridgeA+"/v1/session", originA, loginA, http.StatusOK, healthA)
	bridgeBrowserRequest(t, http.MethodPost, bridgeB+"/v1/session", originB, loginB, http.StatusOK, healthB)
	bridgeBrowserRequest(t, http.MethodDelete, bridgeB+"/v1/session", originA, credentials.ClearRequest{ExpectedSession: loginA}, http.StatusForbidden)
	assertBridgeLogin(t, homeA, loginA.AccessToken)
	assertBridgeLogin(t, homeB, loginB.AccessToken)

	if err := assistantbridge.ReleaseClient(t.Context(), clientA); err != nil {
		t.Fatal(err)
	}
	if _, err := assistantbridge.Health(t.Context(), addressA); err == nil {
		t.Fatal("a browser login kept its Assistant Bridge running after the final owner released it")
	}
	t.Setenv(deploymentKey, deploymentB)
	remaining, err := assistantbridge.DeveloperHealthForClient(t.Context(), "", assistantbridge.ClientOptions{ID: clientB.ID})
	if err != nil || remaining["instance_id"] != healthB["instance_id"] {
		t.Fatalf("stopping one deployment changed the other: %+v, %v", remaining, err)
	}
	assertBridgeLogin(t, homeB, loginB.AccessToken)
	if err := assistantbridge.ReleaseClient(t.Context(), clientB); err != nil {
		t.Fatal(err)
	}

	// A project can reclaim another project's old frontend and Assistant Bridge
	// ports. Requests pinned to the old deployment must still be rejected.
	replacement := assistantbridge.ClientOptions{ID: clientB.ID, ServerURL: originA}
	cleanUpBridgeClient(t, replacement)
	current := startTestBridge(t, addressA, replacement)
	assertDeveloperBridgeHealth(t, current, bridgeA, homeB, "compose", originA)
	bridgeBrowserRequest(t, http.MethodPost, bridgeA+"/v1/session", originA, loginA, http.StatusConflict, healthA)
	bridgeBrowserRequest(t, http.MethodPost, bridgeA+"/v1/session", originA, loginB, http.StatusConflict, healthB)
	newLogin := bridgeTestLogin(originA, "replacement-account")
	bridgeBrowserRequest(t, http.MethodPost, bridgeA+"/v1/session", originA, newLogin, http.StatusOK, current)
	assertBridgeLogin(t, homeB, newLogin.AccessToken)
}

func TestAssistantStartLeavesOtherServiceRunning(t *testing.T) {
	developerBridgeTestEnvironment(t, connectorconfig.LocalBridgeProfile)
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("X-LazyMind-Bridge-Control") != "" {
			t.Errorf("unrelated service received a management request %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "version": "v9"})
	}))
	t.Cleanup(other.Close)
	address := strings.TrimPrefix(other.URL, "http://")
	client := assistantbridge.ClientOptions{ID: "local-third-party", ServerURL: other.URL}
	home := bridgeTestHome(t, other.URL)
	if _, err := assistantbridge.StartWithClient(t.Context(), address, client); err == nil || !strings.Contains(err.Error(), "already in use") {
		t.Fatalf("start on an occupied port = %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "bridge")); !os.IsNotExist(err) {
		t.Fatalf("an occupied port should fail before staging: %v", err)
	}
	if err := assistantbridge.ReleaseClient(t.Context(), client); err != nil {
		t.Fatal(err)
	}
	if _, err := assistantbridge.Health(t.Context(), address); err != nil {
		t.Fatalf("unrelated listener became unavailable: %v", err)
	}
}

func TestLocalBridgeRestartsOnNewPortAfterCrash(t *testing.T) {
	developerBridgeTestEnvironment(t, connectorconfig.LocalBridgeProfile)
	workingDir := filepath.Join(t.TempDir(), "working-dir")
	t.Setenv(bridgeWorkingDirFixture, workingDir)
	client, home := newBridgeTestClient(t, "local-restart")
	origin := client.ServerURL
	oldAddress := unusedBridgeTestAddress(t)
	original := startTestBridge(t, oldAddress, client)
	assertDeveloperBridgeHealth(t, original, "http://"+oldAddress, home, "local", origin)
	login := bridgeTestLogin(origin, "restart-account")
	bridgeBrowserRequest(t, http.MethodPost, "http://"+oldAddress+"/v1/session", origin, login, http.StatusOK, original)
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
	assertDeveloperBridgeHealth(t, restarted, "http://"+newAddress, home, "local", origin)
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
		stopped["running"] != false {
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
		return nil, stderr.String() + "\n" + bridgeTestLaunchLog(client), err
	}
	var health map[string]any
	if err := json.Unmarshal(out, &health); err != nil {
		t.Fatalf("decode started Assistant Bridge health: %v", err)
	}
	return health, stderr.String(), nil
}

func TestDeveloperBridgeRequiresExplicitStopBeforeUpgrade(t *testing.T) {
	developerBridgeTestEnvironment(t, connectorconfig.LocalBridgeProfile)
	first, home := newBridgeTestClient(t, "local-first")
	origin := first.ServerURL
	address := unusedBridgeTestAddress(t)
	base := "http://" + address
	original := startTestBridge(t, address, first)
	assertDeveloperBridgeHealth(t, original, base, home, "local", origin)
	alias := assistantbridge.ClientOptions{ID: first.ID, ServerURL: strings.Replace(origin, "127.0.0.1", "localhost", 1)}
	if reused := startTestBridge(t, address, alias); reused["instance_id"] != original["instance_id"] {
		t.Fatalf("same owner did not reuse its verified instance: %+v", reused)
	}
	second := assistantbridge.ClientOptions{ID: "local-second", ServerURL: origin}
	if _, err := assistantbridge.StartWithClient(t.Context(), address, second); err == nil || !strings.Contains(err.Error(), "original environment") {
		t.Fatalf("different owner unexpectedly started the Assistant Bridge: %v", err)
	}
	if err := assistantbridge.ReleaseClient(t.Context(), second); err == nil || !strings.Contains(err.Error(), "original environment") {
		t.Fatalf("different owner unexpectedly stopped the Assistant Bridge: %v", err)
	}
	login := bridgeTestLogin(origin, "upgrade-account")
	bridgeBrowserRequest(t, http.MethodPost, base+"/v1/session", origin, login, http.StatusOK, original)

	// Changing a packaged Connector gives the fixture a distinct build ID while
	// retaining the signed executable bytes used by some platforms.
	updatedBinary := copyBridgeTestBinary(t, "")
	installed := connectortest.WritePackage(t, updatedBinary, "codex", "0.2.0", map[string]string{
		"main.mjs": "export const revision = 2;", "adapter.mjs": "", "presentation.mjs": "",
	})
	if _, diagnostic, err := runTestBridgeStart(t, updatedBinary, address, first); err == nil || !strings.Contains(diagnostic, "original environment") {
		t.Fatalf("upgrade without a stop: %v, %s", err, diagnostic)
	}
	stagedExecutable := original["executable"].(string)
	buildDir := filepath.Dir(stagedExecutable)
	if builds, err := os.ReadDir(filepath.Dir(buildDir)); err != nil || len(builds) != 1 || builds[0].Name() != filepath.Base(buildDir) {
		t.Fatalf("rejected upgrade left extra staged builds: %v, %v", builds, err)
	}
	active, err := assistantbridge.DeveloperHealthForClient(t.Context(), address, first)
	if err != nil || active["instance_id"] != original["instance_id"] {
		t.Fatalf("rejected upgrade changed the active Assistant Bridge: %+v, %v", active, err)
	}
	if err := assistantbridge.ReleaseClient(t.Context(), first); err != nil {
		t.Fatal(err)
	}

	failingBinary := copyBridgeTestBinary(t, failedBridgeFixture)
	connectortest.WritePackage(t, failingBinary, "codex", "0.3.0", map[string]string{
		"main.mjs": "export const revision = 3;", "adapter.mjs": "", "presentation.mjs": "",
	})
	if _, diagnostic, err := runTestBridgeStart(t, failingBinary, address, first); err == nil || !strings.Contains(diagnostic, "start the previous build") {
		t.Fatalf("failed upgrade did not report recovery steps: %v, %s", err, diagnostic)
	}
	if _, err := assistantbridge.Health(t.Context(), address); err == nil {
		t.Fatal("failed upgrade automatically restarted the old Assistant Bridge")
	}
	assertBridgeLogin(t, home, login.AccessToken)
	restored, diagnostic, err := runTestBridgeStart(t, stagedExecutable, address, first)
	if err != nil || restored["build_id"] != original["build_id"] || restored["instance_id"] == original["instance_id"] {
		t.Fatalf("explicit recovery did not restart the previous build: %+v, %v, %s", restored, err, diagnostic)
	}
	if err := assistantbridge.ReleaseClient(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	updated, diagnostic, err := runTestBridgeStart(t, updatedBinary, address, first)
	if err != nil {
		t.Fatalf("upgrade after stop: %v, %s", err, diagnostic)
	}
	assertDeveloperBridgeHealth(t, updated, base, home, "local", origin)
	if updated["build_id"] == original["build_id"] || updated["instance_id"] == original["instance_id"] {
		t.Fatalf("Assistant Bridge upgrade did not start the new instance: %+v", updated)
	}
	assertBridgeLogin(t, home, login.AccessToken)
	current, err := workflowconnector.Resolve(home, "codex")
	if err != nil || current.Release != installed.Release {
		t.Fatalf("explicit upgrade did not select the new Connector: %+v, %v", current, err)
	}
	if _, err := os.Stat(stagedExecutable); err != nil {
		t.Fatalf("previous executable is unavailable for recovery: %v", err)
	}
}

func startBridgeWithDamagedCodex(t *testing.T, address string, client assistantbridge.ClientOptions, home string) map[string]any {
	t.Helper()
	binary := copyBridgeTestBinary(t, "")
	connectortest.WriteMinimalPackage(t, binary, "codex")
	workbuddy := connectortest.WritePackage(t, binary, "workbuddy", "0.2.0", map[string]string{
		"main.mjs": "export const healthy = true;", "adapter.mjs": "", "presentation.mjs": "",
	})
	codexDir := filepath.Join(filepath.Dir(binary), "workflow-connectors", "codex")
	if err := os.WriteFile(filepath.Join(codexDir, "main.mjs"), []byte("modified after packaging"), 0600); err != nil {
		t.Fatal(err)
	}
	health, diagnostic, err := runTestBridgeStart(t, binary, address, client)
	if err != nil {
		t.Fatalf("cold start with damaged Codex Connector: %v\n%s", err, diagnostic)
	}
	if !strings.Contains(diagnostic, "release digest mismatch") || !strings.Contains(diagnostic, codexDir) {
		t.Fatalf("diagnostic for damaged Codex Connector = %q", diagnostic)
	}
	installed, err := workflowconnector.Resolve(home, "workbuddy")
	if err != nil || installed.Release != workbuddy.Release {
		t.Fatalf("healthy WorkBuddy Connector was not installed: %+v, %v", installed, err)
	}
	if _, err := os.Stat(workflowconnector.RecordPath(home, "codex")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("damaged Codex Connector record should be absent: %v", err)
	}
	return health
}
