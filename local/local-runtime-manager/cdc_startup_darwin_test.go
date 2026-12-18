//go:build darwin && !lazymind_unsigned_test

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

// Count installed verifier invocations outside the bundle. Use the live
// transaction and a real subprocess at the identity provider boundary.
func TestCDCStartupActionIdentity(t *testing.T) {
	f := actualUpdateFormatFixture(t, 2)
	root, err := filepath.EvalSymlinks(t.TempDir())
	requireOwnerFixture(t, err)
	old := resolveRuntimeRecoveryRoot
	resolveRuntimeRecoveryRoot = func() (string, error) { return root, nil }
	t.Cleanup(func() { resolveRuntimeRecoveryRoot = old })
	app := filepath.Join(root, "LazyMind.app", "Contents", "Resources")
	f.paths.ResourcesRoot = filepath.Join(app, "runtime")
	row := bootstrapRecord(t, f, root, "installing", nil)
	helper := filepath.Join(f.paths.ResourcesRoot, "bin", "lazymind-update-helper")
	requireOwnerFixture(t, os.Rename(helper, helper+".real"))
	counter := filepath.Join(root, "calls")
	t.Setenv("FIXTURE_CALLS", counter)
	requireOwnerFixture(t, os.WriteFile(helper, []byte("#!/bin/sh\n[ \"$1\" = verify-identity ] || exit 4\nprintf x >> \"$FIXTURE_CALLS\"\nexec \"$0.real\" \"$@\"\n"), 0700))
	payload := filepath.Join(app, "app.asar")
	requireOwnerFixture(t, os.WriteFile(payload, []byte("old"), 0600))
	opts := RuntimeConfigOptions{Profile: "desktop", ResourcesRoot: f.paths.ResourcesRoot}
	ctx, closeProof := withBootstrapActionProof(t.Context())
	defer closeProof()
	got, err := nativeRuntimeOptions(ctx, opts)
	requireOwnerFixture(t, err)
	if got.RuntimeRoot != f.paths.RuntimeRoot {
		t.Fatal(got.RuntimeRoot)
	}
	requireOwnerFixture(t, nativeShellStartup(ctx, f.cfg, f.paths))
	calls := func(want string) {
		t.Helper()
		b, e := os.ReadFile(counter)
		requireOwnerFixture(t, e)
		if string(b) != want {
			t.Errorf("verifier invocations %q, want %q", b, want)
		}
	}
	calls("x")
	r, err := desktopupdate.ReadNativeRecord(root)
	requireOwnerFixture(t, err)
	info, err := os.Stat(payload)
	requireOwnerFixture(t, err)
	requireOwnerFixture(t, os.WriteFile(payload, []byte("new"), 0600))
	requireOwnerFixture(t, os.Chtimes(payload, info.ModTime(), info.ModTime()))
	if _, err = readBootstrapRecordIdentity(ctx, root, f.paths, r); err == nil {
		t.Error("accepted a changed bundle in the same action")
	}
	closeProof()
	next, release := withBootstrapActionProof(t.Context())
	defer release()
	requireOwnerFixture(t, nativeShellStartup(next, f.cfg, f.paths))
	calls("xx")
	row["policySequence"] = 43
	saveBootstrapRecord(t, root, row)
	_, err = desktopupdate.ReadNativeRecord(root)
	requireOwnerFixture(t, err)
	if _, err = readBootstrapRecordIdentity(next, root, f.paths, r); err == nil {
		t.Error("accepted stale transaction")
	}
}
