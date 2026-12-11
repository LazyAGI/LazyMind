//go:build !lazymind_unsigned_test

package desktopupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const windowsManifestDownloadPath = "/releases/r2/installed-manifest.json"

func newWindowsManifestDownloadFixture(t *testing.T) *transferFixture {
	t.Helper()
	f := newTransferFixtureForPolicy(t, newWindowsPolicyManifestFixture(t))
	for _, item := range f.policy["releases"].([]any) {
		release := item.(map[string]any)
		id := release["releaseId"].(string)
		path := "/releases/" + id + "/installed-manifest.json"
		body := []byte("synthetic installed manifest for " + id)
		if id == "r2" {
			body = bytes.Repeat([]byte("m"), (1<<20)+1)
		}
		f.files[path] = body
		digest := sha256.Sum256(body)
		release["installedManifest"] = Artifact{
			URL: f.server.URL + path, SHA256: hex.EncodeToString(digest[:]), Size: int64(len(body)),
		}
	}
	return f
}

func windowsManifestReceiptPath(t *testing.T, receipt DownloadReceipt) string {
	t.Helper()
	raw, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		InstalledManifestPath string `json:"installedManifestPath"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	return wire.InstalledManifestPath
}

func TestWindowsPolicyManifestDownloadBindsSelectedArtifact(t *testing.T) {
	f := newWindowsManifestDownloadFixture(t)
	var final Progress
	receipt, err := Download(t.Context(), f.config, f.state, f.root, "r2", f.server.Client(), policyTime, func(p Progress) { final = p })
	if err != nil || receipt.Status != "downloaded" || receipt.ReleaseID != "r2" || receipt.PackagePath == "" || receipt.ComponentsPath == "" {
		t.Fatalf("unexpected download receipt: %+v, err=%v", receipt, err)
	}
	if _, requested := f.artifactRequests.Load(windowsManifestDownloadPath); !requested {
		t.Error("selected release's installed manifest was not requested")
	}
	for _, path := range []string{"/releases/r1/installed-manifest.json", "/releases/r3/installed-manifest.json", "/r2/feed"} {
		if _, requested := f.artifactRequests.Load(path); requested {
			t.Errorf("requested an artifact outside the selected v2 download: %s", path)
		}
	}
	if receipt.FeedPath != "" {
		t.Errorf("v2 receipt contains a remote feed: %q", receipt.FeedPath)
	}
	wantBytes := f.files[windowsManifestDownloadPath]
	path := windowsManifestReceiptPath(t, receipt)
	if path == "" {
		t.Error("download did not return installedManifestPath")
	} else {
		actual, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(actual, wantBytes) {
			t.Errorf("receipt path did not contain the exact pinned manifest: %q, err=%v", actual, err)
		}
		digest := sha256.Sum256(wantBytes)
		name, sha := filepath.Base(path), hex.EncodeToString(digest[:])
		relative, err := filepath.Rel(filepath.Join(f.root, "downloads"), path)
		if err != nil || !filepath.IsLocal(relative) || filepath.Dir(path) != filepath.Dir(receipt.PackagePath) ||
			(name != sha && !strings.HasPrefix(name, sha+".")) {
			t.Errorf("manifest path is outside the existing content-addressed cache: %q", path)
		}
	}
	wantTotal := int64(len(f.files["/r2/package"]) + len(f.files["/r2/components"]) + len(wantBytes))
	if final.TotalBytes != wantTotal || final.DownloadedBytes != wantTotal {
		t.Errorf("final download progress = %+v, want %d completed bytes", final, wantTotal)
	}
}

func TestWindowsPolicyManifestDownloadRejectsUnverifiedBytes(t *testing.T) {
	for _, tc := range []struct {
		name, wantError string
		change          func([]byte) []byte
	}{
		{"same length wrong digest", "artifact_hash", func(body []byte) []byte {
			changed := bytes.Clone(body)
			changed[0] ^= 1
			return changed
		}},
		{"wrong length", "artifact_size", func(body []byte) []byte { return body[:len(body)-1] }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newWindowsManifestDownloadFixture(t)
			f.serveArtifacts[windowsManifestDownloadPath] = func(w http.ResponseWriter, _ *http.Request, body []byte) {
				_, _ = w.Write(tc.change(body))
			}
			receipt, err := f.download(t)
			if ErrorCode(err) != tc.wantError || receipt.Status == "downloaded" || windowsManifestReceiptPath(t, receipt) != "" {
				t.Errorf("unverified manifest download: receipt=%+v err=%v, want %s with no receipt path", receipt, err, tc.wantError)
			}
			if _, requested := f.artifactRequests.Load(windowsManifestDownloadPath); !requested {
				t.Error("corrupt manifest response was never exercised")
			}
			digest := sha256.Sum256(f.files[windowsManifestDownloadPath])
			sha := hex.EncodeToString(digest[:])
			if err := filepath.WalkDir(filepath.Join(f.root, "downloads"), func(_ string, entry fs.DirEntry, err error) error {
				if err == nil && !entry.IsDir() && (entry.Name() == sha || strings.HasPrefix(entry.Name(), sha+".")) {
					t.Errorf("unverified manifest was promoted to a content-addressed cache entry: %q", entry.Name())
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWindowsFileDeltaMissingSourceInventoryStopsBeforeFallback(t *testing.T) {
	f := newWindowsManifestDownloadFixture(t)
	delete(f.files, "/r1/feed")
	setDeltaOffer(t, f, "selected")
	_, err := DownloadForDesktop(t.Context(), f.config, f.state, f.root, "r2", f.server.Client(), policyTime, nil, true, t.TempDir())
	if ErrorCode(err) != "windows_source_inventory_unknown" || f.packageRequests.Load() != 0 {
		t.Fatalf("unproven ownership selected a full package or staged files: %v; requests=%d", err, f.packageRequests.Load())
	}
}

func TestWindowsDesktopFullDownloadAlwaysStagesGuardBeforeFetchingInstaller(t *testing.T) {
	for _, scenario := range []string{"target feed 404", "bridge without target feed", "no matching source", "patch 404", "no delta index", "delta disabled", "no source evidence", "source conflict", "stager returns plain path", "corrupt target delta"} {
		t.Run(scenario, func(t *testing.T) {
			f := newWindowsManifestDownloadFixture(t)
			resources := t.TempDir()
			offer := "selected"
			if scenario == "no matching source" {
				offer = "different source"
			}
			if scenario == "patch 404" {
				offer = "missing"
			}
			if scenario == "corrupt target delta" {
				offer = "corrupt bytes"
			}
			setDeltaOffer(t, f, offer)
			wantStatus := "direct"
			if scenario == "bridge without target feed" {
				wantStatus = "bridge"
				original := f.policy["edges"].([]any)[0].(map[string]any)
				next := map[string]any{}
				for k, v := range original {
					next[k] = v
				}
				next["sourceReleaseId"], next["targetReleaseId"] = "r2", "r3"
				class := original["componentTransitions"].(map[string]any)["rag"].(map[string]any)["sourceClasses"]
				catalog := f.policy["releases"].([]any)[2].(map[string]any)["components"].(map[string]any)["sha256"]
				next["componentTransitions"] = map[string]any{"rag": map[string]any{"sourceClasses": class, "targetComponentsSHA256": catalog}}
				f.policy["edges"] = []any{original, next}
			}
			target := f.policy["releases"].([]any)[1].(map[string]any)
			feedPath := "/releases/r2/feed.json"
			if scenario == "no delta index" {
				raw := []byte(`{"version":"2"}`)
				sum := sha256.Sum256(raw)
				f.files[feedPath] = raw
				target["feed"] = map[string]any{"url": f.server.URL + feedPath, "sha256": hex.EncodeToString(sum[:]), "size": len(raw)}
			}
			fullOnly := scenario == "target feed 404" || scenario == "bridge without target feed" || scenario == "no source evidence" || scenario == "source conflict" || scenario == "stager returns plain path"
			if fullOnly {
				delete(f.files, feedPath)
			}
			if scenario == "no source evidence" {
				delete(f.files, "/r1/feed")
			}
			calls := 0
			prepare := func(ctx context.Context, c Config, d Decision, cache, resources string, r DownloadReceipt) (string, error) {
				calls++
				if r.FileDelta != nil || d.Status != wantStatus || d.Source.ID != "r1" || d.Next.ID != "r2" || f.packageRequests.Load() != 0 {
					t.Fatalf("unsafe or wrong-hop preparation: %+v requests=%v", r, f.packageRequests.Load())
				}
				if _, err := os.Stat(filepath.Join(cache, d.Source.Feed.SHA256+".feed.json")); err != nil {
					t.Fatal("source feed not authenticated before preparation", err)
				}
				if scenario == "source conflict" {
					return "", failure(windowsUnownedContent, nil)
				}
				if scenario == "stager returns plain path" {
					return filepath.Join(cache, d.Next.Package.SHA256+".exe"), nil
				}
				guard := filepath.Join(cache, d.Next.Package.SHA256+".guarded.exe")
				artifact, err := DeliveryArtifact(f.root, c, d, guard)
				if err != nil || artifact.SHA256 != d.Next.Package.SHA256 || artifact.Size != d.Next.Package.Size {
					t.Fatal("failed to authorize full payload without a target delta", err)
				}
				return guard, nil
			}
			receipt, err := downloadWithStage(t.Context(), f.config, f.state, f.root, "r2", f.server.Client(), policyTime, nil, scenario != "delta disabled", resources, prepare)
			switch scenario {
			case "corrupt target delta":
				if ErrorCode(err) != "artifact_hash" || calls != 0 || f.packageRequests.Load() != 0 {
					t.Fatalf("corruption bypassed validation: %v", err)
				}
			case "no source evidence":
				if ErrorCode(err) != "windows_source_inventory_unknown" || calls != 0 || f.packageRequests.Load() != 0 {
					t.Fatalf("missing source evidence fetched installer: %v", err)
				}
			case "source conflict", "stager returns plain path":
				if err == nil || calls != 1 || f.packageRequests.Load() != 0 || receipt.Status != "" {
					t.Fatalf("unprotected fallback: %+v %v", receipt, err)
				}
			default:
				if err != nil || calls != 1 || f.packageRequests.Load() != 1 || receipt.FileDelta != nil || !strings.HasSuffix(receipt.PackagePath, ".guarded.exe") {
					t.Fatalf("wrong receipt or request count: %+v %v %d", receipt, err, calls)
				}
			}
		})
	}
}

func TestWindowsDesktopCrossVolumeDownloadSelectsSignedDelta(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("requires Windows volume path semantics")
	}
	for _, scenario := range []string{"selected", "corrupt bytes"} {
		t.Run(scenario, func(t *testing.T) {
			f := newWindowsManifestDownloadFixture(t)
			_, patch, _ := setDeltaOffer(t, f, scenario)
			// Only transport and selection are under test. The synthetic path
			// does not need to exist and the stager never writes to it.
			resources := `Z:\LazyMind\App\resources\runtime`
			if strings.EqualFold(filepath.VolumeName(f.root), "Z:") {
				resources = `Y:\LazyMind\App\resources\runtime`
			}
			staged := false
			prepare := func(_ context.Context, _ Config, d Decision, cache, _ string, receipt DownloadReceipt) (string, error) {
				if receipt.FileDelta == nil {
					return filepath.Join(cache, d.Next.Package.SHA256+".guarded.exe"), nil
				}
				staged = true
				got, err := os.ReadFile(receipt.FileDelta.Path)
				if err != nil || !bytes.Equal(got, patch) {
					t.Fatalf("staged delta does not match the signed offer: %v", err)
				}
				return receipt.FileDelta.Path, nil
			}
			receipt, err := downloadWithStage(t.Context(), f.config, f.state, f.root, "r2", f.server.Client(), policyTime, nil, true, resources, prepare)
			if scenario == "corrupt bytes" {
				if ErrorCode(err) != "artifact_hash" || staged || f.packageRequests.Load() != 0 {
					t.Fatalf("corrupt delta reached installation or triggered a full download: %v", err)
				}
				return
			}
			if err != nil || !staged || receipt.FileDelta == nil || receipt.PackagePath != receipt.FileDelta.Path || f.packageRequests.Load() != 0 {
				t.Fatalf("cross-volume installation did not select the signed delta: %+v, full requests=%d, error=%v", receipt, f.packageRequests.Load(), err)
			}
		})
	}
}
