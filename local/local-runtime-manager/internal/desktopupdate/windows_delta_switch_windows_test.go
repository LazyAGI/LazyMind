package desktopupdate

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsDeltaOccupiedFileResumesWithoutRewritingInstalledTarget(t *testing.T) {
	dir := t.TempDir()
	app, stage := filepath.Join(dir, "app"), filepath.Join(dir, "stage")
	for _, d := range []string{app, stage} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	p := windowsDeltaPlan{before: windowsDeltaTree{files: map[string]installedManifestEntry{}}, after: windowsDeltaTree{files: map[string]installedManifestEntry{}}, write: []string{"a.bin", "b.bin"}, unlink: []string{"old.bin"}}
	put := func(file, body string) {
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range p.write {
		p.before.files[name] = deltaTestEntry(name, "old "+name)
		p.after.files[name] = deltaTestEntry(name, "new "+name)
		put(filepath.Join(app, name), "old "+name)
		put(stagedWindowsFile(stage, "new-", name), "new "+name)
	}
	p.before.files["old.bin"] = deltaTestEntry("old.bin", "old")
	put(filepath.Join(app, "old.bin"), "old")
	put(filepath.Join(app, "python-environment"), "keep")
	held, err := PinWindowsUpdatePath(filepath.Join(app, "b.bin"), false)
	if err != nil {
		t.Fatal(err)
	}
	err = p.installWindowsFiles(t.Context(), app, stage, true, new(bool))
	held()
	if err == nil {
		t.Fatal("occupied destination accepted")
	}
	unchanged, err := os.Stat(filepath.Join(app, "a.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := p.installWindowsFiles(t.Context(), app, stage, true, new(bool)); err != nil {
		t.Fatal(err)
	}
	stat, err := os.Stat(filepath.Join(app, "a.bin"))
	if err != nil || !os.SameFile(stat, unchanged) {
		t.Fatal("completed file rewritten", err)
	}
	for _, name := range p.write {
		b, err := os.ReadFile(filepath.Join(app, name))
		if err != nil || string(b) != "new "+name {
			t.Fatal(name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(app, "old.bin")); !os.IsNotExist(err) {
		t.Fatal("removed file remains", err)
	}
	b, err := os.ReadFile(filepath.Join(app, "python-environment"))
	if err != nil || string(b) != "keep" {
		t.Fatal("unmanaged environment changed", err)
	}
}

func TestWindowsDeltaRechecksRemovedDirectoryBeforeAnyReplacement(t *testing.T) {
	dir := t.TempDir()
	app, stage := filepath.Join(dir, "app"), filepath.Join(dir, "stage")
	if err := os.MkdirAll(filepath.Join(app, "obsolete"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	source := deltaTestEntry("a.bin", "source")
	target := deltaTestEntry("a.bin", "target")
	p := windowsDeltaPlan{
		before: windowsDeltaTree{files: map[string]installedManifestEntry{"a.bin": source}, dirs: map[string]bool{"obsolete": true}},
		after:  windowsDeltaTree{files: map[string]installedManifestEntry{"a.bin": target}},
		write:  []string{"a.bin"}, rmdir: []string{"obsolete"},
	}
	put := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(app, "a.bin"), "source")
	put(stagedWindowsFile(stage, "new-", "a.bin"), "target")
	if err := p.checkRemovedDirectories(t.Context(), app); err != nil {
		t.Fatal(err)
	}
	put(filepath.Join(app, "obsolete", "added-after-download"), "local")
	if err := p.checkWindowsDestinations(t.Context(), app, false); ErrorCode(err) != windowsUnownedContent {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(app, "a.bin"))
	if err != nil || string(raw) != "source" {
		t.Fatal("partially switched installation", err)
	}
}
