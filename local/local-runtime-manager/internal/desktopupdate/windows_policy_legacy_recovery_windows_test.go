//go:build windows && lazymind_manual_installer_repair && !lazymind_unsigned_test

package desktopupdate

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/storagepath"
	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/teststorage"
	"golang.org/x/sys/windows"
)

func TestWindowsPolicyRecoveryProvesProtectedProgramInventory(t *testing.T) {
	for _, scenario := range []string{
		"complete package repaired the target", "older layout without a receipt",
		"missing digest", "missing live and registered proof with a staged receipt", "registered stale receipt",
		"switch already started", "installer still writing",
	} {
		t.Run(scenario, func(t *testing.T) {
			hkcu := teststorage.New(t)
			f := newWindowsPolicyInstallProofFixture(t, "repair")
			r := makeWindowsRecoveryRecord(t, f)
			const added = "resources/full-package-only.bin"
			data := []byte("file already published by the complete target")
			f.disk.writeFile(t, added, data)
			f.disk.manifest["files"] = append(f.disk.manifest["files"].([]map[string]any), fileManifestEntry(added, data))
			addWindowsRecoverySelection(t, f, r)
			c := f.policy.config
			c.ReleaseID, c.Version = r.TargetReleaseID, r.TargetVersion
			r.PackagePath = filepath.Join(DownloadCacheDirectory(f.native.root, c), strings.Repeat("a", 64)+".cdc-manifest.json.gz")
			if err := writeNativeRecord(f.native.root, r); err != nil {
				t.Fatal(err)
			}
			marker := " prepared"
			if scenario == "switch already started" {
				marker = " switching"
			}
			if err := atomicWrite(windowsDeltaSwitchPath(f.native.root), []byte(r.TransactionID+marker)); err != nil {
				t.Fatal(err)
			}

			f.disk.writeFile(t, windowsUninstallerName, []byte("complete package uninstaller"))
			hkcu.SetString(teststorage.UninstallKey, "DisplayName", "LazyMind")
			hkcu.SetString(teststorage.UninstallKey, "DisplayVersion", c.Version)
			hkcu.SetString(teststorage.UninstallKey, "UninstallString", `"`+filepath.Join(f.disk.root, windowsUninstallerName)+`"`)
			hkcu.SetString(storagepath.InstallKey, "InstallLocation", f.disk.root)
			program := storagepath.ProgramManifest{Version: 1}
			if err := json.Unmarshal(nativeJSON(t, f.disk.manifest["files"]), &program.Files); err != nil {
				t.Fatal(err)
			}
			uninstall := deltaTestEntry(windowsUninstallerName, "complete package uninstaller")
			program.Files = append(program.Files, storagepath.ProgramFile(uninstall),
				storagepath.ProgramFile{Path: windowsManifestName, Size: r.InstalledManifestSize, SHA256: r.InstalledManifestSHA256})
			if scenario == "registered stale receipt" {
				program.Files[0].SHA256 = strings.Repeat("1", 64)
			}
			raw := nativeJSON(t, program)
			switch scenario {
			case "complete package repaired the target", "registered stale receipt", "switch already started", "installer still writing":
				hkcu.SetString(storagepath.InstallKey, storagepath.LegacyProgramDigestValue, legacyDeltaDigest(raw))
				f.disk.writeFile(t, storagepath.LegacyProgramManifest, raw)
			case "missing digest":
				f.disk.writeFile(t, storagepath.LegacyProgramManifest, raw)
			case "missing live and registered proof with a staged receipt":
				stage := windowsDeliveryStage(r.PackagePath, r.InstallationRoot)
				if err := os.MkdirAll(stage, 0700); err != nil {
					t.Fatal(err)
				}
				name := stagedWindowsFile(stage, "old-", storagepath.LegacyProgramManifest)
				if err := os.WriteFile(name, raw, 0600); err != nil {
					t.Fatal(err)
				}
			}

			if scenario == "installer still writing" {
				name := "Global\\LazyMindProgramMutation-" + teststorage.SID(t)
				handle, err := windows.CreateMutex(nil, false, windows.StringToUTF16Ptr(name))
				if err != nil {
					t.Fatal(err)
				}
				defer windows.CloseHandle(handle)
			}
			before, err := os.ReadFile(f.native.filename)
			if err != nil {
				t.Fatal(err)
			}
			err = RecoverPreparedWindowsDeltaInstallation(t.Context(), f.native.root, r.InstallationRoot, r.TransactionID, c, strings.Repeat("b", 64), policyTime)
			if scenario == "complete package repaired the target" || scenario == "older layout without a receipt" {
				if err != nil || !readWindowsInstallProof(t, f) {
					t.Fatalf("recovery rejected valid installed target: %v", err)
				}
				return
			}
			want := "native_install_registration"
			if scenario == "switch already started" {
				want = "update_transaction_conflict"
			} else if scenario == "installer still writing" {
				want = "handoff_state_unknown"
			}
			if ErrorCode(err) != want {
				t.Fatalf("recovery returned %v, want %s", err, want)
			}
			after, err := os.ReadFile(f.native.filename)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("rejected recovery changed its native record: %v", err)
			}
		})
	}
}
