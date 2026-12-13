package desktopupdate

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestWindowsGuardedPythonOwnershipUsesOnlySignedOrRelocatedBytes(t *testing.T) {
	app := t.TempDir()
	res := filepath.Join(app, "resources", "runtime")
	if err := os.MkdirAll(res, 0700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(app, filepath.FromSlash(windowsPythonArchive))
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	config := "home = C:\\builder\\base\r\nbase-prefix = C:\\builder\\base\r\n"
	payload := map[string]string{"runtimes/python/base/python.exe": "real python", "runtimes/python/base/pkg.dll": "real DLL",
		"deps/python/algorithm/pyvenv.cfg": config, "deps/python/algorithm/Scripts/python.exe": "original launcher"}
	for rel, data := range payload {
		w, e := z.Create(rel)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = w.Write([]byte(data)); e != nil {
			t.Fatal(e)
		}
		file := filepath.Join(res, filepath.FromSlash(rel))
		if e = os.MkdirAll(filepath.Dir(file), 0700); e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(file, []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	sha := sha256.Sum256(raw)
	desc := installedManifestEntry{windowsPythonArchive, int64(len(raw)), hex.EncodeToString(sha[:])}
	home := filepath.Join(res, "runtimes", "python", "base")
	venv := filepath.Join(res, "deps", "python", "algorithm")
	check := func(rel, content string) {
		t.Helper()
		tree, e := windowsPythonOwnership(t.Context(), app, desc)
		if e != nil {
			t.Fatal(e)
		}
		entry := tree.files["resources/runtime/deps/python/algorithm/"+rel]
		digest := sha256.Sum256([]byte(content))
		if entry.SHA256 != hex.EncodeToString(digest[:]) || entry.Size != int64(len(content)) {
			t.Fatalf("%s: %+v", rel, entry)
		}
		if _, ok := tree.files["resources/runtime/deps/python/algorithm/personal.db"]; ok {
			t.Fatal("granted directory-wide ownership")
		}
	}
	if err := os.WriteFile(filepath.Join(venv, "personal.db"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	check("pyvenv.cfg", config)
	rewritten := fmt.Sprintf("home = %s\nbase-prefix = %s\n", home, home)
	if err := os.WriteFile(filepath.Join(venv, "pyvenv.cfg"), []byte(rewritten), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(venv, "Scripts", "python.exe"), []byte("real python"), 0600); err != nil {
		t.Fatal(err)
	}
	check("pyvenv.cfg", rewritten)
	check("Scripts/python.exe", "real python")
	check("Scripts/pkg.dll", "real DLL")
	desc.SHA256 = hex.EncodeToString(make([]byte, 32))
	if _, err := windowsPythonOwnership(t.Context(), app, desc); err == nil {
		t.Fatal("trusted a different archive")
	}
}
