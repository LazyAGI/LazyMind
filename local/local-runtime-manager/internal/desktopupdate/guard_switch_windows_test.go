//go:build !lazymind_unsigned_test

package desktopupdate

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// A copy of this test binary keeps the real target image mapped until EOF.
// The parent must neither terminate it nor touch the installation while waiting.
func TestWindowsDeltaGuardBeforeLiveWrites(t *testing.T) {
	if os.Getenv("LAZYMIND_TEST_GUARD_IMAGE") == "1" && filepath.Base(os.Args[0]) == "local-runtime-manager.exe" {
		_, _ = os.Stdout.Write([]byte("ready"))
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	const manager = "resources/runtime/bin/local-runtime-manager.exe"
	const first = "resources/app.asar"
	self, err := os.Executable()
	cdcOK(t, err)
	image := cdcRead(t, self)
	for _, mode := range []string{"mapped", "unchanged manager", "locked", "replay", "exits normally", "other installation"} {
		t.Run(mode, func(t *testing.T) {
			app, stage := filepath.Join(t.TempDir(), "private-app-root"), t.TempDir()
			before := map[string]installedManifestEntry{first: deltaTestEntry(first, "source"), manager: {manager, int64(len(image)), cdcID(image)}}
			after := map[string]installedManifestEntry{first: deltaTestEntry(first, "target"), manager: deltaTestEntry(manager, "replacement")}
			p := windowsDeltaPlan{before: windowsDeltaTree{files: before}, after: windowsDeltaTree{files: after}, cdc: true, write: []string{first, manager}}
			exe := filepath.Join(app, manager)
			cdcPut(t, exe, image)
			cdcPut(t, filepath.Join(app, first), []byte("source"))
			cdcPut(t, stagedWindowsFile(stage, "new-", first), []byte("target"))
			var completed os.FileInfo
			const done = "added.dll"
			if mode == "replay" {
				p.write = append([]string{done}, p.write...)
				after[done] = deltaTestEntry(done, "committed")
				cdcPut(t, stagedWindowsFile(stage, "new-", done), []byte("committed"))
				cdcOK(t, os.Rename(stagedWindowsFile(stage, "new-", done), filepath.Join(app, done)))
				completed = cdcStat(t, filepath.Join(app, done))
			}
			checkCompleted := func() {
				if completed != nil && (!os.SameFile(completed, cdcStat(t, filepath.Join(app, done))) || string(cdcRead(t, filepath.Join(app, done))) != "committed") {
					t.Fatal("recovery rewrote the completed item")
				}
			}
			if mode == "unchanged manager" {
				p.write = []string{first}
				after[manager] = before[manager]
			} else {
				cdcPut(t, stagedWindowsFile(stage, "new-", manager), []byte("replacement"))
			}
			if mode == "other installation" {
				exe = filepath.Join(t.TempDir(), manager)
				cdcPut(t, exe, image)
			}
			release := func() {}
			if mode == "locked" {
				hold, err := PinWindowsUpdatePath(exe, false)
				cdcOK(t, err)
				release = hold
			} else {
				lifetime, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				cmd := exec.CommandContext(lifetime, exe, "-test.run=^TestWindowsDeltaGuardBeforeLiveWrites$")
				cmd.Env = append(os.Environ(), "LAZYMIND_TEST_GUARD_IMAGE=1")
				in, err := cmd.StdinPipe()
				cdcOK(t, err)
				out, err := cmd.StdoutPipe()
				cdcOK(t, err)
				cdcOK(t, cmd.Start())
				release = func() { cdcOK(t, in.Close()); cdcOK(t, cmd.Wait()) }
				ready := make([]byte, 5)
				_, err = io.ReadFull(out, ready)
				if err != nil || string(ready) != "ready" {
					release()
					t.Fatalf("guard startup: %q %v", ready, err)
				}
				if mode == "exits normally" {
					observed := make(chan string, 1)
					time.AfterFunc(600*time.Millisecond, func() {
						body, _ := os.ReadFile(filepath.Join(app, first))
						observed <- string(body)
						_ = in.Close()
					})
					release = func() {
						if <-observed != "source" {
							t.Error("live write before guard exited")
						}
						cdcOK(t, cmd.Wait())
					}
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			var changed bool
			err := p.installWindowsFiles(ctx, app, stage, mode == "replay", &changed)
			release()
			checkCompleted()
			if mode != "other installation" && mode != "exits normally" {
				if err == nil || changed || string(cdcRead(t, filepath.Join(app, first))) != "source" || !bytes.Equal(cdcRead(t, filepath.Join(app, manager)), image) || string(cdcRead(t, stagedWindowsFile(stage, "new-", first))) != "target" {
					t.Fatalf("guard conflict must precede all live writes: changed=%v err=%v", changed, err)
				}
				raw, marshalErr := json.Marshal(windowsInstallCauses(err))
				cdcOK(t, marshalErr)
				if !bytes.Contains(raw, []byte("local-runtime-manager.exe")) || bytes.Contains(raw, []byte(filepath.Base(app))) {
					t.Fatalf("missing or sensitive diagnostic: %s", raw)
				}
				err = p.installWindowsFiles(t.Context(), app, stage, mode == "replay", &changed)
			}
			cdcOK(t, err)
			checkCompleted()
			if !changed || string(cdcRead(t, filepath.Join(app, first))) != "target" {
				t.Fatal("unoccupied update did not complete")
			}
			if mode != "unchanged manager" && string(cdcRead(t, filepath.Join(app, manager))) != "replacement" {
				t.Fatal("manager was not updated")
			}
		})
	}
}
