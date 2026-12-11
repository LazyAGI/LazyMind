//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/storagepath"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	legacyPendingValue  = storagepath.InstallRecoveryLegacyUpgrade
	legacyKeptDataValue = "KeptLegacyLayout"
)

type keptLegacyLayout struct {
	RetainedData string
	LegacyID     installDirectoryID
}

type legacyUpgradeState struct {
	AppID, BackupID           installDirectoryID
	Program                   []uninstallObject
	Sources                   []legacyPublishedFile
	ReceiptDigest             string
	PayloadVerified           bool
	InstallerPID              uint32
	InstallerStart            uint64
	Moved, Verified, Cleaning bool
	CleanupOnly               bool
	RollingBack               bool
}

type legacyPublishedFile struct {
	File   uninstallObject
	Source string
}

type pendingLegacyUpgrade struct {
	App, Stage string
	ID         installDirectoryID
}

func legacyProgramDirectory(data string) string {
	return filepath.Join(filepath.Dir(data), "Programs", appDataLeaf)
}

func registeredRetainedData(app string) (string, error) {
	value, err := readInstallStringRaw(storagepath.DataKey, "DataRoot")
	if err != nil || value == "" {
		return "", err
	}
	if !filepath.IsAbs(value) ||
		(executableMatchesRoots(value, []string{app}) && !executableMatchesRoots(value, compactRoots(filepath.Join(app, "Data"), filepath.Join(app, "App")))) {
		return "", errors.New("registered retained data overlaps the replaceable program")
	}
	if err := validateOwnedData(value); err != nil {
		return "", err
	}
	return filepath.Clean(value), nil
}

func resolveInstallerStorage(legacy string) (string, bool, error) {
	data, modern, err := storagepath.Resolve("")
	if err == nil {
		if modern {
			keep, err := keptLegacyDataApplies(legacy, data)
			if err != nil {
				return "", false, err
			}
			if keep {
				return "", false, nil
			}
		}
		return data, modern, nil
	}
	app := legacyProgramDirectory(legacy)
	registered, regErr := readInstallStringRaw(storagepath.InstallKey, "InstallLocation")
	if regErr != nil || !samePath(registered, app) {
		return "", false, err
	}
	if retained, retainedErr := registeredRetainedData(app); retainedErr != nil || retained == "" {
		return "", false, err
	}
	if info, statErr := os.Lstat(filepath.Join(app, "LazyMind.exe")); statErr != nil || !info.Mode().IsRegular() {
		return "", false, err
	}
	return "", false, nil
}

func keptLegacyDataApplies(legacy, retained string) (bool, error) {
	value, err := readInstallStringRaw(storagepath.DataKey, legacyKeptDataValue)
	if err != nil || value == "" {
		return false, err
	}
	registered, err := readInstallStringRaw(storagepath.InstallKey, "InstallLocation")
	if err != nil || registered != "" {
		return false, err
	}
	var kept keptLegacyLayout
	if err := json.Unmarshal([]byte(value), &kept); err != nil {
		return false, err
	}
	if kept.LegacyID == (installDirectoryID{}) || !samePath(kept.RetainedData, retained) {
		return false, nil
	}
	actual, err := directoryIdentity(legacy)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil || actual != kept.LegacyID {
		return false, err
	}
	sid, err := currentUserSID()
	if err != nil {
		return false, err
	}
	return true, privateOwner(legacy, sid)
}

func rememberKeptLegacyData(session installSession) error {
	if session.Removal.Purge || session.RetainedData == "" {
		return clearKeptLegacyData()
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, storagepath.DataKey, registry.QUERY_VALUE|registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return err
	}
	defer key.Close()
	id, err := directoryIdentity(session.Data)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := privateOwner(session.Data, session.Owner); err != nil {
		return err
	}
	content, err := json.Marshal(keptLegacyLayout{RetainedData: session.RetainedData, LegacyID: id})
	if err != nil {
		return err
	}
	if err := key.SetStringValue(legacyKeptDataValue, string(content)); err != nil {
		return err
	}
	return flushInstallRegistry(key)
}

func clearKeptLegacyData() error {
	key, err := registry.OpenKey(registry.CURRENT_USER, storagepath.DataKey, registry.SET_VALUE|registry.WOW64_64KEY)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer key.Close()
	if err := key.DeleteValue(legacyKeptDataValue); errors.Is(err, registry.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return flushInstallRegistry(key)
}

func validateProtectedLegacySession(session installSession) error {
	legacy, err := localAppDataRoot()
	if err != nil {
		return err
	}
	if !samePath(session.App, legacyProgramDirectory(legacy)) || !samePath(session.Data, legacy) ||
		(session.Program["InstallLocation"] != "" && !samePath(session.Program["InstallLocation"], session.App)) {
		return errors.New("protected upgrade does not identify the registered legacy installation")
	}
	registered, err := readInstallStringRaw(storagepath.InstallKey, "InstallLocation")
	if err != nil {
		return err
	}
	if registered != "" && !samePath(registered, session.App) {
		return errors.New("the legacy installation registration changed during setup")
	}
	current, err := registeredRetainedData(session.App)
	if err != nil {
		return err
	}
	if !samePath(current, session.RetainedData) &&
		!(current == "" && session.LegacyUpgrade != nil && session.LegacyUpgrade.CleanupOnly) {
		return errors.New("the retained data registration changed during setup")
	}
	return privateOwner(session.App, session.Owner)
}

func readPendingLegacyUpgrade() (pendingLegacyUpgrade, error) {
	var pending pendingLegacyUpgrade
	value, err := readInstallStringRaw(freshRecoveryKey, legacyPendingValue)
	if err != nil || value == "" {
		return pending, err
	}
	if err := json.Unmarshal([]byte(value), &pending); err != nil {
		return pending, err
	}
	if !filepath.IsAbs(pending.App) || !filepath.IsAbs(pending.Stage) || pending.ID == (installDirectoryID{}) ||
		!samePath(filepath.Dir(pending.Stage), filepath.Join(filepath.Dir(pending.App), ".install-tmp")) ||
		!strings.HasPrefix(filepath.Base(pending.Stage), "install-") {
		return pending, errors.New("invalid protected upgrade recovery location")
	}
	return pending, nil
}

func recordPendingLegacyUpgrade(pending pendingLegacyUpgrade) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, freshRecoveryKey, registry.QUERY_VALUE|registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return err
	}
	defer key.Close()
	if pending.Stage == "" {
		if err := key.DeleteValue(legacyPendingValue); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
	} else {
		raw, err := json.Marshal(pending)
		if err != nil {
			return err
		}
		if err := key.SetStringValue(legacyPendingValue, string(raw)); err != nil {
			return err
		}
	}
	return flushInstallRegistry(key)
}

func saveProtectedProgramDigest(app, digest string) error {
	key, err := registry.OpenKey(registry.CURRENT_USER, storagepath.InstallKey, registry.QUERY_VALUE|registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return err
	}
	defer key.Close()
	registered, kind, err := key.GetStringValue("InstallLocation")
	if err != nil || kind != registry.SZ || !samePath(registered, app) {
		return errors.Join(errors.New("the protected program registration changed before recording its files"), err)
	}
	if err := key.SetStringValue(legacyProgramDigestValue, digest); err != nil {
		return err
	}
	return flushInstallRegistry(key)
}

func stageProtectedLegacyProgram(opts commandOptions, session installSession) error {
	if pending, err := readPendingLegacyUpgrade(); err != nil || pending.Stage != "" {
		return errors.Join(errors.New("another protected legacy upgrade is pending"), err)
	}
	if err := leaveAppForMutation(session.App, opts.StageDir); err != nil {
		return err
	}
	state := &legacyUpgradeState{InstallerPID: session.LegacyInstallerPID, InstallerStart: session.LegacyInstallerStart}
	var err error
	state.AppID, err = directoryIdentity(session.App)
	if err != nil {
		return err
	}
	if session.Program["InstallLocation"] != "" {
		inventory, err := legacyProgramInventory(session.App, session.Program[legacyProgramDigestValue])
		if err != nil {
			return err
		}
		state.Program, err = ownedLegacyProgramFiles(session.App, inventory)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(state.Program, func(entry uninstallObject) bool { return strings.EqualFold(entry.Name, "LazyMind.exe") }) {
			return fmt.Errorf("cannot verify the installed program: %s", filepath.Join(session.App, "LazyMind.exe"))
		}
	}
	targets := append(slices.Clone(session.LegacyPayload), payloadFile{Path: legacyProgramManifest})
	if err := checkLegacyPayloadDestinations(session.App, targets, state.Program); err != nil {
		return err
	}
	pythonDirs, err := legacyPythonDirectories(session.App, session.LegacyPayload, state.Program)
	if err != nil {
		return err
	}
	backup := filepath.Join(opts.StageDir, "old-app")
	if _, err := createDirectoryWithPrivateACL(backup, session.Owner); err != nil {
		return err
	}
	state.BackupID, err = directoryIdentity(backup)
	if err != nil {
		return err
	}
	stageID, err := directoryIdentity(opts.StageDir)
	if err != nil {
		return err
	}
	session.LegacyUpgrade = state
	if err := writeInstallSession(opts.StageDir, session); err != nil {
		return err
	}
	if err := recordPendingLegacyUpgrade(pendingLegacyUpgrade{App: session.App, Stage: opts.StageDir, ID: stageID}); err != nil {
		return err
	}
	if err := moveLegacyProgramToBackup(session.App, backup, state.BackupID, state.Program, false); err != nil {
		return err
	}
	for _, dir := range pythonDirs {
		if err := removeUninstallObject(filepath.Join(session.App, dir.Name), dir, false); err != nil {
			return err
		}
	}
	state.Moved = true
	return writeInstallSession(opts.StageDir, session)
}

func recordProtectedPayload(opts commandOptions, manifest payloadManifest, session installSession) error {
	state := session.LegacyUpgrade
	if state == nil || !state.Moved || state.Cleaning || state.CleanupOnly || state.RollingBack ||
		!samePath(opts.PayloadDir, filepath.Join(opts.StageDir, "7z-out")) {
		return errors.New("protected program replacement is not ready for validation")
	}
	if len(session.LegacyPayload) != len(manifest.Files)+1 ||
		!slices.Equal(session.LegacyPayload[:len(manifest.Files)], manifest.Files) ||
		session.LegacyPayload[len(manifest.Files)].Path != freshUninstaller {
		return errors.New("verified program entries differ from the prepared upgrade")
	}
	state.PayloadVerified = true
	return writeInstallSession(opts.StageDir, session)
}

func publishProtectedLegacyPayload(opts commandOptions, pending pendingLegacyUpgrade) error {
	if !samePath(pending.Stage, opts.StageDir) || !samePath(pending.App, opts.InstallDir) {
		return errors.New("payload target does not match the protected upgrade")
	}
	session, err := readSession(opts.StageDir, opts.InstallDir)
	if err != nil {
		return err
	}
	if err := requireUninstallDirectory(opts.StageDir, pending.ID, session.Owner); err != nil {
		return err
	}
	state := session.LegacyUpgrade
	if state == nil || !state.PayloadVerified || len(state.Sources) != 0 || state.RollingBack {
		return errors.New("protected program replacement is not ready to publish")
	}
	if err := requireUninstallDirectory(session.App, state.AppID, session.Owner); err != nil {
		return err
	}
	payload := session.LegacyPayload
	if len(payload) == 0 || payload[len(payload)-1].Path != freshUninstaller {
		return errors.New("protected program payload receipt is incomplete")
	}
	uninstaller := payload[len(payload)-1]
	stagedUninstaller, err := stageFreshUninstaller(opts.StageDir, opts.Uninstaller, uninstaller)
	if err != nil {
		return err
	}
	manifest, err := protectedProgramManifest(filepath.Join(opts.StageDir, "7z-out"), payload)
	if err != nil {
		return err
	}
	content, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	stagedReceipt := filepath.Join(opts.StageDir, "published-inventory.json")
	if err := writeFreshMarker(stagedReceipt, session.Owner, string(content)); err != nil {
		return err
	}
	state.ReceiptDigest = fmt.Sprintf("%x", sha256.Sum256(content))
	files := append(slices.Clone(payload), payloadFile{Path: legacyProgramManifest, Size: int64(len(content)), SHA256: state.ReceiptDigest})
	if err := checkLegacyPayloadDestinations(session.App, files, nil); err != nil {
		return err
	}

	// Persist the source identities before the first rename. After a crash, only
	// a destination holding that exact object with its staged name gone is ours.
	for _, expected := range files {
		relative := filepath.FromSlash(expected.Path)
		source := filepath.Join("7z-out", relative)
		switch expected.Path {
		case freshUninstaller:
			source = filepath.Base(stagedUninstaller)
		case legacyProgramManifest:
			source = filepath.Base(stagedReceipt)
		}
		id, dir, err := uninstallObjectIdentity(filepath.Join(opts.StageDir, source))
		if err != nil || dir {
			return errors.Join(fmt.Errorf("invalid staged file: %s", source), err)
		}
		state.Sources = append(state.Sources, legacyPublishedFile{File: uninstallObject{Name: relative, ID: id}, Source: source})
	}
	if err := writeInstallSession(opts.StageDir, session); err != nil {
		return err
	}
	for index, expected := range files {
		entry := state.Sources[index]
		source := filepath.Join(opts.StageDir, entry.Source)
		target := filepath.Join(session.App, entry.File.Name)
		parent := filepath.Dir(target)
		if err := noReparsePath(parent); err != nil {
			return err
		}
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return err
		}
		if err := moveVerifiedInstallFileTo(source, target, expected, entry.File.ID, nil); err != nil {
			return err
		}
	}
	state.Verified = true
	return writeInstallSession(opts.StageDir, session)
}

func moveVerifiedInstallFileTo(source, target string, expected payloadFile, identity installDirectoryID, parentID *installDirectoryID) error {
	file, err := openVerifiedFreshFile(source, expected, windows.GENERIC_READ|windows.DELETE)
	if err != nil {
		return fmt.Errorf("publish %s: %w", target, err)
	}
	defer file.Close()
	handle := windows.Handle(file.Fd())
	id, _, err := uninstallHandleIdentity(handle)
	if err != nil || id != identity {
		return errors.Join(fmt.Errorf("verified source changed before publishing: %s", source), err)
	}
	return moveInstallHandle(handle, target, id.Volume, parentID)
}

func rollbackProtectedLegacyProgram(session installSession, backup string) error {
	state := session.LegacyUpgrade
	if err := requireUninstallDirectory(backup, state.BackupID, session.Owner); err != nil {
		return err
	}
	for _, entry := range state.Sources {
		if !legacyProgramEntry(entry.File.Name) || !filepath.IsLocal(entry.Source) || entry.File.Dir {
			return errors.New("invalid protected payload receipt")
		}
		source := filepath.Join(filepath.Dir(backup), entry.Source)
		if err := noReparsePath(source); err != nil {
			return err
		}
		if _, err := os.Lstat(source); err == nil {
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		name := filepath.Join(session.App, entry.File.Name)
		id, dir, err := uninstallObjectIdentity(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !dir && id == entry.File.ID {
			if err := removeUninstallObject(name, entry.File, false); err != nil {
				return err
			}
		}
	}
	for index, entry := range state.Program {
		if !legacyProgramEntry(entry.Name) || entry.Dir {
			return errors.New("invalid protected program backup entry")
		}
		source := filepath.Join(backup, legacyBackupEntry(index, entry).Name)
		destination := filepath.Join(session.App, entry.Name)
		if _, err := os.Lstat(source); errors.Is(err, fs.ErrNotExist) {
			id, dir, err := uninstallObjectIdentity(destination)
			if err != nil || id != entry.ID || dir {
				return fmt.Errorf("original program entry is missing or changed: %s", entry.Name)
			}
			continue
		} else if err != nil {
			return err
		}
		parent := filepath.Dir(destination)
		if err := noReparsePath(parent); err != nil {
			return err
		}
		if err := os.MkdirAll(parent, 0o700); err != nil {
			return err
		}
		parentID, err := directoryIdentity(parent)
		if err != nil {
			return err
		}
		if err := moveUninstallObject(source, destination, entry, parentID); err != nil {
			return err
		}
	}
	return restoreProgramRegistration(session)
}

func finishProtectedLegacyUpgrade(opts commandOptions, session installSession, rollback bool) error {
	state := session.LegacyUpgrade
	if state == nil {
		if rollback {
			return os.RemoveAll(opts.StageDir)
		}
		return errors.New("missing protected program backup")
	}
	pending, err := readPendingLegacyUpgrade()
	if err != nil {
		return err
	}
	if !samePath(pending.Stage, opts.StageDir) || !samePath(pending.App, session.App) {
		return errors.New("protected program finish does not match the pending upgrade")
	}
	if err := requireUninstallDirectory(opts.StageDir, pending.ID, session.Owner); err != nil {
		return err
	}
	if err := requireUninstallDirectory(session.App, state.AppID, session.Owner); err != nil {
		return err
	}
	if !state.Cleaning {
		if rollback || state.RollingBack {
			if !state.RollingBack {
				state.RollingBack = true
				if err := writeInstallSession(opts.StageDir, session); err != nil {
					return err
				}
			}
			if err := rollbackProtectedLegacyProgram(session, filepath.Join(opts.StageDir, "old-app")); err != nil {
				return err
			}
			if state.CleanupOnly && session.RetainedData != "" {
				if err := restoreRetainedDataRegistration(session); err != nil {
					return err
				}
			}
		} else {
			if !state.Moved || !state.Verified {
				return errors.New("the replacement program was not verified")
			}
			registered, err := readInstallStringRaw(storagepath.InstallKey, "InstallLocation")
			if err != nil || !samePath(registered, session.App) {
				return errors.Join(errors.New("the replacement program registration was not written"), err)
			}
			state.CleanupOnly = true
			if err := writeInstallSession(opts.StageDir, session); err != nil {
				return err
			}
			if err := saveProtectedProgramDigest(session.App, state.ReceiptDigest); err != nil {
				return err
			}
			if session.RetainedData != "" {
				// The legacy program uses its original data. The old test data
				// remains in place and is no longer the active data locator.
				if err := removeUninstalledDataLocator(session.RetainedData); err != nil {
					return err
				}
			}
		}
		state.Cleaning = true
		if err := writeInstallSession(opts.StageDir, session); err != nil {
			return err
		}
	}
	if !state.RollingBack {
		if err := clearKeptLegacyData(); err != nil {
			return err
		}
	}
	if err := recordPendingLegacyUpgrade(pendingLegacyUpgrade{}); err != nil {
		return err
	}
	if err := os.RemoveAll(opts.StageDir); err != nil {
		fmt.Fprintf(os.Stderr, "Program transition finished; temporary cleanup deferred at %s: %v\n", opts.StageDir, err)
	}
	return nil
}

func recoverProtectedLegacyUpgrade() error {
	pending, err := readPendingLegacyUpgrade()
	if err != nil || pending.Stage == "" {
		return err
	}
	session, err := readSession(pending.Stage, pending.App)
	if err != nil {
		return err
	}
	state := session.LegacyUpgrade
	if state == nil {
		return errors.New("protected upgrade recovery session has no program inventory")
	}
	if state.InstallerPID != 0 {
		start, err := installerCreationTime(state.InstallerPID)
		if err != nil {
			return err
		}
		if start != 0 && start == state.InstallerStart {
			return errors.New("another LazyMind installer is still running")
		}
	}
	if err := finishProtectedLegacyUpgrade(commandOptions{InstallDir: pending.App, StageDir: pending.Stage}, session, state.RollingBack || !state.CleanupOnly); err != nil {
		return err
	}
	fmt.Println("Recovered the interrupted protected upgrade")
	return nil
}

func restoreRetainedDataRegistration(session installSession) error {
	current, err := registeredRetainedData(session.App)
	if err != nil {
		return err
	}
	if current != "" {
		if !samePath(current, session.RetainedData) {
			return errors.New("retained data registration changed before rollback")
		}
		return nil
	}
	if err := validateOwnedData(session.RetainedData); err != nil {
		return err
	}
	key, _, err := registry.CreateKey(registry.CURRENT_USER, storagepath.DataKey, registry.QUERY_VALUE|registry.SET_VALUE|registry.WOW64_64KEY)
	if err != nil {
		return err
	}
	defer key.Close()
	if _, _, err := key.GetValue("DataRoot", nil); !errors.Is(err, registry.ErrNotExist) {
		return errors.New("retained data registration appeared before rollback")
	}
	if err := key.SetStringValue("DataRoot", session.RetainedData); err != nil {
		return err
	}
	return flushInstallRegistry(key)
}
