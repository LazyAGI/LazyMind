package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/storagepath"
	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/winfile"
	"golang.org/x/sys/windows"
)

// Called by ordinary preflight under the installer recovery lock, after
// matching the registered program path to the current user's legacy layout.
func repairLegacyProgramOwner(layout installLayout, sid string) error {
	if err := storagepath.CheckInstallerRecoveryIdle(); err != nil {
		return err
	}
	app := layout.App
	if err := storageVolume(app); err != nil {
		return err
	}
	pin, err := desktopupdate.PinWindowsUpdatePath(app, true)
	if err != nil {
		return err
	}
	defer pin()
	handle, err := windows.CreateFile(windows.StringToUTF16Ptr(app),
		windows.FILE_READ_ATTRIBUTES|windows.FILE_WRITE_DATA|windows.READ_CONTROL|windows.WRITE_OWNER,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	if _, directory, err := uninstallHandleIdentity(handle); err != nil || !directory {
		return errors.Join(errors.New("owner repair requires an ordinary program directory"), err)
	}

	identityFiles := []string{"LazyMind.exe", "resources/app.asar"}
	for _, name := range identityFiles {
		pin, err := desktopupdate.PinWindowsUpdatePath(filepath.Join(app, filepath.FromSlash(name)), false)
		if err != nil {
			return err
		}
		defer pin()
	}
	digest, err := storagepath.LegacyProgramDigestForApp(app)
	if err != nil {
		return err
	}
	inventory, _, err := readLegacyProgramInventory(app, digest)
	if err != nil {
		return err
	}
	// Without a stored digest the historical inventory lookup has already
	// identified both pinned files by content. A stored receipt must also
	// contain proof of both files as they are installed now.
	if digest != "" {
		for _, name := range identityFiles {
			index := slices.IndexFunc(inventory.Files, func(file payloadFile) bool { return file.Path == name })
			if index < 0 {
				return fmt.Errorf("legacy program inventory does not identify %s", name)
			}
			if err := checkFreshFile(filepath.Join(app, filepath.FromSlash(name)), inventory.Files[index], false); err != nil {
				return err
			}
		}
	}

	sd, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
		return errors.Join(errors.New("the old program directory is not owned by the local Administrators group"), err)
	}
	current, err := windows.StringToSid(sid)
	if err != nil {
		return err
	}
	// Check the original DACL against the normal private-storage policy with
	// the proposed owner in a copy. Commit only the owner field on the handle.
	proposed, err := sd.ToAbsolute()
	if err != nil {
		return err
	}
	if err := proposed.SetOwner(current, false); err != nil {
		return err
	}
	if err := winfile.CheckStorageACL(proposed, app, sid, false); err != nil {
		return err
	}
	// Require the ordinary write checks to pass with the existing access rules
	// before changing the owner. Any saved data continues to use its own ACL.
	for _, directory := range []string{app, layout.Data} {
		if err := noReparsePath(directory); err != nil {
			return err
		}
		if _, err := os.Lstat(directory); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if err := ensureWritableDirectory(directory); err != nil {
			return fmt.Errorf("test existing write access for %s: %w", directory, err)
		}
	}
	registered, err := readInstallStringRaw(storagepath.InstallKey, "InstallLocation")
	if err != nil || !samePath(registered, app) {
		return errors.Join(errors.New("the legacy program registration changed during owner repair"), err)
	}
	return windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION, current, nil, nil, nil)
}
