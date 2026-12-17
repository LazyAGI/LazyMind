package desktopupdate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The same signed spelling can denote the intended image on one volume
// and a distinct executable on another. Only the former can share a check.
func TestWindowsStartupImageCaseAlias(t *testing.T) {
	f := newInstalledManifestFixture(t)
	cfg := f.policy.config
	cfg.ReleaseID, cfg.Version = "windows-amd64-1.1.0", "1.1.0"
	for _, file := range f.manifest["files"].([]map[string]any) {
		name := file["path"].(string)
		if name != "LazyMindApp.exe" {
			continue
		}
		twin := strings.ToLower(name)
		file["path"] = twin
		f.writeFile(t, twin, []byte("installed fixture: "+name))
		actual := filepath.Join(f.root, name)
		signed := filepath.Join(f.root, twin)
		a, err := os.Stat(actual)
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.Stat(signed)
		if err != nil {
			t.Fatal(err)
		}
		same := os.SameFile(a, b)
		raw := f.envelope(t, f.policy.private)
		err = VerifyWindowsStartupProvider(t.Context(), f.root, raw, cfg, digestBytes(raw))
		if (err == nil) != same || SameWindowsStartupFile(actual, signed) != same {
			t.Fatalf("case alias accepted inconsistently with file identity: same=%t err=%v", same, err)
		}
		t.Logf("case aliases resolve to the same file: %t", same)
		return
	}
	t.Fatal("missing Electron image in fixture")
}
