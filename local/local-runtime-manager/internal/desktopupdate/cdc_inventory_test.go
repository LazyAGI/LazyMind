package desktopupdate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCDCWindowsInstalledSourceInventory(t *testing.T) {
	for _, fault := range []string{"valid", "mixed", "release", "package", "missing directories", "standalone full", "invalid cdc", "legacy only", "modified feed"} {
		t.Run(fault, func(t *testing.T) {
			cache := t.TempDir()
			source := Release{ID: "r100", Platform: "windows", Arch: "amd64", UpdaterProtocol: 2, Package: Artifact{SHA256: strings.Repeat("b", 64)}}
			inventory := map[string]any{"version": 1, "targetReleaseId": source.ID, "targetPackageSHA256": source.Package.SHA256, "emptyDirectories": []string{"resources/empty"}}
			feed := map[string]any{"cdc": map[string]any{"version": 1, "size": 500, "sha256": strings.Repeat("d", 64)}, "windowsInventory": inventory,
				"windowsUninstaller": map[string]any{"size": 42, "sha256": strings.Repeat("f", 64)}}
			switch fault {
			case "mixed":
				feed["fileDelta"] = inventory
			case "release":
				inventory["targetReleaseId"] = "r1"
			case "package":
				inventory["targetPackageSHA256"] = strings.Repeat("c", 64)
			case "missing directories":
				delete(inventory, "emptyDirectories")
			case "invalid cdc":
				feed["cdc"] = nil
			case "legacy only":
				delete(feed, "windowsInventory")
				delete(feed, "cdc")
				feed["fileDelta"] = inventory
			case "standalone full":
				delete(feed, "cdc")
			}
			raw, err := json.Marshal(feed)
			if err != nil {
				t.Fatal(err)
			}
			raw = append(raw, '\n')
			source.Feed = Artifact{SHA256: cdcID(raw), Size: int64(len(raw))}
			if fault == "modified feed" {
				raw[len(raw)-1] = ' '
			}
			if err := os.WriteFile(filepath.Join(cache, source.Feed.SHA256+".feed.json"), raw, 0600); err != nil {
				t.Fatal(err)
			}
			got, err := signedWindowsDeltaInventory(t.Context(), cache, &source)
			if fault != "valid" && fault != "standalone full" {
				if err == nil {
					t.Fatal("accepted unbound or ambiguous source inventory")
				}
				return
			}
			if err != nil || !slices.Equal(got.directories, []string{"resources/empty"}) || got.uninstaller == nil ||
				got.uninstaller.Size != 42 || got.uninstaller.SHA256 != strings.Repeat("f", 64) {
				t.Fatalf("missing signed Windows inventory: %+v, %v", got, err)
			}
		})
	}
}
