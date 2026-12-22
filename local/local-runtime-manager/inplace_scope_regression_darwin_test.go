//go:build darwin && lazymind_unsigned_test

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	update "github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

func unsignedStorageFixture(t *testing.T) (update.UnsignedTestPaths, RuntimeConfigOptions, RuntimeConfig, RuntimePaths) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "user")
	t.Setenv("HOME", home)
	t.Setenv(localHostHomeEnvVar, home)
	layout := runtimePathLayoutForGOOS("darwin", home, "", "", "", "")
	p := update.UnsignedTestPaths{Home: home, Application: filepath.Join(home, "Applications", "LazyMind.app"), Runtime: layout.DataRoot, Cache: layout.CacheRoot, Logs: layout.LogsRoot, Documents: layout.LocalImportRoot}
	p.Profile = filepath.Join(home, "Library", "Application Support", "lazymind-desktop")
	old := unsignedRuntimeLocations
	unsignedRuntimeLocations = func() (update.UnsignedTestPaths, string, error) { return p, filepath.Join(base, "Applications"), nil }
	t.Cleanup(func() { unsignedRuntimeLocations = old })
	resources := filepath.Join(p.Application, "Contents", "Resources", "runtime")
	repo := filepath.Join(resources, "app")
	if err := os.MkdirAll(repo, 0700); err != nil {
		t.Fatal(err)
	}
	writeComposeFixture(t, repo)
	opts := RuntimeConfigOptions{Profile: "desktop", OwnerToken: "fixture", RepoRoot: repo, ResourcesRoot: resources}
	for _, key := range []string{authServiceDatabaseURLEnvVar, localMilvusLiteDBPathEnvVar, localMilvusLiteDataDirEnvVar, localSQLiteDirEnvVar,
		runtimeRootEnvVar, localBuildRootEnvVar, "LAZYMIND_FILE_WATCHER_WATCH_HOST_DIR", "LAZYMIND_FILE_WATCHER_EXTRA_ALLOWED_ROOTS_JSON"} {
		t.Setenv(key, "")
	}
	cfg, paths, err := newRuntimeConfigWithOptions(opts, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(paths.StateFile), 0700); err != nil {
		t.Fatal(err)
	}
	return p, opts, cfg, paths
}

func TestUnsignedRuntimeHonorsOnlyPersistedLegacyAuthAndVector(t *testing.T) {
	p, opts, cfg, paths := unsignedStorageFixture(t)
	state := defaultRuntimeState(cfg, cfg.ProcessComposePort, paths.RunDirTokenFile)
	external := filepath.Join(filepath.Dir(p.Home), "custom")
	if err := os.MkdirAll(external, 0700); err != nil {
		t.Fatal(err)
	}
	auth, vector := filepath.Join(external, "configured-auth.sqlite"), filepath.Join(external, "configured-vector")
	state.Config.AuthService.DatabaseURL = sqliteURL(auth)
	state.Config.ModeProfile.VectorStore.DBPath = vector
	state.Config.UpdateStorage = nil
	if err := writeRuntimeState(paths.StateFile, state); err != nil {
		t.Fatal(err)
	}
	watch := filepath.Join(external, "input-documents")
	anotherDB := filepath.Join(external, "old-state.db")
	for _, modern := range []bool{false, true} {
		shape := "early-0.5"
		if modern {
			shape = "with-snapshot"
		}
		t.Run(shape, func(t *testing.T) {
			saved := state
			saved.Config.FileWatcher.WatchHostDir = watch
			saved.Config.FileWatcher.AllowedRoots = []string{watch}
			if modern {
				saved.Config.UpdateStorage = cloneUpdateStorage(cfg.UpdateStorage)
				saved.Config.UpdateStorage.Databases["auth"] = auth
				saved.Config.UpdateStorage.Databases["core-state"] = anotherDB
				saved.Config.UpdateStorage.VectorPath = vector
			}
			if err := writeRuntimeState(paths.StateFile, saved); err != nil {
				t.Fatal(err)
			}
			cases := []struct {
				name, auth, vector, watch string
				valid                     bool
			}{
				{"stored uses", auth, vector, watch, true}, {"unrecorded auth", auth + ".different", vector, watch, false}, {"unrecorded vector", auth, vector + ".different", watch, false},
				{"auth as vector", auth, auth, watch, false}, {"auth WAL as vector", auth, auth + "-wal", watch, false}, {"auth SHM as vector", auth, auth + "-shm", watch, false},
				{"watch as vector", auth, watch, watch, false}, {"auth as watcher", auth, vector, auth, false}, {"auth WAL as watcher", auth, vector, auth + "-wal", false},
				{"auth SHM as watcher", auth, vector, auth + "-shm", false}, {"vector as watcher", auth, vector, vector, false},
				{"watch as database", watch, vector, watch, false}, {"vector as database", vector, vector, watch, false},
			}
			if modern {
				cases = append(cases, struct {
					name, auth, vector, watch string
					valid                     bool
				}{"other database family as auth", anotherDB, vector, watch, false})
			}
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					t.Setenv(authServiceDatabaseURLEnvVar, sqliteURL(tc.auth))
					t.Setenv(localMilvusLiteDataDirEnvVar, tc.vector)
					t.Setenv("LAZYMIND_FILE_WATCHER_WATCH_HOST_DIR", tc.watch)
					t.Setenv("LAZYMIND_FILE_WATCHER_EXTRA_ALLOWED_ROOTS_JSON", "")
					effective, _, err := newRuntimeConfigWithOptions(opts, true)
					if tc.valid {
						if err != nil || effective.UpdateStorage.Databases["auth"] != auth || effective.ModeProfile.VectorStore.DBPath != vector || effective.FileWatcher.WatchHostDir != watch {
							t.Fatalf("stored external roles: %v", err)
						}
					} else if err == nil {
						t.Fatalf("accepted %s", tc.name)
					}
				})
			}
		})
	}
}

func TestUnsignedRuntimeDesktopFolderGrants(t *testing.T) {
	for _, scenario := range []string{
		"desktop", "stopped local", "matching snapshot", "environment only", "environment profile only",
		"local snapshot only", "discovery only", "broader parent",
		"revoked extra", "malformed", "linked record", "linked folder", "as primary", "as vector", "as database",
	} {
		t.Run(scenario, func(t *testing.T) {
			p, opts, cfg, paths := unsignedStorageFixture(t)
			// Only the OS account profile is authoritative, even when the process has a different home.
			otherHome := filepath.Join(filepath.Dir(p.Home), "other-user")
			t.Setenv("HOME", otherHome)
			t.Setenv(localHostHomeEnvVar, otherHome)
			folder := filepath.Join(p.Home, "Downloads", "飞书 文档")
			for _, dir := range []string{p.Profile, folder} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			state := defaultRuntimeState(cfg, cfg.ProcessComposePort, paths.RunDirTokenFile)
			state.OverallStatus = "stopped"
			grants := []string{p.Documents, folder}
			requested := slices.Clone(grants)
			record := filepath.Join(p.Profile, "local-folder-access.json")
			switch scenario {
			case "matching snapshot":
				state.Config.FileWatcher.AllowedRoots = requested
			case "environment profile only":
				record = filepath.Join(otherHome, "Library", "Application Support", "lazymind-desktop", "local-folder-access.json")
				if err := os.MkdirAll(filepath.Dir(record), 0700); err != nil {
					t.Fatal(err)
				}
			case "stopped local", "local snapshot only":
				state.Profile, state.Runtime, state.ResourcesRoot = "local", "local", p.Home
				state.Config.FileWatcher.AllowedRoots = []string{p.Documents, filepath.Join(p.Home, "local-only")}
				if scenario == "local snapshot only" {
					state.Config.FileWatcher.AllowedRoots = requested
					grants = grants[:1]
				}
			case "discovery only":
				grants = grants[:1]
			case "broader parent":
				requested[1] = filepath.Dir(folder)
			case "revoked extra":
				state.Config.FileWatcher.AllowedRoots = requested
				grants = grants[:1]
			case "linked folder":
				alias := filepath.Join(p.Home, "alias")
				if err := os.Symlink(folder, alias); err != nil {
					t.Fatal(err)
				}
				grants[1], requested[1] = alias, alias
			case "as primary":
				t.Setenv("LAZYMIND_FILE_WATCHER_WATCH_HOST_DIR", folder)
			case "as vector":
				t.Setenv(localMilvusLiteDataDirEnvVar, folder)
			case "as database":
				t.Setenv(authServiceDatabaseURLEnvVar, sqliteURL(folder))
			}
			if err := writeRuntimeState(paths.StateFile, state); err != nil {
				t.Fatal(err)
			}
			body, err := json.Marshal(map[string]any{"version": 1, "discoveryConsentGranted": true,
				"discoveryRoots": []string{filepath.Dir(folder)}, "allowedRoots": grants})
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "malformed" {
				body = append(body, '!')
			}
			if scenario == "linked record" {
				if err := os.Symlink(filepath.Join(p.Home, "other.json"), record); err != nil {
					t.Fatal(err)
				}
			}
			if scenario != "environment only" {
				if err := os.WriteFile(record, body, 0600); err != nil {
					t.Fatal(err)
				}
			}
			extra, err := json.Marshal(requested)
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("LAZYMIND_FILE_WATCHER_EXTRA_ALLOWED_ROOTS_JSON", string(extra))
			got, _, err := newRuntimeConfigWithOptions(opts, true)
			if scenario != "desktop" && scenario != "stopped local" && scenario != "matching snapshot" {
				if err == nil || update.ErrorCode(err) != "unsigned_test_storage_scope" {
					t.Fatalf("expected storage scope rejection, got %v", err)
				}
				return
			}
			if err != nil || !slices.Equal(got.FileWatcher.AllowedRoots, grants) {
				t.Errorf("effective roots = %v, want %v, error = %v", got.FileWatcher.AllowedRoots, grants, err)
			}
			var output bytes.Buffer
			cli := NewCLI(&output, io.Discard, &fakeRunner{t: t}, "fixture-manager")
			cli.newManager = func(runner CommandRunner, exe string) *RuntimeManager {
				m := NewRuntimeManager(runner, exe)
				m.probeAPI = func(int, time.Duration) bool { return false }
				m.runtimeReady = func(context.Context, RuntimeConfig, RuntimePaths) bool { return false }
				return m
			}
			args := []string{"--profile", "desktop", "--repo-root", opts.RepoRoot, "--resources-root", opts.ResourcesRoot, "--owner-token", opts.OwnerToken}
			if err := cli.Run(t.Context(), append([]string{"update-bootstrap", "--action", "inspect"}, args...)); err != nil {
				t.Fatal(err)
			}
			var inspection struct{ Status, RuntimeRoot string }
			if err := json.Unmarshal(output.Bytes(), &inspection); err != nil || inspection.Status != "allowed" || inspection.RuntimeRoot != p.Runtime {
				t.Errorf("startup inspection: %s (%v)", output.String(), err)
			}
			output.Reset()
			var status StatusResponse
			if err := cli.Run(t.Context(), append([]string{"status", "--json"}, args...)); err != nil ||
				json.Unmarshal(output.Bytes(), &status) != nil || status.Profile != state.Profile || status.OverallStatus != "stopped" {
				t.Errorf("status: %s (%v)", output.String(), err)
			}
			after, err := readRuntimeState(paths.StateFile)
			if err != nil || after.Profile != state.Profile || !slices.Equal(after.Config.FileWatcher.AllowedRoots, state.Config.FileWatcher.AllowedRoots) {
				t.Fatalf("read-only checks changed the previous runtime snapshot: %v", err)
			}
		})
	}
}

func TestUnsignedRuntimeKeepsForeignV1HandoffAndMarkers(t *testing.T) {
	for _, phase := range []string{"", "prepared", "authorized"} {
		t.Run("phase-"+phase, func(t *testing.T) {
			base := t.TempDir()
			paths := RuntimePaths{StateDir: filepath.Join(base, "state"), RuntimeRoot: base, ResourcesRoot: filepath.Join(base, "app")}
			if err := os.MkdirAll(paths.StateDir, 0700); err != nil {
				t.Fatal(err)
			}
			digest := strings.Repeat("a", 64)
			r := update.V1ComponentHandoff{SourceID: "official-A", SourceVersion: "1.0.0", TargetID: "official-B", TargetVersion: "1.1.0", SourceOwner: digest, Installation: paths.ResourcesRoot, Runtime: base, PolicyURL: "https://official.example.invalid/policy", DataProfile: "format", EdgeDigest: digest, SelectionDigest: digest, Phase: phase}
			if phase != "" {
				actor, err := update.CurrentProcessIdentity()
				if err != nil {
					t.Fatal(err)
				}
				r.SourceActor = &actor
				r.SourceConfigDigest = digest
				r.AttemptID = strings.Repeat("1", 32)
			}
			if phase == "authorized" {
				r.MarkerChanges = map[string]*string{"rag": nil}
			}
			if err := r.Save(paths.StateDir); err != nil {
				t.Fatal(err)
			}
			if read, err := update.ReadV1ComponentHandoff(paths.StateDir); err != nil || read == nil {
				t.Fatalf("invalid v1 prerequisite: %v", err)
			}
			file := filepath.Join(paths.StateDir, "v1-component-handoff.json")
			before, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			marker := filepath.Join(paths.StateDir, "rag-component-app-version")
			if err := os.WriteFile(marker, []byte("official previous marker"), 0600); err != nil {
				t.Fatal(err)
			}
			t.Setenv(desktopAppVersionEnvVar, "1.2.0")
			if err := prepareDesktopPythonComponents(t.Context(), RuntimeConfig{Profile: "desktop"}, paths); err == nil {
				t.Fatal("foreign unfinished handoff allowed startup")
			}
			after, err := os.ReadFile(file)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatal("foreign v1 receipt changed")
			}
			if got, err := os.ReadFile(marker); err != nil || string(got) != "official previous marker" {
				t.Fatal("foreign v1 marker changed")
			}
		})
	}
}
