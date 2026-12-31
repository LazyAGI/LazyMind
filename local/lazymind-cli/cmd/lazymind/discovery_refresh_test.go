package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lazymind/agentconnector/internal/agentexec"
	"lazymind/agentconnector/internal/agentintegration"
	"lazymind/agentconnector/internal/credentials"
)

type discoveryOfflineTransport struct{ t *testing.T }

func (transport discoveryOfflineTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if transport.t != nil {
		transport.t.Errorf("unexpected request %s %s", request.Method, request.URL.Path)
	}
	return nil, errors.New("fixture Core unavailable")
}

func TestInternalCursorUsesBindingWithoutPackageDiscovery(t *testing.T) {
	transport := http.DefaultTransport
	http.DefaultTransport = discoveryOfflineTransport{}
	t.Cleanup(func() { http.DefaultTransport = transport })
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	t.Setenv("LAZYMIND_HOME", filepath.Join(root, "lazymind"))
	t.Setenv("LAZYMIND_CONNECTOR_CONFIG", "")
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", "")
	t.Setenv("LAZYMIND_MCP_URL", "")
	if err := os.MkdirAll(filepath.Join(root, ".cursor"), 0700); err != nil {
		t.Fatal(err)
	}
	desktop := filepath.Join(root, "Cursor.exe")
	if err := os.WriteFile(desktop, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := agentexec.SetExecutableBinding(agentexec.CursorDesktop, desktop); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"status", "connect"} {
		t.Run(action, func(t *testing.T) {
			args := []string{"agent", "cursor", action}
			if action == "status" {
				args = append(args, "--refresh-installations")
			}
			var stdout, stderr bytes.Buffer
			if err := runInternal(context.Background(), args, &stdout, &stderr); err != nil {
				t.Fatalf("%s failed on cache maintenance: %v", action, err)
			}
			var status agentintegration.Status
			if err := json.Unmarshal(stdout.Bytes(), &status); err != nil {
				t.Fatalf("invalid status JSON: %s: %v", &stdout, err)
			}
			if status.Agent != "cursor" || agentintegration.MissingRequirement(status.Requirements) {
				t.Fatalf("explicit desktop binding was ignored: %+v", status)
			}
			if action == "status" && status.State != agentintegration.Ready {
				t.Fatalf("status did not use bound installation: %+v", status)
			}
			// Connect must reach its normal authentication check. This fixture has
			// no credentials and must neither contact Core nor launch the desktop.
			if action == "connect" && (status.State != agentintegration.Failed || !strings.Contains(status.Message, "not logged in")) {
				t.Fatalf("connection did not reach authentication: %+v", status)
			}
			if stderr.Len() != 0 {
				t.Fatalf("unexpected cache refresh error: %s", &stderr)
			}
		})
	}
}

func TestInternalAgentCacheRefreshPreservesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var output bytes.Buffer
	err := runInternal(ctx, []string{"agent", "cursor", "connect"}, &output, &output)
	if !errors.Is(err, context.Canceled) || output.Len() != 0 {
		t.Fatalf("canceled operation continued: output=%s err=%v", &output, err)
	}
}

func TestInternalExecutorStatusStaysLocal(t *testing.T) {
	transport := http.DefaultTransport
	http.DefaultTransport = discoveryOfflineTransport{t: t}
	t.Cleanup(func() { http.DefaultTransport = transport })
	home := t.TempDir()
	t.Setenv("LAZYMIND_HOME", home)
	t.Setenv("LAZYMIND_CONNECTOR_CONFIG", "")
	t.Setenv("LAZYMIND_RUNTIME_PROFILE", "")
	t.Setenv("LAZYMIND_MCP_URL", "")
	missingCLI := filepath.Join(home, "missing-cli")
	t.Setenv("LAZYMIND_CODEX_BIN", missingCLI)
	t.Setenv("LAZYMIND_CURSOR_AGENT_BIN", missingCLI)
	t.Setenv("LAZYMIND_WORKBUDDY_AGENT_BIN", missingCLI)
	store, err := credentials.NewStore(home, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(credentials.Credentials{
		ServerURL: "http://core.invalid", AccessToken: "test", RefreshToken: "test-refresh", ExpiresIn: 3600,
	}); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(home, "executor-policy", "codex.disabled", "keep"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"cursor", "all"} {
		if err := runInternalExecutor(t.Context(), []string{provider, "status"}, io.Discard); err != nil {
			t.Fatalf("%s status: %v", provider, err)
		}
	}
}
