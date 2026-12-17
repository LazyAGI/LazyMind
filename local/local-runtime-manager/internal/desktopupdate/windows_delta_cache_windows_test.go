//go:build !lazymind_unsigned_test

package desktopupdate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsCrossVolumeDeltaStageStaysWithInstalledApp(t *testing.T) {
	cache := `C:\Users\test\AppData\Local\LazyMindUpdater\downloads\` + strings.Repeat("a", 64)
	archive := filepath.Join(cache, strings.Repeat("b", 64)+".cdc-manifest.json.gz")
	full := filepath.Join(cache, strings.Repeat("c", 64)+".guarded.exe")
	resources := `D:\LazyMind\App\resources\runtime`
	want := filepath.Join(WindowsDeltaStagingRoot(`D:\LazyMind\Data`), filepath.Base(cache), filepath.Base(archive)+".stage")
	if got := windowsDeliveryStage(archive, resources); got != want {
		t.Fatalf("cross-volume delta stages at %q, want %q", got, want)
	}
	if got := windowsDeliveryStage(full, resources); got != full+".stage" {
		t.Fatalf("guarded full stage moved out of the download cache: %q", got)
	}
	if got := windowsDeliveryStage(archive, `C:\LazyMind\App\resources\runtime`); got != archive+".stage" {
		t.Fatalf("same-volume release lost its existing recovery stage: %q", got)
	}
}

func TestWindowsStageCleanupKeepsCaseVariantOfActivePath(t *testing.T) {
	data := t.TempDir()
	root := WindowsDeltaStagingRoot(data)
	dir := filepath.Join(root, strings.Repeat("c", 64))
	otherChannel := filepath.Join(root, strings.Repeat("d", 64))
	for _, channel := range []string{dir, otherChannel} {
		if err := os.MkdirAll(channel, 0700); err != nil {
			t.Fatal(err)
		}
	}
	active := filepath.Join(dir, strings.Repeat("a", 64)+".cdc-manifest.json.gz.stage")
	for _, path := range []string{active, filepath.Join(dir, strings.Repeat("b", 64)+".cdc-manifest.json.gz.stage")} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := pruneWindowsStagesIn(dir, "", strings.ToUpper(active)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(active); err != nil {
		t.Fatalf("active stage removed through a case alias: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("unused stage not removed: %v, %v", entries, err)
	}
	if err := removeEmptyWindowsDeltaParents(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(active); err != nil {
		t.Fatalf("active stage did not survive empty-directory cleanup: %v", err)
	}
	if err := removeWindowsDeltaStage(dir, active); err != nil {
		t.Fatal(err)
	}
	if err := removeEmptyWindowsDeltaParents(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("empty partition remains: %v", err)
	}
	if err := removeEmptyWindowsDeltaParents(otherChannel); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("empty staging root remains: %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, "tmp")); err != nil {
		t.Fatalf("parent temporary directory was removed: %v", err)
	}
}

func TestWindowsDeltaCleanupKeepsClaimAndRemovesUnclaimedPreparation(t *testing.T) {
	f := newWindowsPolicyInstallProofFixture(t, "pending")
	root, c := f.native.root, f.policy.config
	cache := DownloadCacheDirectory(root, c)
	r, err := ReadNativeRecord(root)
	if err != nil {
		t.Fatal(err)
	}
	makeStage := func(digit, suffix string) string {
		archive := filepath.Join(cache, strings.Repeat(digit, 64)+".cdc-manifest.json.gz")
		d := archive + suffix
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"source.json", "worker.exe", "new-" + strings.Repeat("e", 64), ".delta-12345.part"} {
			if err := os.WriteFile(filepath.Join(d, name), []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		return archive
	}
	r.PackagePath = makeStage("a", ".stage")
	keep := makeStage("b", ".stage")
	old := makeStage("c", ".stage")
	interrupted := makeStage("d", ".preparing")
	foreign := makeStage("e", ".stage")
	if err := os.WriteFile(filepath.Join(foreign+".stage", "user.data"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	unlock, err := claimWindowsDeltaStage(t.Context(), root, r)
	if err != nil {
		t.Fatal(err)
	}
	err = writeNativeRecord(root, r)
	unlock()
	if err != nil {
		t.Fatal(err)
	}
	dl, err := acquireDownloadLock(t.Context(), cache)
	if err != nil {
		t.Fatal(err)
	}
	err = pruneWindowsDeltaStages(root, c, "", keep)
	dl()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{r.PackagePath + ".stage", keep + ".stage", foreign + ".stage"} {
		if _, err := os.Stat(filepath.Join(d, "worker.exe")); err != nil {
			t.Fatal("removed protected files", err)
		}
	}
	for _, d := range []string{old + ".stage", interrupted + ".preparing"} {
		if _, err := os.Stat(d); !os.IsNotExist(err) {
			t.Fatal("abandoned staging not removed", d, err)
		}
	}
	f.native.command(t, "cancel", map[string]any{"transactionId": r.TransactionID}, "cancelled", "")
	if _, err := os.Stat(r.PackagePath + ".stage"); !os.IsNotExist(err) {
		t.Fatal("cancelled pending stage retained", err)
	}
}

func TestGuardedWindowsInstallerKeepsRecoveryStageUntilCancellation(t *testing.T) {
	f := newWindowsPolicyInstallProofFixture(t, "pending")
	root, c := f.native.root, f.policy.config
	r, err := ReadNativeRecord(root)
	if err != nil {
		t.Fatal(err)
	}
	cache := DownloadCacheDirectory(root, c)
	r.PackagePath = filepath.Join(cache, r.PackageSHA256+".guarded.exe")
	stage := windowsDeltaStage(r.PackagePath)
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"worker.exe", "source.json"} {
		if err := os.WriteFile(filepath.Join(stage, name), []byte("verified fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	unlock, err := claimWindowsDeltaStage(t.Context(), root, r)
	if err != nil {
		t.Fatal(err)
	}
	err = writeNativeRecord(root, r)
	unlock()
	if err != nil {
		t.Fatal(err)
	}
	if !windowsDeltaPrepared(t.Context(), root, r) {
		t.Fatal("pre-NSIS transaction cannot recover")
	}
	dl, err := acquireDownloadLock(t.Context(), cache)
	if err != nil {
		t.Fatal(err)
	}
	err = pruneWindowsDeltaStages(root, c, "", "")
	dl()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(stage, "worker.exe")); err != nil {
		t.Fatal("active guarded workspace pruned", err)
	}
	if err := atomicWrite(windowsDeltaSwitchPath(root), []byte(r.TransactionID+" switching")); err != nil {
		t.Fatal(err)
	}
	if windowsDeltaPrepared(t.Context(), root, r) {
		t.Fatal("may relaunch NSIS after process creation")
	}
	f.native.command(t, "cancel", map[string]any{"transactionId": r.TransactionID}, "cancelled", "")
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Fatal("guarded stage retained", err)
	}
}
