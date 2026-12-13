package mcpclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"lazymind/agentconnector/internal/agentexec"
	"lazymind/agentconnector/internal/agentintegration"
	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/credentials"
	"lazymind/agentconnector/internal/mcpbridge"
	"lazymind/agentconnector/internal/workflowconnector"
	"lazymind/agentconnector/internal/workflowconnector/connectortest"
	"lazymind/agentconnector/internal/workflowhost"
)

type dshTestProbe struct{}

func (dshTestProbe) Probe(context.Context) (mcpbridge.ProbeResult, error) {
	return mcpbridge.ProbeResult{}, nil
}

const dshFixtureBuild = "0.1.1+0000000000000001"

const desktopManifest = `{"dsh":{"profile":{"bundles":["@deepseek-ai/dsh-base","@deepseek-ai/dsh-web-app"]}}}`

func desktopAdapterFixture(t *testing.T) *Adapter {
	t.Helper()
	root := t.TempDir()
	setTestHome(t, root)
	t.Setenv("DSH_HOME", filepath.Join(root, "中文 DSH"))
	t.Setenv("LAZYMIND_DSH_PROFILE", "../ignored-in-desktop-mode")
	app := filepath.Join(root, "桌面 DSH.app")
	resources := filepath.Join(app, "Contents", "Resources")
	launcher, script := "dsh", "#!/bin/sh\necho 0.2.0-rc.2\n"
	if runtime.GOOS == "windows" {
		resources = filepath.Join(root, "桌面 DSH", "resources")
		launcher, script = "dsh.cmd", "@echo off\r\necho 0.2.0-rc.2\r\n"
	}
	cli := filepath.Join(resources, "runtime", "cli", "bin", launcher)
	writeTestFile(t, cli, script)
	if err := os.Chmod(cli, 0700); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(resources, "app.asar"), "fixture")
	t.Setenv("LAZYMIND_DSH_DESKTOP_PATH", cli)
	writeTestFile(t, filepath.Join(dshHome(), "profiles", "desktop", "package.json"), desktopManifest)
	a := testAdapter(DeepSeekHarness)
	selfName, selfScript := "lazymind", "#!/bin/sh\nexit 0\n"
	if runtime.GOOS == "windows" {
		selfName, selfScript = "lazymind.cmd", "@echo off\r\nexit /b 0\r\n"
	}
	a.self = filepath.Join(root, selfName)
	writeTestFile(t, a.self, selfScript)
	if err := os.Chmod(a.self, 0700); err != nil {
		t.Fatal(err)
	}
	// Ownership checks resolve both executable paths, so the fixture must be
	// discoverable by the current platform, not merely exist on disk.
	if !agentexec.SameExecutable(a.self, a.self) {
		t.Fatal("LazyMind fixture is not a resolvable executable")
	}
	connectortest.WriteDSHPackage(t, a.self, dshFixtureBuild)
	a.home = filepath.Join(root, "LazyMind home")
	a.bridge = dshTestProbe{}
	a.dshRunning = func(context.Context, string) (bool, error) { return false, nil }
	a.dshInspector = func(context.Context, string) (dshRuntimeInspection, error) {
		return dshRuntimeInspection{Version: "0.2.0-rc.2", Supported: true, Profiles: []dshRuntimeProfile{
			{Name: "desktop", MCPVersion: "0.2.0-rc.2", MCPPath: "/bundled/mcp"},
			{Name: "web", MCPVersion: "0.2.0-rc.2", MCPPath: "/bundled/mcp"},
		}}, nil
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/core/workflow-control/capabilities" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"schema_ready":true,"protocol":"workflow.control.v1"}`))
	}))
	t.Cleanup(server.Close)
	store, err := credentials.NewStore(a.home, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(credentials.Credentials{ServerURL: server.URL, Username: "fixture", AccessToken: "access", RefreshToken: "refresh", ExpiresIn: 3600, SavedAt: float64(time.Now().Unix())}); err != nil {
		t.Fatal(err)
	}
	return a
}

func installDSHFixture(t *testing.T, name string, nativeArgs ...string) {
	t.Helper()
	profile := filepath.Join(dshHome(), "profiles", name)
	writeTestFile(t, filepath.Join(profile, "package.json"), `{"dependencies":{"@lazymind/dsh-workflow":"file:workflow.tgz"},"dsh":{"profile":{"bundles":["@deepseek-ai/dsh-base","@deepseek-ai/dsh-web-app","@lazymind/dsh-workflow"]}}}`)
	copyDSHFixtureFiles(t, profile, nativeArgs...)
}

func copyDSHFixtureFiles(t *testing.T, profile string, nativeArgs ...string) {
	t.Helper()
	archive := filepath.Join(filepath.Dir(dshHome()), "workflow-connectors", "dsh", "dsh-workflow.tgz")
	if len(nativeArgs) > 0 {
		archive = nativeArgs[len(nativeArgs)-1]
	}
	connectortest.UnpackDSHFixture(t, archive, filepath.Join(profile, "node_modules", dshWorkflowPackage))
}

func TestDesktopStatusIsReadOnlyAndRequiresValidInitialization(t *testing.T) {
	a := desktopAdapterFixture(t)
	if s := a.Status(context.Background()); s.State != agentintegration.Ready || !s.CanConnect {
		t.Fatalf("desktop-only status: %+v", s)
	}
	if pathExists(filepath.Join(dshHome(), "profiles", "web")) || pathExists(a.dshRecordPath()) {
		t.Fatal("status wrote installation state")
	}
	manifest := filepath.Join(dshHome(), "profiles", "desktop", "package.json")
	for _, body := range []string{"", `{}`, `{broken`} {
		writeTestFile(t, manifest, body)
		if s := a.Status(context.Background()); s.State != agentintegration.Failed || s.CanConnect || s.Issue == nil || s.Issue.Code != "dependency_environment" {
			t.Fatalf("bad manifest %q: %+v", body, s)
		}
	}
}

func TestDesktopInstallChecksExitBeforeChangingProfiles(t *testing.T) {
	for _, configured := range []bool{false, true} {
		for _, inspectionError := range []bool{false, true} {
			t.Run(fmt.Sprintf("configured=%v/inspectionError=%v", configured, inspectionError), func(t *testing.T) {
				a := desktopAdapterFixture(t)
				a.dshRunning = func(context.Context, string) (bool, error) { return false, nil }
				runs := 0
				a.dshRunner = func(_ context.Context, profile string, _ ...string) error {
					runs++
					installDSHFixture(t, profile)
					return nil
				}
				if configured {
					if s := a.Connect(context.Background()); s.State != agentintegration.Enabled {
						t.Fatalf("setup: %+v", s)
					}
				}
				runs = 0
				checks := 0
				a.dshRunning = func(context.Context, string) (bool, error) {
					checks++
					if inspectionError {
						return false, errors.New("process inspection unavailable")
					}
					return true, nil
				}
				status := a.Connect(context.Background())
				want := "quit_required"
				if inspectionError {
					want = "process_inspection_failed"
				}
				if checks == 0 || runs != 0 || status.Issue == nil || status.Issue.Code != want {
					t.Fatalf("want=%s checks=%d profile mutations=%d status=%+v", want, checks, runs, status)
				}
			})
		}
	}
}

func TestDesktopPartialInstallRetryAndDisconnect(t *testing.T) {
	a := desktopAdapterFixture(t)
	untouched := filepath.Join(dshHome(), "profiles", "headless", "cordis.patch.yml")
	writeTestFile(t, untouched, "# headless\n[]\n")
	webPatch := filepath.Join(dshHome(), "profiles", "web", "cordis.patch.yml")
	const original = "# 用户配置\n- id: unrelated\n  disabled: false\n"
	writeTestFile(t, webPatch, original)
	failWeb := true
	calls := map[string]int{}
	a.dshRunner = func(_ context.Context, name string, args ...string) error {
		calls[name]++
		if len(args) != 2 || args[0] != "add" || !strings.HasSuffix(args[1], ".tgz") {
			t.Fatalf("expected only the local Workflow archive, got %v", args)
		}
		if name == "web" && failWeb {
			return errors.New("simulated package failure")
		}
		installDSHFixture(t, name)
		return nil
	}
	s := a.Connect(context.Background())
	if s.State != agentintegration.Failed || !s.CanConnect || !s.CanDisconnect || s.Profiles[0].State != agentintegration.Enabled {
		t.Fatalf("partial: %+v", s)
	}
	if body, _ := os.ReadFile(webPatch); string(body) != original {
		t.Fatalf("failed target not restored: %s", body)
	}
	desktopPatch := a.forDSHProfile("desktop", "").dshConfigPath()
	first, _ := os.ReadFile(desktopPatch)
	restarted := *a
	if s := restarted.Status(context.Background()); s.State != agentintegration.Failed {
		t.Fatalf("lost partial result after restart: %+v", s)
	}
	failWeb = false
	if s := restarted.Connect(context.Background()); s.State != agentintegration.Enabled {
		t.Fatalf("retry: %+v", s)
	}
	if calls["desktop"] != 1 || calls["web"] != 2 {
		t.Fatalf("retry reinstalled successful target: %v", calls)
	}
	if body, _ := os.ReadFile(desktopPatch); string(body) != string(first) {
		t.Fatal("retry changed successful target")
	}
	if s := restarted.Connect(context.Background()); s.State != agentintegration.Enabled || calls["desktop"] != 1 || calls["web"] != 2 {
		t.Fatal("repeated enable was not idempotent")
	}
	desktopDoc, _ := readYAMLDocument(desktopPatch)
	webDoc, _ := readYAMLDocument(webPatch)
	pairFiles := []string{}
	for _, doc := range []*yaml.Node{desktopDoc, webDoc} {
		for _, row := range yamlSequence(doc).Content {
			if scalarValue(row, "id") == dshWorkflowRow {
				connection, err := connectorconfig.Load(scalarValue(mappingValue(row, "config"), "connectorConfig"))
				if err != nil {
					t.Fatal(err)
				}
				pairFiles = append(pairFiles, connection.PairingFile)
			}
		}
	}
	if len(pairFiles) != 2 || pairFiles[0] == pairFiles[1] {
		t.Fatalf("profiles share pairing: %v", pairFiles)
	}
	if s := restarted.Disconnect(context.Background()); s.State != agentintegration.Ready || s.CanDisconnect {
		t.Fatalf("disconnect: %+v", s)
	}
	for _, file := range pairFiles {
		body, _ := os.ReadFile(file)
		if !strings.Contains(string(body), `"enabled":false`) {
			t.Fatal("pairing still enabled")
		}
	}
	for _, name := range dshDesktopProfiles {
		target := a.forDSHProfile(name, "")
		doc, _ := readYAMLDocument(target.dshConfigPath())
		if findDSHEntry(doc) != nil || target.dshWorkflowConfiguration(true) {
			t.Fatal("connection remains enabled")
		}
		if _, err := dshModuleVersion(filepath.Dir(target.dshConfigPath()), dshWorkflowPackage); err != nil {
			t.Fatal("disconnect removed package")
		}
	}
	if body, _ := os.ReadFile(webPatch); !strings.Contains(string(body), "unrelated") {
		t.Fatal("removed unrelated config")
	}
	if body, _ := os.ReadFile(untouched); string(body) != "# headless\n[]\n" {
		t.Fatal("modified headless")
	}
	if pathExists(filepath.Join(dshHome(), "cordis.patch.yml")) {
		t.Fatal("wrote global patch")
	}
}

func TestDesktopConnectEnablesAlreadyInstalledBundle(t *testing.T) {
	a := desktopAdapterFixture(t)
	dir := filepath.Join(dshHome(), "profiles", "desktop")
	manifest := filepath.Join(dir, "package.json")
	// DSH leaves an existing dependency unselected even when plugin add succeeds.
	const before = `{
		"private": true,
		"dependencies": {"@lazymind/dsh-workflow": "file:workflow.tgz"},
		"dsh": {"profile": {
			"patchReload": "startup",
			"bundles": ["@deepseek-ai/dsh-base", "@deepseek-ai/dsh-web-app", "another-bundle"]
		}}
	}`
	writeTestFile(t, manifest, before)
	writeTestFile(t, filepath.Join(dir, "node_modules", dshWorkflowPackage, "package.json"), `{"version":"0.1.1"}`)
	a.dshRunner = func(_ context.Context, name string, _ ...string) error {
		if name == "web" {
			installDSHFixture(t, name)
		} else {
			copyDSHFixtureFiles(t, dir)
		}
		return nil
	}
	if s := a.Connect(context.Background()); s.State != agentintegration.Enabled {
		t.Fatalf("connect with existing bundle: %+v", s)
	}
	body, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"private": true`, `"@lazymind/dsh-workflow": "file:workflow.tgz"`,
		`"patchReload": "startup"`, "\"another-bundle\",\n        \"@lazymind/dsh-workflow\""} {
		if !strings.Contains(string(body), field) {
			t.Fatalf("expected %q in updated manifest: %s", field, body)
		}
	}
	if backup, err := os.ReadFile(manifest + ".lazymind-backup"); err != nil || string(backup) != before {
		t.Fatalf("original manifest backup: %s (%v)", backup, err)
	}
}

func TestDesktopConflictsPreventAllInstallation(t *testing.T) {
	for _, where := range []string{"global", "web"} {
		t.Run(where, func(t *testing.T) {
			a := desktopAdapterFixture(t)
			calls := 0
			a.dshRunner = func(context.Context, string, ...string) error { calls++; return nil }
			path := filepath.Join(dshHome(), "cordis.patch.yml")
			if where == "web" {
				path = a.forDSHProfile("web", "").dshConfigPath()
			}
			const manual = "- insert:\n    - id: custom\n      config:\n        serverName: lazymind\n    - id: another\n"
			writeTestFile(t, path, manual)
			if s := a.Connect(context.Background()); s.State != agentintegration.Conflict || s.Issue == nil || s.Issue.Code != "operation_failed" {
				t.Fatalf("conflict: %+v", s)
			}
			if calls != 0 {
				t.Fatal("installed despite preflight conflict")
			}
			if body, _ := os.ReadFile(path); string(body) != manual {
				t.Fatal("changed manual entry")
			}
		})
	}
}

func TestDesktopConfigFailureRestoresPairingAndAllowsRetry(t *testing.T) {
	a := desktopAdapterFixture(t)
	path := a.forDSHProfile("web", "").dshConfigPath()
	const original = "- id: user-setting\n  disabled: false\n"
	writeTestFile(t, path, original)
	a.dshRunner = func(_ context.Context, name string, _ ...string) error {
		installDSHFixture(t, name)
		if name == "web" {
			writeTestFile(t, connectorconfig.Path(a.home, string(DeepSeekHarness), filepath.Dir(path)), "{broken")
		}
		return nil
	}
	if s := a.Connect(context.Background()); s.State != agentintegration.Failed {
		t.Fatalf("configuration failure: %+v", s)
	}
	if body, _ := os.ReadFile(path); string(body) != original {
		t.Fatal("patch not restored")
	}
	files, _ := filepath.Glob(filepath.Join(a.home, "workflow-hosts", "*.json"))
	if len(files) != 1 {
		t.Fatalf("failed profile left a pairing: %v", files)
	}
	if err := os.Remove(connectorconfig.Path(a.home, string(DeepSeekHarness), filepath.Dir(path))); err != nil {
		t.Fatal(err)
	}
	a.dshRunner = func(_ context.Context, name string, _ ...string) error { installDSHFixture(t, name); return nil }
	if s := a.Connect(context.Background()); s.State != agentintegration.Enabled {
		t.Fatalf("repair: %+v", s)
	}
}

func TestDesktopDisconnectOccupiedProfileCanBeRetried(t *testing.T) {
	a := desktopAdapterFixture(t)
	a.dshRunner = func(_ context.Context, name string, _ ...string) error { installDSHFixture(t, name); return nil }
	if s := a.Connect(context.Background()); s.State != agentintegration.Enabled {
		t.Fatalf("connect: %+v", s)
	}
	web := a.forDSHProfile("web", "")
	before, _ := os.ReadFile(web.dshConfigPath())
	writeTestFile(t, web.dshConfigPath()+".lock", "occupied")
	s := a.Disconnect(context.Background())
	if s.State != agentintegration.Failed || !s.CanDisconnect || s.RetryAction != "disconnect" || s.Issue == nil || s.Issue.Code != "operation_failed" {
		t.Fatalf("partial disconnect: %+v", s)
	}
	restarted := *a
	if s := restarted.Status(context.Background()); s.RetryAction != "disconnect" || !s.CanDisconnect {
		t.Fatalf("lost disconnect intent after refresh: %+v", s)
	}
	if a.forDSHProfile("desktop", "").dshWorkflowConfiguration(true) {
		t.Fatal("successful disconnect was not retained")
	}
	if body, _ := os.ReadFile(web.dshConfigPath()); string(body) != string(before) {
		t.Fatal("modified occupied profile")
	}
	if err := os.Remove(web.dshConfigPath() + ".lock"); err != nil {
		t.Fatal(err)
	}
	if s := restarted.Disconnect(context.Background()); s.State != agentintegration.Ready || s.CanDisconnect || s.RetryAction != "" {
		t.Fatalf("retry disconnect: %+v", s)
	}
}

func TestDesktopDisconnectRecoversExitedPatchWriter(t *testing.T) {
	a := desktopAdapterFixture(t)
	a.dshRunner = func(_ context.Context, name string, _ ...string) error { installDSHFixture(t, name); return nil }
	if s := a.Connect(context.Background()); s.State != agentintegration.Enabled {
		t.Fatalf("connect: %+v", s)
	}
	web := a.forDSHProfile("web", "")
	writeTestFile(t, web.dshConfigPath()+".lock", exitedDSHTestProcess(t))
	if s := a.Disconnect(context.Background()); s.State != agentintegration.Ready || s.CanDisconnect {
		t.Fatalf("disconnect after writer exit: %+v", s)
	}
	for _, name := range dshDesktopProfiles {
		target := a.forDSHProfile(name, "")
		doc, err := readYAMLDocument(target.dshConfigPath())
		if err != nil || findDSHEntry(doc) != nil || pathExists(target.dshConfigPath()+".lock") {
			t.Fatalf("profile %s was not cleaned: %v", name, err)
		}
	}
}

func TestDesktopDisconnectInspectsRuntimeOnceAndReadsFreshConfig(t *testing.T) {
	a := desktopAdapterFixture(t)
	a.dshRunner = func(_ context.Context, name string, _ ...string) error { installDSHFixture(t, name); return nil }
	if s := a.Connect(context.Background()); s.State != agentintegration.Enabled {
		t.Fatalf("connect: %+v", s)
	}
	inspect := a.dshInspector
	calls := 0
	a.dshInspector = func(ctx context.Context, cli string) (dshRuntimeInspection, error) {
		calls++
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("runtime inspection lost the operation deadline")
		}
		if calls > 1 {
			return dshRuntimeInspection{}, errors.New("a second inspection would exceed the caller's budget")
		}
		return inspect(ctx, cli)
	}
	s := a.Disconnect(context.Background())
	if calls != 1 || s.State != agentintegration.Ready || s.CanDisconnect {
		t.Fatalf("disconnect: inspections=%d, status=%+v", calls, s)
	}
	for _, profile := range s.Profiles {
		if profile.State != agentintegration.Ready {
			t.Fatalf("stale enabled profile after disconnect: %+v", profile)
		}
	}
}

func TestDesktopStatusAndDisconnectRespectCancellation(t *testing.T) {
	for _, action := range []string{"status", "disconnect"} {
		t.Run(action, func(t *testing.T) {
			a := desktopAdapterFixture(t)
			a.dshRunner = func(_ context.Context, name string, _ ...string) error { installDSHFixture(t, name); return nil }
			if s := a.Connect(context.Background()); s.State != agentintegration.Enabled {
				t.Fatalf("connect: %+v", s)
			}
			patch := a.forDSHProfile("desktop", "").dshConfigPath()
			before, _ := os.ReadFile(patch)
			ctx, cancel := context.WithCancel(context.Background())
			a.dshInspector = func(probeCtx context.Context, _ string) (dshRuntimeInspection, error) {
				cancel()
				select {
				case <-probeCtx.Done():
					return dshRuntimeInspection{}, probeCtx.Err()
				case <-time.After(time.Second):
					t.Fatal("runtime inspection ignored caller cancellation")
					return dshRuntimeInspection{}, nil
				}
			}
			defer cancel()
			if action == "status" {
				a.Status(ctx)
			} else {
				a.Disconnect(ctx)
			}
			if after, _ := os.ReadFile(patch); string(after) != string(before) {
				t.Fatal("cancelled operation changed the managed config")
			}
		})
	}
}

func TestDesktopPairingFailureDoesNotUndoOtherProfile(t *testing.T) {
	a := desktopAdapterFixture(t)
	store, err := credentials.NewStore(a.home, "")
	if err != nil {
		t.Fatal(err)
	}
	account, err := store.AccountScope()
	if err != nil {
		t.Fatal(err)
	}
	profile := filepath.Dir(a.forDSHProfile("web", "").dshConfigPath())
	sum := sha256.Sum256([]byte(account + "\x00" + profile))
	lockPath := filepath.Join(a.home, "workflow-hosts", "dsh-"+hex.EncodeToString(sum[:16])+".json.lock")
	a.dshRunner = func(_ context.Context, name string, _ ...string) error {
		installDSHFixture(t, name)
		if name == "web" {
			// A directory at the lock-file path fails pairing on every platform,
			// unlike POSIX permission bits, which Windows does not enforce.
			if err := os.MkdirAll(lockPath, 0700); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	}
	s := a.Connect(context.Background())
	if err := os.Remove(lockPath); err != nil {
		t.Fatal(err)
	}
	if s.State != agentintegration.Failed || s.Profiles[0].State != agentintegration.Enabled {
		t.Fatalf("pairing failure: %+v", s)
	}
	doc, err := readYAMLDocument(a.forDSHProfile("web", "").dshConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	if findDSHEntry(doc) != nil {
		t.Fatal("published MCP before pairing succeeded")
	}
	a.dshRunner = func(_ context.Context, name string, _ ...string) error { installDSHFixture(t, name); return nil }
	if s := a.Connect(context.Background()); s.State != agentintegration.Enabled {
		t.Fatalf("pairing retry: %+v", s)
	}
}

// Opt-in: install only the local Workflow archive with the official Desktop runtime.
// The profile, credentials, Core fixture, and archive are all temporary.
func TestInstalledDSHDesktopCLISmoke(t *testing.T) {
	cli := os.Getenv("DSH_DESKTOP_TEST_CLI")
	if cli == "" {
		t.Skip("set DSH_DESKTOP_TEST_CLI to opt into installed-runtime smoke test")
	}
	cli, err := agentexec.ResolveDSHDesktopCLI(cli)
	if err != nil {
		t.Fatal(err)
	}
	a := desktopAdapterFixture(t)
	connector := os.Getenv("DSH_DESKTOP_TEST_CONNECTOR")
	if connector == "" {
		t.Skip("set DSH_DESKTOP_TEST_CONNECTOR to a staged DSH package directory")
	}
	a.actualSelf = filepath.Join(filepath.Dir(filepath.Dir(connector)), "lazymind")
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("LAZYMIND_DSH_DESKTOP_PATH", cli)
	a.dshInspector = nil
	writeTestFile(t, filepath.Join(dshHome(), "profiles", "desktop", "pnpm-workspace.yaml"), "packages:\n  - .\nnodeLinker: hoisted\nautoInstallPeers: false\n")
	before, err := inspectDSHRuntime(context.Background(), cli)
	if err != nil || dshInspectionIssue(before, err, cli) != nil {
		t.Fatalf("runtime inspection: %+v %v", before, err)
	}
	if pathExists(filepath.Join(dshHome(), "profiles", "web")) {
		t.Fatal("fixture unexpectedly contains Web")
	}
	source, err := workflowconnector.DSHRelease(t.Context(), a.home, a.actualSelf)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range dshDesktopProfiles {
		if err := a.forDSHProfile(name, cli).changeDSHProfile(t.Context(), &source); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if s := a.Status(t.Context()); s.State != agentintegration.Enabled {
		t.Fatalf("installed runtime result: %+v", s)
	}
	// Reproduce an old store in a disposable profile after a valid installation.
	modulesPath := filepath.Join(dshHome(), "profiles", "web", "node_modules", ".modules.yaml")
	original, err := os.ReadFile(modulesPath)
	if err != nil {
		t.Fatal(err)
	}
	var modules map[string]any
	if err := yaml.Unmarshal(original, &modules); err != nil {
		t.Fatal(err)
	}
	modules["storeDir"] = filepath.Join(t.TempDir(), "old-store", "v10")
	changed, _ := yaml.Marshal(modules)
	writeTestFile(t, modulesPath, string(changed))
	s := a.Status(context.Background())
	if s.Issue == nil || s.Issue.Code != "dependency_environment" || s.Issue.Path != filepath.Dir(filepath.Dir(modulesPath)) || s.CanConnect {
		t.Fatalf("old store was not blocked: %+v", s)
	}
	if body, _ := os.ReadFile(modulesPath); string(body) != string(changed) {
		t.Fatal("inspection repaired dependencies")
	}
	writeTestFile(t, modulesPath, string(original))
	if s := a.Disconnect(context.Background()); s.State != agentintegration.Ready {
		t.Fatalf("cleanup: %+v", s)
	}
}

func TestDesktopPreflightBlocksBothTargetsWithoutWrites(t *testing.T) {
	for _, scenario := range []string{"old-version", "unreadable-cli", "desktop-environment", "web-environment", "incomplete-probe"} {
		t.Run(scenario, func(t *testing.T) {
			a := desktopAdapterFixture(t)
			good := a.dshInspector
			a.dshInspector = func(ctx context.Context, cli string) (dshRuntimeInspection, error) {
				result, _ := good(ctx, cli)
				switch scenario {
				case "old-version":
					result.Version = "0.2.0-rc.1"
					result.Supported = false
				case "unreadable-cli":
					return result, errors.New("cannot execute runtime")
				case "desktop-environment":
					result.Profiles[0].Diagnostic = "missing MCP"
				case "web-environment":
					result.Profiles[1].Diagnostic = "ERR_PNPM_UNEXPECTED_STORE"
				case "incomplete-probe":
					result.Profiles = nil
				}
				return result, nil
			}
			calls := 0
			a.dshRunner = func(context.Context, string, ...string) error { calls++; return nil }
			s := a.Connect(context.Background())
			code := "dependency_environment"
			if scenario == "old-version" {
				code = "unsupported_version"
			}
			if s.State != agentintegration.Failed || s.CanConnect || s.Issue == nil || s.Issue.Code != code {
				t.Fatalf("preflight: %+v", s)
			}
			if calls != 0 || pathExists(a.dshRecordPath()) || pathExists(filepath.Join(a.home, "workflow-hosts")) || pathExists(filepath.Join(dshHome(), "profiles", "web")) {
				t.Fatal("blocked preflight wrote state or installed packages")
			}
		})
	}
}

func TestDesktopCleanupRemainsAvailableAfterUnsupportedVersion(t *testing.T) {
	a := desktopAdapterFixture(t)
	a.dshRunner = func(_ context.Context, name string, _ ...string) error { installDSHFixture(t, name); return nil }
	if s := a.Connect(context.Background()); s.State != agentintegration.Enabled {
		t.Fatalf("connect: %+v", s)
	}
	a.dshInspector = func(context.Context, string) (dshRuntimeInspection, error) {
		return dshRuntimeInspection{Version: "0.2.0-rc.1"}, nil
	}
	s := a.Disconnect(context.Background())
	if s.CanDisconnect {
		t.Fatalf("cleanup blocked: %+v", s)
	}
	for _, name := range dshDesktopProfiles {
		doc, _ := readYAMLDocument(a.forDSHProfile(name, "").dshConfigPath())
		if findDSHEntry(doc) != nil {
			t.Fatal("managed entry remains")
		}
	}
}

func TestDesktopHistoricalDiagnosticsAreNotUserMessages(t *testing.T) {
	a := desktopAdapterFixture(t)
	record := `{"root":` + strconv.Quote(dshHome()) + `,"profiles":{"web":"ERR_PNPM_UNEXPECTED_STORE very long raw diagnostic"}}`
	writeTestFile(t, a.dshRecordPath(), record)
	s := a.Status(context.Background())
	if s.Issue == nil || s.Issue.Code != "dependency_environment" || s.Issue.Path != filepath.Join(dshHome(), "profiles", "web") {
		t.Fatalf("classification: %+v", s)
	}
	if strings.Contains(s.Message, "ERR_PNPM") || strings.Contains(s.Profiles[1].Message, "raw diagnostic") {
		t.Fatal("raw diagnostic exposed")
	}
}

func TestInstalledDSHInspectionIsReadOnly(t *testing.T) {
	cli := os.Getenv("DSH_DESKTOP_TEST_CLI")
	if cli == "" {
		t.Skip("requires installed Desktop")
	}
	a := desktopAdapterFixture(t)
	a.dshInspector = nil
	t.Setenv("LAZYMIND_DSH_DESKTOP_PATH", cli)
	snapshot := func() string {
		var entries []string
		err := filepath.Walk(dshHome(), func(path string, info os.FileInfo, err error) error {
			if err != nil {
				return err
			}
			if !info.IsDir() {
				body, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				entries = append(entries, path+":"+string(body))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(entries, "\n")
	}
	before := snapshot()
	result, err := inspectDSHRuntime(context.Background(), cli)
	if issue := dshInspectionIssue(result, err, cli); issue != nil {
		t.Fatalf("inspection: %+v %v", result, err)
	}
	if before != snapshot() || pathExists(filepath.Join(dshHome(), "profiles", "web")) {
		t.Fatal("inspection initialized a profile or changed files")
	}
	web := filepath.Join(dshHome(), "profiles", "web")
	writeTestFile(t, filepath.Join(web, "package.json"), `{"dependencies":{"@deepseek-ai/dsh-mcp-client":"0.1.6-alpha.1"},"dsh":{"profile":{"bundles":["@deepseek-ai/dsh-base","@deepseek-ai/dsh-web-app"]}}}`)
	writeTestFile(t, filepath.Join(web, "node_modules/@deepseek-ai/dsh-mcp-client/package.json"), `{"name":"@deepseek-ai/dsh-mcp-client","version":"0.1.6-alpha.1","main":"index.js"}`)
	before = snapshot()
	result, err = inspectDSHRuntime(context.Background(), cli)
	issue := dshInspectionIssue(result, err, cli)
	if issue == nil || issue.Code != "dependency_environment" || issue.Path != web {
		t.Fatalf("old local MCP was ignored: %+v %v", result, err)
	}
	if result.Profiles[1].MCPVersion != "0.1.6-alpha.1" {
		t.Fatalf("wrong MCP resolution: %+v", result)
	}
	if before != snapshot() {
		t.Fatal("inspection changed old environment")
	}
}

func TestDesktopConnectionCanMoveBetweenLazyMindEnvironments(t *testing.T) {
	first := desktopAdapterFixture(t)
	first.dshRunner = func(_ context.Context, name string, _ ...string) error { installDSHFixture(t, name); return nil }
	if status := first.Connect(context.Background()); status.State != agentintegration.Enabled {
		t.Fatalf("first connect: %+v", status)
	}
	second := *first
	second.home = filepath.Join(t.TempDir(), "second-state")
	second.hostID = "host-second"
	firstStore, err := credentials.NewStore(first.home, "")
	if err != nil {
		t.Fatal(err)
	}
	serverURL, err := firstStore.ServerURL(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	secondStore, err := credentials.NewStore(second.home, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := secondStore.Save(credentials.Credentials{ServerURL: serverURL, Username: "fixture", AccessToken: "access", RefreshToken: "refresh", ExpiresIn: 3600, SavedAt: float64(time.Now().Unix())}); err != nil {
		t.Fatal(err)
	}
	for _, name := range dshDesktopProfiles {
		path := first.forDSHProfile(name, "").dshConfigPath()
		reference := connectorconfig.Path(first.home, string(DeepSeekHarness), filepath.Dir(path))
		writeTestFile(t, reference, "{invalid")
	}
	assertSwitchable := func() {
		t.Helper()
		if status := second.Status(t.Context()); status.State != agentintegration.Conflict || status.Issue == nil ||
			status.Issue.Code != "environment_mismatch" || status.Enabled == nil || *status.Enabled || !status.CanConnect || status.CanDisconnect {
			t.Fatalf("second status: %+v", status)
		}
	}
	assertSwitchable()
	// Desktop has only a foreign Workflow reference. Web has only a foreign MCP reference.
	for _, name := range dshDesktopProfiles {
		path := second.forDSHProfile(name, "").dshConfigPath()
		reference, err := connectorconfig.Save(connectorconfig.Config{
			Home: second.home, Provider: string(DeepSeekHarness), HostID: second.hostID, Profile: filepath.Dir(path), Controlled: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if name == "desktop" {
			err = writeDSHConfig(path, second.self, second.home, second.hostID, true)
		} else {
			err = configureDSHWorkflow(path, reference, second.self, false)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	assertSwitchable()
	if status := second.Connect(t.Context()); status.State != agentintegration.Enabled {
		t.Fatalf("second connect: %+v", status)
	}
	for _, name := range dshDesktopProfiles {
		path := second.forDSHProfile(name, "").dshConfigPath()
		state, err := readDSHConfig(path, second.self, second.home, second.hostID)
		want := connectorconfig.Path(second.home, string(DeepSeekHarness), filepath.Dir(path))
		if err != nil || !state.current || state.reference != want || state.workflowReference != want {
			t.Fatalf("%s did not replace both references: %+v, %v", name, state, err)
		}
	}
	if status := first.Status(t.Context()); status.State != agentintegration.Conflict || status.Enabled == nil || *status.Enabled || status.CanDisconnect {
		t.Fatalf("first status: %+v", status)
	}

	for _, name := range dshDesktopProfiles {
		profile := filepath.Dir(first.forDSHProfile(name, "").dshConfigPath())
		if err := os.Remove(connectorconfig.Path(first.home, string(DeepSeekHarness), profile)); err != nil {
			t.Fatal(err)
		}
	}
	second.dshRunning = func(ctx context.Context, _ string) (bool, error) {
		if status := first.Connect(ctx); status.State != agentintegration.Enabled {
			t.Fatalf("switch during the old deployment's disconnect: %+v", status)
		}
		return false, nil
	}
	second.Disconnect(t.Context())
	for _, name := range dshDesktopProfiles {
		path := first.forDSHProfile(name, "").dshConfigPath()
		state, err := readDSHConfig(path, first.self, first.home, first.hostID)
		if err != nil || !state.current || !state.workflowConfigured || state.workflowMismatch {
			t.Fatalf("%s: the old deployment removed the new registration: %+v, %v", name, state, err)
		}
	}
}

func TestDesktopRepairsMissingMCPReferenceUsingItsWorkflowRegistration(t *testing.T) {
	a := desktopAdapterFixture(t)
	a.dshRunner = func(_ context.Context, name string, _ ...string) error { installDSHFixture(t, name); return nil }
	if status := a.Connect(t.Context()); status.State != agentintegration.Enabled {
		t.Fatalf("initial connect: %+v", status)
	}
	path := a.forDSHProfile("desktop", "").dshConfigPath()
	document, err := readYAMLDocument(path)
	if err != nil {
		t.Fatal(err)
	}
	entry := mappingValue(findDSHEntry(document), "insert").Content[0]
	config := mappingValue(entry, "config")
	mappingValue(config, "env").Content = nil
	writePatch := func() {
		t.Helper()
		body, err := encodeYAML(document)
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, path, string(body))
	}
	command := mappingValue(config, "command")
	originalCommand := command.Value
	command.Value = filepath.Join(t.TempDir(), "custom-command")
	writePatch()
	if status := a.Status(t.Context()); status.CanConnect {
		t.Fatalf("a Workflow reference authorized an unrelated command: %+v", status)
	}
	command.Value = originalCommand
	writePatch()
	if status := a.Status(t.Context()); status.Enabled == nil || *status.Enabled || !status.CanConnect || status.CanDisconnect {
		t.Fatalf("expected the incomplete registration to be switchable: %+v", status)
	}
	if status := a.Connect(t.Context()); status.State != agentintegration.Enabled {
		t.Fatalf("repair connect: %+v", status)
	}
	state, err := readDSHConfig(path, a.self, a.home, a.hostID)
	if err != nil || !state.current || state.reference == "" || state.reference != state.workflowReference {
		t.Fatalf("repair did not restore a matching MCP reference: %+v, %v", state, err)
	}
}

func TestDesktopReconnectPreservesManualMCPEnvironmentReferences(t *testing.T) {
	a := desktopAdapterFixture(t)
	a.dshRunner = func(_ context.Context, name string, _ ...string) error { installDSHFixture(t, name); return nil }
	if status := a.Connect(t.Context()); status.State != agentintegration.Enabled {
		t.Fatalf("initial connect: %+v", status)
	}
	path := a.forDSHProfile("desktop", "").dshConfigPath()
	reference := connectorconfig.Path(a.home, string(DeepSeekHarness), filepath.Dir(path))
	workflow := fmt.Sprintf("- id: %s\n  config:\n    connectorConfig: %q\n    command: %q\n", dshWorkflowRow, reference, a.self)
	manual := fmt.Sprintf("%s: %q", connectorconfig.EnvironmentKey, filepath.Join(t.TempDir(), "manual.json"))
	for _, tc := range []struct{ name, anchor, field string }{
		{"alias", "    " + manual + "\n", "env: *manual"},
		{"merge", "    env:\n      " + manual + "\n", "<<: *manual"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mcp := strings.Replace(dshProfilePatch(a.self, nil), "        failOnStartupError:", "        "+tc.field+"\n        failOnStartupError:", 1)
			patch := "- id: manual-config\n  disabled: true\n  config: &manual\n" + tc.anchor + mcp + workflow
			writeTestFile(t, path, patch)
			if status := a.Connect(t.Context()); status.CanConnect || status.State != agentintegration.Conflict {
				t.Errorf("manual environment was treated as switchable: %+v", status)
			}
			body, err := os.ReadFile(path)
			if err != nil || string(body) != patch {
				t.Fatalf("reconnect changed the manual environment: %v", err)
			}
		})
	}
}

func TestDesktopMalformedPatchReportsUnknownConfiguration(t *testing.T) {
	adapter := desktopAdapterFixture(t)
	writeTestFile(t, adapter.forDSHProfile("web", "").dshConfigPath(), "[broken")
	status := adapter.Status(context.Background())
	if status.Enabled != nil || status.Issue == nil || status.Issue.Code != "configuration_unreadable" {
		t.Fatalf("unreadable patch: %+v", status)
	}
}

func TestDesktopReconnectInstallsSelectedReleaseAndRetriesFailedProfile(t *testing.T) {
	a, desktop, web := connectedDSHFixture(t)
	ctx := t.Context()
	read := func(path string) string {
		t.Helper()
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	legacy := a.forDSHProfile("web", "")
	if err := os.Remove(legacy.dshBuildPath()); err != nil {
		t.Fatal(err)
	}
	webDoc, err := readYAMLDocument(legacy.dshConfigPath())
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range yamlSequence(webDoc).Content {
		if scalarValue(row, "id") == dshWorkflowRow {
			config := mappingValue(row, "config")
			setDSHYAML(config, "bundleHash", &yaml.Node{Kind: yaml.ScalarNode, Value: "legacy-digest"})
			setDSHYAML(config, "custom", &yaml.Node{Kind: yaml.ScalarNode, Value: "preserved"})
		}
	}
	webPatch, err := encodeYAML(webDoc)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, legacy.dshConfigPath(), string(webPatch)+"\n- id: web-user-override\n  disabled: true\n")
	webPairPath := filepath.Join(a.home, "workflow-hosts", web.ConnectorID+".json")
	web.RuntimeRevision = ""
	pairBody, err := json.Marshal(web)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, webPairPath, string(pairBody))
	webConfigPath := connectorconfig.Path(a.home, string(DeepSeekHarness), web.Profile)
	webConfig, err := connectorconfig.Load(webConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	webConfig.Overrides = map[string]string{"LAZYMIND_WEB_URL": "http://localhost:8090"}
	configBody, err := json.Marshal(webConfig)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, webConfigPath, string(configBody))

	if err := recordDSHFixtureRuntime(t, a, desktop, "", true); err != nil {
		t.Fatal(err)
	}
	if err := workflowconnector.Provision(ctx, a.home, a.self, true); err != nil {
		t.Fatal(err)
	}
	// Stage the new distribution separately from the stable launcher.
	a.actualSelf = filepath.Join(t.TempDir(), filepath.Base(a.self))
	writeTestFile(t, a.actualSelf, read(a.self))
	if err := os.Chmod(a.actualSelf, 0700); err != nil {
		t.Fatal(err)
	}
	next := connectortest.WriteDSHPackage(t, a.actualSelf, "0.1.1+0000000000000002")
	archive := filepath.Join(filepath.Dir(a.actualSelf), "workflow-connectors", "dsh", next.Entry)
	calls := map[string]int{}
	failWeb := true
	a.dshRunner = func(_ context.Context, name string, args ...string) error {
		calls[name]++
		if len(args) != 2 || args[0] != "add" || filepath.Base(filepath.Dir(args[1])) != next.Release {
			t.Fatalf("expected the selected release's archive: %v", args)
		}
		if name == "web" && failWeb {
			return errors.New("native installation interrupted")
		}
		installDSHFixture(t, name, args...)
		return nil
	}
	desktopTarget := a.forDSHProfile("desktop", "")
	desktopPatch, oldWebPatch := read(desktopTarget.dshConfigPath()), read(legacy.dshConfigPath())
	oldDesktopBuild := read(desktopTarget.dshBuildPath())
	oldArchive := read(archive)
	writeTestFile(t, archive, "invalid package")
	if s := a.Connect(ctx); s.State != agentintegration.Failed || s.RetryAction != "connect" || !s.CanDisconnect || len(calls) != 0 {
		t.Fatalf("invalid distribution changed a profile: %+v, native calls %v", s, calls)
	}
	if s := a.Status(ctx); s.State != agentintegration.Enabled || !s.Connection.ControlReady ||
		read(desktopTarget.dshConfigPath()) != desktopPatch || read(legacy.dshConfigPath()) != oldWebPatch || read(desktopTarget.dshBuildPath()) != oldDesktopBuild {
		t.Fatalf("invalid package displaced the working connection: %+v", s)
	}
	writeTestFile(t, archive, oldArchive)
	if err := workflowconnector.Provision(ctx, a.home, a.actualSelf, true); err != nil {
		t.Fatal(err)
	}
	a.dshRunning = func(context.Context, string) (bool, error) { return true, nil }
	if s := a.Connect(ctx); s.Issue == nil || s.Issue.Code != "quit_required" || len(calls) != 0 {
		t.Fatalf("profile changed before DSH exited: %+v, native calls %v", s, calls)
	}
	a.dshRunning = func(context.Context, string) (bool, error) { return false, nil }
	if s := a.Connect(ctx); s.State != agentintegration.Failed || s.RetryAction != "connect" || !s.CanConnect ||
		s.Profiles[0].State != agentintegration.Enabled || s.Profiles[1].State != agentintegration.Failed ||
		calls["desktop"] != 1 || calls["web"] != 1 || read(legacy.dshConfigPath()) != oldWebPatch {
		t.Fatalf("partial reconnect: %+v, native calls %v", s, calls)
	}
	installedDesktopBuild := read(desktopTarget.dshBuildPath())
	failWeb = false
	if s := a.Connect(ctx); s.State != agentintegration.Enabled || s.Connection.RuntimeState != "waiting" ||
		s.Connection.ControlReady || calls["desktop"] != 1 || calls["web"] != 2 ||
		read(desktopTarget.dshBuildPath()) != installedDesktopBuild {
		t.Fatalf("reconnect did not reuse successful work and wait for the new process: %+v, native calls %v", s, calls)
	}
	for _, before := range []workflowhost.Pairing{desktop, web} {
		after, err := workflowhost.Load(a.home, before.ConnectorID, before.AccountScope)
		if err != nil || after.Token != before.Token || after.Profile != before.Profile || after.RuntimeRevision == "" ||
			(before.RuntimeRevision != "" && after.RuntimeRevision != before.RuntimeRevision) {
			t.Fatalf("reconnect changed pairing for %s: %v", before.Profile, err)
		}
		installed, err := a.forDSHProfile(filepath.Base(before.Profile), "").readDSHBuild()
		if err != nil || installed.Release != next.Release || installed.Build != next.Version {
			t.Fatalf("profile did not install the active release: %+v %v", installed, err)
		}
	}
	body := read(legacy.dshConfigPath())
	if !strings.Contains(body, "web-user-override") || !strings.Contains(body, "custom: preserved") || strings.Contains(body, "bundleHash") {
		t.Fatalf("reconnect lost Web settings or retained the legacy digest: %s", body)
	}
	webConfig, err = connectorconfig.Load(webConfigPath)
	if err != nil || webConfig.Overrides["LAZYMIND_WEB_URL"] != "http://localhost:8090" {
		t.Fatalf("reconnect changed connection overrides: %v", err)
	}
	if err := recordDSHFixtureRuntime(t, a, desktop, "", true); err != nil {
		t.Fatal(err)
	}
	if s := a.Connect(ctx); s.State != agentintegration.Enabled || !s.Connection.ControlReady || calls["desktop"] != 1 || calls["web"] != 2 {
		t.Fatalf("same-release reconnect did not reuse the native install and verified readiness: %+v, native calls %v", s, calls)
	}
}
