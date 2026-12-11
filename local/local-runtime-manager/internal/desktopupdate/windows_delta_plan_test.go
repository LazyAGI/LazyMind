package desktopupdate

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func deltaTestEntry(name, content string) installedManifestEntry {
	h := sha256.Sum256([]byte(content))
	return installedManifestEntry{name, int64(len(content)), hex.EncodeToString(h[:])}
}

func TestWindowsDeltaPlanUsesBothSignedTrees(t *testing.T) {
	old := deltaTestEntry("payload/old.bin", "old")
	current := deltaTestEntry("payload/current.bin", "current")
	python := deltaTestEntry(windowsPythonArchive, "original")
	manifest := Artifact{Size: 1, SHA256: deltaTestEntry("manifest", "x").SHA256}
	before, err := windowsDeltaTreeFor([]installedManifestEntry{old, python}, manifest, nil)
	if err != nil {
		t.Fatal(err)
	}
	after, err := windowsDeltaTreeFor([]installedManifestEntry{current, python}, manifest, []string{"empty"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, extraMember, remove string
		skip                      bool
		want                      string
	}{
		{name: "replace", remove: old.Path}, {name: "outside installation", remove: "../user", want: "delta_archive_invalid"},
		{name: "unexpected body", remove: old.Path, extraMember: "files/user-file", want: "delta_archive_invalid"},
		{name: "unsigned historical empty directory", remove: "legacy-empty", want: windowsUnownedContent},
		{name: "missing changed file", remove: old.Path, skip: true, want: "delta_archive_invalid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "delta.zip")
			f, err := os.Create(file)
			if err != nil {
				t.Fatal(err)
			}
			z := zip.NewWriter(f)
			write := func(name string, body []byte) {
				w, err := z.Create(name)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := w.Write(body); err != nil {
					t.Fatal(err)
				}
			}
			entries := []map[string]string{{"type": "directory", "path": "empty"}}
			if !tc.skip {
				entries = append(entries, map[string]string{"type": "file", "path": current.Path, "sha256": current.SHA256})
				write("files/"+current.Path, []byte("current"))
			}
			header, err := json.Marshal(map[string]any{"entries": entries, "remove": []string{tc.remove}})
			if err != nil {
				t.Fatal(err)
			}
			write("delta.json", header)
			if tc.extraMember != "" {
				write(tc.extraMember, []byte("x"))
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
			archive, err := zip.OpenReader(file)
			if err != nil {
				t.Fatal(err)
			}
			defer archive.Close()
			p, err := readWindowsDeltaPlan(t.Context(), archive, before, after)
			if tc.want != "" {
				if ErrorCode(err) != tc.want {
					t.Fatalf("got %v, want %s", err, tc.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(p.write, []string{current.Path}) || !slices.Equal(p.unlink, []string{old.Path}) || !slices.Equal(p.mkdir, []string{"empty"}) {
				t.Fatalf("unexpected plan: %+v", p)
			}
		})
	}
}

func TestWindowsDeltaDirectoryPreflightRejectsUnownedContent(t *testing.T) {
	app := t.TempDir()
	e := deltaTestEntry("old/nested/program", "signed")
	p := windowsDeltaPlan{before: windowsDeltaTree{files: map[string]installedManifestEntry{e.Path: e}, dirs: map[string]bool{"old": true, "old/nested": true}}, after: windowsDeltaTree{}, rmdir: []string{"old/nested", "old"}}
	if err := os.MkdirAll(filepath.Join(app, "old", "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, filepath.FromSlash(e.Path)), []byte("signed"), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		err := p.checkRemovedDirectories(t.Context(), app)
		if want == "" && err != nil || want != "" && ErrorCode(err) != want {
			t.Fatalf("wanted %q, got %v", want, err)
		}
	}
	check("")
	for _, name := range []string{"old/local.db", "old/nested/local.db"} {
		file := filepath.Join(app, filepath.FromSlash(name))
		if err := os.WriteFile(file, []byte("user"), 0600); err != nil {
			t.Fatal(err)
		}
		check(windowsUnownedContent)
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(app, filepath.FromSlash(e.Path)), []byte("edited"), 0600); err != nil {
		t.Fatal(err)
	}
	check("installed_manifest_file")
	// A partial installation may already have removed a signed member.
	if err := os.Remove(filepath.Join(app, filepath.FromSlash(e.Path))); err != nil {
		t.Fatal(err)
	}
	check("")
}

func TestWindowsDeltaTargetOnlyNamesRemainUntouched(t *testing.T) {
	app := t.TempDir()
	e := deltaTestEntry("incoming.bin", "same bytes")
	p := windowsDeltaPlan{before: windowsDeltaTree{}, after: windowsDeltaTree{dirs: map[string]bool{"new-dir": true}, files: map[string]installedManifestEntry{e.Path: e}}, write: []string{e.Path}, mkdir: []string{"new-dir"}}
	check := func(replay bool, want string) {
		t.Helper()
		err := p.checkWindowsDestinations(t.Context(), app, replay)
		if err != nil && ErrorCode(err) != want || err == nil && want != "" {
			t.Fatalf("wanted %q, got %v", want, err)
		}
	}
	check(false, "")
	occupied := filepath.Join(app, e.Path)
	if err := os.WriteFile(occupied, []byte("same bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	check(false, windowsUnownedContent)
	check(true, "")
	if err := os.WriteFile(occupied, []byte("user content"), 0600); err != nil {
		t.Fatal(err)
	}
	check(true, windowsUnownedContent)
	if err := os.Remove(occupied); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(app, "new-dir")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	check(false, windowsUnownedContent)
	check(true, "")
	user := filepath.Join(dir, "private.db")
	if err := os.WriteFile(user, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	check(true, windowsUnownedContent)
	raw, err := os.ReadFile(user)
	if err != nil || string(raw) != "untouched" {
		t.Fatal("unowned data changed", err)
	}
}

func TestWindowsDeltaAdmitsOnlySourceOwnedShapeChanges(t *testing.T) {
	for _, tc := range []struct {
		name, oldFile, newFile       string
		createDirs, remove, oldEmpty []string
		foreign                      string
	}{
		{"file becomes directory", "slot", "slot/sub/item", []string{"slot", "slot/sub"}, nil, nil, ""},
		{"directory becomes file", "slot/nested/item", "slot", nil, []string{"slot/nested/item", "slot/nested", "slot/empty"}, []string{"slot/empty"}, "slot/local.db"},
		{"directory spelling changes", "Old/nested/item", "old/nested/item", []string{"old", "old/nested"}, []string{"Old/nested/item", "Old/nested", "Old"}, nil, "Old/nested/local.db"},
		{"file spelling changes", "Former.bin", "former.bin", nil, []string{"Former.bin"}, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			app := filepath.Join(dir, "install")
			python := deltaTestEntry(windowsPythonArchive, "unchanged")
			old, newEntry := deltaTestEntry(tc.oldFile, "original"), deltaTestEntry(tc.newFile, "target")
			manifest := Artifact{Size: 1, SHA256: deltaTestEntry("manifest", "x").SHA256}
			before, err := windowsDeltaTreeFor([]installedManifestEntry{old, python}, manifest, tc.oldEmpty)
			if err != nil {
				t.Fatal(err)
			}
			after, err := windowsDeltaTreeFor([]installedManifestEntry{newEntry, python}, manifest, nil)
			if err != nil {
				t.Fatal(err)
			}
			var entries []map[string]string
			for _, d := range tc.createDirs {
				entries = append(entries, map[string]string{"type": "directory", "path": d})
			}
			entries = append(entries, map[string]string{"type": "file", "path": newEntry.Path, "sha256": newEntry.SHA256})
			archive := windowsDeltaFixtureZIP(t, entries, tc.remove, map[string]string{newEntry.Path: "target"})
			p, err := readWindowsDeltaPlan(t.Context(), archive, before, after)
			if err != nil || !p.requiresFull {
				t.Fatalf("expected a full-install shape change: %v %+v", err, p)
			}
			for name := range before.dirs {
				if err := os.MkdirAll(filepath.Join(app, filepath.FromSlash(name)), 0700); err != nil {
					t.Fatal(err)
				}
			}
			write := func(name, body string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(app, filepath.FromSlash(name)), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write(old.Path, "original")
			write(windowsManifestName, "x")
			write(windowsPythonArchive, "unchanged")
			uninstaller := deltaTestEntry(windowsUninstallerName, "known NSIS bytes")
			p.uninstaller = &uninstaller
			p.registeredUninstaller = func(string, string) (func(), error) { return func() {}, nil }
			write(windowsUninstallerName, "known NSIS bytes")
			if err := p.checkWindowsDestinations(t.Context(), app, false); err != nil {
				t.Fatalf("authenticated source was treated as a collision: %v", err)
			}
			write(old.Path, "tampered")
			if err := p.checkWindowsDestinations(t.Context(), app, false); ErrorCode(err) != windowsUnownedContent {
				t.Fatalf("unverified predecessor permitted NSIS: %v", err)
			}
			write(old.Path, "original")
			started, marked, stopped := 0, 0, 0
			tryStart := func() error {
				return p.startGuardedWindowsInstaller(t.Context(), app, func(err error) error { stopped++; return err }, func() error { marked++; return nil }, func() error {
					if marked != started+1 {
						t.Fatal("started before durable marker")
					}
					started++
					return nil
				})
			}
			if err := tryStart(); err != nil || started != 1 || stopped != 0 {
				t.Fatalf("legitimate full installer rejected: %v", err)
			}
			if tc.foreign != "" {
				write(tc.foreign, "private")
				if err := p.checkWindowsDestinations(t.Context(), app, false); ErrorCode(err) != windowsUnownedContent {
					t.Fatalf("extra content permitted NSIS: %v", err)
				}
				if err := tryStart(); ErrorCode(err) != windowsUnownedContent || started != 1 || marked != 1 || stopped != 1 {
					t.Fatalf("late private data passed native start: %v (%d,%d,%d)", err, started, marked, stopped)
				}
				raw, err := os.ReadFile(filepath.Join(app, filepath.FromSlash(tc.foreign)))
				if err != nil || string(raw) != "private" {
					t.Fatal("foreign bytes changed", err)
				}
			}
			if strings.EqualFold(old.Path, newEntry.Path) && old.Path != newEntry.Path {
				if _, err := os.Lstat(filepath.Join(app, filepath.FromSlash(newEntry.Path))); errors.Is(err, os.ErrNotExist) {
					if err := os.MkdirAll(filepath.Dir(filepath.Join(app, filepath.FromSlash(newEntry.Path))), 0700); err != nil {
						t.Fatal(err)
					}
					write(newEntry.Path, "other file")
					if err := p.checkWindowsDestinations(t.Context(), app, false); ErrorCode(err) != windowsUnownedContent {
						t.Fatalf("distinct case-sensitive twin inherited source ownership: %v", err)
					}
				}
			}
		})
	}
}

func windowsDeltaFixtureZIP(t *testing.T, entries []map[string]string, remove []string, bodies map[string]string) *zip.ReadCloser {
	t.Helper()
	name := filepath.Join(t.TempDir(), "changes.zip")
	file, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(file)
	header, err := z.Create("delta.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.NewEncoder(header).Encode(map[string]any{"entries": entries, "remove": remove}); err != nil {
		t.Fatal(err)
	}
	for member, body := range bodies {
		f, err := z.Create("files/" + member)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(f, body); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	reader, err := zip.OpenReader(name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reader.Close() })
	return reader
}

func TestWindowsDeltaEmptyDirectoryRemovalNeedsBoundHistoricalFeed(t *testing.T) {
	cache := t.TempDir()
	app := t.TempDir()
	source := Release{ID: "source", Package: Artifact{SHA256: strings.Repeat("a", 64)}}
	save := func(id, digest string, empty any) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"fileDelta": map[string]any{"version": 1, "targetReleaseId": id, "targetPackageSHA256": digest, "emptyDirectories": empty}})
		if err != nil {
			t.Fatal(err)
		}
		hash := sha256.Sum256(raw)
		source.Feed = Artifact{SHA256: hex.EncodeToString(hash[:]), Size: int64(len(raw))}
		if err := os.WriteFile(filepath.Join(cache, source.Feed.SHA256+".feed.json"), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range []struct {
		id, hash string
		dirs     any
	}{{"different", source.Package.SHA256, []string{"old-empty"}}, {source.ID, strings.Repeat("b", 64), []string{"old-empty"}}, {source.ID, source.Package.SHA256, nil}} {
		save(m.id, m.hash, m.dirs)
		if _, err := signedWindowsDeltaInventory(t.Context(), cache, &source); ErrorCode(err) != "delta_index_invalid" {
			t.Fatalf("invalid historical evidence accepted: %v", err)
		}
	}
	save(source.ID, source.Package.SHA256, []string{"old-empty"})
	empty, err := signedWindowsDeltaInventory(t.Context(), cache, &source)
	if err != nil {
		t.Fatal(err)
	}
	manifest := Artifact{Size: 1, SHA256: deltaTestEntry("manifest", "x").SHA256}
	files := []installedManifestEntry{deltaTestEntry(windowsPythonArchive, "unchanged")}
	before, err := windowsDeltaTreeFor(files, manifest, empty.directories)
	if err != nil {
		t.Fatal(err)
	}
	after, err := windowsDeltaTreeFor(files, manifest, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := readWindowsDeltaPlan(t.Context(), windowsDeltaFixtureZIP(t, nil, []string{"old-empty"}, nil), before, after)
	if err != nil || p.requiresFull || !slices.Equal(p.rmdir, []string{"old-empty"}) {
		t.Fatalf("authorized empty directory not admitted: %v %+v", err, p)
	}
	d := filepath.Join(app, "old-empty")
	if err := os.Mkdir(d, 0700); err != nil {
		t.Fatal(err)
	}
	if err := p.checkWindowsDestinations(t.Context(), app, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(d, "local.db"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := p.checkWindowsDestinations(t.Context(), app, false); ErrorCode(err) != windowsUnownedContent {
		t.Fatalf("source empty directory now contains a user file: %v", err)
	}
}

func TestGuardedWindowsFullTreeProtectsUnchangedDirectory(t *testing.T) {
	dir := t.TempDir()
	unchanged := deltaTestEntry("stable/config.db", "release data")
	slot := deltaTestEntry("slot", "old slot")
	newSlot := deltaTestEntry("slot/item", "new slot")
	var archiveBytes bytes.Buffer
	zipper := zip.NewWriter(&archiveBytes)
	member, err := zipper.Create("runtimes/python/python.exe")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(member, "signed python"); err != nil {
		t.Fatal(err)
	}
	if err := zipper.Close(); err != nil {
		t.Fatal(err)
	}
	python := deltaTestEntry(windowsPythonArchive, archiveBytes.String())
	manifest := Artifact{Size: 1, SHA256: deltaTestEntry("manifest", "m").SHA256}
	before, err := windowsDeltaTreeFor([]installedManifestEntry{unchanged, slot, python}, manifest, []string{"old-owned-empty"})
	if err != nil {
		t.Fatal(err)
	}
	after, err := windowsDeltaTreeFor([]installedManifestEntry{unchanged, newSlot, python}, manifest, []string{"old-owned-empty"})
	if err != nil {
		t.Fatal(err)
	}
	z := windowsDeltaFixtureZIP(t, []map[string]string{{"type": "directory", "path": "slot"}, {"type": "file", "path": newSlot.Path, "sha256": newSlot.SHA256}}, nil, map[string]string{newSlot.Path: "new slot"})
	p, err := readWindowsDeltaPlan(t.Context(), z, before, after)
	if err != nil || !p.requiresFull {
		t.Fatal(p, err)
	}
	p.sourceVersion = "1.0.0"
	uninstaller := deltaTestEntry(windowsUninstallerName, "sealed NSIS tool")
	p.uninstaller = &uninstaller
	registered := true
	p.registeredUninstaller = func(app, version string) (func(), error) {
		if app != dir || version != p.sourceVersion || !registered {
			return nil, errors.New("not registered")
		}
		return func() {}, nil
	}
	for name := range before.dirs {
		if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(name)), 0700); err != nil {
			t.Fatal(err)
		}
	}
	put := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put(unchanged.Path, "release data")
	put(slot.Path, "old slot")
	put(python.Path, archiveBytes.String())
	put(windowsManifestName, "m")
	put(windowsUninstallerName, "sealed NSIS tool")
	if err := p.checkWindowsGuardedFiles(t.Context(), dir); err != nil {
		t.Fatalf("clean preparation rejected: %v", err)
	}
	handOff := func(want bool) {
		t.Helper()
		var stopped, marked, started bool
		err := p.startGuardedWindowsInstaller(t.Context(), dir, func(e error) error { stopped = true; return e }, func() error { marked = true; return nil }, func() error { started = true; return nil })
		if want {
			if err != nil || stopped || !marked || !started {
				t.Fatalf("clean source did not start NSIS: %v", err)
			}
		} else if ErrorCode(err) != windowsUnownedContent || !stopped || marked || started {
			t.Fatalf("unsafe NSIS handoff: err=%v stopped=%t marked=%t started=%t", err, stopped, marked, started)
		}
	}
	handOff(true)
	const marker = ".lazymind-installed"
	put(marker, "")
	handOff(false) // An unregistered marker does not authorize deleting an extra file.
	p.storageMarker = marker
	handOff(true)
	put(marker, "unexpected data")
	handOff(false)
	put(marker, "")
	personal := filepath.Join(dir, "stable", "personal.db")
	put("stable/personal.db", "keep")
	if err := p.checkWindowsGuardedFiles(t.Context(), dir); ErrorCode(err) != windowsUnownedContent {
		t.Fatal("unguarded preparation", err)
	}
	handOff(false)
	if body, err := os.ReadFile(personal); err != nil || string(body) != "keep" {
		t.Fatal("personal.db changed", err)
	}
	if err := os.Remove(personal); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(dir, "stable", "unowned")
	if err := os.Mkdir(extra, 0700); err != nil {
		t.Fatal(err)
	}
	handOff(false)
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), extra); err == nil {
		handOff(false)
		if err := os.Remove(extra); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Link(filepath.Join(dir, "slot"), extra); err == nil {
		handOff(false)
		if err := os.Remove(extra); err != nil {
			t.Fatal(err)
		}
	}
	put("stable/config.db", "personal replacement")
	handOff(false)
	put("stable/config.db", "release data")
	put(windowsUninstallerName, "same size? no")
	handOff(false)
	put(windowsUninstallerName, "sealed NSIS tool")
	registered = false
	handOff(false)
	registered = true
	pyDir := filepath.Join(dir, "resources", "runtime", "runtimes", "python")
	if err := os.MkdirAll(pyDir, 0700); err != nil {
		t.Fatal(err)
	}
	put("resources/runtime/runtimes/python/python.exe", "signed python")
	handOff(true)
	put("resources/runtime/runtimes/python/personal.db", "keep")
	handOff(false)
	if err := os.Remove(filepath.Join(pyDir, "personal.db")); err != nil {
		t.Fatal(err)
	}
	put("resources/runtime/runtimes/python/python.exe", "tampered")
	handOff(false)
	put("resources/runtime/runtimes/python/python.exe", "signed python")
	p.uninstaller = nil
	handOff(false)
	p.historicalUninstaller = func(_ context.Context, entry installedManifestEntry) (bool, error) { return entry == uninstaller, nil }
	handOff(true)
}
