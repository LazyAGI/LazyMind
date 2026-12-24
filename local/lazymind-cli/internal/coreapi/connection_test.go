package coreapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/credentials"
)

func TestWebURLFollowsLocalFrontendWithoutChangingAPI(t *testing.T) {
	t.Setenv("LAZYMIND_WEB_URL", "")
	t.Setenv(connectorconfig.EnvironmentKey, "")
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", "")
	for _, tc := range []struct {
		port, override, want string
	}{
		{"17432", "", "http://localhost:17432"},
		{"17432", "https://example.org/ui", "https://example.org/ui"},
		{"", "", ""},
		{"65536", "", ""},
		{"0", "", ""},
		{"1234/other", "", ""},
	} {
		t.Run(tc.port+tc.override, func(t *testing.T) {
			t.Setenv("LAZYMIND_WEB_URL", tc.override)
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.override != "" {
					t.Error("explicit web URL must skip discovery")
				}
				w.Header().Set("X-LazyMind-Frontend-Port", tc.port)
			}))
			defer proxy.Close()
			store, err := credentials.NewStore(t.TempDir(), proxy.URL)
			if err != nil {
				t.Fatal(err)
			}
			api, _ := New(store)
			want := tc.want
			if want == "" {
				want = proxy.URL
			}
			if got, err := api.WebURL(context.Background()); err != nil || got != want {
				t.Errorf("web=%q, want %q, err=%v", got, want, err)
			}
			if got, err := api.ServerURL(context.Background()); err != nil || got != proxy.URL {
				t.Errorf("API origin changed: %q, err=%v", got, err)
			}
		})
	}
}

func TestManagedEndpointsFollowCredentialsWithoutReinstall(t *testing.T) {
	home := t.TempDir()
	store, _ := credentials.NewStore(home, "")
	path, err := connectorconfig.Save(connectorconfig.Config{Home: home, Provider: "codex", HostID: "host"})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(connectorconfig.EnvironmentKey, path)
	t.Setenv("LAZYMIND_MCP_URL", "http://obsolete.example/mcp")
	t.Setenv("LAZYMIND_WEB_URL", "file:///invalid")
	api, _ := New(store)
	for _, base := range []string{"http://127.0.0.1:8090", "http://127.0.0.1:8190/prefix"} {
		if err := store.Save(credentials.Credentials{ServerURL: base, AccessToken: "a", RefreshToken: "r"}); err != nil {
			t.Fatal(err)
		}
		if got, err := api.WebURL(context.Background()); err != nil || got != base {
			t.Fatalf("web=%q %v", got, err)
		}
		if got, err := api.MCPURL(context.Background()); err != nil || got != base+"/api/core/mcp/capabilities/v1" {
			t.Fatalf("mcp=%q %v", got, err)
		}
	}
}
