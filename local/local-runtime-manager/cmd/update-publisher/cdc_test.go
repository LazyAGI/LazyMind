package main

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func contentID(body []byte) string { return fmt.Sprintf("%x", sha256.Sum256(body)) }

// Decode the public format independently of the production decoder.
type publishedCDC struct {
	Version                                              int
	TargetReleaseID, TargetPackageSHA256, Platform, Arch string
	Files                                                []struct {
		Path, SHA256 string
		Size         int
		Chunks       []string
	}
	Chunks map[string]struct {
		Pack                           string
		PackSize, Offset, Length, Size int
	}
}

func buildFixtureCDC(t *testing.T, plan map[string]any, valid bool) (string, publishedCDC) {
	t.Helper()
	dir := t.TempDir()
	input, output := filepath.Join(dir, "plan.json"), filepath.Join(dir, "out")
	data, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(input, data, 0600); err != nil {
		t.Fatal(err)
	}
	err = run([]string{"cdc", "--plan", input, "--output", output})
	name := filepath.Join(output, "cdc-manifest.json.gz")
	if !valid {
		if _, stat := os.Lstat(name); err == nil || !os.IsNotExist(stat) {
			t.Fatalf("invalid inputs produced a publishable manifest: %v, %v", err, stat)
		}
		return "", publishedCDC{}
	}
	if err != nil {
		t.Fatalf("build CDC: %v", err)
	}
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	z, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	raw, err = io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	var m publishedCDC
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if m.Version != 1 || m.TargetReleaseID != plan["targetReleaseId"] ||
		m.TargetPackageSHA256 != plan["targetPackageSHA256"] || m.Platform != plan["platform"] || m.Arch != plan["arch"] {
		t.Fatal("manifest not bound to the exact release")
	}
	return name, m
}

func TestCDCPublishOnlyNewContent(t *testing.T) {
	for _, platform := range []string{"windows", "darwin"} {
		t.Run(platform, func(t *testing.T) {
			dir := t.TempDir()
			root := filepath.Join(dir, "app")
			if err := os.MkdirAll(filepath.Join(root, "bin"), 0700); err != nil {
				t.Fatal(err)
			}
			other := filepath.Join(dir, "other")
			if err := os.Mkdir(other, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(other, "outside"), nil, 0600); err != nil {
				t.Fatal(err)
			}
			original := make([]byte, 4<<20)
			rand.NewChaCha8([32]byte{42}).Read(original)
			packs := map[string][]byte{}
			var previous map[string]any
			for _, id := range []string{"r1", "r100", "r101"} {
				body := original
				if id != "r1" {
					body = append([]byte("inserted prefix"), original...)
				}
				contents := map[string][]byte{"bin/core": body, "duplicate": body, "empty": {}}
				var files []map[string]any
				for _, path := range []string{"bin/core", "duplicate", "empty"} {
					if err := os.WriteFile(filepath.Join(root, path), contents[path], 0600); err != nil {
						t.Fatal(err)
					}
					files = append(files, map[string]any{"path": path, "size": len(contents[path]), "sha256": contentID(contents[path])})
				}
				plan := map[string]any{"root": root, "platform": platform, "arch": map[string]string{"darwin": "arm64", "windows": "amd64"}[platform],
					"targetReleaseId": id, "targetPackageSHA256": contentID([]byte("package-" + id)), "files": files}
				if previous != nil {
					plan["previous"] = []any{previous}
				}
				name, m := buildFixtureCDC(t, plan, true)
				raw, err := os.ReadFile(name)
				if err != nil {
					t.Fatal(err)
				}
				paths, err := filepath.Glob(filepath.Join(filepath.Dir(name), "packs", "*.pack"))
				if err != nil {
					t.Fatal(err)
				}
				added := 0
				for _, path := range paths {
					raw, err := os.ReadFile(path)
					key := contentID(raw)
					if err != nil || len(raw) == 0 || filepath.Base(path) != key+".pack" || packs[key] != nil {
						t.Fatal("new packs must be digest-named and unique", err)
					}
					packs[key] = raw
					added += len(raw)
				}
				switch id {
				case "r1":
					if added < len(body)*9/10 || added > len(body)*11/10 {
						t.Fatalf("first pack must store each unique byte once: %d", added)
					}
				case "r100":
					if added == 0 || added > len(body)/4 {
						t.Fatalf("small insert emitted %d bytes", added)
					}
				case "r101":
					if added != 0 {
						t.Fatal("an identical release emitted new packs")
					}
				}
				// No previous manifest or source version is needed to decode a target.
				for _, file := range m.Files {
					want, ok := contents[file.Path]
					if !ok || file.Size != len(want) || file.SHA256 != contentID(want) {
						t.Fatalf("unexpected file %q", file.Path)
					}
					delete(contents, file.Path)
					var got bytes.Buffer
					for _, chunk := range file.Chunks {
						c, ok := m.Chunks[chunk]
						pack := packs[c.Pack]
						if !ok || c.PackSize != len(pack) || c.Offset < 0 || c.Length <= 0 || c.Length > len(pack)-c.Offset || c.Size <= 0 || c.Size > 128<<10 {
							t.Fatalf("invalid span for %s", chunk)
						}
						z, err := zlib.NewReader(bytes.NewReader(pack[c.Offset : c.Offset+c.Length]))
						if err != nil {
							t.Fatal(err)
						}
						data, err := io.ReadAll(io.LimitReader(z, int64(c.Size)+1))
						z.Close()
						if err != nil || len(data) != c.Size || contentID(data) != chunk {
							t.Fatal("bad raw chunk", err)
						}
						got.Write(data)
					}
					if !bytes.Equal(got.Bytes(), want) {
						t.Fatalf("cannot reconstruct %s/%s", id, file.Path)
					}
				}
				if len(contents) != 0 {
					t.Fatalf("missing %d files", len(contents))
				}
				if id == "r100" {
					priorDigest := previous["sha256"]
					previous["sha256"] = contentID([]byte("untrusted"))
					buildFixtureCDC(t, plan, false)
					previous["sha256"] = priorDigest
					files[0]["sha256"] = contentID(original)
					buildFixtureCDC(t, plan, false)
					files[0]["sha256"] = contentID(body)
					files[2]["path"] = "../other/outside"
					buildFixtureCDC(t, plan, false)
					alias := filepath.Join(root, "alias")
					if runtime.GOOS == "windows" {
						if out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", alias, other).CombinedOutput(); err != nil {
							t.Fatalf("create directory junction: %v %s", err, out)
						}
					} else if err := os.Symlink(other, alias); err != nil {
						t.Fatal(err)
					}
					files[2]["path"] = "alias/outside"
					if b, err := os.ReadFile(filepath.Join(alias, "outside")); err != nil || len(b) != 0 {
						t.Fatalf("outside fixture must be reachable through the directory alias: %v", err)
					}
					buildFixtureCDC(t, plan, false)
					if err := os.Remove(alias); err != nil {
						t.Fatal(err)
					}
				}
				previous = map[string]any{"path": name, "size": len(raw), "sha256": contentID(raw)}
			}
		})
	}
}
