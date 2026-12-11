package winfile

import (
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestCheckStorageACLAdministratorOwner(t *testing.T) {
	const userSID = "S-1-5-21-101-102-103-1001"
	const userRights = "D:P(A;OICI;FA;;;" + userSID + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	for _, tc := range []struct {
		name, owner, extraRights, wantError string
		updater                             bool
	}{
		{name: "updater cache", owner: "BA", updater: true},
		{name: "updater cache with inherited readers", owner: "BA", extraRights: "(A;OICIIO;FR;;;BU)", updater: true},
		{name: "updater cache with inherited writers", owner: "BA", extraRights: "(A;OICIIO;FW;;;BU)", updater: true,
			wantError: "another user has access to storage"},
		{name: "updater cache owned by a different user", owner: "S-1-5-21-101-102-103-1002", updater: true,
			wantError: "path is not owned by the current user"},
		{name: "application storage", owner: "BA", wantError: "path is not owned by the current user"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sd, err := windows.SecurityDescriptorFromString("O:" + tc.owner + userRights + tc.extraRights)
			if err != nil {
				t.Fatalf("create security descriptor: %v", err)
			}
			err = CheckStorageACL(sd, "storage fixture", userSID, tc.updater)
			if tc.wantError == "" {
				if err != nil {
					t.Fatalf("check storage ACL: %v", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("expected %q, got %v", tc.wantError, err)
			}
		})
	}
}
