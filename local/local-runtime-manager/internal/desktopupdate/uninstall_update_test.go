package desktopupdate

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func newWindowsUninstallFixture(t *testing.T) (*nativeStateFixture, *NativeRecord) {
	t.Helper()
	f := newNativeStateFixture(t)
	var r NativeRecord
	if err := decodeStrict(nativeJSON(t, f.record), &r); err != nil {
		t.Fatal(err)
	}
	r.Mode, r.Platform, r.Arch = "windows-policy", "windows", "amd64"
	r.Phase, r.WindowsInstallVerified = "activated", true
	r.InstalledManifestPath = filepath.Join(f.root, "installed-manifest.fixture")
	r.InstalledManifestSHA256, r.InstalledManifestSize = strings.Repeat("e", 64), 100
	r.BootID = strings.Repeat("1", 64)
	return f, &r
}

func writeWindowsUninstallFixture(t *testing.T, f *nativeStateFixture, r *NativeRecord) []byte {
	t.Helper()
	if err := validateNativeRecord(r); err != nil {
		t.Fatalf("invalid fixture: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(f.filename), 0700); err != nil {
		t.Fatal(err)
	}
	// Preserve the exact on-disk bytes, including a trailing newline.
	raw := append(nativeJSON(t, r), '\n')
	if err := os.WriteFile(f.filename, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return raw
}

func assertUninstallRecordBytes(t *testing.T, filename string, want []byte) {
	t.Helper()
	raw, err := os.ReadFile(filename)
	if err != nil || !bytes.Equal(raw, want) {
		t.Fatalf("%s did not preserve the transaction bytes: %v", filename, err)
	}
}

func uninstallArchivePath(f *nativeStateFixture) string {
	return filepath.Join(filepath.Dir(f.filename), "uninstalled-"+f.tx+".json")
}

func TestWindowsUninstallPurgeArchivesStoppedActivatedTransaction(t *testing.T) {
	f, record := newWindowsUninstallFixture(t)
	current, err := CurrentProcessIdentity()
	if err != nil {
		t.Fatal(err)
	}
	// A reused PID with a different start identity isn't an active actor.
	current.StartID++
	record.SourceActor, record.HandoffActor, record.TargetActor = &current, &current, &current
	want := writeWindowsUninstallFixture(t, f, record)
	purged := false
	err = withWindowsUninstallPurge(t.Context(), f.root, f.installation, f.runtimeRoot, func(context.Context) (string, error) {
		t.Error("verified installation must not require a reboot")
		return "", errors.New("unexpected boot lookup")
	}, false, func() error {
		purged = true
		assertUninstallRecordBytes(t, f.filename, want)
		if _, err := os.Stat(uninstallArchivePath(f)); !os.IsNotExist(err) {
			t.Errorf("transaction was archived before cleanup completed: %v", err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		lock, err := nativeStateLock(ctx, f.root)
		if err == nil {
			releaseLock(lock)
			t.Error("another actor could obtain the state lock during cleanup")
		}
		return nil
	})
	if err != nil || !purged {
		t.Fatalf("purge activated transaction: called=%t, error=%v", purged, err)
	}
	assertUninstallRecordBytes(t, uninstallArchivePath(f), want)
}

func TestWindowsUninstallPurgePreservesUnconfirmedTransactions(t *testing.T) {
	live, err := CurrentProcessIdentity()
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []string{"external disjoint", "external shared data", "same installation different runtime", "source live", "worker live", "target live", "unknown identity", "orphan installer same boot", "orphan installer unknown boot", "orphan installer after reboot", "orphan repair same boot", "orphan repair after reboot", "legacy activated same boot", "legacy activated after reboot", "pending", "component writer busy", "archive collision", "data purge failed"} {
		t.Run(scenario, func(t *testing.T) {
			f, record := newWindowsUninstallFixture(t)
			installation, data := f.installation, f.runtimeRoot
			boot := strings.Repeat("1", 64)
			wantPurge, wantArchive, wantError := false, false, true
			var purgeErr error
			switch scenario {
			case "external disjoint":
				installation, data = filepath.Join(t.TempDir(), "other-app"), filepath.Join(t.TempDir(), "other-runtime")
				wantPurge, wantError = true, false
			case "external shared data":
				installation = filepath.Join(t.TempDir(), "other-app")
			case "same installation different runtime":
				data = filepath.Join(t.TempDir(), "other-runtime")
				wantPurge, wantError = true, false
			case "source live":
				record.SourceActor = &live
			case "worker live":
				record.HandoffActor = &live
			case "target live":
				record.TargetActor = &live
			case "unknown identity":
				record.TargetActor = &ProcessIdentity{PID: live.PID}
			case "orphan installer same boot", "orphan installer unknown boot", "orphan installer after reboot":
				record.Phase, record.WindowsInstallVerified = "installing", false
				record.HandoffActor = &ProcessIdentity{PID: live.PID, StartID: live.StartID + 1}
				if scenario == "orphan installer unknown boot" {
					boot = ""
				}
				if scenario == "orphan installer after reboot" {
					boot = strings.Repeat("2", 64)
					wantPurge, wantArchive, wantError = true, true, false
				}
			case "orphan repair same boot", "orphan repair after reboot":
				record.Phase, record.WindowsInstallVerified = "repair", false
				record.HandoffActor = &ProcessIdentity{PID: live.PID, StartID: live.StartID + 1}
				if scenario == "orphan repair after reboot" {
					boot = strings.Repeat("2", 64)
					wantPurge, wantArchive, wantError = true, true, false
				}
			case "legacy activated same boot", "legacy activated after reboot":
				record.Mode, record.WindowsInstallVerified = "", false
				record.InstalledManifestPath, record.InstalledManifestSHA256, record.InstalledManifestSize = "", "", 0
				if scenario == "legacy activated after reboot" {
					boot = strings.Repeat("2", 64)
					wantPurge, wantArchive, wantError = true, true, false
				}
			case "pending":
				record.Phase, record.WindowsInstallVerified = "pending", false
				record.BootID, boot = "", ""
				wantPurge, wantArchive, wantError = true, true, false
			case "component writer busy":
				lock, err := NativeComponentLock(f.runtimeRoot)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { releaseLock(lock) })
			case "data purge failed":
				wantPurge = true
				purgeErr = errors.New("fixture data purge failure")
			}
			original := writeWindowsUninstallFixture(t, f, record)
			if scenario == "archive collision" {
				if err := os.WriteFile(uninstallArchivePath(f), []byte("prior archive"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			purged := false
			err := withWindowsUninstallPurge(t.Context(), f.root, installation, data, func(context.Context) (string, error) { return boot, nil }, false, func() error {
				purged = true
				return purgeErr
			})
			if (err != nil) != wantError || purged != wantPurge || (purgeErr != nil && !errors.Is(err, purgeErr)) {
				t.Errorf("purge=%t (want %t), error=%v (want error=%t)", purged, wantPurge, err, wantError)
			}
			if wantArchive {
				assertUninstallRecordBytes(t, uninstallArchivePath(f), original)
				if _, err := os.Stat(f.filename); !os.IsNotExist(err) {
					t.Errorf("archive left active transaction: %v", err)
				}
				return
			}
			assertUninstallRecordBytes(t, f.filename, original)
			if scenario == "archive collision" {
				assertUninstallRecordBytes(t, uninstallArchivePath(f), []byte("prior archive"))
			} else if _, err := os.Stat(uninstallArchivePath(f)); !os.IsNotExist(err) {
				t.Errorf("unexpected archive: %v", err)
			}
		})
	}
}

func TestWindowsUninstallPurgeDoesNotNeedUpdaterStateOnACleanMachine(t *testing.T) {
	f, _ := newWindowsUninstallFixture(t)
	called := false
	if err := withWindowsUninstallPurge(t.Context(), f.root, f.installation, f.runtimeRoot, nil, false, func() error {
		called = true
		return nil
	}); err != nil || !called {
		t.Fatalf("normal cleanup: called=%t, error=%v", called, err)
	}
	if _, err := os.Stat(f.filename); !os.IsNotExist(err) {
		t.Fatalf("cleanup created an active transaction: %v", err)
	}
}

func TestWindowsStandaloneUninstallGuardsSameBootRepairBeforeRemoval(t *testing.T) {
	for _, witness := range []string{"prepared", "switching", "foreign"} {
		t.Run(witness, func(t *testing.T) {
			f, record := newWindowsUninstallFixture(t)
			record.Phase, record.WindowsInstallVerified = "repair", false
			record.PackagePath = filepath.Join(f.root, record.PackageSHA256+".guarded.exe")
			live, err := CurrentProcessIdentity()
			if err != nil {
				t.Fatal(err)
			}
			record.HandoffActor = &ProcessIdentity{PID: live.PID, StartID: live.StartID + 1}
			writeWindowsUninstallFixture(t, f, record)
			marker := record.TransactionID + " " + witness
			if witness == "foreign" {
				marker = strings.Repeat("f", 32) + " prepared"
			}
			if err := atomicWrite(windowsDeltaSwitchPath(f.root), []byte(marker)); err != nil {
				t.Fatal(err)
			}
			removed := false
			err = withWindowsUninstallPurge(t.Context(), f.root, f.installation, f.runtimeRoot, func(context.Context) (string, error) {
				return record.BootID, nil
			}, true, func() error {
				removed = true
				ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
				defer cancel()
				lock, err := nativeStateLock(ctx, f.root)
				if err == nil {
					releaseLock(lock)
					t.Fatal("recovery acquired the state lock during removal")
				}
				return nil
			})
			if witness == "prepared" {
				if err != nil || !removed {
					t.Fatalf("verified pre-dispatch failure should permit uninstall: %v", err)
				}
				if active, err := ReadNativeRecord(f.root); err != nil || active != nil {
					t.Fatalf("a waiting recovery worker could still claim the old record: %+v, %v", active, err)
				}
			} else if ErrorCode(err) != "handoff_restart_required" || removed {
				t.Fatalf("ambiguous installer state must be blocked before removal: %v", err)
			}
		})
	}
}

func TestWindowsUninstallPurgeKeepsRecordWhenAnotherWriterHoldsStateLock(t *testing.T) {
	f, record := newWindowsUninstallFixture(t)
	want := writeWindowsUninstallFixture(t, f, record)
	lock, err := nativeStateLock(t.Context(), f.root)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseLock(lock)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := withWindowsUninstallPurge(ctx, f.root, f.installation, f.runtimeRoot, nil, false, func() error {
		t.Error("cleanup ran with a concurrent state writer")
		return nil
	}); err == nil {
		t.Error("busy lock permitted cleanup")
	}
	assertUninstallRecordBytes(t, f.filename, want)
}

type observedUninstallLockWait struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (ctx *observedUninstallLockWait) Done() <-chan struct{} {
	ctx.once.Do(func() { close(ctx.waiting) })
	return ctx.Context.Done()
}

func TestWindowsUninstallPurgeReadsTheRecordAfterTakingStateLock(t *testing.T) {
	f, record := newWindowsUninstallFixture(t)
	writeWindowsUninstallFixture(t, f, record)
	lock, err := nativeStateLock(t.Context(), f.root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if lock != nil {
			releaseLock(lock)
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	observed := &observedUninstallLockWait{Context: ctx, waiting: make(chan struct{})}
	purged := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- withWindowsUninstallPurge(observed, f.root, f.installation, f.runtimeRoot, nil, false, func() error {
			purged <- struct{}{}
			return nil
		})
	}()
	select {
	case <-observed.waiting:
	case err := <-done:
		t.Fatalf("cleanup finished with the state lock still held: %v", err)
	case <-ctx.Done():
		t.Fatal("cleanup did not wait for the state lock")
	}
	live, err := CurrentProcessIdentity()
	if err != nil {
		t.Fatal(err)
	}
	record.TargetActor = &live
	want := writeWindowsUninstallFixture(t, f, record)
	releaseLock(lock)
	lock = nil
	select {
	case err := <-done:
		if err == nil || len(purged) != 0 {
			t.Errorf("cleanup ignored the live actor recorded while it waited: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("cleanup did not finish after the state lock was released")
	}
	assertUninstallRecordBytes(t, f.filename, want)
}

func TestWindowsUninstallPurgeRefusesAliasedTransactionDirectory(t *testing.T) {
	f, record := newWindowsUninstallFixture(t)
	want := writeWindowsUninstallFixture(t, f, record)
	updater := t.TempDir()
	alias := filepath.Join(updater, "native-v2")
	if runtime.GOOS == "windows" {
		command := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", alias, filepath.Dir(f.filename))
		if out, err := command.CombinedOutput(); err != nil {
			t.Fatalf("create fixture junction: %v: %s", err, out)
		}
	} else if err := os.Symlink(filepath.Dir(f.filename), alias); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(alias) })
	if err := withWindowsUninstallPurge(t.Context(), updater, f.installation, f.runtimeRoot, nil, false, func() error {
		t.Error("cleanup followed an aliased state directory")
		return nil
	}); err == nil {
		t.Error("aliased state directory permitted cleanup")
	}
	assertUninstallRecordBytes(t, f.filename, want)
}

func TestWindowsUninstallPurgeRefusesWriterWithoutActiveRecord(t *testing.T) {
	for _, scenario := range []string{"no active record", "disjoint external active record"} {
		t.Run(scenario, func(t *testing.T) {
			f, r := newWindowsUninstallFixture(t)
			installation, data := f.installation, f.runtimeRoot
			writer, err := BeginIndependentComponentWrite(t.Context(), f.root, data)
			if err != nil {
				t.Fatal(err)
			}
			defer ReleaseNativeLock(writer)
			var raw []byte
			if scenario == "disjoint external active record" {
				r.InstallationRoot = t.TempDir()
				r.Scope.Installation = r.InstallationRoot
				r.RuntimeRoot = t.TempDir()
				r.Scope.DataRoots = []string{r.RuntimeRoot}
				r.SourceStorage.VectorPath = filepath.Join(r.RuntimeRoot, "indexes")
				for family := range r.SourceStorage.Databases {
					r.SourceStorage.Databases[family] = filepath.Join(r.RuntimeRoot, family+".db")
				}
				raw = writeWindowsUninstallFixture(t, f, r)
			}
			purged := false
			if err := withWindowsUninstallPurge(t.Context(), f.root, installation, data, nil, false, func() error {
				purged = true
				return nil
			}); err == nil || purged {
				t.Errorf("cleanup ignored a live component writer: purge=%t, error=%v", purged, err)
			}
			if raw != nil {
				assertUninstallRecordBytes(t, f.filename, raw)
			} else if _, err := os.Stat(f.filename); !os.IsNotExist(err) {
				t.Errorf("cleanup created a transaction: %v", err)
			}
		})
	}
}

func TestWindowsUninstallPurgeKeepsFenceAfterCleanupProcessExits(t *testing.T) {
	if os.Getenv("LAZYMIND_UNINSTALL_FIXTURE_EXIT") == "1" {
		_ = withWindowsUninstallPurge(t.Context(), os.Getenv("LAZYMIND_UNINSTALL_FIXTURE_UPDATER"),
			os.Getenv("LAZYMIND_UNINSTALL_FIXTURE_INSTALL"), os.Getenv("LAZYMIND_UNINSTALL_FIXTURE_DATA"), nil, false, func() error {
				os.Exit(73)
				return nil
			})
		return
	}
	f, record := newWindowsUninstallFixture(t)
	want := writeWindowsUninstallFixture(t, f, record)
	command := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestWindowsUninstallPurgeKeepsFenceAfterCleanupProcessExits$")
	command.Env = append(os.Environ(), "LAZYMIND_UNINSTALL_FIXTURE_EXIT=1", "LAZYMIND_UNINSTALL_FIXTURE_UPDATER="+f.root,
		"LAZYMIND_UNINSTALL_FIXTURE_INSTALL="+f.installation, "LAZYMIND_UNINSTALL_FIXTURE_DATA="+f.runtimeRoot)
	if out, err := command.CombinedOutput(); err == nil {
		t.Fatal("cleanup subprocess returned before reaching the fixture exit")
	} else if status, ok := err.(*exec.ExitError); !ok || status.ExitCode() != 73 {
		t.Fatalf("cleanup subprocess did not exit inside data purge: %v: %s", err, out)
	}
	assertUninstallRecordBytes(t, f.filename, want)
	if _, err := os.Stat(uninstallArchivePath(f)); !os.IsNotExist(err) {
		t.Fatalf("the interrupted cleanup left a completed archive: %v", err)
	}
	if err := withWindowsUninstallPurge(t.Context(), f.root, f.installation, f.runtimeRoot, nil, false, func() error { return nil }); err != nil {
		t.Fatalf("retry cleanup after process exit: %v", err)
	}
	assertUninstallRecordBytes(t, uninstallArchivePath(f), want)
}
