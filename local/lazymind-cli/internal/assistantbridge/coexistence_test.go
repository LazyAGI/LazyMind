package assistantbridge

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/localfile"
)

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
			options, _ := stubDirectListener(t, []string{"checkout"}, func(_ string, health map[string]any) error {
				health[test.field] = test.value
				return nil
			})
			if _, err := StartWithClient(t.Context(), "", options); err == nil {
				t.Fatal("start accepted a different live listener")
			}
			if err := ReleaseClient(t.Context(), options); err == nil {
				t.Fatal("release accepted a different live listener")
			}
		})
	}
}

func TestAssistantBridgeReleaseKeepsOtherOwners(t *testing.T) {
	options, home := stubDirectListener(t, []string{"checkout-a", "checkout-b"}, nil)
	remaining := 1
	assertDirectRelease(t, options, ClientRelease{OK: true, Released: true, Running: true, RemainingClients: &remaining})
	assertDirectRelease(t, options, ClientRelease{OK: true, Running: true})
	assertDirectOwners(t, home, []string{"checkout-b"})
}

func TestAssistantBridgeReleaseStatusWithoutEndpoint(t *testing.T) {
	setDirectTestHome(t)
	assertDirectRelease(t, ClientOptions{ID: "checkout"}, ClientRelease{OK: true})
}

func TestAssistantBridgeReleaseStatusWhenPersistenceFails(t *testing.T) {
	owners := []string{"checkout-a", "checkout-b"}
	options, home := stubDirectListener(t, owners, func(home string, _ map[string]any) error {
		path := filepath.Join(home, "bridge-endpoint.json")
		if err := os.Rename(path, path+".backup"); err != nil {
			return err
		}
		return os.Mkdir(path, 0700)
	})
	status, err := ReleaseClientStatus(t.Context(), options)
	if err == nil || status != (ClientRelease{}) || !strings.Contains(err.Error(), "publish Assistant Bridge endpoint") {
		t.Fatalf("failed release = %+v, err = %v", status, err)
	}
	path := filepath.Join(home, "bridge-endpoint.json")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".backup", path); err != nil {
		t.Fatal(err)
	}
	assertDirectOwners(t, home, owners)
}

func TestAssistantBridgeSharesLocalProcessLock(t *testing.T) {
	home := t.TempDir()
	s := newTestServer(t, home)
	unlock, err := localfile.LockContext(t.Context(), filepath.Join(home, "bridge-serve.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	assertBlockedStartup(t, s, "exclusive Assistant Bridge ownership")
}

func TestAssistantBridgeBindFailureDoesNotProvisionOrRunHosts(t *testing.T) {
	s := newTestServer(t, t.TempDir())
	listener := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(listener.Close)
	s.address = listener.Listener.Addr().String()
	if listenerAbsent(s.address) {
		t.Fatal("active listener reported absent")
	}
	assertBlockedStartup(t, s, "could not bind")
	listener.Close()
	if !listenerAbsent(s.address) {
		t.Fatal("closed listener reported active")
	}
}

func assertBlockedStartup(t *testing.T, s *Server, want string) {
	t.Helper()
	err := s.Serve(t.Context(), func(context.Context, bool) {
		t.Error("blocked startup provisioned the Workflow Connector")
	}, func(context.Context) {
		t.Error("blocked startup ran the agent hosts")
	})
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("startup error = %v, want %q", err, want)
	}
	if _, err := connectorconfig.ReadBridgeEndpoint(s.store.Directory()); !os.IsNotExist(err) {
		t.Fatalf("blocked startup published an endpoint: %v", err)
	}
}

func setDirectTestHome(t *testing.T) {
	t.Helper()
	t.Setenv("LAZYMIND_HOME", t.TempDir())
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", "")
	t.Setenv("LAZYMIND_ASSISTANT_BRIDGE_URL", "")
	t.Setenv("LAZYMIND_ASSISTANT_ORIGIN", "")
	t.Setenv(connectorconfig.EnvironmentKey, "")
}

func stubDirectListener(t *testing.T, owners []string, beforeHealth func(string, map[string]any) error) (ClientOptions, string) {
	t.Helper()
	setDirectTestHome(t)
	options := ClientOptions{ID: owners[0], ServerURL: "http://localhost:8090"}
	client, err := currentClient(options)
	if err != nil {
		t.Fatal(err)
	}
	endpoint := connectorconfig.BridgeEndpoint{
		PID: os.Getpid(), Scope: "local", Origin: client.ServerURL, Owners: owners,
		BuildID: strings.Repeat("a", 64), InstanceID: "original",
	}
	listener := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/health" {
			t.Errorf("unexpected Assistant Bridge request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		health := map[string]any{
			"service": bridgeProduct, "version": bridgeProtocol, "platform": runtime.GOOS, "home": client.Home,
			"scope": endpoint.Scope, "desktop_owned_home": false, "origin": endpoint.Origin, "pid": endpoint.PID,
			"build_id": endpoint.BuildID, "instance_id": endpoint.InstanceID, "ready": true,
		}
		if beforeHealth != nil {
			if err := beforeHealth(client.Home, health); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
		}
		writeJSON(w, http.StatusOK, health)
	}))
	t.Cleanup(listener.Close)
	endpoint.URL = listener.URL
	if err := connectorconfig.WriteBridgeEndpoint(client.Home, endpoint); err != nil {
		t.Fatal(err)
	}
	return options, client.Home
}

func assertDirectRelease(t *testing.T, options ClientOptions, want ClientRelease) {
	t.Helper()
	status, err := ReleaseClientStatus(t.Context(), options)
	if err != nil || !reflect.DeepEqual(status, want) {
		t.Fatalf("release = %+v, want %+v, err = %v", status, want, err)
	}
}

func assertDirectOwners(t *testing.T, home string, want []string) {
	t.Helper()
	endpoint, err := connectorconfig.ReadBridgeEndpoint(home)
	if err != nil || !slices.Equal(endpoint.Owners, want) {
		t.Fatalf("registered owners = %v, want %v, err = %v", endpoint.Owners, want, err)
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
