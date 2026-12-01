package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"lazymind/agentconnector/internal/assistantbridge"
	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/workflowconnector"
	"lazymind/agentconnector/internal/workflowconnector/connectortest"
)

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

func strconvQuote(value string) string { body, _ := json.Marshal(value); return string(body) }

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
