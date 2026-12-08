package desktopupdate

import (
	"context"
	"os"
	"path/filepath"
)

func withWindowsUninstallPurge(ctx context.Context, root, installationRoot, runtimeRoot string, bootID func(context.Context) (string, error), purge func() error) error {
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
	if err := checkUninstallStateFile(filepath.Join(stateDir, "state.lock")); err != nil {
		return err
	}
	lock, err := nativeStateLock(ctx, root)
	if err != nil {
		return err
	}
	defer releaseLock(lock)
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
		return purge()
	}
	if record.Platform != "windows" || pathKey(filepath.Clean(record.InstallationRoot)) != pathKey(filepath.Clean(installationRoot)) ||
		pathKey(filepath.Clean(record.Scope.Installation)) != pathKey(filepath.Clean(installationRoot)) ||
		pathKey(filepath.Clean(record.RuntimeRoot)) != pathKey(filepath.Clean(runtimeRoot)) {
		shared, err := ScopesIntersect(record.Scope, UpdateScope{DataRoots: []string{runtimeRoot}})
		if err != nil {
			return err
		}
		if shared {
			return failure("update_transaction_conflict", nil)
		}
		return purge()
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
	if record.Phase != "pending" && !record.WindowsInstallVerified {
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
	archive := filepath.Join(stateDir, "uninstalled-"+record.TransactionID+".json")
	if _, err := os.Lstat(archive); !os.IsNotExist(err) {
		if err == nil {
			err = os.ErrExist
		}
		return failure("update_record_write", err)
	}
	// Keep the active record as a persistent startup fence if the process
	// exits or is terminated while the data directory is being purged.
	if err := purge(); err != nil {
		return err
	}
	if err := moveUninstallRecord(active, archive); err != nil {
		return failure("update_record_write", err)
	}
	return nil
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
