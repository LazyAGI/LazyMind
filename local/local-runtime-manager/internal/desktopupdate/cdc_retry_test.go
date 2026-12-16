package desktopupdate

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestCDCReuseAndRetry(t *testing.T) {
	for _, scenario := range []string{"all local", "file to directory", "directory to file", "interrupted", "aliased parent"} {
		t.Run(scenario, func(t *testing.T) {
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			f := newTransferFixtureForPolicy(t, newV2PolicyFixture(t, false))
			target := f.policy["releases"].([]any)[1].(map[string]any)
			pkg := target["package"].(map[string]any)
			pkg["unpackedBytes"] = 128
			app := filepath.Join(t.TempDir(), "LazyMind.app")
			const prefix = "Contents/Resources/runtime/"
			runtime := filepath.Join(app, prefix)
			check(os.MkdirAll(runtime, 0700))
			old, next := "slot", "slot"
			payload := []byte("target")
			installed := []byte("installed")
			switch scenario {
			case "all local":
				installed = payload
			case "file to directory":
				next = "slot/sub/item"
			case "directory to file":
				old = "slot/sub/item"
			case "aliased parent":
				old, next = "real/item", "slot/item"
				check(os.MkdirAll(filepath.Join(runtime, "real"), 0700))
				if err := os.Symlink(filepath.Join(runtime, "real"), filepath.Join(runtime, "slot")); err != nil {
					t.Skipf("directory symlink unavailable: %v", err)
				}
			}
			source := filepath.Join(runtime, old)
			check(os.MkdirAll(filepath.Dir(source), 0700))
			check(os.WriteFile(source, installed, 0600))
			id := cdcID(payload)
			pack := cdcZlib(t, payload)
			packID := cdcID(pack)
			var gz bytes.Buffer
			z := gzip.NewWriter(&gz)
			check(json.NewEncoder(z).Encode(map[string]any{
				"version": 1, "platform": "darwin", "arch": "arm64", "targetReleaseId": "r2", "targetPackageSHA256": pkg["sha256"],
				"files":  []any{map[string]any{"path": prefix + next, "size": len(payload), "sha256": id, "chunks": []string{id}}},
				"chunks": map[string]any{id: map[string]any{"pack": packID, "packSize": len(pack), "offset": 0, "length": len(pack), "size": len(payload)}},
			}))
			check(z.Close())
			digest := cdcID(gz.Bytes())
			feed, err := json.Marshal(map[string]any{"cdc": map[string]any{"version": 1, "size": gz.Len(), "sha256": digest}})
			check(err)
			const rel = "/releases/r2/"
			target["feed"] = map[string]any{"url": f.server.URL + rel + "feed.json", "size": len(feed), "sha256": cdcID(feed)}
			f.files[rel+"feed.json"], f.files[rel+"cdc-manifest.json.gz"] = feed, gz.Bytes()
			packURL := "/packs/" + packID + ".pack"
			f.files[packURL] = pack
			var requests atomic.Int32
			f.serveArtifacts[packURL] = func(w http.ResponseWriter, _ *http.Request, data []byte) { requests.Add(1); w.Write(data) }
			cache := DownloadCacheDirectory(f.root, f.config)
			ready := false
			download := func(ctx context.Context, report func(Progress)) error {
				_, err := downloadWithStage(ctx, f.config, f.state, f.root, "r2", f.server.Client(), policyTime, report, true, runtime, func(_ context.Context, _ Config, _ Decision, dir, _ string, _ DownloadReceipt) (string, error) {
					name := filepath.Join(dir, digest+".cdc", id)
					got, err := os.ReadFile(name)
					if err != nil || !bytes.Equal(got, payload) {
						t.Fatalf("invalid stage %v", err)
					}
					ready = true
					return name, nil
				})
				return err
			}
			var stale, unknown string
			if scenario == "interrupted" {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				snapshot := filepath.Join(t.TempDir(), "copy")
				// Preserve exactly the on-disk layout a killed helper would leave.
				err := download(ctx, func(p Progress) {
					if p.DownloadedBytes != 0 || p.TotalBytes == 0 {
						return
					}
					dirs, err := filepath.Glob(filepath.Join(cache, ".cdc-stage-*"))
					if err != nil || len(dirs) != 1 {
						t.Fatalf("temporary stage %v %v", dirs, err)
					}
					stale = dirs[0]
					check(os.CopyFS(snapshot, os.DirFS(stale)))
					cancel()
				})
				if !errors.Is(err, context.Canceled) || stale == "" || ready {
					t.Fatalf("interruption: %v", err)
				}
				check(os.CopyFS(stale, os.DirFS(snapshot)))
				check(os.WriteFile(filepath.Join(stale, id), []byte("partial"), 0600))
				unknown = stale + "1"
				check(os.CopyFS(unknown, os.DirFS(stale)))
				check(os.WriteFile(filepath.Join(unknown, "unowned"), installed, 0600))
				// Even a recognized digest must not authorize removing a link.
				check(os.Mkdir(stale+"2", 0700))
				check(os.Link(filepath.Join(unknown, "unowned"), filepath.Join(stale+"2", id)))
			}
			err = download(t.Context(), func(p Progress) {
				if p.TotalBytes <= 0 || p.DownloadedBytes < 0 || p.DownloadedBytes > p.TotalBytes {
					t.Errorf("invalid Electron progress %+v", p)
				}
				if stale != "" {
					if _, err := os.Lstat(stale); !os.IsNotExist(err) {
						t.Errorf("abandoned stage survived retry: %v", err)
					}
				}
			})
			got, readErr := os.ReadFile(source)
			if readErr != nil || !bytes.Equal(got, installed) || f.packageRequests.Load() != 0 {
				t.Fatal("installed file changed or full installer requested")
			}
			if scenario == "aliased parent" {
				if err == nil || ready || requests.Load() != 0 {
					t.Fatal("followed aliased parent")
				}
				return
			}
			check(err)
			want := int32(1)
			if scenario == "all local" {
				want = 0
			}
			if !ready || requests.Load() != want {
				t.Fatalf("ready=%t pack requests=%d", ready, requests.Load())
			}
			if unknown != "" {
				if _, err := os.Lstat(stale); !os.IsNotExist(err) {
					t.Fatal("interrupted stage retained")
				}
				data, err := os.ReadFile(filepath.Join(unknown, "unowned"))
				if err != nil || !bytes.Equal(data, installed) {
					t.Fatal("removed unknown stage content")
				}
				if _, err := os.Lstat(filepath.Join(unknown, id)); err != nil {
					t.Fatal("partially removed unknown stage", err)
				}
				if _, err := os.Lstat(filepath.Join(stale+"2", id)); err != nil {
					t.Fatal("removed link from interrupted stage", err)
				}
			}
		})
	}
}
