//go:build !lazymind_unsigned_test

package desktopupdate

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func cdcOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func cdcGzip(t *testing.T, value any) []byte {
	t.Helper()
	var encoded bytes.Buffer
	w := gzip.NewWriter(&encoded)
	cdcOK(t, json.NewEncoder(w).Encode(value))
	cdcOK(t, w.Close())
	return encoded.Bytes()
}

func cdcZIP(t *testing.T, paths []string, values map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	for _, name := range paths {
		w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		cdcOK(t, err)
		_, err = w.Write(values[name])
		cdcOK(t, err)
	}
	cdcOK(t, z.Close())
	return buf.Bytes()
}

func cdcFixtureIndex(t *testing.T, f *transferFixture, files map[string][]byte) []byte {
	t.Helper()
	target := f.policy["releases"].([]any)[1].(map[string]any)
	pkg := target["package"].(map[string]any)
	pkg["unpackedBytes"] = 1 << 20
	m := CDCManifest{Version: 1, Platform: f.config.Platform, Arch: f.config.Arch, TargetReleaseID: "r2", TargetPackageSHA256: pkg["sha256"].(string), Chunks: map[string]CDCSpan{}}
	for name, body := range files {
		hash := cdcID(body)
		pack := cdcZlib(t, body)
		id := cdcID(pack)
		f.files["/packs/"+id+".pack"] = pack
		m.Chunks[hash] = CDCSpan{Pack: id, PackSize: int64(len(pack)), Length: int64(len(pack)), Size: int64(len(body))}
		m.Files = append(m.Files, CDCFile{Path: name, SHA256: hash, Size: int64(len(body)), Chunks: []string{hash}})
	}
	_, err := m.Validate()
	cdcOK(t, err)
	index := cdcGzip(t, m)
	f.files["/releases/r2/cdc-manifest.json.gz"] = index
	return index
}

func cdcFixtureFeed(t *testing.T, f *transferFixture, slot int, index []byte, fields map[string]any) []byte {
	t.Helper()
	release := f.policy["releases"].([]any)[slot].(map[string]any)
	url := "/releases/" + release["releaseId"].(string) + "/feed.json"
	fields["cdc"] = map[string]any{"version": 1, "size": len(index), "sha256": cdcID(index)}
	feed, err := json.Marshal(fields)
	cdcOK(t, err)
	f.files[url] = feed
	release["feed"] = map[string]any{"url": f.server.URL + url, "size": len(feed), "sha256": cdcID(feed)}
	return feed
}

const cdcRecipeURL = "/releases/r2/cdc-mac-install.json.gz"

func cdcMacFixture(t *testing.T, fault string) (*transferFixture, string, []byte, []byte) {
	t.Helper()
	f := newTransferFixtureForPolicy(t, newV2PolicyFixture(t, false))
	runtime := filepath.Join(t.TempDir(), "LazyMind.app", "Contents", "Resources", "runtime")
	cdcOK(t, os.MkdirAll(runtime, 0700))
	cdcOK(t, os.WriteFile(filepath.Join(runtime, "core"), []byte("original core"), 0600))
	name := "Contents/Resources/runtime/core"
	payload := []byte("updated test binary, never run")
	second := "Contents/Resources/app.asar"
	frontend := []byte("second file, different length and offset")
	index := cdcFixtureIndex(t, f, map[string][]byte{name: payload, second: frontend})
	entry, other := "LazyMind.app/"+name, "LazyMind.app/"+second
	archive := cdcZIP(t, []string{entry, other}, map[string][]byte{entry: payload, other: frontend})
	at := bytes.Index(archive, payload)
	layout := bytes.Replace(archive, payload, nil, 1)
	nextAt := bytes.Index(layout, frontend)
	if at <= 0 || nextAt <= at {
		t.Fatal("invalid recipe offsets")
	}
	layout = bytes.Replace(layout, frontend, nil, 1)
	hash := cdcID(archive)
	if fault == "zip hash" {
		hash = cdcID([]byte("another zip"))
	}
	if fault == "path" {
		name = "../other"
	}
	recipe := cdcGzip(t, map[string]any{"size": len(archive), "sha256": hash, "layout": cdcZlib(t, layout),
		"files": []any{map[string]any{"path": name, "at": at, "size": len(payload)}, map[string]any{"path": second, "at": nextAt, "size": len(frontend)}}})
	cdcFixtureFeed(t, f, 1, index, map[string]any{"macInstall": map[string]any{"size": len(recipe), "sha256": cdcID(recipe)}})
	if fault == "recipe" {
		recipe[len(recipe)-1] ^= 1
	}
	f.files[cdcRecipeURL] = recipe
	return f, runtime, index, archive
}

func assertCDCWire(t *testing.T, receipt DownloadReceipt, d Decision, index, archive []byte) {
	t.Helper()
	raw, err := json.Marshal(receipt)
	cdcOK(t, err)
	var wire map[string]any
	cdcOK(t, json.Unmarshal(raw, &wire))
	c, _ := wire["cdc"].(map[string]any)
	pinned := func(key string, b []byte) bool {
		v, _ := c[key].(map[string]any)
		return v["sha256"] == cdcID(b) && v["size"] == float64(len(b))
	}
	if c["sourceReleaseId"] != d.Source.ID || c["targetPackageSHA256"] != d.Next.Package.SHA256 || !pinned("manifest", index) ||
		wire["status"] != "downloaded" || wire["releaseId"] != d.Next.ID || wire["version"] != d.Next.Version || wire["fileDelta"] != nil ||
		wire["packagePath"] != receipt.PackagePath || wire["policySequence"] != float64(d.PolicySequence) || wire["policyDigest"] != d.PolicyDigest ||
		wire["feedPath"] != filepath.Join(filepath.Dir(receipt.PackagePath), d.Next.Feed.SHA256+".feed.json") ||
		(archive != nil && !pinned("macPackage", archive)) || (archive == nil && (c["macPackage"] != nil || wire["installedManifestPath"] != receipt.InstalledManifestPath)) {
		t.Fatalf("invalid CDC receipt: %s", raw)
	}
}

func TestCDCNativeProof(t *testing.T) {
	for _, platform := range []string{"windows", "darwin"} {
		t.Run(platform, func(t *testing.T) {
			var f *transferFixture
			var index, body []byte
			var suffix string
			if platform == "windows" {
				f = newWindowsManifestDownloadFixture(t)
				index = cdcFixtureIndex(t, f, map[string][]byte{"resources/app.asar": []byte("new frontend")})
				cdcFixtureFeed(t, f, 1, index, cdcWindowsFeed(f, 1))
				body, suffix = index, ".cdc-manifest.json.gz"
			} else {
				f, _, index, body = cdcMacFixture(t, "")
				suffix = ".mac.zip"
			}
			d, err := Discover(t.Context(), f.config, f.state, f.root, f.server.Client(), policyTime)
			cdcOK(t, err)
			if d.Status != "direct" || d.Source == nil || d.Edge == nil || d.Next.ID != "r2" {
				t.Fatal(d)
			}
			cache := DownloadCacheDirectory(f.root, f.config)
			cdcOK(t, os.MkdirAll(cache, 0700))
			put := func(raw []byte, ext string) string {
				name := filepath.Join(cache, cdcID(raw)+ext)
				cdcOK(t, os.WriteFile(name, raw, 0600))
				return name
			}
			feed := put(f.files["/releases/r2/feed.json"], ".feed.json")
			manifest := put(index, ".cdc-manifest.json.gz")
			var recipe string
			if platform == "darwin" {
				recipe = put(f.files[cdcRecipeURL], ".cdc-mac-install.json.gz")
			}
			path := put(body, suffix)
			verify := func(d Decision, path string) error { return VerifyDelivery(t.Context(), f.root, f.config, d, path) }
			cdcOK(t, verify(d, path))
			if !IsFileDeltaDelivery(path) {
				t.Fatal("lost native incremental recovery route")
			}
			for _, fault := range []string{"foreign cache", "foreign digest", "target", "source", "bridge", "edge", "feed", "index", "recipe", "body"} {
				if fault == "recipe" && recipe == "" {
					continue
				}
				t.Run(fault, func(t *testing.T) {
					changed, src, target := d, *d.Source, *d.Next
					changed.Source, changed.Next = &src, &target
					candidate := path
					var corrupt string
					switch fault {
					case "foreign cache":
						candidate = filepath.Join(t.TempDir(), filepath.Base(path))
						cdcOK(t, os.WriteFile(candidate, body, 0600))
					case "foreign digest":
						candidate = put([]byte("attacker payload"), suffix)
					case "target":
						target.Package.SHA256 = cdcID([]byte("changed package"))
					case "source":
						src.ID = "r0"
					case "bridge":
						changed.Status = "bridge"
					case "edge":
						changed.Edge = nil
					case "feed":
						corrupt = feed
					case "index":
						corrupt = manifest
					case "recipe":
						corrupt = recipe
					case "body":
						corrupt = path
					}
					if corrupt != "" {
						original, err := os.ReadFile(corrupt)
						cdcOK(t, err)
						t.Cleanup(func() { cdcOK(t, os.WriteFile(corrupt, original, 0600)) })
						wrong := bytes.Clone(original)
						wrong[len(wrong)-1] ^= 1
						cdcOK(t, os.WriteFile(corrupt, wrong, 0600))
					}
					if verify(changed, candidate) == nil {
						t.Fatal("accepted unbound CDC delivery")
					}
				})
			}
			cdcOK(t, verify(d, path))
		})
	}
}

func cdcWindowsFeed(f *transferFixture, slot int) map[string]any {
	r := f.policy["releases"].([]any)[slot].(map[string]any)
	return map[string]any{"windowsInventory": map[string]any{"version": 1, "targetReleaseId": r["releaseId"],
		"targetPackageSHA256": r["package"].(map[string]any)["sha256"], "emptyDirectories": []string{}},
		"windowsUninstaller": map[string]any{"size": 3, "sha256": cdcID([]byte("old"))}}
}
