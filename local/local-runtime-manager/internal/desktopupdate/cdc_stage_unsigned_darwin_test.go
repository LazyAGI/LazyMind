//go:build darwin && lazymind_unsigned_test

package desktopupdate

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestAdhocCDCDownloadHandsOffOnlyAuthenticatedZIP(t *testing.T) {
	cache := t.TempDir()
	runtime := filepath.Join(t.TempDir(), "LazyMind.app/Contents/Resources/runtime")
	if err := os.MkdirAll(runtime, 0700); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	entry, err := zw.Create("LazyMind.app/Contents/Resources/test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = entry.Write([]byte("content")); err != nil {
		t.Fatal(err)
	}
	if err = zw.Close(); err != nil {
		t.Fatal(err)
	}
	pin := PreparedMacPackage{Size: int64(archive.Len()), SHA256: CDCDigest(archive.Bytes())}
	out := filepath.Join(cache, pin.SHA256+".mac.zip")
	stage := func(b []byte) (string, error) {
		return stageMacPackage(t.Context(), Config{Mode: "unsigned-test", Platform: "darwin", SigningIdentity: "adhoc"}, Decision{Next: &Release{Package: Artifact{UnpackedBytes: 4096}}}, cache, runtime, pin,
			func(context.Context, string, Config) error {
				t.Error("download unpacked a disposable app before native prepare")
				return nil
			},
			func(w io.Writer) (int64, error) { return io.Copy(w, bytes.NewReader(b)) })
	}
	bad := bytes.Clone(archive.Bytes())
	bad[0] ^= 1
	if got, err := stage(bad); err == nil || got != "" || ErrorCode(err) != "delta_base_unavailable" {
		t.Fatalf("bad ZIP accepted or wrong boundary: %s %v", got, err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("bad archive published")
	}
	for i := 0; i < 2; i++ {
		got, err := stage(archive.Bytes())
		if err != nil || got != out {
			t.Fatalf("pass %d: %s %v", i, got, err)
		}
		raw, err := os.ReadFile(out)
		if err != nil || !bytes.Equal(raw, archive.Bytes()) {
			t.Fatalf("prepared ZIP changed: %v", err)
		}
	}
}
