package knowledge_market

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestPrebuiltReleaseLimitsBySchema(t *testing.T) {
	for _, tc := range []struct {
		name, manifest string
		schema, chunks int
		size, decoded  int64
	}{
		{"legacy", "releases/v1/manifest.json", 1, 1_000_000, 512 << 20, 512 << 20},
		{"packed", "manifest-v1.json", 2, 18_000_000, 2 << 30, 8 << 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			release := prebuiltRelease{
				Schema: tc.schema, ItemID: "demo", Version: "v1", ManifestPath: tc.manifest,
				ManifestSHA256: strings.Repeat("a", 64), DocumentCount: 1, ChunkCount: tc.chunks, Size: tc.size,
			}
			if !validPrebuiltRelease(&release, "demo") || release.decodedLimit() != tc.decoded {
				t.Fatal("expected the release to be valid at the schema limits")
			}
			release.Size++
			if validPrebuiltRelease(&release, "demo") {
				t.Fatal("accepted a release beyond the compressed size limit")
			}
			release.Size = tc.size
			release.ChunkCount++
			if validPrebuiltRelease(&release, "demo") {
				t.Fatal("accepted a release beyond the chunk count limit")
			}
		})
	}
}

func TestPackedMarketReleaseReadsTwoDocumentsInOneDownload(t *testing.T) {
	files, _ := prebuiltDemoFiles(t)
	var release prebuiltRelease
	if err := json.Unmarshal(files["/latest.json"], &release); err != nil {
		t.Fatal(err)
	}
	var m prebuiltManifest
	if err := json.Unmarshal(files["/"+release.ManifestPath], &m); err != nil {
		t.Fatal(err)
	}
	var pack []byte
	for _, d := range m.Documents {
		pack = append(pack, files["/"+d.ObjectPath]...)
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(pack))
	body, err := json.Marshal(map[string]any{"schema_version": 2, "item_id": m.ItemID, "version": m.Version, "source_revision": m.SourceRevision, "chunk_profile": m.ChunkProfile, "parts": []any{map[string]any{"sha256": hash, "documents": m.Documents}}})
	if err != nil {
		t.Fatal(err)
	}
	release.Schema = 2
	release.ManifestPath = "manifest-" + release.Version + ".json"
	release.ManifestSHA256 = fmt.Sprintf("%x", sha256.Sum256(body))
	pointer, err := json.Marshal(release)
	if err != nil {
		t.Fatal(err)
	}
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest.json":
			w.Write(pointer)
		case "/" + release.ManifestPath:
			w.Write(body)
		case "/part-" + hash + ".jsonl.gz":
			requests++
			w.Write(pack)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	pin, err := readPrebuiltRelease(context.Background(), server.URL+"/latest.json", m.ItemID)
	if err != nil {
		t.Fatal(err)
	}
	result, err := fetchPrebuiltFiles(context.Background(), pin, t.TempDir())
	if err != nil || len(result) != len(m.Documents) || requests != 1 {
		t.Fatalf("files=%d requests=%d err=%v", len(result), requests, err)
	}
	for i, f := range result {
		b, err := os.ReadFile(f.PrebuiltPath)
		if err != nil || !bytes.Equal(b, files["/"+m.Documents[i].ObjectPath]) {
			t.Fatalf("incorrect import artifact at %d: %v", i, err)
		}
	}
	pack[0] ^= 1
	if _, err := fetchPrebuiltFiles(context.Background(), pin, t.TempDir()); err == nil {
		t.Fatal("corrupt part accepted")
	}
}
