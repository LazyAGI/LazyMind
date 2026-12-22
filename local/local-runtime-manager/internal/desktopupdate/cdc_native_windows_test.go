//go:build !lazymind_unsigned_test

package desktopupdate

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestCDCNativeWindowsHandoff(t *testing.T) {
	for _, mode := range []string{"unchanged", "changed", "unknown dependency", "altered stage", "late unknown", "partial switch", "occupied target", "occupied manager"} {
		t.Run(mode, func(t *testing.T) {
			f := newWindowsManifestDownloadFixture(t)
			base := t.TempDir()
			f.root = filepath.Join(base, "LazyMind")
			app := filepath.Join(base, "Programs", "LazyMind")
			rt := filepath.Join(app, "resources", "runtime")
			cdcOK(t, os.MkdirAll(f.root, 0700))
			disk := newInstalledManifestFixture(t)
			disk.manifest["trustDomain"] = f.config.TrustDomain
			const frontend = "resources/app.asar"
			const core = "resources/runtime/bin/core.exe"
			const manager = "resources/runtime/bin/local-runtime-manager.exe"
			keep := "LazyMind.exe"
			var before, after map[string][]byte
			for slot := 0; slot < 2; slot++ {
				release := f.policy["releases"].([]any)[slot].(map[string]any)
				disk.manifest["releaseId"], disk.manifest["version"] = release["releaseId"], release["version"]
				files := map[string][]byte{}
				for _, name := range []string{keep, "LazyMindApp.exe", windowsHelperName, manager, "resources/runtime/config/python-components.json"} {
					files[name] = []byte("unchanged " + name)
				}
				revision := "v1"
				if slot == 1 && mode != "unchanged" {
					revision = "v2"
				}
				if mode == "occupied manager" {
					files[manager] = []byte("manager " + revision)
				}
				python, expanded := cdcPythonBundle(t, revision)
				files[windowsPythonArchive] = python
				files[frontend] = []byte(fmt.Sprintf("front %d", slot))
				files[core] = []byte(fmt.Sprintf("core %d", slot))
				if slot == 0 {
					files["removed.dll"] = []byte("retired")
				} else {
					files["added.dll"] = []byte("new")
				}
				var entries []map[string]any
				for name, value := range files {
					entries = append(entries, fileManifestEntry(name, value))
				}
				disk.manifest["files"] = entries
				raw := disk.envelope(t, f.private)
				files[windowsManifestName] = raw
				url := "/releases/" + release["releaseId"].(string) + "/installed-manifest.json"
				f.files[url] = raw
				release["installedManifest"] = Artifact{URL: f.server.URL + url, SHA256: cdcID(raw), Size: int64(len(raw))}
				if slot == 0 {
					before = files
					for name, b := range files {
						cdcPut(t, filepath.Join(app, name), b)
					}
					for name, b := range expanded {
						cdcPut(t, filepath.Join(rt, name), b)
					}
					cdcFixtureFeed(t, f, 0, []byte("previous index not in cache"), cdcWindowsFeed(f, 0))
				} else {
					after = files
				}
			}
			index := cdcFixtureIndex(t, f, after)
			cdcFixtureFeed(t, f, 1, index, cdcWindowsFeed(f, 1))
			marker := filepath.Join(rt, ".python-runtime-ready")
			markerValue := func() string {
				archive := cdcStat(t, filepath.Join(app, windowsPythonArchive))
				return fmt.Sprintf("%d:%d\n", archive.Size(), archive.ModTime().UTC().UnixNano())
			}
			cdcPut(t, marker, []byte(markerValue()))
			oldMarker := cdcStat(t, marker)
			interpreter := filepath.Join(rt, cdcPythonBase)
			oldBase := cdcStat(t, interpreter)
			unknown := filepath.Join(rt, "deps", "python", "user.txt")
			if mode == "unknown dependency" {
				cdcPut(t, unknown, []byte("private"))
			}
			sentinel := filepath.Join(f.root, "unrelated-user-data")
			cdcPut(t, sentinel, []byte("protected"))
			dep := filepath.Join(rt, cdcPythonDep)
			original := cdcStat(t, dep)
			keepInfo := cdcStat(t, filepath.Join(app, keep))
			receipt, err := DownloadForDesktop(t.Context(), f.config, f.state, f.root, "r2", f.server.Client(), policyTime, nil, true, rt)
			if f.packageRequests.Load() != 0 {
				t.Fatal("CDC requested NSIS")
			}
			for name, b := range before {
				if !bytes.Equal(cdcRead(t, filepath.Join(app, name)), b) {
					t.Fatal("preparation changed live file", name)
				}
			}
			if !os.SameFile(original, cdcStat(t, dep)) || string(cdcRead(t, dep)) != "v1" ||
				!os.SameFile(oldBase, cdcStat(t, interpreter)) || string(cdcRead(t, interpreter)) != "interpreter v1" ||
				!os.SameFile(oldMarker, cdcStat(t, marker)) || string(cdcRead(t, marker)) != markerValue() {
				t.Fatal("premature Python switch")
			}
			if mode == "unknown dependency" {
				if ErrorCode(err) != windowsUnownedContent || string(cdcRead(t, unknown)) != "private" {
					t.Fatalf("unowned dependency not blocked: %v", err)
				}
				return
			}
			cdcOK(t, err)
			d, err := Discover(t.Context(), f.config, f.state, f.root, f.server.Client(), policyTime)
			cdcOK(t, err)
			assertCDCWire(t, receipt, d, index, nil)
			// Exercise the actual transaction claim and the second check after the old process exits.
			actors := newWindowsPolicyHandoffFixture(t)
			r := actors.record(t)
			r.InstallationRoot, r.Scope.Installation = rt, rt
			r.PolicySequence, r.PolicyDigest = d.PolicySequence, d.PolicyDigest
			r.PackagePath, r.PackageSize, r.PackageSHA256, r.PackageUnpackedBytes = receipt.PackagePath, d.Next.Package.Size, d.Next.Package.SHA256, d.Next.Package.UnpackedBytes
			r.ComponentsPath, r.ComponentsSHA256, r.ComponentsSize = receipt.ComponentsPath, d.Next.Components.SHA256, d.Next.Components.Size
			r.InstalledManifestPath, r.InstalledManifestSHA256, r.InstalledManifestSize = receipt.InstalledManifestPath, d.Next.InstalledManifest.SHA256, d.Next.InstalledManifest.Size
			cdcOK(t, validateNativeRecord(r))
			cdcOK(t, os.MkdirAll(filepath.Dir(NativeRecordPath(f.root)), 0700))
			cdcOK(t, writeNativeRecord(f.root, r))
			if !isWindowsDeltaHandoff(r.PackagePath) {
				t.Fatal("CDC misrouted to NSIS")
			}
			claimed, err := claimWindowsPolicyHandoff(t.Context(), f.root, f.config, r.TransactionID, actors.source, actors.worker, policyTime)
			cdcOK(t, err)
			cdcOK(t, recheckWindowsPolicyHandoff(t.Context(), f.root, f.config, claimed, policyTime))
			changed := bytes.Clone(index)
			changed[len(changed)-1] ^= 1
			cdcPut(t, r.PackagePath, changed)
			if recheckWindowsPolicyHandoff(t.Context(), f.root, f.config, claimed, policyTime) == nil {
				t.Fatal("claim survived index replacement")
			}
			cdcPut(t, r.PackagePath, index)
			cdcOK(t, recheckWindowsPolicyHandoff(t.Context(), f.root, f.config, claimed, policyTime))
			cache, ok := windowsDeltaCache(f.config, f.root, claimed)
			if !ok || receipt.PackagePath != filepath.Join(cache, cdcID(index)+".cdc-manifest.json.gz") {
				t.Fatal("not recoverable", receipt.PackagePath)
			}
			stage := windowsDeliveryStage(receipt.PackagePath, rt)
			load := func() *windowsDeltaPlan {
				p, z, err := loadWindowsDelta(t.Context(), f.config, d, cache, receipt.PackagePath, stage, "source.json")
				cdcOK(t, err)
				if z != nil {
					cdcOK(t, z.Close())
				}
				if p.requiresFull {
					t.Fatal("guarded NSIS unexpectedly required")
				}
				return p
			}
			p := load()
			cdcOK(t, verifyWindowsReadyStage(t.Context(), stage, p, p.write))
			staged := filepath.Join(stage, "python", cdcPythonDep)
			ready, readyBase := original, oldBase
			expected := "v1"
			if mode != "unchanged" {
				expected = "v2"
				ready = cdcStat(t, staged)
				readyBase = cdcStat(t, filepath.Join(stage, "python", cdcPythonBase))
				if string(cdcRead(t, staged)) != "v2" {
					t.Fatal("missing expanded staging file")
				}
			}
			if mode == "altered stage" || mode == "late unknown" {
				if mode == "altered stage" {
					cdcPut(t, staged, []byte("xx"))
					if verifyWindowsReadyStage(t.Context(), stage, p, p.write) == nil {
						t.Fatal("accepted tampered ready stage")
					}
				} else {
					cdcPut(t, unknown, []byte("late user file"))
				}
				var mutated bool
				err = p.installWindowsFiles(t.Context(), app, stage, false, &mutated)
				if err == nil || mutated {
					t.Fatal("changed live installation before final proof", err)
				}
				if mode == "late unknown" && (ErrorCode(err) != windowsUnownedContent || string(cdcRead(t, unknown)) != "late user file") {
					t.Fatal("unowned file lost", err)
				}
				for name, b := range before {
					if !bytes.Equal(cdcRead(t, filepath.Join(app, name)), b) {
						t.Fatal("premature mutation", name)
					}
				}
				if !os.SameFile(original, cdcStat(t, dep)) || !os.SameFile(oldBase, cdcStat(t, interpreter)) || !os.SameFile(oldMarker, cdcStat(t, marker)) {
					t.Fatal("disturbed live Python")
				}
				return
			}
			var done os.FileInfo
			added := filepath.Join(app, "added.dll")
			if mode == "occupied manager" {
				release, err := PinWindowsUpdatePath(filepath.Join(app, manager), false)
				cdcOK(t, err)
				var mutated bool
				err = p.installWindowsFiles(t.Context(), app, stage, false, &mutated)
				release()
				if err == nil || mutated {
					t.Fatalf("manager must be checked before Python: mutated=%v err=%v", mutated, err)
				}
				for name, b := range before {
					if !bytes.Equal(cdcRead(t, filepath.Join(app, name)), b) {
						t.Fatal("premature mutation", name)
					}
				}
				if !os.SameFile(original, cdcStat(t, dep)) || string(cdcRead(t, dep)) != "v1" ||
					!os.SameFile(oldBase, cdcStat(t, interpreter)) || string(cdcRead(t, interpreter)) != "interpreter v1" ||
					!os.SameFile(oldMarker, cdcStat(t, marker)) || string(cdcRead(t, marker)) != markerValue() {
					t.Fatal("manager conflict changed Python")
				}
			}
			if mode == "partial switch" {
				// Simulate losing the worker immediately after one committed file move.
				cdcOK(t, os.Rename(stagedWindowsFile(stage, "new-", "added.dll"), added))
				done = cdcStat(t, added)
			}
			if mode == "occupied target" {
				release, err := PinWindowsUpdatePath(filepath.Join(app, frontend), false)
				cdcOK(t, err)
				err = p.installWindowsFiles(t.Context(), app, stage, false, new(bool))
				release()
				if err == nil {
					t.Fatal("occupied destination accepted")
				}
			}
			replay := mode == "partial switch" || mode == "occupied target"
			if replay {
				p = load()
			}
			cdcOK(t, p.installWindowsFiles(t.Context(), app, stage, replay, new(bool)))
			if done == nil {
				done = cdcStat(t, added)
			}
			cdcOK(t, load().installWindowsFiles(t.Context(), app, stage, true, new(bool)))
			if !os.SameFile(done, cdcStat(t, added)) {
				t.Fatal("recovery rewrote completed file")
			}
			for name, b := range after {
				if !bytes.Equal(cdcRead(t, filepath.Join(app, name)), b) {
					t.Fatal("incomplete switch", name)
				}
			}
			if _, err := os.Stat(filepath.Join(app, "removed.dll")); !os.IsNotExist(err) {
				t.Fatal("retired file retained")
			}
			if !os.SameFile(keepInfo, cdcStat(t, filepath.Join(app, keep))) || !os.SameFile(ready, cdcStat(t, dep)) || string(cdcRead(t, sentinel)) != "protected" {
				t.Fatal("rewritten unchanged file, expanded again or altered data")
			}
			if !os.SameFile(readyBase, cdcStat(t, interpreter)) || string(cdcRead(t, interpreter)) != "interpreter "+expected ||
				string(cdcRead(t, dep)) != expected || string(cdcRead(t, marker)) != markerValue() || mode == "unchanged" && !os.SameFile(oldMarker, cdcStat(t, marker)) {
				t.Fatal("wrong interpreter, dependency or startup marker")
			}
		})
	}
}
