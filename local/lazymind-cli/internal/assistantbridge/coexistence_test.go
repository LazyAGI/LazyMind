package assistantbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/credentials"
	"lazymind/agentconnector/internal/executorpolicy"
	"lazymind/agentconnector/internal/mcpbridge"
)

func TestListenerAbsentRecognizesClosedLoopbackPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	address := listener.Addr().String()
	if listenerAbsent(address) {
		t.Fatal("an active loopback listener was reported absent")
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if !listenerAbsent(address) {
		t.Fatal("a refused connection to the closed listener was not recognized")
	}
}

func TestSharedBridgeDoesNotInheritDesktopProcessOwnership(t *testing.T) {
	for _, key := range []string{"LAZYMIND_RUNTIME_ROOT", "LAZYMIND_RUNTIME_OWNER_TOKEN", "LAZYMIND_DESKTOP_OWNER_PID", "LAZYMIND_AGENT_RUN_ID", "LAZYMIND_WORKFLOW_RUN_ID"} {
		t.Setenv(key, "desktop-owned")
	}
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", "desktop")
	t.Setenv("PATH", "/preserved/path")
	for _, isolated := range []bool{false, true} {
		env := map[string]string{}
		for _, entry := range bridgeEnvironment("/shared/bridge", isolated) {
			key, value, _ := strings.Cut(entry, "=")
			env[key] = value
		}
		for _, key := range []string{"LAZYMIND_RUNTIME_ROOT", "LAZYMIND_RUNTIME_OWNER_TOKEN", "LAZYMIND_DESKTOP_OWNER_PID", "LAZYMIND_AGENT_RUN_ID", "LAZYMIND_WORKFLOW_RUN_ID"} {
			if _, ok := env[key]; ok {
				t.Fatalf("bridge inherited Desktop ownership: %s", key)
			}
		}
		if env["LAZYMIND_RUNTIME_PROFILE"] != "bridge" || env["LAZYMIND_HOME"] != "/shared/bridge" || env["PATH"] != "/preserved/path" {
			t.Fatal("bridge lost its own identity or executable search path")
		}
	}
}

func scopedTestServer(t *testing.T, home string) *Server {
	t.Helper()
	store, err := credentials.NewStore(home, "")
	if err != nil {
		t.Fatal(err)
	}
	bridge, err := mcpbridge.New(store)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := executorpolicy.New(home)
	if err != nil {
		t.Fatal(err)
	}
	s, err := New("127.0.0.1:0", bridge, store, policy)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func sharedTestServer(t *testing.T) (*Server, *sharedBridge) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("LAZYMIND_HOME", root)
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", "")
	t.Setenv("LAZYMIND_BRIDGE_ISOLATED", "")
	t.Setenv(connectorconfig.EnvironmentKey, "")
	if _, err := connectorconfig.EnvironmentHome(root, "desktop"); err != nil {
		t.Fatal(err)
	}
	s := scopedTestServer(t, root)
	b, err := newSharedBridge(s)
	if err != nil {
		t.Fatal(err)
	}
	s.shared = b
	return s, b
}

func lifecycleRequest(s *Server, b *sharedBridge, action string, client ClientOptions) *httptest.ResponseRecorder {
	body, _ := json.Marshal(client)
	r := httptest.NewRequest(http.MethodPost, "/v1/clients/"+action, bytes.NewReader(body))
	r.Header.Set(managementHeader, b.token)
	w := httptest.NewRecorder()
	s.routes().ServeHTTP(w, r)
	return w
}

func TestSharedBridgeReleasePreservesOtherDeployment(t *testing.T) {
	s, b := sharedTestServer(t)
	var stopped atomic.Bool
	s.stop = func() { stopped.Store(true) }
	for _, id := range []string{"desktop", "compose"} {
		w := lifecycleRequest(s, b, "acquire", ClientOptions{ID: id, Home: b.root})
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
	}
	w := lifecycleRequest(s, b, "release", ClientOptions{ID: "desktop", Home: b.root})
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"running":true`) || stopped.Load() {
		t.Fatalf("stopped borrowed service: %s", w.Body.String())
	}
	if w.Flushed {
		t.Fatal("release with remaining clients flushed a shutdown response")
	}
	if _, ok := b.clients["compose"]; !ok {
		t.Fatal("lost Compose lease")
	}
	w = lifecycleRequest(s, b, "release", ClientOptions{ID: "unregistered", Home: b.root})
	if w.Code != 200 || len(b.clients) != 1 {
		t.Fatal("unknown owner changed leases")
	}
	w = lifecycleRequest(s, b, "release", ClientOptions{ID: "compose", Home: b.root})
	if w.Code != 200 || !b.stopping {
		t.Fatalf("last owner was not released: %s", w.Body.String())
	}
	assertShutdownResponse(t, w, `{"ok":true,"remaining_clients":0,"running":false}`)
}

func TestSharedBridgeReleaseRestoresSameHomeLeasesWhenPersistenceFails(t *testing.T) {
	s, b := sharedTestServer(t)
	for _, id := range []string{"local:fixture:8090", "browser:origin:http://127.0.0.1:8090", "manual:other"} {
		if w := lifecycleRequest(s, b, "acquire", ClientOptions{ID: id, Home: b.root}); w.Code != http.StatusOK {
			t.Fatal(w.Body.String())
		}
	}
	registry := filepath.Join(b.root, "bridge-clients.json")
	if err := os.Remove(registry); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(registry, 0700); err != nil {
		t.Fatal(err)
	}
	released := ClientOptions{ID: "local:fixture:8090", Home: b.root}
	if w := lifecycleRequest(s, b, "release", released); w.Code == http.StatusOK {
		t.Fatal("release reported success with an unwritable registry")
	}
	for _, id := range []string{released.ID, "browser:origin:http://127.0.0.1:8090", "manual:other"} {
		if b.clients[id].ID != id {
			t.Errorf("lost registration %q after a failed release", id)
		}
	}
}

func TestIsolatedBridgeFlushesShutdownResponseBeforeStop(t *testing.T) {
	_, b := sharedTestServer(t)
	home, err := connectorconfig.EnvironmentHome(b.root, "desktop")
	if err != nil {
		t.Fatal(err)
	}
	child := scopedTestServer(t, home)
	child.isolated = true
	w := httptest.NewRecorder()
	flushedAtStop := make(chan bool, 1)
	child.stop = func() { flushedAtStop <- w.Flushed }
	r := httptest.NewRequest(http.MethodPost, "/v1/shutdown", nil)
	r.Header.Set(managementHeader, b.token)
	child.routes().ServeHTTP(w, r)

	select {
	case flushed := <-flushedAtStop:
		if !flushed {
			t.Fatal("bridge stopped before flushing the HTTP response")
		}
	case <-time.After(time.Second):
		t.Fatal("isolated bridge did not stop")
	}
	assertShutdownResponse(t, w, `{"ok":true}`)
}

func TestUpgradeChildRejectsSessionsUntilItsBrokerCommits(t *testing.T) {
	parent, b := sharedTestServer(t)
	parent.upgradeLaunch = "parent-launch"
	b.upgradePending.Store(true)
	broker := httptest.NewServer(parent.routes())
	defer broker.Close()
	const origin = "http://127.0.0.1:8090"
	identity, err := connectorconfig.OriginIdentity(origin)
	if err != nil {
		t.Fatal(err)
	}
	home, err := connectorconfig.EnvironmentHome(b.root, identity)
	if err != nil {
		t.Fatal(err)
	}
	child := scopedTestServer(t, home)
	child.isolated = true
	child.upgradeLaunch = "child-launch"
	child.upgradeParent = &bridgeUpgradeParent{
		pid: os.Getpid(), address: strings.TrimPrefix(broker.URL, "http://"), root: b.root, launchID: parent.upgradeLaunch,
	}
	handler := child.routes()
	session := func() *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/v1/session", strings.NewReader(
			`{"server_url":"http://127.0.0.1:8090","access_token":"access","refresh_token":"refresh"}`))
		request.Header.Set("Origin", origin)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	health := httptest.NewRecorder()
	handler.ServeHTTP(health, httptest.NewRequest(http.MethodGet, "/v1/health", nil))
	if health.Code != http.StatusOK || !strings.Contains(health.Body.String(), `"upgrade_pending":true`) {
		t.Fatalf("child was advertised as ready before commit: %s", health.Body.String())
	}
	native := httptest.NewRecorder()
	handler.ServeHTTP(native, httptest.NewRequest(http.MethodGet, "/v1/codex/recovery", nil))
	if browser := session(); native.Code != http.StatusServiceUnavailable || browser.Code != http.StatusServiceUnavailable {
		t.Fatalf("pending child accepted requests: native=%d browser=%d", native.Code, browser.Code)
	}
	if _, err := os.Stat(filepath.Join(home, "credentials.json")); !os.IsNotExist(err) {
		t.Fatalf("pending child changed browser credentials: %v", err)
	}
	b.upgradePending.Store(false)
	if browser := session(); browser.Code != http.StatusOK {
		t.Fatalf("committed child rejected the session: %s", browser.Body.String())
	}
}

func TestUpgradeChildShutdownCannotStopAReplacementListener(t *testing.T) {
	_, b := sharedTestServer(t)
	home, err := connectorconfig.EnvironmentHome(b.root, "desktop")
	if err != nil {
		t.Fatal(err)
	}
	replacement := scopedTestServer(t, home)
	replacement.isolated = true
	replacement.upgradeLaunch = "new-launch"
	var stopped atomic.Bool
	replacement.stop = func() { stopped.Store(true) }
	var attempts atomic.Int32
	handler := replacement.routes()
	listener := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			// The original child answered health. The replacement receives shutdown.
			writeJSON(w, http.StatusOK, map[string]any{
				"service": bridgeProduct, "version": localBridgeChildProtocol, "scope": "local", "platform": runtime.GOOS,
				"home": home, "isolated": true, "pid": os.Getpid(), "upgrade_launch": "old-launch",
			})
			return
		}
		attempts.Add(1)
		want := "/v1/shutdown/" + strconv.Itoa(os.Getpid()) + "/old-launch"
		if r.URL.Path != want {
			t.Errorf("shutdown did not target the launched child: %s", r.URL.Path)
		}
		handler.ServeHTTP(w, r)
	}))
	defer listener.Close()
	b.children[home] = bridgeChild{url: listener.URL, pid: os.Getpid(), launchID: "old-launch"}
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	if err := b.stopChildren(ctx); err == nil {
		t.Fatal("reported the original child stopped while its PID remains live")
	}
	if attempts.Load() != 1 || stopped.Load() {
		t.Fatalf("replacement listener was not preserved: shutdown calls=%d stopped=%t", attempts.Load(), stopped.Load())
	}
}

func assertShutdownResponse(t *testing.T, w *httptest.ResponseRecorder, body string) {
	t.Helper()
	if result := w.Result(); result.StatusCode != http.StatusOK || !w.Flushed ||
		result.ContentLength != int64(w.Body.Len()) || w.Body.String() != body+"\n" {
		t.Fatalf("invalid shutdown response: status=%d flushed=%v content-length=%d body=%q", result.StatusCode, w.Flushed, result.ContentLength, w.Body.String())
	}
}

func TestLifecycleRequiresControlTokenAndRejectsBrowserShutdown(t *testing.T) {
	s, b := sharedTestServer(t)
	for _, path := range []string{"/v1/clients/release", "/v1/shutdown"} {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
		r.Header.Set("Origin", "http://localhost:8090")
		r.Header.Set(managementHeader, b.token)
		w := httptest.NewRecorder()
		s.routes().ServeHTTP(w, r)
		if w.Code != 403 && w.Code != 409 {
			t.Fatalf("browser shutdown status=%d", w.Code)
		}
	}
}

func TestBrowserSessionsRouteToIndependentStores(t *testing.T) {
	s, b := sharedTestServer(t)
	if err := s.store.Save(credentials.Credentials{ServerURL: "http://127.0.0.1:8091", AccessToken: "desktop-token", RefreshToken: "desktop-refresh", LocalRuntimeID: "desktop"}); err != nil {
		t.Fatal(err)
	}
	identity, _ := connectorconfig.OriginIdentity("http://localhost:8090")
	home, err := connectorconfig.EnvironmentHome(b.root, identity)
	if err != nil {
		t.Fatal(err)
	}
	child := scopedTestServer(t, home)
	child.isolated = true
	childHTTP := httptest.NewServer(child.routes())
	defer childHTTP.Close()
	if err := connectorconfig.WriteBridgeEndpoint(home, connectorconfig.BridgeEndpoint{URL: childHTTP.URL, Broker: "http://" + s.address}); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodPost, http.MethodDelete} {
		requestBody := `{"server_url":"http://localhost:8090","access_token":"compose-token","refresh_token":"compose-refresh"}`
		if method == http.MethodDelete {
			requestBody = `{"expected_session":` + requestBody + `}`
		}
		r := httptest.NewRequest(method, "/v1/session", strings.NewReader(requestBody))
		r.Header.Set("Origin", "http://localhost:8090")
		w := httptest.NewRecorder()
		s.routes().ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", method, w.Code, w.Body.String())
		}
		origins := w.Header().Values("Access-Control-Allow-Origin")
		if len(origins) != 1 || origins[0] != "http://localhost:8090" {
			t.Fatalf("%s: browser needs exactly one allowed origin, got %q", method, origins)
		}
		body, _ := os.ReadFile(filepath.Join(b.root, "credentials.json"))
		if !bytes.Contains(body, []byte("desktop-token")) {
			t.Fatal("Compose overwrote or cleared Desktop login")
		}
		if method == http.MethodPost {
			body, _ := os.ReadFile(filepath.Join(home, "credentials.json"))
			if !bytes.Contains(body, []byte("compose-token")) {
				t.Fatal("Compose session missing")
			}
		}
	}
	// Direct requests cannot bypass the environment router to overwrite a sibling.
	r := httptest.NewRequest(http.MethodPost, "/v1/session", strings.NewReader(`{"server_url":"http://localhost:8091","access_token":"wrong","refresh_token":"wrong"}`))
	r.Header.Set("Origin", "http://localhost:8091")
	w := httptest.NewRecorder()
	child.routes().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("cross-environment request=%d", w.Code)
	}
}

func TestComposeOriginDoesNotUseSavedDesktopAddress(t *testing.T) {
	s, b := sharedTestServer(t)
	origin := "http://localhost:8090"
	if err := s.store.Save(credentials.Credentials{ServerURL: origin, AccessToken: "test-access", RefreshToken: "test-refresh", LocalRuntimeID: "old-desktop"}); err != nil {
		t.Fatal(err)
	}
	identity, err := connectorconfig.OriginIdentity(origin)
	if err != nil {
		t.Fatal(err)
	}
	compose, err := connectorconfig.EnvironmentHome(b.root, identity)
	if err != nil {
		t.Fatal(err)
	}
	b.clients["compose"] = ClientOptions{ID: "compose", Home: compose, ServerURL: origin}
	home, err := b.browserHome(identity)
	if err != nil || home != compose {
		t.Fatalf("registered Compose origin routed to %q, want %q: %v", home, compose, err)
	}
	delete(b.clients, "compose")
	home, err = b.browserHome(identity)
	if err != nil || home != compose {
		t.Fatalf("historical Desktop address claimed an unregistered browser: home=%q err=%v", home, err)
	}
}

func TestIsolatedDesktopAcceptsOnlyItsRegisteredOrigin(t *testing.T) {
	root := t.TempDir()
	const desktopOrigin = "http://localhost:8091"
	const composeOrigin = "http://localhost:8090"
	composeIdentity, err := connectorconfig.OriginIdentity(composeOrigin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := connectorconfig.EnvironmentHome(root, composeIdentity); err != nil {
		t.Fatal(err)
	}
	desktop, err := connectorconfig.EnvironmentHome(root, "desktop")
	if err != nil {
		t.Fatal(err)
	}
	b := &sharedBridge{root: root, clients: map[string]ClientOptions{
		"desktop": {ID: "desktop", Home: desktop, OwnerPID: os.Getpid(), ServerURL: desktopOrigin},
		"compose": {ID: "compose", Home: root, ServerURL: composeOrigin},
	}}
	if err := b.saveClients(); err != nil {
		t.Fatal(err)
	}
	s := scopedTestServer(t, desktop)
	s.isolated = true
	for origin, want := range map[string]int{
		desktopOrigin: http.StatusOK,
		composeOrigin: http.StatusForbidden,
	} {
		request := httptest.NewRequest(http.MethodGet, "/v1/executors", nil)
		request.Header.Set("Origin", origin)
		response := httptest.NewRecorder()
		s.routes().ServeHTTP(response, request)
		if response.Code != want {
			t.Fatalf("origin %s: got HTTP %d, want %d", origin, response.Code, want)
		}
	}
	const bridge = "http://127.0.0.1:19100"
	request := httptest.NewRequest(http.MethodPost, bridge+"/v1/workflow-runs/run-1/host-logs", nil)
	request.Header.Set("Origin", bridge)
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	response := httptest.NewRecorder()
	s.routes().ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "INVALID_LOG_GRANT") {
		t.Fatalf("embedded Workflow log request did not reach grant verification: HTTP %d", response.Code)
	}
}

func TestBridgeIdentityRequiresProductProtocolPlatformAndEnvironment(t *testing.T) {
	good := map[string]any{"service": bridgeProduct, "version": bridgeProtocol, "platform": runtime.GOOS, "home": "/expected", "isolated": false, "scope": "local"}
	if !compatibleBridge(good, "/expected", false) {
		t.Fatal("compatible service rejected")
	}
	for key, value := range map[string]any{"service": "other", "version": "v8", "platform": "different", "home": "/other", "isolated": true} {
		copy := map[string]any{}
		for k, v := range good {
			copy[k] = v
		}
		copy[key] = value
		if compatibleBridge(copy, "/expected", false) {
			t.Fatalf("accepted wrong %s", key)
		}
	}
}

func TestReleaseDoesNotStopUnmanagedLegacyBridge(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LAZYMIND_HOME", root)
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", "")
	t.Setenv(connectorconfig.EnvironmentKey, "")
	var stopped atomic.Bool
	legacy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			stopped.Store(true)
		}
		writeJSON(w, 200, map[string]any{"version": "v9", "platform": runtime.GOOS, "executable": "/legacy/lazymind"})
	}))
	defer legacy.Close()
	if err := connectorconfig.WriteBridgeEndpoint(root, connectorconfig.BridgeEndpoint{URL: legacy.URL, Broker: legacy.URL}); err != nil {
		t.Fatal(err)
	}
	if err := ReleaseClient(context.Background(), ClientOptions{}); err == nil {
		t.Fatal("legacy ownership was not reported")
	}
	if stopped.Load() {
		t.Fatal("stopped legacy service")
	}
}

func TestReleaseDrainsPreviousScopedBridgeWithoutStoppingOtherClient(t *testing.T) {
	s, b := sharedTestServer(t)
	t.Setenv("LAZYMIND_HOME", b.root)
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", "")
	t.Setenv(connectorconfig.EnvironmentKey, "")
	for _, id := range []string{"desktop", "compose"} {
		w := lifecycleRequest(s, b, "acquire", ClientOptions{ID: id, Home: b.root})
		if w.Code != http.StatusOK {
			t.Fatal(w.Body.String())
		}
	}
	routes := s.routes()
	broker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/health" {
			writeJSON(w, http.StatusOK, map[string]any{
				"version": "v9", "service": bridgeProduct, "platform": runtime.GOOS,
				"home": b.root, "isolated": false,
			})
			return
		}
		routes.ServeHTTP(w, r)
	}))
	defer broker.Close()
	if err := connectorconfig.WriteBridgeEndpoint(b.root, connectorconfig.BridgeEndpoint{URL: broker.URL, Broker: broker.URL}); err != nil {
		t.Fatal(err)
	}
	if err := ReleaseClient(t.Context(), ClientOptions{ID: "compose"}); err != nil {
		t.Fatal(err)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.clients["desktop"]; !ok || len(b.clients) != 1 || b.stopping {
		t.Fatalf("releasing Compose must keep the Desktop client active: %+v", b.clients)
	}
}
