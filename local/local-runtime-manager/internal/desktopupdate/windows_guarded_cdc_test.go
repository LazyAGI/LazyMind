//go:build !lazymind_unsigned_test

package desktopupdate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestMacRejectsWindowsCDCWithoutFullFallback(t *testing.T) {
	f, runtime, index, _ := cdcMacFixture(t, "")
	feed, err := json.Marshal(map[string]any{"windowsCDC": map[string]any{
		"index": map[string]any{"version": 1, "size": len(index), "sha256": cdcID(index)},
	}})
	cdcOK(t, err)
	const url = "/releases/r2/feed.json"
	f.files[url] = feed
	f.policy["releases"].([]any)[1].(map[string]any)["feed"] = map[string]any{"url": f.server.URL + url, "size": len(feed), "sha256": cdcID(feed)}
	r, err := DownloadForDesktop(t.Context(), f.config, f.state, f.root, "r2", f.server.Client(), policyTime, nil, true, runtime)
	if ErrorCode(err) != "delta_index_invalid" || r.PackagePath != "" || f.packageRequests.Load() != 0 {
		t.Fatalf("Windows feed on macOS: %v, package requests=%d", err, f.packageRequests.Load())
	}
}

// The same signed target must remain a complete installer to old updaters.
// Current updaters must recognize its index both on download and on restart.
func TestWindowsGuardedCDCFeed(t *testing.T) {
	for _, fault := range []string{"valid", "two indexes", "two python pins", "empty extension", "bad index", "bad python", "mac recipe", "tampered"} {
		t.Run(fault, func(t *testing.T) {
			f := newWindowsManifestDownloadFixture(t)
			index := cdcFixtureIndex(t, f, map[string][]byte{"resources/app.asar": []byte("new UI")})
			fields := cdcWindowsFeed(f, 1)
			python := cdcID([]byte("python inventory"))
			pin := map[string]any{"version": 1, "size": len(index), "sha256": cdcID(index)}
			ext := map[string]any{"index": pin, "pythonSHA256": python}
			fields["windowsCDC"] = ext
			switch fault {
			case "two indexes":
				fields["cdc"] = pin
			case "two python pins":
				fields["windowsPythonSHA256"] = python
			case "empty extension":
				fields["windowsCDC"] = nil
			case "bad index":
				pin["size"] = 0
			case "bad python":
				ext["pythonSHA256"] = "bad"
			case "mac recipe":
				fields["macInstall"] = map[string]any{"sha256": python, "size": 10}
			}
			raw, err := json.Marshal(fields)
			cdcOK(t, err)
			const url = "/releases/r2/feed.json"
			f.files[url] = raw
			f.policy["releases"].([]any)[1].(map[string]any)["feed"] = map[string]any{"url": f.server.URL + url, "size": len(raw), "sha256": cdcID(raw)}
			d, err := Discover(t.Context(), f.config, f.state, f.root, f.server.Client(), policyTime)
			cdcOK(t, err)
			if d.Status != "direct" || d.Next.ID != "r2" {
				t.Fatal(d.Status)
			}
			cache := DownloadCacheDirectory(f.root, f.config)
			cdcOK(t, os.MkdirAll(cache, 0700))
			path := filepath.Join(cache, cdcID(index)+cdcManifestSuffix)
			cdcOK(t, os.WriteFile(path, index, 0600))
			name := filepath.Join(cache, cdcID(raw)+".feed.json")
			if fault == "tampered" {
				raw = append([]byte(nil), raw...)
				raw[2] ^= 1
			}
			cdcOK(t, os.WriteFile(name, raw, 0600))
			feed, readErr := readDeliveryFeed(f.config, d, name)
			inv, invErr := signedWindowsDeltaInventory(t.Context(), cache, d.Next)
			got, proofErr := DeliveryArtifact(f.root, f.config, d, path)
			if fault != "valid" {
				if readErr == nil || invErr == nil || proofErr == nil {
					t.Fatalf("invalid signed input accepted: download=%v inventory=%v proof=%v", readErr, invErr, proofErr)
				}
				return
			}
			cdcOK(t, readErr)
			authorized, err := cdcIndex(f.config, d, feed.CDC)
			cdcOK(t, err)
			cdcOK(t, invErr)
			cdcOK(t, proofErr)
			if got.SHA256 != cdcID(index) || got.Size != int64(len(index)) || *authorized != got || inv.pythonPin != python || inv.uninstaller == nil {
				t.Fatal("lost authenticated index or ownership")
			}
		})
	}
}
