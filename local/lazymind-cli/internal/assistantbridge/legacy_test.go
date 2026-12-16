package assistantbridge

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"lazymind/agentconnector/internal/connectorconfig"
)

func TestLegacyBrokerIsOnlyObserved(t *testing.T) {
	setDirectTestHome(t)
	options := ClientOptions{ID: "checkout", ServerURL: "http://localhost:8090"}
	client, err := currentClient(options)
	if err != nil {
		t.Fatal(err)
	}
	old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/health" {
			t.Errorf("unexpected legacy lifecycle request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"service": bridgeProduct, "version": "v12", "platform": runtime.GOOS,
			"scope": "local", "home": client.Home, "isolated": false,
		})
	}))
	defer old.Close()
	record := connectorconfig.BridgeEndpoint{URL: old.URL, Broker: old.URL}
	if err := connectorconfig.WriteBridgeEndpoint(client.Home, record); err != nil {
		t.Fatal(err)
	}
	registry := filepath.Join(client.Home, "bridge-clients.json")
	if err := os.WriteFile(registry, []byte("unused legacy registry"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := StartWithClient(t.Context(), "", options); !errors.Is(err, errStopFromOriginalEnvironment) {
		t.Fatalf("start with active legacy broker: %v", err)
	}
	if err := ReleaseClient(t.Context(), options); !errors.Is(err, errStopFromOriginalEnvironment) {
		t.Fatalf("stop with active legacy broker: %v", err)
	}
	old.Close()
	if err := checkLegacyBridges(t.Context(), client.Home, record); err != nil {
		t.Fatalf("stale legacy record blocked startup: %v", err)
	}
	if current, err := connectorconfig.ReadBridgeEndpoint(client.Home); err != nil || current != record {
		t.Fatalf("legacy endpoint was changed: %+v, %v", current, err)
	}
	if body, err := os.ReadFile(registry); err != nil || !strings.Contains(string(body), "unused legacy registry") {
		t.Fatalf("legacy registry was changed: %q, %v", body, err)
	}
}
