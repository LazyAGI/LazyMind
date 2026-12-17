package desktopupdate

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func cdcID(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func cdcZlib(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zlib.NewWriter(&buf)
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestCDCTransferSignedTarget(t *testing.T) {
	for _, scenario := range []string{"range", "whole pack", "wrong pack", "wrong range", "wrong block", "wrong file",
		"wrong target", "wrong package", "wrong platform", "wrong arch", "wrong feed", "wrong manifest", "unsafe path", "invalid span", "revoked", "no edge"} {
		t.Run(scenario, func(t *testing.T) {
			p := newV2PolicyFixture(t, false)
			releases := p.policy["releases"].([]any)[:2]
			p.policy["releases"] = releases
			target := releases[1].(map[string]any)
			target["releaseId"], target["version"] = "r100", "1.0.100"
			p.policy["edges"].([]any)[0].(map[string]any)["targetReleaseId"] = "r100"
			f := newTransferFixtureForPolicy(t, p)
			if scenario == "revoked" {
				f.policy["revoked"] = []string{"r100"}
			}
			if scenario == "no edge" {
				f.policy["edges"] = []any{}
			}

			// Start from the installed file without any local index or historical patch.
			app := filepath.Join(t.TempDir(), "LazyMind.app")
			runtime := filepath.Join(app, "Contents", "Resources", "runtime")
			if err := os.MkdirAll(filepath.Join(runtime, "bin"), 0700); err != nil {
				t.Fatal(err)
			}
			path := "Contents/Resources/runtime/bin/core"
			source := filepath.Join(app, filepath.FromSlash(path))
			old := make([]byte, 128<<10)
			if err := os.WriteFile(source, old, 0600); err != nil {
				t.Fatal(err)
			}
			change := []byte("new release payload")
			want := bytes.Join([][]byte{old, change}, nil)
			before, after := cdcZlib(t, old), cdcZlib(t, change)
			pack := bytes.Join([][]byte{before, after}, nil)
			packID := cdcID(pack)
			span := func(offset, length, size int) map[string]any {
				return map[string]any{"pack": packID, "packSize": len(pack), "offset": offset, "length": length, "size": size}
			}
			chunk := span(len(before), len(after), len(change))
			changeID := cdcID(change)
			if scenario == "wrong block" {
				// Keep the actual payload and final file hash correct to isolate block validation.
				changeID = cdcID([]byte("different block"))
			}
			if scenario == "invalid span" {
				chunk["offset"] = len(pack)
			}
			fileHash := cdcID(want)
			if scenario == "wrong file" {
				fileHash = cdcID([]byte("different"))
			}
			if scenario == "unsafe path" {
				path = "../escape"
			}
			targetID := "r100"
			if scenario == "wrong target" {
				targetID = "r1"
			}
			full := bytes.Repeat([]byte("full package"), 20000)
			f.files["/r100/package"] = full
			pkg := target["package"].(map[string]any)
			pkg["size"], pkg["sha256"], pkg["unpackedBytes"] = len(full), cdcID(full), len(full)
			files := []any{map[string]any{"path": path, "size": len(want), "sha256": fileHash, "chunks": []string{cdcID(old), changeID}}}
			success := scenario == "range" || scenario == "whole pack"
			if success {
				// A second file needs the same missing chunk. Both bodies must be ready after one request.
				files = append(files, map[string]any{"path": "Contents/Resources/runtime/bin/new", "size": len(change), "sha256": changeID, "chunks": []string{changeID}})
			}
			manifest := map[string]any{"version": 1, "targetReleaseId": targetID, "targetPackageSHA256": cdcID(full),
				"platform": "darwin", "arch": "arm64",
				"files":  files,
				"chunks": map[string]any{cdcID(old): span(0, len(before), len(old)), changeID: chunk}}
			if scenario == "wrong package" {
				manifest["targetPackageSHA256"] = cdcID([]byte("another build"))
			}
			if scenario == "wrong platform" {
				manifest["platform"] = "windows"
			}
			if scenario == "wrong arch" {
				manifest["arch"] = "amd64"
			}
			var gz bytes.Buffer
			z := gzip.NewWriter(&gz)
			if err := json.NewEncoder(z).Encode(manifest); err != nil {
				t.Fatal(err)
			}
			if err := z.Close(); err != nil {
				t.Fatal(err)
			}
			digest := cdcID(gz.Bytes())
			if scenario == "wrong manifest" {
				digest = cdcID([]byte("another manifest"))
			}
			feed, err := json.Marshal(map[string]any{"cdc": map[string]any{"version": 1, "size": gz.Len(), "sha256": digest}})
			if err != nil {
				t.Fatal(err)
			}
			const feedPath = "/releases/r100/feed.json"
			const indexPath = "/releases/r100/cdc-manifest.json.gz"
			packPath := "/packs/" + packID + ".pack"
			feed = append(feed, '\n')
			f.files[feedPath], f.files[indexPath], f.files[packPath] = feed, gz.Bytes(), pack
			target["feed"] = map[string]any{"url": f.server.URL + feedPath, "size": len(feed), "sha256": cdcID(feed)}
			if scenario == "wrong feed" {
				// Same size and JSON value, different bytes from those pinned by the policy.
				feed[len(feed)-1] = ' '
			}
			if scenario == "wrong pack" {
				// The requested range is intact. An HTTP 200 must verify the entire pack.
				f.files[packPath][0] ^= 1
			}
			var requests atomic.Int32
			f.serveArtifacts[packPath] = func(w http.ResponseWriter, r *http.Request, data []byte) {
				requests.Add(1)
				if value := r.Header.Get("Range"); value != fmt.Sprintf("bytes=%d-%d", len(before), len(pack)-1) {
					t.Errorf("unexpected range %q, already have first chunk", value)
					http.Error(w, "invalid request", 400)
					return
				}
				if scenario == "whole pack" || scenario == "wrong pack" {
					w.Write(data)
					return
				}
				start := len(before)
				if scenario == "wrong range" {
					start--
				}
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, start+len(after)-1, len(pack)))
				w.WriteHeader(http.StatusPartialContent)
				w.Write(after)
			}
			// Stop at the native installer boundary. No installed application is touched.
			prepared := false
			stage := func(_ context.Context, _ Config, d Decision, cache, installation string, receipt DownloadReceipt) (string, error) {
				prepared = true
				if d.Status != "direct" || d.Next.ID != "r100" || installation != runtime || receipt.FeedPath == "" {
					t.Fatal("staged without admitted target and pinned feed")
				}
				for _, payload := range [][]byte{want, change} {
					body := filepath.Join(cache, digest+".cdc", cdcID(payload))
					got, err := os.ReadFile(body)
					if err != nil || !bytes.Equal(got, payload) {
						t.Fatalf("unverified staged content %s: %v", body, err)
					}
				}
				return filepath.Join(cache, digest+".cdc", fileHash), nil
			}
			receipt, err := downloadWithStage(t.Context(), f.config, f.state, f.root, "r100", f.server.Client(), policyTime, nil, true, runtime, stage)
			got, readErr := os.ReadFile(source)
			if readErr != nil || !bytes.Equal(got, old) {
				t.Fatal("old installation was modified")
			}
			if n := f.packageRequests.Load(); n != 0 {
				t.Fatalf("requested full installer %d times, error %v", n, err)
			}
			if !success {
				for _, hash := range []string{fileHash, cdcID(want)} {
					name := filepath.Join(DownloadCacheDirectory(f.root, f.config), digest+".cdc", hash)
					if _, stat := os.Lstat(name); !os.IsNotExist(stat) {
						t.Fatalf("failed delivery left a handoff file %q: %v", name, stat)
					}
				}
			}
			_, fetchedFeed := f.artifactRequests.Load(feedPath)
			_, fetchedIndex := f.artifactRequests.Load(indexPath)
			switch scenario {
			case "range", "whole pack":
				expected := len(after)
				if scenario == "whole pack" {
					expected = len(pack)
				}
				expected += len(feed) + gz.Len() + len(f.files["/r100/components"])
				if err != nil || requests.Load() != 1 || !prepared || receipt.Status != "downloaded" || receipt.TransferStats == nil || receipt.TransferStats.NetworkBytes != int64(expected) {
					t.Fatalf("result=%+v requests=%d prepared=%v err=%v", receipt, requests.Load(), prepared, err)
				}
			case "no edge", "revoked", "wrong feed":
				if err == nil || fetchedFeed != (scenario == "wrong feed") || fetchedIndex || requests.Load() != 0 || prepared {
					t.Fatalf("unexpected admission: feed=%v index=%v err=%v", fetchedFeed, fetchedIndex, err)
				}
			default:
				needsBlock := scenario == "wrong pack" || scenario == "wrong range" || scenario == "wrong block" || scenario == "wrong file"
				if err == nil || prepared || !fetchedIndex || (requests.Load() > 0) != needsBlock {
					t.Fatalf("fault did not stop at expected stage: index=%v requests=%d prepared=%v err=%v", fetchedIndex, requests.Load(), prepared, err)
				}
			}
		})
	}
}
