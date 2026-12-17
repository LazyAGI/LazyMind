//go:build !lazymind_unsigned_test && (darwin || windows)

package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
)

// Exercise the ordinary desktop startup path, without a previous native
// transaction, policy ledger, installed-version receipt or update cache.
func TestCDCFullPackageLegacyComponentSelection(t *testing.T) {
	for _, scenario := range []string{"compatible", "replacement", "not selected"} {
		t.Run(scenario, func(t *testing.T) {
			check := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			cfg, paths, legacy := legacyDesktopStartupFixture(t)
			check(writeRuntimeState(paths.StateFile, legacy))
			f := &updateStateFixture{cfg: cfg, paths: paths}
			installBootstrapFixtureRAG(t, f)
			if scenario == "not selected" {
				state, err := readRuntimeState(paths.StateFile)
				check(err)
				state.Config.Algorithm.RAGDisabled = true
				check(writeRuntimeState(paths.StateFile, state))
				f.cfg.Algorithm.RAGDisabled = true
				t.Setenv(ragEnabledEnvVar, "false")
			}
			root := filepath.Join(paths.RuntimeRoot, "deps", "python-components", "rag")
			// A pre-updater packaged pin has no catalog receipt.
			check(os.Remove(filepath.Join(root, "catalog-"+strings.Repeat("c", 64)+".json")))
			previous := strings.Repeat("a", 64)
			ready := filepath.Join(root, previous, ".ready")
			catalog := filepath.Join(paths.ResourcesRoot, "config", "python-components.json")
			raw, err := os.ReadFile(catalog)
			check(err)
			if scenario != "compatible" {
				var c pythonComponentCatalog
				check(json.Unmarshal(raw, &c))
				pin := c.Components["rag"]
				pin.Revision = strings.Repeat("d", 64)
				pin.SHA256 = strings.Repeat("e", 64)
				pin.Tag = strings.Repeat("f", 64)
				c.Components["rag"] = pin
				raw, err = json.Marshal(c)
				check(err)
				check(os.WriteFile(catalog, raw, 0600))
			}
			key, _, err := ed25519.GenerateKey(rand.Reader)
			check(err)
			identity := pythonPayloadIdentityConfig("official", key)
			identity.Platform, identity.Arch = runtime.GOOS, runtime.GOARCH
			if runtime.GOOS == "windows" {
				identity.Mode = "windows-policy"
			}
			identity.ReleaseID, identity.Version = "r100", "1.0.100"
			t.Setenv(desktopAppVersionEnvVar, identity.Version)
			probe := installPythonPayloadIdentityProbe(t, paths.ResourcesRoot, identity)
			for i := 0; i < 2; i++ {
				check(prepareDesktopPythonComponents(t.Context(), f.cfg, paths))
				if _, err := os.Stat(probe); err != nil {
					t.Fatal("packaged identity was not checked", err)
				}
				data, err := os.ReadFile(ready)
				if err != nil || !bytes.Equal(data, []byte(hexDigest([]byte("test")))) {
					t.Fatal("old revision lost", err)
				}
				selected, err := desktopupdate.ReadSelectedComponents(paths.RuntimeRoot)
				check(err)
				if scenario == "replacement" {
					if selected == nil || selected.ReleaseID != "r100" || selected.ComponentsSHA256 != hexDigest(raw) ||
						!slices.Equal(selected.Wanted, []string{"rag"}) || selected.SourceRevisions["rag"] != previous {
						t.Fatalf("lost the previous selection: %+v", selected)
					}
				} else if selected != nil {
					t.Fatalf("unexpected replacement: %+v", selected)
				}
				if scenario == "compatible" && !slices.Contains(pythonComponentSites(paths), filepath.Join(root, previous, "site-packages")) {
					t.Fatal("compatible RAG was not retained")
				}
			}
		})
	}
}
