package winfile

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// CheckStorageACL requires user ownership and restricts other accounts.
// For updater state, Windows may assign ownership to Administrators when an
// elevated process creates the cache. It can still grant other users only
// read/execute access, including through inherited grants.
func CheckStorageACL(sd *windows.SECURITY_DESCRIPTOR, name, sid string, updaterState bool) error {
	return checkStorageACL(sd, name, sid, updaterState, updaterState)
}

// CheckLegacyUninstallDataACL allows the historical Administrators owner while
// applying the ordinary private-data access rules.
func CheckLegacyUninstallDataACL(sd *windows.SECURITY_DESCRIPTOR, name, sid string) error {
	return checkStorageACL(sd, name, sid, true, false)
}

func checkStorageACL(sd *windows.SECURITY_DESCRIPTOR, name, sid string, allowAdministratorsOwner, updaterState bool) error {
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	if owner == nil || owner.String() != sid && !(allowAdministratorsOwner && owner.IsWellKnown(windows.WinBuiltinAdministratorsSid)) {
		return fmt.Errorf("path is not owned by the current user: %s", name)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if dacl == nil {
		return fmt.Errorf("unrestricted ACL: %s", name)
	}
	var foreignReadMask windows.ACCESS_MASK
	if updaterState {
		foreignReadMask = windows.FILE_GENERIC_READ | windows.FILE_GENERIC_EXECUTE | windows.GENERIC_READ | windows.GENERIC_EXECUTE
	}
	for index := uint32(0); index < uint32(dacl.AceCount); index++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, index, &ace); err != nil {
			return err
		}
		inheritOnly := ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0
		if inheritOnly && (!updaterState || ace.Header.AceFlags&(windows.OBJECT_INHERIT_ACE|windows.CONTAINER_INHERIT_ACE) == 0) {
			continue
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			if ace.Header.AceType != windows.ACCESS_DENIED_ACE_TYPE {
				return fmt.Errorf("unsupported ACL entry: %s", name)
			}
			continue
		}
		trustee := (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()
		// CREATOR OWNER is substituted with the new object's owner on inheritance.
		if trustee == sid || trustee == "S-1-5-18" || trustee == "S-1-5-32-544" || inheritOnly && trustee == "S-1-3-0" {
			continue
		}
		if ace.Mask&^foreignReadMask != 0 {
			return fmt.Errorf("another user has access to storage: %s", name)
		}
	}
	return nil
}
