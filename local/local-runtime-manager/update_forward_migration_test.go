package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestForwardBootstrapAdmitsSourceBeforeServicesAndChecksTargetAfterwards(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("exercises the packaged macOS CLI identity fixture")
	}
	t.Setenv(desktopAppVersionEnvVar, "1.1.0")
	f := actualUpdateFormatFixture(t, 2)
	root := t.TempDir()
	beforeRoot, beforeRecipe := resolveRuntimeRecoveryRoot, updateFormatRecipe
	t.Cleanup(func() { resolveRuntimeRecoveryRoot, updateFormatRecipe = beforeRoot, beforeRecipe })
	resolveRuntimeRecoveryRoot = func() (string, error) { return root, nil }

	// Supply two real, distinct schema measurements to the same updater binary,
	// just as the separately installed A and B embed their respective recipes.
	var recipe localFormatRecipe
	requireOwnerFixture(t, json.Unmarshal(beforeRecipe, &recipe))
	bindFamily := func(family string) {
		t.Helper()
		shape, dirty, err := inspectUpdateSQLite(t.Context(), f.cfg.UpdateStorage.Databases[family], family == "core")
		if err != nil || dirty {
			t.Fatalf("measure %s: dirty=%v err=%v", family, dirty, err)
		}
		recipe.Families[family] = shapeDigest(shape, family == "core")
	}
	bindFamily("core")
	bindFamily("auth")
	sourceRecipe, err := json.Marshal(recipe)
	requireOwnerFixture(t, err)
	updateFormatRecipe = sourceRecipe
	auth := f.databases["auth"]
	_, err = auth.Exec("CREATE TABLE forward_fixture (id INTEGER)")
	requireOwnerFixture(t, err)
	bindFamily("auth")
	targetRecipe, err := json.Marshal(recipe)
	requireOwnerFixture(t, err)
	target := "format-v2-" + hexDigest(targetRecipe)
	_, err = auth.Exec("DROP TABLE forward_fixture")
	requireOwnerFixture(t, err)
	configDir := filepath.Join(f.paths.ResourcesRoot, "config")
	requireOwnerFixture(t, os.MkdirAll(configDir, 0700))
	snapshot := filepath.Join(configDir, "update-format-v2.json")
	requireOwnerFixture(t, os.WriteFile(snapshot, sourceRecipe, 0600))
	state := defaultRuntimeState(f.cfg, f.cfg.ProcessComposePort, f.paths.RunDirTokenFile)
	state.OverallStatus, state.ProcessCompose.APIPort = "stopped", 0
	requireOwnerFixture(t, writeRuntimeState(f.paths.StateFile, state))
	record := bootstrapRecordForPlatform(t, f, root, "installing", nil, runtime.GOOS, runtime.GOARCH, target)
	catalog, err := os.ReadFile(record["componentsPath"].(string))
	requireOwnerFixture(t, err)
	requireOwnerFixture(t, os.WriteFile(filepath.Join(configDir, "python-components.json"), catalog, 0600))
	tx := record["transactionId"].(string)
	// Component activation is a separate packaged executable. Its fixture
	// accepts only this transaction and the actual maintenance operation.
	request, err := json.Marshal(map[string]string{"transactionId": tx})
	requireOwnerFixture(t, err)
	reply, err := json.Marshal(map[string]string{"status": "activated", "transactionId": tx, "componentMode": "absent"})
	requireOwnerFixture(t, err)
	script := "#!/bin/sh\nset -eu\n[ \"$1/$2\" = --component-maintenance/activate ]\nIFS= read -r request\n[ \"$request\" = '" + string(request) + "' ]\nprintf '%s\\n' '" + string(reply) + "'\n"
	requireOwnerFixture(t, os.MkdirAll(filepath.Dir(f.paths.CoreBin), 0700))
	requireOwnerFixture(t, os.WriteFile(f.paths.CoreBin, []byte(script), 0700))
	const owner = "fixture-forward-owner"
	updateFormatRecipe = targetRecipe
	requireOwnerFixture(t, os.WriteFile(snapshot, targetRecipe, 0600))
	var out bytes.Buffer
	cli := NewCLI(&out, &out, &fakeRunner{t: t}, "fixture-manager")
	action := func(name string) map[string]any {
		t.Helper()
		out.Reset()
		err := cli.Run(t.Context(), []string{"update-bootstrap", "--profile", "desktop", "--action", name, "--transaction-id", tx, "--owner-token", owner, "--repo-root", f.cfg.RepoRoot, "--resources-root", f.paths.ResourcesRoot, "--runtime-root", f.paths.RuntimeRoot})
		var status map[string]any
		if err != nil || json.Unmarshal(out.Bytes(), &status) != nil {
			t.Fatalf("%s: %v %s", name, err, out.String())
		}
		return status
	}
	if v := action("activate"); v["status"] != "activated" {
		t.Fatalf("pre-migration activate: %v", v)
	}
	cfg := f.cfg
	cfg.OwnerToken = owner
	requireOwnerFixture(t, bindNativeStartup(t.Context(), &cfg, &f.paths, tx, owner))
	if cfg.UpdateBootstrap == nil || cfg.UpdateBootstrap.DataProfile != target || !slices.Contains(updateBootstrapEnvironment(cfg), "LAZYMIND_UPDATE_BOOTSTRAP_FORWARD=1") {
		t.Fatal("target did not authorize migration in bound service environment")
	}
	released := serveCompletionPeers(t, &cfg, tx, 0)
	state.OverallStatus, state.OwnerToken, state.Config = "ready", owner, snapshotRuntimeConfig(cfg)
	requireOwnerFixture(t, writeRuntimeState(f.paths.StateFile, state))
	for _, name := range []string{"verify", "complete"} {
		if v := action(name); v["status"] != "blocked" {
			t.Fatalf("%s accepted unmigrated storage: %v", name, v)
		}
	}
	persisted, err := readRuntimeState(f.paths.StateFile)
	requireOwnerFixture(t, err)
	if persisted.Config.NativeCommittedTx != "" || released.Load() != 0 {
		t.Fatal("old schema was marked committed")
	}
	_, err = auth.Exec("CREATE TABLE forward_fixture (id INTEGER)")
	requireOwnerFixture(t, err)
	profile, dirty, err := inspectStoredUpdateFormat(t.Context(), cfg.UpdateStorage, cfg.Algorithm.RAGDisabled)
	if err != nil || dirty || profile != target {
		t.Fatalf("post-migration profile %s dirty=%v err=%v", profile, dirty, err)
	}
	if proof := action("verify"); proof["status"] != "ready" || proof["dataProfile"] != target || proof["transactionId"] != tx {
		t.Fatalf("verified target proof: %v", proof)
	}
	if result := action("complete"); result["status"] != "completed" || result["transactionId"] != tx {
		t.Fatalf("complete migrated target: %v", result)
	}
	persisted, err = readRuntimeState(f.paths.StateFile)
	requireOwnerFixture(t, err)
	if persisted.Config.NativeCommittedTx != tx || persisted.Config.NativeCommittedReleaseID != "target" ||
		persisted.Config.UpdateBootstrap != nil || released.Load() != int64(len(bootstrapPeerNames(cfg))) {
		t.Fatal("target receipt or peer release is incomplete")
	}
	if _, err := os.Stat(filepath.Join(root, "native-v2", "active.json")); !os.IsNotExist(err) {
		t.Fatalf("active transaction after commit: %v", err)
	}
}
