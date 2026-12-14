//go:build windows

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/storagepath"
	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/winfile"
	"golang.org/x/sys/windows"
)

const permissionRepairExitCode = 11

// Derive the targets from the current user's installation, not from paths
// supplied to an elevated process. The legacy Programs parent is shared.
func registeredPermissionDirectories(app, legacyOwnerSID string) (dirs [3]string, legacyOwnerRepaired bool, err error) {
	legacy, err := localAppDataRoot()
	if err != nil {
		return dirs, false, err
	}
	layout, err := planInstallation(commandOptions{InstallDir: app}, false)
	if err != nil {
		return dirs, false, err
	}
	if !samePath(layout.App, app) || layout.Mode == "new" {
		return dirs, false, nil
	}
	registered, err := readInstallStringRaw(storagepath.InstallKey, "InstallLocation")
	if err != nil {
		return dirs, false, err
	}
	if registered != "" {
		if _, err := trustedInstallDir(legacy, app); err != nil {
			if legacyOwnerSID == "" || layout.Mode != "legacy" || !samePath(registered, layout.App) {
				return dirs, false, err
			}
			if repairErr := repairLegacyProgramOwner(layout, legacyOwnerSID); repairErr != nil {
				return dirs, false, errors.Join(err, fmt.Errorf("repair legacy program owner: %w", repairErr))
			}
			if _, err := trustedInstallDir(legacy, app); err != nil {
				return dirs, false, err
			}
			// The owner repair verified write access for this legacy layout.
			return dirs, true, nil
		}
	} else if layout.Mode != "restore" {
		return dirs, false, nil
	}
	dirs[0], dirs[1] = layout.App, layout.Data
	if layout.Mode != "legacy" {
		dirs[2] = filepath.Join(filepath.Dir(app), ".install-tmp")
	}
	return dirs, false, nil
}

func repairRegisteredPermissions(app string, requested uint64, sid string) error {
	current, err := currentUserSID()
	if err != nil {
		return err
	}
	if requested == 0 || requested > 7 || sid != current || !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("permission repair requires elevation of the original Windows account")
	}
	return withInstallRecoveryLock(func() error {
		dirs, _, err := registeredPermissionDirectories(app, "")
		if err != nil {
			return err
		}
		for index, dir := range dirs {
			if requested&(1<<index) == 0 {
				continue
			}
			if dir == "" {
				return errors.New("permission repair does not match the registered layout")
			}
			if err := grantInstallerDirectoryAccess(dir, sid); err != nil {
				return fmt.Errorf("repair permissions for %s: %w", dir, err)
			}
		}
		return nil
	})
}

func prepareRegisteredPermissions(app, output string) (bool, error) {
	current, err := currentUserSID()
	if err != nil {
		return false, err
	}
	var roles uint64
	var inaccessible error
	err = withInstallRecoveryLock(func() error {
		dirs, legacyOwnerRepaired, err := registeredPermissionDirectories(app, current)
		if err != nil || legacyOwnerRepaired {
			return err
		}
		for index, dir := range dirs {
			if dir == "" {
				continue
			}
			if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
				continue
			} else if err != nil {
				return fmt.Errorf("inspect permissions for %s: %w", dir, err)
			}
			if err := noReparsePath(dir); err != nil {
				return err
			}
			if err := ensureWritableDirectory(dir); err == nil {
				continue
			} else if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				return fmt.Errorf("test write access for %s: %w", dir, err)
			}
			if err := grantInstallerDirectoryAccess(dir, current); err != nil {
				if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
					return fmt.Errorf("repair permissions for %s: %w", dir, err)
				}
				roles |= 1 << index
				inaccessible = errors.Join(inaccessible, fmt.Errorf("cannot repair permissions for %s: %w", dir, err))
				continue
			}
			if err := ensureWritableDirectory(dir); err != nil {
				return fmt.Errorf("directory %s is still not writable after permission repair: %w", dir, err)
			}
		}
		return nil
	})
	if err != nil || roles == 0 {
		return false, err
	}
	if err := writeInstallerINI(output, fmt.Sprintf("[permissions]\r\nsid=%s\r\nroles=%d\r\n", current, roles)); err != nil {
		return false, err
	}
	return true, inaccessible
}

func grantInstallerDirectoryAccess(path, sid string) error {
	if err := privateOwner(path, sid); err != nil {
		return err
	}
	handle, err := windows.CreateFile(windows.StringToUTF16Ptr(path), windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL|windows.WRITE_DAC,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	if _, dir, err := uninstallHandleIdentity(handle); err != nil || !dir {
		return errors.Join(errors.New("permission repair requires an ordinary directory"), err)
	}
	descriptor, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	if err := winfile.CheckStorageACL(descriptor, path, sid, false); err != nil {
		return err
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		return err
	}
	account, err := windows.StringToSid(sid)
	if err != nil {
		return err
	}
	const deleteChild = 0x40
	const repairAccess = windows.FILE_GENERIC_WRITE | deleteChild | windows.DELETE
	if err := clearDirectWriteDenials(dacl, account, repairAccess); err != nil {
		return err
	}
	repaired, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: repairAccess,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(account),
		},
	}}, dacl)
	if err != nil {
		return err
	}
	return windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, repaired, nil)
}

func clearDirectWriteDenials(dacl *windows.ACL, account *windows.SID, access windows.ACCESS_MASK) error {
	// FILE_ALL_ACCESS combines the standard rights and every file-specific right.
	const fileAllAccess = windows.STANDARD_RIGHTS_REQUIRED | windows.SYNCHRONIZE | 0x1ff
	for index := uint32(0); index < uint32(dacl.AceCount); index++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, index, &ace); err != nil {
			return err
		}
		// This repair is for the originating user's direct directory ACE.
		// Preserve inherited policy, group restrictions and propagation.
		if ace.Header.AceType != windows.ACCESS_DENIED_ACE_TYPE || ace.Header.AceFlags != 0 ||
			!account.Equals((*windows.SID)(unsafe.Pointer(&ace.SidStart))) {
			continue
		}
		mask := ace.Mask
		for _, mapping := range []struct {
			generic, file windows.ACCESS_MASK
		}{
			{windows.GENERIC_READ, windows.FILE_GENERIC_READ},
			{windows.GENERIC_WRITE, windows.FILE_GENERIC_WRITE},
			{windows.GENERIC_EXECUTE, windows.FILE_GENERIC_EXECUTE},
			{windows.GENERIC_ALL, fileAllAccess},
		} {
			if mask&mapping.generic != 0 {
				mask = mask&^mapping.generic | mapping.file
			}
		}
		ace.Mask = mask &^ access
	}
	return nil
}
