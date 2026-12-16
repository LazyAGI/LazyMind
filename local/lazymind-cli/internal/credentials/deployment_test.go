package credentials

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"lazymind/agentconnector/internal/connectorconfig"
)

func TestDeploymentPairingScopeAcrossPortChange(t *testing.T) {
	t.Setenv(connectorconfig.EnvironmentKey, "")
	t.Setenv("LAZYMIND_HOME", t.TempDir())
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", connectorconfig.LocalBridgeProfile)
	const initial = "http://localhost:8090"
	const moved = "http://localhost:8991"
	firstID := "local-" + strings.Repeat("a", 64)
	secondID := "local-" + strings.Repeat("b", 64)
	t.Setenv(connectorconfig.DeploymentIDEnv, firstID)
	t.Setenv("LAZYMIND_ASSISTANT_ORIGIN", initial)
	store, err := NewStore("", "")
	if err != nil {
		t.Fatal(err)
	}
	original := Credentials{ServerURL: initial, Username: "first", TenantID: "tenant-1", AccessToken: "x.eyJzdWIiOiJhIn0.x", RefreshToken: "refresh"}
	scope := func(store *Store, value Credentials) string {
		t.Helper()
		if err := store.Save(value); err != nil {
			t.Fatal(err)
		}
		got, err := store.AccountScopeSnapshot()
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	initialScope := scope(store, original)
	t.Setenv("LAZYMIND_ASSISTANT_ORIGIN", moved)
	if _, err := store.AccountScopeSnapshot(); !errors.Is(err, ErrAuthenticationRequired) {
		t.Fatalf("old server port remained valid: %v", err)
	}
	original.ServerURL = moved
	if got := scope(store, original); got != initialScope {
		t.Fatal("port change invalidated same deployment/account pairing")
	}
	for _, change := range []struct {
		name  string
		apply func(*Credentials)
	}{
		{"account", func(c *Credentials) { c.Username = "second" }},
		{"tenant", func(c *Credentials) { c.TenantID = "tenant-2" }},
		{"subject", func(c *Credentials) { c.AccessToken = "x.eyJzdWIiOiJiIn0.x" }},
	} {
		t.Run(change.name, func(t *testing.T) {
			changed := original
			change.apply(&changed)
			if got := scope(store, changed); got == initialScope {
				t.Fatal("pairing survived account switch")
			}
		})
	}
	t.Setenv(connectorconfig.DeploymentIDEnv, secondID)
	other, err := NewStore("", "")
	if err != nil {
		t.Fatal(err)
	}
	if other.Directory() == store.Directory() || scope(other, original) == initialScope {
		t.Fatal("different deployment inherited the pairing at the same port")
	}
}

type deploymentRoundTrip func(*http.Request) (*http.Response, error)

func (f deploymentRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestLocalDeploymentAutoLoginAndRefreshPreserveAccount(t *testing.T) {
	t.Setenv(connectorconfig.EnvironmentKey, "")
	t.Setenv("LAZYMIND_HOME", t.TempDir())
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", connectorconfig.LocalBridgeProfile)
	const origin = "http://localhost:8090"
	t.Setenv("LAZYMIND_ASSISTANT_ORIGIN", origin)
	id := "local-" + strings.Repeat("a", 64)
	t.Setenv(connectorconfig.DeploymentIDEnv, id)
	store, err := NewStore("", "")
	if err != nil {
		t.Fatal(err)
	}
	markerID, replyAccount := id, "admin"
	loginRequests, refreshRequests := 0, 0
	store.httpClient.Transport = deploymentRoundTrip(func(req *http.Request) (*http.Response, error) {
		var body string
		status := http.StatusOK
		switch req.URL.Path {
		case "/_local/assistant-bridge-deployment":
			body = `{"deployment_id":"` + markerID + `"}`
		case localSessionPath:
			loginRequests++
			body = `{"token":"access","refreshToken":"refresh","username":"` + replyAccount + `","tenantId":"tenant"}`
		case authPath + "/refresh":
			refreshRequests++
			status = http.StatusUnauthorized
			body = `{"message":"expired"}`
		default:
			t.Errorf("unexpected request %s", req.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})
	if _, err := store.AccessToken(t.Context()); err != nil || loginRequests != 1 {
		t.Fatalf("Local automatic login: requests=%d, err=%v", loginRequests, err)
	}
	if _, err := store.ForceRefresh(t.Context(), "access"); err != nil || loginRequests != 2 || refreshRequests != 1 {
		t.Fatalf("same account recovery: login=%d refresh=%d err=%v", loginRequests, refreshRequests, err)
	}
	replyAccount = "different"
	if _, err := store.ForceRefresh(t.Context(), "access"); err == nil {
		t.Fatal("Local recovery silently switched accounts")
	}
	body, err := os.ReadFile(store.path())
	var saved Credentials
	if err != nil || json.Unmarshal(body, &saved) != nil || saved.Username != "admin" {
		t.Fatalf("unexpected saved login: %s, %v", body, err)
	}
	markerID = "local-" + strings.Repeat("b", 64)
	if _, err := store.ForceRefresh(t.Context(), "access"); err == nil || refreshRequests != 2 || loginRequests != 3 {
		t.Fatalf("port reuse reached auth: login=%d refresh=%d err=%v", loginRequests, refreshRequests, err)
	}
}
