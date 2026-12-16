//go:build !lazymind_unsigned_test

package desktopupdate

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCDCNativeMacPreparation(t *testing.T) {
	for _, fault := range []string{"unsigned", "recipe", "zip hash", "path"} {
		t.Run(fault, func(t *testing.T) {
			f, runtime, _, archive := cdcMacFixture(t, fault)
			receipt, err := DownloadForDesktop(t.Context(), f.config, f.state, f.root, "r2", f.server.Client(), policyTime, nil, true, runtime)
			if err == nil || receipt.PackagePath != "" || f.packageRequests.Load() != 0 {
				t.Fatalf("unsafe handoff or full fallback: %+v %v", receipt, err)
			}
			if _, requested := f.artifactRequests.Load(cdcRecipeURL); !requested {
				t.Fatalf("did not verify signed CDC recipe: %v", err)
			}
			// Only a correctly rebuilt archive may reach the official codesign check.
			if (ErrorCode(err) == "native_signature_invalid") != (fault == "unsigned") || ErrorCode(err) == "native_install_unavailable" {
				t.Fatalf("wrong validation boundary: %v", err)
			}
			source, err := os.ReadFile(filepath.Join(runtime, "core"))
			cdcOK(t, err)
			if string(source) != "original core" {
				t.Fatal("modified running source")
			}
			cache := DownloadCacheDirectory(f.root, f.config)
			if _, err := os.Stat(filepath.Join(cache, cdcID(archive)+".mac.zip")); !os.IsNotExist(err) {
				t.Fatal("published invalid archive")
			}
			for _, pattern := range []string{".download-*.part", ".verify-app-*", "*.mac.zip"} {
				paths, err := filepath.Glob(filepath.Join(cache, pattern))
				cdcOK(t, err)
				if len(paths) > 0 {
					t.Fatal("abandoned native payload", paths)
				}
			}
		})
	}
}

func TestCDCNativeMacReconstruction(t *testing.T) {
	f, runtime, index, archive := cdcMacFixture(t, "")
	cache := DownloadCacheDirectory(f.root, f.config)
	output := filepath.Join(cache, cdcID(archive)+".mac.zip")
	var decision Decision
	verified := 0
	receipt, err := downloadWithStage(t.Context(), f.config, f.state, f.root, "r2", f.server.Client(), policyTime, nil, true, runtime,
		func(ctx context.Context, c Config, d Decision, dir, installed string, r DownloadReceipt) (string, error) {
			decision = d
			// Only substitute platform identity verification. Require the real, extracted two-file bundle.
			return stageMacCDC(ctx, c, d, dir, installed, r, func(_ context.Context, app string, build Config) error {
				verified++
				if filepath.Base(app) != "LazyMind.app" || filepath.Dir(filepath.Dir(app)) != cache || build.ReleaseID != d.Next.ID || build.Version != d.Next.Version || build.SigningIdentity != c.SigningIdentity {
					t.Fatal("wrong verification target", app, build.ReleaseID)
				}
				if string(cdcRead(t, filepath.Join(app, "Contents/Resources/runtime/core"))) != "updated test binary, never run" ||
					string(cdcRead(t, filepath.Join(app, "Contents/Resources/app.asar"))) != "second file, different length and offset" {
					t.Fatal("incorrectly reconstructed bundle")
				}
				if _, err := os.Stat(output); !os.IsNotExist(err) {
					t.Fatal("published before signature verification")
				}
				return nil
			})
		})
	cdcOK(t, err)
	if verified != 1 || receipt.PackagePath != output || f.packageRequests.Load() != 0 || !bytes.Equal(cdcRead(t, output), archive) {
		t.Fatal("wrong native ZIP or handoff", receipt)
	}
	if string(cdcRead(t, filepath.Join(runtime, "core"))) != "original core" {
		t.Fatal("modified running bundle")
	}
	assertCDCWire(t, receipt, decision, index, archive)
	cdcOK(t, VerifyDelivery(t.Context(), f.root, f.config, decision, output))
}
