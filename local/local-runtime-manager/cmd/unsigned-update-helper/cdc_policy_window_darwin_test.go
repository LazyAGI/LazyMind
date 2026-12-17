//go:build darwin && lazymind_unsigned_test

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	update "github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

// The offer remains signed and valid. Changing an interior file after preflight
// must still prevent acknowledgment or replacement, even after ad hoc re-signing.
func TestAdhocCDCPolicyWindow(t *testing.T) {
	c, key := inPlaceSourceConfig(t)
	target := c
	target.ReleaseID, target.Version = "fixture-target", "0.5.230"
	base, err := filepath.EvalSymlinks(t.TempDir())
	stageOK(t, err)
	dst := inPlaceBundle(t, filepath.Join(base, "new"), target, update.TestAppName, update.TestAppID)
	src := inPlaceBundle(t, filepath.Join(base, "old"), c, update.TestAppName, update.TestAppID)
	for _, phase := range []string{"before ACK", "before swap", "backup before swap"} {
		t.Run(phase, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			stageOK(t, err)
			p := update.UnsignedTestPaths{Home: root, Application: filepath.Join(root, "Applications", "LazyMind.app"), Updater: filepath.Join(root, "updater"), Runtime: filepath.Join(root, "data")}
			stageOK(t, os.MkdirAll(p.Runtime, 0700))
			runInPlaceFixture(t, "/usr/bin/ditto", src, p.Application)
			r := signedMacStage(t, c, key, p.Application, dst, target, p.Updater)
			r.RuntimeRoot = p.Runtime
			proc := exec.CommandContext(t.Context(), filepath.Join(p.Application, "Contents/MacOS/LazyMindApp"))
			stageOK(t, proc.Start())
			stop := sync.OnceFunc(func() { _ = proc.Process.Kill(); _ = proc.Wait() })
			defer stop()
			actor, err := update.IdentifyProcess(proc.Process.Pid)
			stageOK(t, err)
			r.SourceActor = &actor
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			stageOK(t, prepare(ctx, p, c, &r))
			plan, err := prepareInstall(ctx, p, c, &r)
			stageOK(t, err)
			defer plan.close()
			backup := filepath.Join(stagePath(p, &r), "previous", "LazyMind.app")
			orig, err := os.Stat(p.Application)
			stageOK(t, err)
			saved, err := os.Stat(backup)
			stageOK(t, err)
			changed := false
			mutate := func() {
				app, cfg := filepath.Join(plan.workspace.Directory, "target", "LazyMind.app"), target
				if phase == "backup before swap" {
					app, cfg = backup, c
				}
				stageOK(t, os.WriteFile(filepath.Join(app, "Contents/Resources/release-witness"), []byte("fixture-forged"), 0600))
				runInPlaceFixture(t, "/usr/bin/codesign", "--force", "--deep", "--sign", "-", app)
				stageOK(t, update.VerifyUnsignedMacBundle(ctx, app, cfg))
				stageOK(t, update.CheckUnsignedHandoffOffer(ctx, c, p.Updater, &r))
				changed = true
			}
			if phase == "before ACK" {
				mutate()
			}
			ack := false
			err = plan.dispatch(ctx, p, c, &r, actor, stageACK(func([]byte) { ack = true; stop() }), func() error {
				if phase != "before ACK" {
					mutate()
				}
				return update.CheckUnsignedHandoffOffer(ctx, c, p.Updater, &r)
			})
			if !changed || ctx.Err() != nil || err == nil || ack != (phase != "before ACK") {
				t.Fatalf("late change not blocked: ack=%v err=%v", ack, err)
			}
			for path, want := range map[string]os.FileInfo{p.Application: orig, backup: saved} {
				got, err := os.Stat(path)
				if err != nil || !os.SameFile(want, got) {
					t.Fatalf("lost original or backup: %v", err)
				}
			}
			stageOK(t, update.VerifyUnsignedMacBundle(ctx, p.Application, c))
		})
	}
}
