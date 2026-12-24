package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateFormatChannelColumnOrder(t *testing.T) {
	f := actualUpdateFormatFixture(t, 2)
	profile := f.measure(t).DataProfile
	db := f.databases["channel"]
	legacy, err := os.ReadFile(filepath.Join("testdata", "update-format", "channel-accounts-after-758.sql"))
	requireOwnerFixture(t, err)
	const original = "id TEXT PRIMARY KEY,\n                owner_user_id TEXT NOT NULL,"
	reordered := strings.Replace(string(legacy), original, "owner_user_id TEXT NOT NULL,\n                id TEXT PRIMARY KEY,", 1)
	if reordered == string(legacy) {
		t.Fatal("fixture has not changed column order")
	}
	var index string
	requireOwnerFixture(t, db.QueryRow("SELECT sql FROM sqlite_schema WHERE name='channel_accounts_owner_idx'").Scan(&index))
	for i, ddl := range []string{string(legacy), reordered} {
		_, err := db.Exec("DROP TABLE channel_accounts; " + ddl + "; " + index)
		requireOwnerFixture(t, err)
		got, err := measureDesktopUpdateState(t.Context(), f.cfg, f.paths)
		if err != nil || got.DataProfile != profile {
			t.Errorf("channel reordered=%t profile=%q err=%v", i == 1, got.DataProfile, err)
		}
	}
}
