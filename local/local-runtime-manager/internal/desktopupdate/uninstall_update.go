package desktopupdate

import (
	"context"
	"os"
	"path/filepath"
)

func withWindowsUninstallPurge(ctx context.Context, root, installationRoot, runtimeRoot string, bootID func(context.Context) (string, error), requireOwnedRecord bool, purge func() error) error {
	return withWindowsUninstallState(ctx, root, installationRoot, runtimeRoot, bootID, requireOwnedRecord, func(record *NativeRecord) error {
		if record == nil {
			return purge()
		}
		active := NativeRecordPath(root)
		archive := filepath.Join(filepath.Dir(active), "uninstalled-"+record.TransactionID+".json")
		if _, err := os.Lstat(archive); !os.IsNotExist(err) {
			if err == nil {
				err = os.ErrExist
			}
			return failure("update_record_write", err)
		}
		// Keep the active record as a startup fence until removal succeeds.
		if err := purge(); err != nil {
			return err
		}
		if err := moveUninstallRecord(active, archive); err != nil {
			return failure("update_record_write", err)
		}
		return nil
	})
}

func withWindowsUninstallState(ctx context.Context, root, installationRoot, runtimeRoot string, bootID func(context.Context) (string, error), requireOwnedRecord bool, action func(*NativeRecord) error) error {
	if !filepath.IsAbs(root) || !filepath.IsAbs(installationRoot) || !filepath.IsAbs(runtimeRoot) {
		return failure("path_invalid", nil)
	}
	active := NativeRecordPath(root)
	stateDir := filepath.Dir(active)
	for _, path := range []string{root, stateDir} {
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !info.IsDir() || policyCacheDirectoryIsReparsePoint(info) {
			return failure("path_invalid", err)
		}
	}
	var checkLockedState func(*os.File) error
	if requireOwnedRecord {
		check, release, err := pinWindowsUninstallAuthority(root)
		if err != nil {
			return err
		}
		defer release()
		checkLockedState = check
	}
	if err := checkUninstallStateFile(filepath.Join(stateDir, "state.lock")); err != nil {
		return err
	}
	lock, err := nativeStateLock(ctx, root)
	if err != nil {
		return err
	}
	defer releaseLock(lock)
	if checkLockedState != nil {
		if err := checkLockedState(lock); err != nil {
			return err
		}
	}
	if err := checkUninstallStateFile(active); err != nil {
		return err
	}
	record, err := ReadNativeRecord(root)
	if err != nil {
		return err
	}
	if err := checkUninstallComponentWriter(runtimeRoot); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if record == nil {
		return action(nil)
	}
	if record.Platform != "windows" || pathKey(filepath.Clean(record.InstallationRoot)) != pathKey(filepath.Clean(installationRoot)) ||
		pathKey(filepath.Clean(record.Scope.Installation)) != pathKey(filepath.Clean(installationRoot)) ||
		pathKey(filepath.Clean(record.RuntimeRoot)) != pathKey(filepath.Clean(runtimeRoot)) {
		if requireOwnedRecord {
			return failure("update_transaction_conflict", nil)
		}
		shared, err := ScopesIntersect(record.Scope, UpdateScope{DataRoots: []string{runtimeRoot}})
		if err != nil {
			return err
		}
		if shared {
			return failure("update_transaction_conflict", nil)
		}
		return action(nil)
	}
	for _, actor := range []*ProcessIdentity{record.SourceActor, record.HandoffActor, record.TargetActor} {
		if actor != nil {
			live, err := SameProcess(*actor)
			if err != nil || live {
				return failure("handoff_state_unknown", err)
			}
		}
	}
	// A dead updater cannot prove that its detached installer stopped. A
	// pending transaction has never launched it. A verified Windows install
	// has completed or been recovered. For other phases require a later boot.
	prepared := record.Mode == "windows-policy" && (record.Phase == "installing" || record.Phase == "repair") &&
		record.RepairTarget == nil && record.TargetActor == nil &&
		len(record.Activation) == 0 && isWindowsDeltaHandoff(record.PackagePath) && windowsDeltaPrepared(ctx, root, record)
	if record.Phase != "pending" && !record.WindowsInstallVerified && !prepared {
		if bootID == nil {
			return failure("handoff_state_unknown", nil)
		}
		current, err := bootID(ctx)
		if err != nil {
			return err
		}
		if err := verifyRepairBoot(root, record, current); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return action(record)
}

func checkUninstallStateFile(path string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || policyCacheDirectoryIsReparsePoint(info) {
		return failure("path_invalid", err)
	}
	return nil
}

func checkUninstallComponentWriter(runtimeRoot string) error {
	path := filepath.Join(runtimeRoot, "deps", "python-components", ".native-update.lock")
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return nil
	}
	if err := checkUninstallStateFile(path); err != nil {
		return err
	}
	lock, err := NativeComponentLock(runtimeRoot)
	if err != nil {
		return err
	}
	// Native update writers need nativeStateLock to start. Probe any previous
	// writer's lock, then close the data-root handle so purge can rename it.
	releaseLock(lock)
	return nil
}
