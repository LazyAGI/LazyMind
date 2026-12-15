package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

func stopRecoveryFixture(t *testing.T, windows bool) (*updateStateFixture, string, map[string]any, []string) {
	t.Helper()
	requirePackagedDesktopStorage(t)
	f := actualUpdateFormatFixture(t, 2)
	root := t.TempDir()
	old := resolveRuntimeRecoveryRoot
	resolveRuntimeRecoveryRoot = func() (string, error) { return root, nil }
	t.Cleanup(func() { resolveRuntimeRecoveryRoot = old })
	var record map[string]any
	if windows {
		record = bootstrapRecordForMode(t, f, root, "pending", nil, "windows", "amd64", "windows-policy")
		// The Windows fixture also installs the target catalog. The source
		// under test has no optional catalog and must still start on this host.
		if runtime.GOOS != "windows" {
			catalog := filepath.Join(f.paths.ResourcesRoot, "config", "python-components.json")
			if err := os.Rename(catalog, filepath.Join(root, "windows-target-catalog.json")); err != nil {
				t.Fatal(err)
			}
		}
	} else {
		record = bootstrapRecord(t, f, root, "pending", nil)
	}
	actor, err := desktopupdate.IdentifyProcess(os.Getppid())
	if err != nil {
		t.Fatal(err)
	}
	record["sourceActor"] = actor
	delete(record, "handoffActor")
	record["phase"] = "installing"
	saveBootstrapRecord(t, root, record)
	args := []string{"--profile", "desktop", "--repo-root", f.cfg.RepoRoot, "--runtime-root", f.paths.RuntimeRoot, "--resources-root", f.paths.ResourcesRoot, "--owner-token", f.cfg.OwnerToken}
	return f, root, record, args
}

func saveReadableStopRecord(t *testing.T, root string, record map[string]any) {
	t.Helper()
	scope := record["scope"].(desktopupdate.UpdateScope)
	scope.Installation = record["installationRoot"].(string)
	record["scope"] = scope
	saveBootstrapRecord(t, root, record)
	if r, err := desktopupdate.ReadNativeRecord(root); err != nil || r == nil {
		t.Fatalf("invalid fixture: %v", err)
	}
}

func TestCommittedSupervisorStopsForNextUpdate(t *testing.T) {
	f, root, record, args := stopRecoveryFixture(t, false)
	r, err := desktopupdate.ReadNativeRecord(root)
	if err != nil {
		t.Fatal(err)
	}
	previous := strings.Repeat("2", 32)
	storage := nativeStorageSnapshot(r)
	state := defaultRuntimeState(f.cfg, 0, f.paths.RunDirTokenFile)
	state.OverallStatus = "ready"
	state.Config.NativeCommittedTx = previous
	state.Config.NativeCommittedReleaseID = r.SourceReleaseID
	state.Config.UpdateStorage = storage
	if err := writeRuntimeState(f.paths.StateFile, state); err != nil {
		t.Fatal(err)
	}
	supervisor := f.cfg
	supervisor.UpdateBootstrap = &RuntimeUpdateBootstrap{TransactionID: previous, Owner: f.cfg.OwnerToken, Storage: storage}
	for _, entry := range updateBootstrapEnvironment(supervisor) {
		k, v, _ := strings.Cut(entry, "=")
		t.Setenv(k, v)
	}
	var output bytes.Buffer
	cli := NewCLI(&output, &output, &fakeRunner{t: t}, "fixture-manager")
	for _, cmd := range [][]string{{"core-down"}, {"algorithm-down", "--service", chatProcessName}} {
		t.Run(cmd[0], func(t *testing.T) {
			if err := cli.Run(t.Context(), append(append([]string{"internal"}, cmd...), args...)); err != nil {
				t.Fatalf("stop inherited supervisor: %v", err)
			}
		})
	}
	if _, _, err := NewRuntimeConfigWithOptions(RuntimeConfigOptions{Profile: "desktop", RepoRoot: f.cfg.RepoRoot, RuntimeRoot: f.paths.RuntimeRoot, ResourcesRoot: f.paths.ResourcesRoot, OwnerToken: f.cfg.OwnerToken}); desktopupdate.ErrorCode(err) != "update_bootstrap_invalid" {
		t.Fatalf("non-stop admitted: %v", err)
	}
	for name, change := range map[string]func(*testing.T, map[string]any){
		"wrong previous transaction": func(t *testing.T, _ map[string]any) {
			t.Setenv("LAZYMIND_UPDATE_BOOTSTRAP_TRANSACTION", strings.Repeat("a", 32))
		},
		"wrong supervisor storage": func(t *testing.T, _ map[string]any) {
			other := cloneUpdateStorage(storage)
			other.Databases["core"] = filepath.Join(t.TempDir(), "other.db")
			raw, _ := json.Marshal(other)
			t.Setenv("LAZYMIND_UPDATE_BOOTSTRAP_STORAGE", string(raw))
		},
		"different source owner":   func(_ *testing.T, m map[string]any) { m["sourceOwnerDigest"] = digestOwner("another") },
		"different source release": func(_ *testing.T, m map[string]any) { m["sourceReleaseId"] = "another" },
		"different installation":   func(t *testing.T, m map[string]any) { m["installationRoot"] = t.TempDir() },
		"different source storage": func(t *testing.T, m map[string]any) {
			other := cloneUpdateStorage(storage)
			other.Databases["core"] = filepath.Join(f.paths.RuntimeRoot, "other.db")
			m["sourceStorage"] = other
		},
		"handoff claimed": func(_ *testing.T, m map[string]any) { m["handoffActor"] = m["sourceActor"] },
		"repair":          func(_ *testing.T, m map[string]any) { m["phase"] = "repair" },
	} {
		t.Run(name, func(t *testing.T) {
			changed := maps.Clone(record)
			change(t, changed)
			saveReadableStopRecord(t, root, changed)
			if err := cli.Run(t.Context(), append([]string{"internal", "core-down"}, args...)); err == nil {
				t.Fatal("invalid shutdown admitted")
			}
		})
	}
}

func TestCancelFailedStopBeforeHandoff(t *testing.T) {
	for _, windows := range []bool{false, true} {
		t.Run(map[bool]string{false: "native", true: "windows-policy"}[windows], func(t *testing.T) {
			_, root, record, args := stopRecoveryFixture(t, windows)
			tx := record["transactionId"].(string)
			invoke := func(t *testing.T, action string) string {
				t.Helper()
				var output bytes.Buffer
				cli := NewCLI(&output, &output, &fakeRunner{t: t}, "fixture-manager")
				cmd := append([]string{"update-bootstrap", "--action", action}, args...)
				if action != "inspect" {
					cmd = append(cmd, "--transaction-id", tx)
				}
				if err := cli.Run(t.Context(), cmd); err != nil {
					t.Error(err)
					return ""
				}
				var result struct{ Status, Reason string }
				if json.Unmarshal(output.Bytes(), &result) != nil {
					t.Error(output.String())
					return ""
				}
				t.Log(action, result.Status, result.Reason)
				return result.Status
			}
			rejected := map[string]any{
				"transactionId":     strings.Repeat("3", 32),
				"phase":             "repair",
				"sourceOwnerDigest": digestOwner("another"),
				"installationRoot":  t.TempDir(),
				"runtimeRoot":       filepath.Join(record["runtimeRoot"].(string), "other"),
				"sourceActor":       nil,
				"handoffActor":      record["sourceActor"],
				"targetActor":       record["sourceActor"],
			}
			if windows {
				rejected["windowsInstallVerified"] = true
			}
			other, err := desktopupdate.CurrentProcessIdentity()
			if err != nil {
				t.Fatal(err)
			}
			rejected["otherProcess"] = other
			for field, value := range rejected {
				t.Run(field, func(t *testing.T) {
					changed := maps.Clone(record)
					if field == "otherProcess" {
						field = "sourceActor"
					}
					changed[field] = value
					saveReadableStopRecord(t, root, changed)
					before, err := os.ReadFile(desktopupdate.NativeRecordPath(root))
					if err != nil {
						t.Fatal(err)
					}
					if invoke(t, "cancel-failed-stop") != "blocked" {
						t.Fatal("unsafe cancellation")
					}
					after, err := os.ReadFile(desktopupdate.NativeRecordPath(root))
					if err != nil || !bytes.Equal(before, after) {
						t.Fatal("changed another or uncertain transaction")
					}
				})
			}
			t.Run("worker claims while cancellation waits", func(t *testing.T) {
				saveReadableStopRecord(t, root, record)
				claimed := maps.Clone(record)
				claimed["handoffActor"] = other
				done := make(chan string, 1)
				var before []byte
				err := withFileLock(filepath.Join(root, "native-v2", "state.lock"), func() error {
					go func() { done <- invoke(t, "cancel-failed-stop") }()
					select {
					case result := <-done:
						t.Fatalf("returned before writer released record: %s", result)
					case <-time.After(200 * time.Millisecond):
					}
					saveReadableStopRecord(t, root, claimed)
					var err error
					before, err = os.ReadFile(desktopupdate.NativeRecordPath(root))
					return err
				})
				if err != nil {
					t.Fatal(err)
				}
				if <-done != "blocked" {
					t.Fatal("cancelled a claimed transaction")
				}
				after, err := os.ReadFile(desktopupdate.NativeRecordPath(root))
				if err != nil || !bytes.Equal(before, after) {
					t.Fatal("changed claimed transaction")
				}
			})
			saveReadableStopRecord(t, root, record)
			if invoke(t, "cancel-failed-stop") != "cancelled" {
				t.Fatal("source could not cancel unclaimed stop")
			}
			if r, err := desktopupdate.ReadNativeRecord(root); err != nil || r != nil {
				t.Fatalf("cold start still fenced: %v", err)
			}
			if invoke(t, "inspect") != "allowed" {
				t.Fatal("original build cannot restart")
			}
			if _, err := os.Stat(record["packagePath"].(string)); err != nil {
				t.Fatal("download lost", err)
			}
		})
	}
}
