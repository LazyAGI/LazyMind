package desktopupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/storagepath"
	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/winprocess"
	"golang.org/x/sys/windows"
)

// A published source helper, staged before shutdown, can finish a transaction
// even when the installed helper or public launcher already belong to B.
func WindowsDeltaRecoveryWorker(ctx context.Context, root, installation string, c Config, r *NativeRecord) (string, func(), error) {
	name, unpin, err := windowsDeltaRecoveryWorker(ctx, root, installation, c, r)
	switch ErrorCode(err) {
	case "policy_time", "trust_missing", "offer_changed":
		if r == nil {
			return "", nil, err
		}
		c.ReleaseID, c.Version = r.SourceReleaseID, r.SourceVersion
		source := WindowsPolicyRecoverySource(r)
		source.SystemVersion = windowsDeltaSystemVersion()
		if _, refreshErr := Discover(ctx, c, source, root, nil, time.Now()); refreshErr != nil {
			return "", nil, err
		}
		return windowsDeltaRecoveryWorker(ctx, root, installation, c, r)
	}
	return name, unpin, err
}

func windowsDeltaRecoveryWorker(ctx context.Context, root, installation string, c Config, r *NativeRecord) (string, func(), error) {
	_, _, err := WindowsUpdateApp(root, installation)
	if err != nil {
		return "", nil, err
	}
	if r == nil || r.InstallationRoot != installation || (r.Phase != "repair" && r.Phase != "installing") || r.Mode != "windows-policy" || r.WindowsInstallVerified ||
		r.RepairTarget != nil || r.TargetActor != nil || len(r.Activation) != 0 || !isWindowsDeltaHandoff(r.PackagePath) ||
		c.TrustDomain != r.TrustDomain || c.Audience != r.Audience || c.Channel != r.Channel || c.SigningIdentity != r.SigningIdentity || c.Platform != r.Platform || c.Arch != r.Arch ||
		(c.ReleaseID != r.SourceReleaseID && c.ReleaseID != r.TargetReleaseID) {
		return "", nil, failure("update_transaction_conflict", nil)
	}
	if strings.HasSuffix(r.PackagePath, ".guarded.exe") && !windowsDeltaPrepared(ctx, root, r) {
		// NSIS may outlive its worker. Only the existing complete-install
		// recovery route can admit a target after process creation.
		return "", nil, failure("handoff_state_unknown", nil)
	}
	for _, actor := range []*ProcessIdentity{r.SourceActor, r.HandoffActor} {
		if actor != nil {
			alive, err := SameProcess(*actor)
			if err != nil || alive {
				return "", nil, failure("handoff_state_unknown", err)
			}
		}
	}
	// Use the public launcher's immutable trust domain and keys with the source
	// identity independently located in the accepted policy.
	c.ReleaseID, c.Version = r.SourceReleaseID, r.SourceVersion
	env, err := ReadAcceptedEnvelope(c, root)
	if err != nil {
		return "", nil, err
	}
	d, err := windowsDeltaDecision(env, c, r, time.Now())
	if err != nil {
		return "", nil, err
	}
	if err := ValidateWindowsPolicyDownloadCache(root, c); err != nil {
		return "", nil, err
	}
	if _, err := DeliveryArtifact(root, c, d, r.PackagePath); err != nil {
		return "", nil, err
	}
	stage := windowsDeliveryStage(r.PackagePath, r.InstallationRoot)
	files, err := windowsDeltaManifest(ctx, stage, "source.json", c, d.Source)
	if err != nil {
		return "", nil, err
	}
	name := filepath.Join(stage, "worker.exe")
	for _, e := range files {
		if e.Path == windowsHelperName {
			pin, err := PinWindowsUpdatePath(name, false)
			if err != nil {
				return "", nil, err
			}
			if err := VerifyArtifact(ctx, name, Artifact{Size: e.Size, SHA256: e.SHA256}); err != nil {
				pin()
				return "", nil, err
			}
			return name, pin, nil
		}
	}
	return "", nil, failure("installed_manifest_invalid", nil)
}

// ApplyWindowsDelta keeps the durable startup fence and policy ledger locked
// while switching. A crash leaves each entry in either its signed old or new
// state. Recovery repeats the same authorized operations from the two manifests.
func ApplyWindowsDelta(ctx context.Context, root string, c Config, expected *NativeRecord, actor ProcessIdentity, resume bool, measureSource func() (LocalState, error), launchSource func(string) error, startInstaller func() error) (result error) {
	defer func() {
		if WindowsDeltaSourceReleased(result) {
			releaseWindowsDeltaStage(context.WithoutCancel(ctx), root, expected)
		}
	}()
	if expected != nil && IsWindowsFileSwitch(expected.PackagePath) {
		releaseNSIS, err := reserveWindowsInstallerSlot()
		if err != nil {
			return err
		}
		defer releaseNSIS()
		releaseInstaller, err := lockWindowsInstallerForUpdate(ctx)
		if err != nil {
			return err
		}
		defer releaseInstaller()
	}
	lock, err := nativeStateLock(ctx, root)
	if err != nil {
		return err
	}
	defer releaseLock(lock)
	r, err := ReadNativeRecord(root)
	if err != nil {
		return err
	}
	if r == nil || expected == nil || r.TransactionID != expected.TransactionID || r.Mode != "windows-policy" || r.WindowsInstallVerified || r.RepairTarget != nil || r.SourceActor == nil || r.TargetActor != nil || len(r.Activation) != 0 ||
		r.SourceReleaseID != c.ReleaseID || r.SourceVersion != c.Version || r.SigningIdentity != c.SigningIdentity || r.TrustDomain != c.TrustDomain || r.Channel != c.Channel || r.Audience != c.Audience || r.Platform != c.Platform || r.Arch != c.Arch ||
		!isWindowsDeltaHandoff(r.PackagePath) || r.InstallationRoot != expected.InstallationRoot {
		return failure("update_transaction_conflict", nil)
	}
	if resume {
		if !reflect.DeepEqual(r, expected) {
			return failure("update_transaction_conflict", nil)
		}
		name, unpin, err := windowsDeltaRecoveryWorker(ctx, root, r.InstallationRoot, c, r)
		if err != nil {
			return err
		}
		defer unpin()
		self, err := os.Executable()
		if err != nil || !strings.EqualFold(self, name) {
			return failure("update_transaction_conflict", err)
		}
	} else {
		claimed := *expected
		claimed.HandoffActor = &actor
		if r.Phase != "installing" || !reflect.DeepEqual(&claimed, r) {
			return failure("update_transaction_conflict", nil)
		}
	}
	cache := DownloadCacheDirectory(root, c)
	release, err := acquireDownloadLock(ctx, cache)
	if err != nil {
		return err
	}
	defer release()
	ledger, err := lockPolicyLedger(ctx, policyLedgerDirectory(root, c))
	if err != nil {
		return err
	}
	defer releaseLock(ledger)
	env, err := ReadAcceptedEnvelope(c, root)
	if err != nil {
		return err
	}
	d, err := windowsDeltaDecision(env, c, r, time.Now())
	if err != nil {
		return err
	}
	app, installedStorage, err := WindowsUpdateApp(root, r.InstallationRoot)
	if err != nil {
		return err
	}
	appPin, err := PinWindowsUpdatePath(app, true)
	if err != nil {
		return err
	}
	defer appPin()
	guarded := strings.HasSuffix(r.PackagePath, ".guarded.exe")
	cdc := strings.HasSuffix(r.PackagePath, cdcManifestSuffix)
	markerPath := windowsDeltaSwitchPath(root)
	prepared := r.TransactionID + " prepared"
	newSwitch := windowsDeltaPrepared(ctx, root, r)
	if (!resume || guarded) && !newSwitch {
		return failure("update_transaction_conflict", nil)
	}
	if resume {
		r.HandoffActor = &actor
		r.Phase, r.Reason = "installing", ""
		if err := writeNativeRecord(root, r); err != nil {
			return failure("update_record_write", err)
		}
	}
	// Legacy transactions without an explicit pre-write witness can only
	// finish forward. Full source verification alone misses target-only files.
	stopBeforeMutation := func(conflict error) error {
		if ctx.Err() != nil || !newSwitch || !windowsDeltaPrepared(ctx, root, r) {
			return conflict
		}
		reason := ErrorCode(conflict)
		if reason != windowsUnownedContent {
			if !guarded && !cdc {
				return conflict
			}
			reason = windowsPreflightFailed
		}
		preflight := windowsInstallPhaseError{error: conflict, phase: "preflight"}
		validationFailed := func(err error) error {
			return errors.Join(windowsInstallPhaseError{error: err, phase: "source_validation"}, preflight)
		}
		launcher := filepath.Join(app, "LazyMind.exe")
		pinLauncher, err := PinWindowsUpdatePath(launcher, false)
		if err != nil {
			return validationFailed(err)
		}
		defer pinLauncher()
		manager := filepath.Join(r.InstallationRoot, "bin", "local-runtime-manager.exe")
		pinManager, err := PinWindowsUpdatePath(manager, false)
		if err != nil {
			return validationFailed(err)
		}
		defer pinManager()
		componentLock, err := NativeComponentLock(r.RuntimeRoot)
		if err != nil {
			return validationFailed(failure("component_state_unknown", err))
		}
		defer releaseLock(componentLock)
		proveRegistration := func() error {
			_, release, err := windowsRegistrationHandles(app, r.SourceVersion, r.SourceVersion, false)
			if err != nil {
				return failure("native_install_registration", err)
			}
			release()
			return nil
		}
		stopped := stopUnmodifiedWindowsDelta(ctx, root, app, r, d.Source, c, reason, measureSource, proveRegistration)
		if !WindowsDeltaSourceReleased(stopped) {
			return validationFailed(stopped)
		}
		if err := launchSource(launcher); err != nil {
			return errors.Join(stopped, preflight, windowsInstallPhaseError{error: err, phase: "source_launch"})
		}
		return errors.Join(stopped, preflight)
	}
	stage := windowsDeliveryStage(r.PackagePath, r.InstallationRoot)
	stagePin, err := PinWindowsUpdatePath(stage, true)
	if err != nil {
		return stopBeforeMutation(err)
	}
	defer stagePin()
	var plan *windowsDeltaPlan
	if guarded {
		if startInstaller == nil {
			return stopBeforeMutation(failure("native_install_unavailable", nil))
		}
		hold, err := PinWindowsUpdatePath(r.PackagePath, false)
		if err != nil {
			return stopBeforeMutation(err)
		}
		defer hold()
		if err := VerifyDelivery(ctx, root, c, d, r.PackagePath); err != nil {
			return stopBeforeMutation(err)
		}
		plan, err = windowsFullSourcePlan(ctx, c, d, cache, stage, "source.json")
		if err != nil {
			return stopBeforeMutation(err)
		}
		if installedStorage {
			plan.storageMarker = storagepath.AppMarker
		}
	} else {
		var hold windowsDeliveryPin
		plan, hold, err = loadWindowsDelta(ctx, c, d, cache, r.PackagePath, stage, "source.json")
		if err != nil {
			return stopBeforeMutation(err)
		}
		defer hold.Close()
	}
	// The CDC switch renames staged files into App. A guarded full
	// delivery delegates program staging to the native installer.
	if !guarded && !strings.EqualFold(filepath.VolumeName(stage), filepath.VolumeName(app)) {
		return failure("native_install_location_mismatch", nil)
	}
	markSwitch := func() error {
		if err := atomicWrite(markerPath, []byte(r.TransactionID+" switching")); err != nil {
			return failure("update_record_write", err)
		}
		return nil
	}
	if guarded {
		// A file can appear in an already visited directory while the signed
		// Python inventory is still being checked. Leave the notification
		// latched throughout the scan and the durable marker write.
		const changes = windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_DIR_NAME | windows.FILE_NOTIFY_CHANGE_SIZE | windows.FILE_NOTIFY_CHANGE_LAST_WRITE | windows.FILE_NOTIFY_CHANGE_ATTRIBUTES
		watch, err := windows.FindFirstChangeNotification(app, true, changes)
		if err != nil {
			return stopBeforeMutation(failure(windowsUnownedContent, err))
		}
		defer windows.FindCloseChangeNotification(watch)
		unchanged := func() error {
			state, err := windows.WaitForSingleObject(watch, 0)
			if err != nil || state != uint32(windows.WAIT_TIMEOUT) {
				return failure(windowsUnownedContent, err)
			}
			return nil
		}
		mark := func() error {
			if err := unchanged(); err != nil {
				return stopBeforeMutation(err)
			}
			if err := markSwitch(); err != nil {
				return stopBeforeMutation(err)
			}
			return nil
		}
		start := func() error {
			if conflict := unchanged(); conflict != nil {
				// This worker still owns the locks and has not created NSIS.
				if err := atomicWrite(markerPath, []byte(prepared)); err != nil {
					return errors.Join(failure("update_record_write", err), conflict)
				}
				return stopBeforeMutation(conflict)
			}
			return startInstaller()
		}
		return plan.startGuardedWindowsInstaller(ctx, app, stopBeforeMutation, mark, start)
	}
	var legacyProgram *legacyProgramTransition
	if err := plan.ensureTargetPython(ctx, stage, app); err != nil {
		return stopBeforeMutation(err)
	}
	if !installedStorage && !plan.requiresFull {
		legacyProgram, err = plan.prepareLegacyProgramInventory(ctx, app, stage, !newSwitch)
		if err != nil {
			return stopBeforeMutation(err)
		}
	}
	if err := plan.checkWindowsDestinations(ctx, app, !newSwitch); err != nil {
		return stopBeforeMutation(err)
	}
	if plan.requiresFull {
		return failure("offer_changed", nil)
	}
	registration, closeRegistration, err := windowsDeltaRegistration(app, r.SourceVersion, r.TargetVersion)
	if err != nil {
		return failure("native_install_registration", err)
	}
	defer closeRegistration()
	if err := windowsDeltaSpace(app, 4096*uint64(1+len(plan.mkdir)+len(plan.write))); err != nil {
		return err
	}
	if newSwitch {
		if err := markSwitch(); err != nil {
			return err
		}
	}
	var mutated bool
	if err := plan.installWindowsFiles(ctx, app, stage, !newSwitch, &mutated); err != nil {
		// A name can be claimed between preflight and our first operation.
		// Only this live worker can attest that every attempted write failed.
		if newSwitch && !mutated && (cdc || ErrorCode(err) == windowsUnownedContent) {
			if err := atomicWrite(markerPath, []byte(prepared)); err != nil {
				return failure("update_record_write", err)
			}
			return stopBeforeMutation(err)
		}
		return err
	}
	if err := legacyProgram.publish(ctx, app); err != nil {
		return err
	}
	if err := legacyProgram.commit(ctx, app); err != nil {
		return err
	}
	return registration()
}

const windowsManagerName = "resources/runtime/bin/local-runtime-manager.exe"

// The resident guard can outlive Electron. Never signal it or wait for
// another installation's manager. Reuse the dispatcher's identity-bound wait.
func waitWindowsManagerExit(ctx context.Context, manager string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	processes, err := winprocess.Snapshot(ctx)
	if err != nil {
		return err
	}
	for _, process := range processes {
		image := winprocess.Text(process.ExecutablePath)
		if !strings.EqualFold(filepath.Base(image), filepath.Base(manager)) {
			continue
		}
		// Toolhelp may only have obtained a basename. An unqueryable
		// live manager is not evidence that it belongs to another install.
		if !filepath.IsAbs(image) || process.StartID == 0 {
			image, process.StartID = winprocess.ImageIdentity(process.ProcessID)
			if !filepath.IsAbs(image) || process.StartID == 0 {
				if stamp, err := processStamp(int(process.ProcessID)); err == nil && stamp == 0 {
					continue
				}
				return failure("process_identity", nil)
			}
		}
		if !strings.EqualFold(image, manager) {
			continue
		}
		actor := ProcessIdentity{PID: int(process.ProcessID), StartID: process.StartID}
		handle, err := OpenWindowsHandoffProcess(actor, image)
		if err != nil {
			// The guard can finish between the snapshot and opening its handle.
			if alive, checkErr := SameProcess(actor); checkErr == nil && !alive {
				continue
			}
			return err
		}
		err = WaitWindowsHandoffProcess(ctx, handle)
		_ = windows.CloseHandle(handle)
		if err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (p *windowsDeltaPlan) installWindowsFiles(ctx context.Context, app, stage string, replay bool, mutated *bool) error {
	// Open every replacement before the first live write. The same handles
	// deny writes and deletion until their checked bytes have been renamed.
	var completed map[string]bool
	if replay {
		completed = make(map[string]bool)
	}
	if err := p.ensureTargetPython(ctx, stage, app); err != nil {
		return err
	}
	pinned := make(map[string]*os.File, len(p.write))
	defer func() {
		for _, f := range pinned {
			f.Close()
		}
	}()
	for i, name := range p.write {
		// The switching marker can precede the very first move. Only a
		// verified, pinned target proves that a stage file is dispensable.
		if replay {
			dst := filepath.Join(app, filepath.FromSlash(name))
			old, hadSource := p.before.files[name]
			hold, err := PinWindowsUpdatePath(dst, false)
			if err == nil {
				target := p.after.files[name]
				if VerifyArtifact(ctx, dst, Artifact{Size: target.Size, SHA256: target.SHA256}) == nil {
					defer hold()
					completed[name] = true
					continue
				}
				if !hadSource || VerifyArtifact(ctx, dst, Artifact{Size: old.Size, SHA256: old.SHA256}) != nil {
					hold()
					return windowsFileError(failure(windowsUnownedContent, nil), "verify_replay", name, i+1)
				}
				hold()
			} else if hadSource || !errors.Is(err, os.ErrNotExist) {
				return windowsFileError(err, "pin_replay", name, i+1)
			}
		}
		f, err := openWindowsDeltaFile(stagedWindowsFile(stage, "new-", name))
		if err != nil {
			return windowsFileError(err, "open_stage", name, i+1)
		}
		pinned[name] = f
		if err := checkWindowsDeltaHandle(ctx, f, p.after.files[name]); err != nil {
			return windowsFileError(err, "verify_stage", name, i+1)
		}
	}
	// Even an unchanged manager may still be running cleanup. Check before
	// the Python switch and on replay, not just at the manager's write slot.
	var releaseManager func()
	if p.cdc {
		name := windowsManagerName
		if actual := p.before.names[strings.ToUpper(name)]; actual != "" {
			name = actual
		}
		manager := filepath.Join(app, name)
		if err := waitWindowsManagerExit(ctx, manager); err != nil {
			return windowsFileError(err, "wait_exit", name, 0)
		}
		if pinned[name] != nil {
			release, err := PinWindowsUpdatePath(filepath.Dir(manager), true)
			if err != nil {
				return windowsFileError(err, "pin_parent", name, 0)
			}
			defer release()
			parent, err := openWindowsRenameParent(manager)
			if err != nil {
				return windowsFileError(err, "open_rename_parent", name, 0)
			}
			defer windows.CloseHandle(parent)
			// Replacing a destination requires all readers to close, including
			// those that share delete access. Reserve it until its write slot.
			current, err := openWindowsDeltaFileWithShare(manager, 0)
			if err != nil {
				return windowsFileError(err, "open_for_replace", name, 0)
			}
			releaseManager = sync.OnceFunc(func() { _ = current.Close() })
			defer releaseManager()
			if err := checkWindowsDeltaHandle(ctx, current, p.before.files[name]); err != nil {
				return windowsFileError(err, "verify_source", name, 0)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.pythonChanged() {
		if err := p.switchCDCPython(ctx, app, stage, replay, mutated); err != nil {
			return err
		}
	}
	for _, name := range p.mkdir {
		dst := filepath.Join(app, filepath.FromSlash(name))
		pin, err := PinWindowsUpdatePath(filepath.Dir(dst), true)
		if err != nil {
			return err
		}
		err = os.Mkdir(dst, 0755)
		if err == nil {
			*mutated = true
		}
		pin()
		if errors.Is(err, os.ErrExist) && !replay {
			return failure(windowsUnownedContent, err)
		}
		if err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		pin, err = PinWindowsUpdatePath(dst, true)
		if err != nil {
			return err
		}
		pin()
	}
	for i, name := range append(append([]string{}, p.write...), p.unlink...) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if completed[name] {
			continue
		}
		if releaseManager != nil && strings.EqualFold(name, windowsManagerName) {
			releaseManager()
		}
		dst := filepath.Join(app, filepath.FromSlash(name))
		newEntry, hasTarget := p.after.files[name]
		old, hadSource := p.before.files[name]
		err := func() error {
			pin, err := PinWindowsUpdatePath(filepath.Dir(dst), true)
			if err != nil {
				if !hasTarget && errors.Is(err, os.ErrNotExist) {
					return nil
				}
				return err
			}
			defer pin()
			_, err = os.Lstat(dst)
			if err == nil {
				if !hadSource && !replay {
					return failure(windowsUnownedContent, nil)
				}
				hold, err := PinWindowsUpdatePath(dst, false)
				if err != nil {
					return err
				}
				if hasTarget && VerifyArtifact(ctx, dst, Artifact{Size: newEntry.Size, SHA256: newEntry.SHA256}) == nil {
					hold()
					return nil
				}
				if !hadSource {
					hold()
					return failure(windowsUnownedContent, nil)
				}
				err = VerifyArtifact(ctx, dst, Artifact{Size: old.Size, SHA256: old.SHA256})
				hold()
				if err != nil {
					return err
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			} else if !hasTarget {
				return nil
			} else if hadSource {
				return failure("installed_manifest_file", err)
			}
			if !hasTarget {
				file, err := openWindowsDeltaFile(dst)
				if err != nil {
					return err
				}
				defer file.Close()
				if err := checkWindowsDeltaHandle(ctx, file, old); err != nil {
					return err
				}
				deleteFile := byte(1)
				err = windows.SetFileInformationByHandle(windows.Handle(file.Fd()), windows.FileDispositionInfo, &deleteFile, 1)
				if err == nil {
					*mutated = true
				}
				return err
			}
			file := pinned[name]
			if file == nil {
				return failure("installed_manifest_file", nil)
			}
			// The public launcher waits for Electron and may still be exiting.
			deadline := time.Now().Add(5 * time.Second)
			for {
				err := renameWindowsDeltaHandle(file, dst, hadSource)
				if err == nil {
					*mutated = true
					file.Close()
					delete(pinned, name)
					return nil
				}
				if !hadSource && (errors.Is(err, windows.ERROR_FILE_EXISTS) || errors.Is(err, windows.ERROR_ALREADY_EXISTS)) {
					return failure(windowsUnownedContent, err)
				}
				if name != "LazyMind.exe" || !(errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED)) || time.Now().After(deadline) {
					return windowsFileError(err, "rename", name, i+1)
				}
				if err := waitForRetry(ctx, 100*time.Millisecond); err != nil {
					return err
				}
			}
		}()
		if err != nil {
			return windowsFileError(err, "switch", name, i+1)
		}
	}
	for _, name := range p.rmdir {
		dst := filepath.Join(app, filepath.FromSlash(name))
		pin, err := PinWindowsUpdatePath(filepath.Dir(dst), true)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		hold, err := PinWindowsUpdatePath(dst, true)
		if err == nil {
			hold()
			native, conv := windows.UTF16PtrFromString(dst)
			err = conv
			if err == nil {
				err = windows.RemoveDirectory(native)
				if err == nil {
					*mutated = true
				}
			}
		}
		pin()
		if errors.Is(err, windows.ERROR_DIR_NOT_EMPTY) {
			return failure(windowsUnownedContent, err)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if p.pythonChanged() {
		return finishCDCPython(ctx, app, stage, mutated)
	}
	return nil
}

// Hold an exclusive rename right on the exact regular file whose bytes were
// verified. NtSetInformationFile renames this handle, never a reopened path.
func openWindowsDeltaFile(path string) (*os.File, error) {
	return openWindowsDeltaFileWithShare(path, windows.FILE_SHARE_READ)
}

func openWindowsDeltaFileWithShare(path string, share uint32) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ|windows.DELETE, share, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	var info windows.ByHandleFileInformation
	err = windows.GetFileInformationByHandle(handle, &info)
	if err != nil || info.NumberOfLinks != 1 || info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		windows.CloseHandle(handle)
		return nil, failure("path_invalid", err)
	}
	if share == 0 && info.FileAttributes&windows.FILE_ATTRIBUTE_READONLY != 0 {
		windows.CloseHandle(handle)
		return nil, windows.ERROR_ACCESS_DENIED
	}
	return os.NewFile(uintptr(handle), path), nil
}

func checkWindowsDeltaHandle(ctx context.Context, file *os.File, e installedManifestEntry) error {
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(contextReader{ctx, file}, e.Size+1))
	if err != nil || n != e.Size || hex.EncodeToString(hash.Sum(nil)) != e.SHA256 {
		return failure("artifact_hash", err)
	}
	return nil
}

func openWindowsRenameParent(dst string) (windows.Handle, error) {
	dir, err := windows.UTF16PtrFromString(filepath.Dir(dst))
	if err != nil {
		return 0, err
	}
	return windows.CreateFile(dir, windows.FILE_WRITE_DATA|windows.FILE_TRAVERSE|windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
}

func renameWindowsDeltaHandle(file *os.File, dst string, replace bool) error {
	parent, err := openWindowsRenameParent(dst)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(parent)
	name, err := windows.UTF16FromString(filepath.Base(dst))
	if err != nil {
		return err
	}
	name = name[:len(name)-1]
	type renameInfo struct {
		Replace uint32
		Root    windows.Handle
		Length  uint32
		Name    [1]uint16
	}
	var layout renameInfo
	buf := make([]byte, int(unsafe.Offsetof(layout.Name))+2*len(name))
	info := (*renameInfo)(unsafe.Pointer(&buf[0]))
	info.Root, info.Length = parent, uint32(len(name)*2)
	if replace {
		info.Replace = 1
	}
	copy(unsafe.Slice(&info.Name[0], len(name)), name)
	var status windows.IO_STATUS_BLOCK
	err = windows.NtSetInformationFile(windows.Handle(file.Fd()), &status, &buf[0], uint32(len(buf)), windows.FileRenameInformation)
	if code, ok := err.(windows.NTStatus); ok {
		return windowsRenameStatus{error: code.Errno(), status: uint32(code)}
	}
	return err
}

func verifyWindowsDeltaResult(ctx context.Context, root string, c Config, r *NativeRecord, envelope []byte, now time.Time) error {
	d, err := windowsDeltaDecision(envelope, c, r, now)
	if err != nil {
		return err
	}
	app, installedStorage, err := WindowsUpdateApp(root, r.InstallationRoot)
	if err != nil {
		return err
	}
	stage := windowsDeliveryStage(r.PackagePath, r.InstallationRoot)
	p, hold, err := loadWindowsDelta(ctx, c, d, DownloadCacheDirectory(root, c), r.PackagePath, stage, "source.json")
	if err != nil {
		return err
	}
	defer hold.Close()
	if p.pythonChanged() {
		if err := p.ensureTargetPython(ctx, stage, app); err != nil {
			return err
		}
		if err := p.verifyCDCPython(ctx, filepath.Join(app, pythonRuntimePrefix)); err != nil {
			return err
		}
	}
	for dir := range p.after.dirs {
		pin, err := PinWindowsUpdatePath(filepath.Join(app, filepath.FromSlash(dir)), true)
		if err != nil {
			return err
		}
		pin()
	}
	for _, name := range append(append([]string{}, p.unlink...), p.rmdir...) {
		if _, err := os.Lstat(filepath.Join(app, filepath.FromSlash(name))); !errors.Is(err, os.ErrNotExist) {
			return failure("installed_manifest_file", err)
		}
	}
	if !installedStorage {
		if err := p.verifyLegacyProgramInventory(ctx, app, stage); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func lockWindowsInstallerForUpdate(ctx context.Context) (func(), error) {
	// NSIS owns the program slot across helper calls. Take it before the
	// recovery mutex and native state lock, in the same order as setup.
	releaseSlot, err := storagepath.ReserveInstallerMutationSlot()
	if err != nil {
		return nil, failure("handoff_state_unknown", err)
	}
	release, err := storagepath.AcquireInstallerRecoveryLock(ctx)
	if err != nil {
		releaseSlot()
		return nil, failure("handoff_state_unknown", err)
	}
	unlock := func() {
		release()
		releaseSlot()
	}
	if err := storagepath.CheckInstallerRecoveryIdle(); err != nil {
		unlock()
		return nil, failure("handoff_state_unknown", err)
	}
	return unlock, nil
}

// Older electron-builder installers only have a session-local APP_GUID slot.
// New full installers also share the SID-scoped program slot with the updater.
func reserveWindowsInstallerSlot() (func(), error) {
	handle, err := windows.CreateMutex(nil, false, windows.StringToUTF16Ptr(storagepath.InstallerAppGUID))
	if err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			windows.CloseHandle(handle)
		}
		return nil, failure("handoff_state_unknown", err)
	}
	return func() { windows.CloseHandle(handle) }, nil
}
