//go:build darwin && lazymind_unsigned_test

package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestAdhocCDCCommittedCleanupAdmission(t *testing.T) {
	_, _, cfg, paths := unsignedStorageFixture(t)
	old := resolveRuntimeRecoveryRoot
	root := t.TempDir()
	resolveRuntimeRecoveryRoot = func() (string, error) { return root, nil }
	t.Cleanup(func() { resolveRuntimeRecoveryRoot = old })
	tx := strings.Repeat("1", 32)
	state := defaultRuntimeState(cfg, 0, paths.RunDirTokenFile)
	state.Config.NativeCommittedTx = tx
	state.Config.NativeCommittedReleaseID = "target"
	// Real home is never a valid cleanup root here. This checks CLI admission,
	// while the existing disposal tests exercise removal under a temporary root.
	check := func(id, owner, want string) {
		t.Helper()
		if err := writeRuntimeState(paths.StateFile, state); err != nil {
			t.Fatal(err)
		}
		current, err := readRuntimeState(paths.StateFile)
		if err != nil || current.Config.NativeCommittedTx != tx || (current.Config.UpdateBootstrap == nil) != (state.Config.UpdateBootstrap == nil) {
			t.Fatalf("wrong persisted state: %v", err)
		}
		var out bytes.Buffer
		cli := NewCLI(&out, &out, &fakeRunner{t: t}, "fixture-manager")
		err = cli.Run(t.Context(), []string{"update-bootstrap", "--action", "cleanup-committed", "--transaction-id", id, "--profile", "desktop", "--owner-token", owner, "--repo-root", cfg.RepoRoot, "--resources-root", paths.ResourcesRoot, "--runtime-root", paths.RuntimeRoot})
		var reply struct{ Status, TransactionID string }
		if err != nil || json.Unmarshal(out.Bytes(), &reply) != nil || reply.Status != want || (want == "accepted" && reply.TransactionID != tx) {
			t.Errorf("want %s, got %v %s", want, err, out.String())
		}
	}
	state.Config.UpdateBootstrap = &RuntimeUpdateBootstrap{TransactionID: tx, Owner: cfg.OwnerToken}
	check(tx, cfg.OwnerToken, "blocked")
	state.Config.UpdateBootstrap = nil
	check(strings.Repeat("2", 32), cfg.OwnerToken, "blocked")
	check(tx, "different-owner", "blocked")
	check(tx, cfg.OwnerToken, "accepted")
}
