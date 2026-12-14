package assistantbridge

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"lazymind/agentconnector/internal/connectorconfig"
)

func TestListenerAbsentRecognizesClosedLoopbackPort(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if listenerAbsent(address) {
		t.Fatal("active listener reported absent")
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if !listenerAbsent(address) {
		t.Fatal("closed listener reported active")
	}
}

func TestAssistantBridgeUsesRequestedPortOrScansDefaultRange(t *testing.T) {
	t.Setenv("LAZYMIND_ASSISTANT_BRIDGE_URL", "")
	for _, test := range []struct {
		name, input, previous, wantFirst string
		wantCount                        int
	}{
		{name: "default range", wantFirst: DefaultAddress, wantCount: 10},
		{name: "reuse registration", previous: "127.0.0.1:19997", wantFirst: "127.0.0.1:19997", wantCount: 11},
		{name: "explicit default", input: DefaultAddress, wantFirst: DefaultAddress, wantCount: 1},
		{name: "arbitrary explicit port", input: "localhost:19997", wantFirst: "127.0.0.1:19997", wantCount: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			address, err := bridgeAddress(test.input)
			if err != nil {
				t.Fatal(err)
			}
			if all := bridgeAddresses(address, test.previous); len(all) != test.wantCount || all[0] != test.wantFirst {
				t.Fatalf("addresses = %v", all)
			}
		})
	}
}

func TestAssistantBridgeShutdownChecksTokenOriginAndInstance(t *testing.T) {
	for _, test := range []struct {
		name, origin, token, instance string
		want                          int
	}{
		{name: "missing token", instance: "current", want: http.StatusForbidden},
		{name: "browser", origin: "http://localhost:8090", token: "token", instance: "current", want: http.StatusForbidden},
		{name: "missing instance", token: "token", want: http.StatusConflict},
		{name: "replacement listener", token: "token", instance: "previous", want: http.StatusConflict},
		{name: "authenticated instance", token: "token", instance: "current", want: http.StatusOK},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := newTestServer(t, t.TempDir())
			s.token, s.instanceID = "token", "current"
			if err := s.SetDeveloperOrigin("http://127.0.0.1:8090"); err != nil {
				t.Fatal(err)
			}
			path := "/v1/shutdown"
			if test.instance != "" {
				path += "/" + test.instance
			}
			request := httptest.NewRequest(http.MethodPost, path, nil)
			request.Header.Set(managementHeader, test.token)
			if test.origin != "" {
				request.Header.Set("Origin", test.origin)
			}
			response := httptest.NewRecorder()
			flushedAtStop := make(chan bool, 1)
			s.stop = func() { flushedAtStop <- response.Flushed }
			s.routes().ServeHTTP(response, request)
			if response.Code != test.want {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
			if test.want != http.StatusOK {
				if response.Flushed {
					t.Fatal("rejected shutdown flushed an acknowledgment")
				}
				return
			}
			select {
			case flushed := <-flushedAtStop:
				if !flushed {
					t.Fatal("service stopped before the reply was flushed")
				}
			case <-time.After(time.Second):
				t.Fatal("authenticated shutdown did not stop the service")
			}
			result := response.Result()
			defer result.Body.Close()
			if result.ContentLength != int64(response.Body.Len()) || response.Body.String() != "{\"ok\":true}\n" {
				t.Fatalf("incomplete shutdown reply: %q", response.Body.String())
			}
		})
	}
}

func TestAssistantBridgePreservesUnverifiedLiveListener(t *testing.T) {
	for _, test := range []struct {
		field string
		value any
	}{
		{field: "service", value: "other"},
		{field: "scope", value: "compose"},
		{field: "pid", value: -1},
		{field: "version", value: "v12"},
		{field: "home", value: "/different"},
		{field: "origin", value: "http://127.0.0.1:8091"},
		{field: "platform", value: "different"},
		{field: "build_id", value: "new-build"},
		{field: "instance_id", value: "replacement"},
		{field: "desktop_owned_home", value: true},
		{field: "ready", value: false},
	} {
		t.Run(test.field, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("LAZYMIND_HOME", root)
			t.Setenv("LAZYMIND_RUNTIME_PROFILE", "")
			options := ClientOptions{ID: "checkout", ServerURL: "http://localhost:8090"}
			client, err := currentClient(options)
			if err != nil {
				t.Fatal(err)
			}
			var mutations atomic.Int32
			status := directTestHealth(client)
			status[test.field] = test.value
			listener := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet && r.URL.Path == "/v1/health" {
					writeJSON(w, http.StatusOK, status)
					return
				}
				mutations.Add(1)
			}))
			defer listener.Close()
			recordDirectTestEndpoint(t, client, listener.URL, []string{client.ID})
			if _, err := StartWithClient(t.Context(), "", options); err == nil {
				t.Fatal("start accepted a different live listener")
			}
			if err := ReleaseClient(t.Context(), options); err == nil {
				t.Fatal("release accepted a different live listener")
			}
			if mutations.Load() != 0 {
				t.Fatalf("live listener received %d control requests", mutations.Load())
			}
		})
	}
}

func TestAssistantBridgeReleaseKeepsOtherOwners(t *testing.T) {
	t.Setenv("LAZYMIND_HOME", t.TempDir())
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", "")
	options := ClientOptions{ID: "checkout-a", ServerURL: "http://localhost:8090"}
	client, err := currentClient(options)
	if err != nil {
		t.Fatal(err)
	}
	var mutations atomic.Int32
	listener := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/health" {
			writeJSON(w, http.StatusOK, directTestHealth(client))
			return
		}
		mutations.Add(1)
	}))
	defer listener.Close()
	recordDirectTestEndpoint(t, client, listener.URL, []string{options.ID, "checkout-b"})
	for range 2 {
		if err := ReleaseClient(t.Context(), options); err != nil {
			t.Fatal(err)
		}
	}
	endpoint, err := connectorconfig.ReadBridgeEndpoint(client.Home)
	if err != nil || !slices.Equal(endpoint.Owners, []string{"checkout-b"}) || mutations.Load() != 0 {
		t.Fatalf("remaining owners=%v mutations=%d err=%v", endpoint.Owners, mutations.Load(), err)
	}
}

func directTestHealth(client ClientOptions) map[string]any {
	return map[string]any{
		"service": bridgeProduct, "version": bridgeProtocol, "platform": runtime.GOOS, "home": client.Home,
		"scope": "local", "desktop_owned_home": false, "origin": client.ServerURL, "pid": os.Getpid(),
		"build_id": strings.Repeat("a", 64), "instance_id": "original", "ready": true,
	}
}

func recordDirectTestEndpoint(t *testing.T, client ClientOptions, endpointURL string, owners []string) {
	t.Helper()
	err := connectorconfig.WriteBridgeEndpoint(client.Home, connectorconfig.BridgeEndpoint{
		URL: endpointURL, PID: os.Getpid(), Scope: "local", Origin: client.ServerURL, Owners: owners,
		BuildID: strings.Repeat("a", 64), InstanceID: "original",
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAssistantBridgeBindFailureDoesNotProvisionOrRunHosts(t *testing.T) {
	s := newTestServer(t, t.TempDir())
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	s.address = listener.Addr().String()
	if err := s.Serve(t.Context(), func(context.Context, bool) {
		t.Error("failed bind provisioned the Workflow Connector")
	}, func(context.Context) {
		t.Error("failed bind ran the agent hosts")
	}); err == nil {
		t.Fatal("binding an occupied port succeeded")
	}
	if _, err := connectorconfig.ReadBridgeEndpoint(s.store.Directory()); !os.IsNotExist(err) {
		t.Fatalf("failed bind published an endpoint: %v", err)
	}
}

func TestAssistantBridgeBrowserOrigins(t *testing.T) {
	const core = "http://127.0.0.1:8090"
	s := newTestServer(t, t.TempDir())
	for _, test := range []struct {
		name, configured, browser, path string
		want                            int
	}{
		{name: "manual browser", browser: core, path: "/v1/bindings", want: http.StatusForbidden},
		{name: "manual browser probe", browser: core, path: "/v1/health", want: http.StatusForbidden},
		{name: "manual local caller", path: "/v1/bindings", want: http.StatusOK},
		{name: "separate deployment", configured: core, browser: "http://127.0.0.1:8091", path: "/v1/bindings", want: http.StatusForbidden},
		{name: "localhost alias", configured: core, browser: "http://localhost:8090", path: "/v1/bindings", want: http.StatusOK},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := s.SetDeveloperOrigin(test.configured); err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodGet, test.path, nil)
			if test.browser != "" {
				request.Header.Set("Origin", test.browser)
			}
			response := httptest.NewRecorder()
			s.routes().ServeHTTP(response, request)
			if response.Code != test.want {
				t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
			}
		})
	}
}

func TestAssistantBridgeSelfWorkflowLogStillChecksGrant(t *testing.T) {
	s := newTestServer(t, t.TempDir())
	const bridge = "http://127.0.0.1:19100"
	request := httptest.NewRequest(http.MethodPost, bridge+"/v1/workflow-runs/run-1/host-logs", nil)
	request.Header.Set("Origin", bridge)
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	response := httptest.NewRecorder()
	s.routes().ServeHTTP(response, request)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "INVALID_LOG_GRANT") {
		t.Fatalf("Workflow log request did not reach grant verification: HTTP %d, body=%s", response.Code, response.Body.String())
	}
}
