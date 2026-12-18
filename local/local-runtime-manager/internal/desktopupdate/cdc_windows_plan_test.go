//go:build !lazymind_unsigned_test

package desktopupdate

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

const cdcPythonBase = "runtimes/python/base/python.exe"
const cdcPythonDep = "deps/python/algorithm/Lib/site-packages/dependency.py"

func cdcPythonBundle(t *testing.T, revision string) ([]byte, map[string][]byte) {
	t.Helper()
	paths := []string{cdcPythonBase, cdcPythonDep}
	values := map[string][]byte{cdcPythonBase: []byte("interpreter " + revision), cdcPythonDep: []byte(revision)}
	if revision == "unsafe" {
		paths = append(paths, "../outside")
		values["../outside"] = []byte("escape")
	}
	return cdcZIP(t, paths, values), values
}

func cdcRead(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(name)
	cdcOK(t, err)
	return b
}

func cdcStat(t *testing.T, name string) os.FileInfo {
	t.Helper()
	// Windows path-based Stat can defer reading the file ID until after a move.
	f, err := os.Open(name)
	cdcOK(t, err)
	info, err := f.Stat()
	closeErr := f.Close()
	cdcOK(t, err)
	cdcOK(t, closeErr)
	return info
}

func cdcPut(t *testing.T, name string, body []byte) {
	t.Helper()
	cdcOK(t, os.MkdirAll(filepath.Dir(name), 0700))
	cdcOK(t, os.WriteFile(name, body, 0600))
}

func TestCDCNativeWindowsPlan(t *testing.T) {
	for _, fault := range []string{"unchanged dependencies", "requirements changed", "unsafe", "omitted", "extra", "wrong hash", "tamper", "occupied destination"} {
		t.Run(fault, func(t *testing.T) {
			app, store, stage := t.TempDir(), t.TempDir(), t.TempDir()
			old, _ := cdcPythonBundle(t, "v1")
			revision := "v1"
			if fault == "requirements changed" {
				revision = "v2"
			}
			if fault == "unsafe" {
				revision = "unsafe"
			}
			next, expected := cdcPythonBundle(t, revision)
			const frontend = "resources/app.asar"
			const core = "resources/runtime/bin/core.exe"
			const untouched = "resources/runtime/bin/unchanged.exe"
			const removed = "old.dll"
			const added = "new.dll"
			beforeFiles := map[string][]byte{core: []byte("old binary"), frontend: []byte("old front"), untouched: []byte("keep"), removed: []byte("removed"), windowsPythonArchive: old}
			afterFiles := map[string][]byte{core: []byte("new binary"), frontend: []byte("new front"), untouched: beforeFiles[untouched], added: []byte("new"), windowsPythonArchive: next}
			tree := func(files map[string][]byte, manifest string) windowsDeltaTree {
				var entries []installedManifestEntry
				for name, value := range files {
					entries = append(entries, deltaTestEntry(name, string(value)))
				}
				files[windowsManifestName] = []byte(manifest)
				result, err := windowsDeltaTreeFor(entries, Artifact{Size: int64(len(manifest)), SHA256: cdcID([]byte(manifest))}, nil)
				cdcOK(t, err)
				return result
			}
			before, after := tree(beforeFiles, "A"), tree(afterFiles, "B")
			for name, b := range beforeFiles {
				cdcPut(t, filepath.Join(app, name), b)
			}
			if fault == "occupied destination" {
				cdcPut(t, filepath.Join(app, added), []byte("user file"))
			}
			if fault == "omitted" {
				delete(afterFiles, untouched)
			}
			if fault == "extra" {
				afterFiles["extra.exe"] = []byte("extra")
			}
			if fault == "wrong hash" {
				afterFiles[core] = []byte("bad binary")
			}
			f := newWindowsManifestDownloadFixture(t)
			index := cdcFixtureIndex(t, f, afterFiles)
			filename := filepath.Join(t.TempDir(), "index")
			cdcPut(t, filename, index)
			manifest, _, err := ReadCDCManifest(filename, int64(len(index)), cdcID(index))
			cdcOK(t, err)
			p, err := planWindowsCDC(before, after, manifest)
			if fault == "omitted" || fault == "extra" || fault == "wrong hash" {
				if err == nil {
					t.Fatal("accepted disagreement with installed manifest")
				}
				return
			}
			cdcOK(t, err)
			want := []string{frontend, core, added, windowsManifestName}
			if revision != "v1" {
				want = append(want, windowsPythonArchive)
			}
			got := slices.Clone(p.write)
			slices.Sort(got)
			slices.Sort(want)
			if p.requiresFull || !slices.Equal(got, want) || !slices.Equal(p.unlink, []string{removed}) {
				t.Fatalf("unexpected writes %v removals %v full %v", got, p.unlink, p.requiresFull)
			}
			err = p.checkWindowsDestinations(t.Context(), app, false)
			if fault == "occupied destination" {
				if ErrorCode(err) != windowsUnownedContent || string(cdcRead(t, filepath.Join(app, added))) != "user file" {
					t.Fatalf("unowned path not protected: %v", err)
				}
				return
			}
			cdcOK(t, err)
			for _, name := range want {
				b := afterFiles[name]
				id := cdcID(b)
				if name == core && fault == "tamper" {
					b = []byte("bad binary")
				}
				cdcPut(t, filepath.Join(store, id), b)
			}
			err = p.stageWindowsCDC(t.Context(), store, stage)
			if fault == "tamper" || fault == "unsafe" {
				if err == nil {
					t.Fatal("accepted unsafe or altered staging content")
				}
				if _, err := os.Lstat(filepath.Join(stage, "outside")); !os.IsNotExist(err) {
					t.Fatal("archive escaped staging")
				}
				return
			}
			cdcOK(t, err)
			for _, name := range want {
				if !bytes.Equal(cdcRead(t, stagedWindowsFile(stage, "new-", name)), afterFiles[name]) {
					t.Fatal("wrong staged content", name)
				}
			}
			if _, err := os.Stat(stagedWindowsFile(stage, "new-", untouched)); !os.IsNotExist(err) {
				t.Fatal("unchanged file staged")
			}
			python := filepath.Join(stage, "python")
			if revision == "v1" {
				if _, err := os.Lstat(python); !os.IsNotExist(err) {
					t.Fatal("expanded unchanged dependencies")
				}
			} else {
				for rel, b := range expected {
					if !bytes.Equal(cdcRead(t, filepath.Join(python, rel)), b) {
						t.Fatal("not expanded before handoff", rel)
					}
				}
			}
			for name, b := range beforeFiles {
				if !bytes.Equal(cdcRead(t, filepath.Join(app, name)), b) {
					t.Fatal("running installation mutated", name)
				}
			}
		})
	}
}
