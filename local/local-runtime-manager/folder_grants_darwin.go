//go:build darwin && lazymind_unsigned_test

package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// Read only the OS account's Electron record. A missing or untrusted record
// grants no extra roots, even if the caller supplied them in the environment.
func unsignedDesktopFolderGrants(profileDir string) map[string]bool {
	if !filepath.IsAbs(profileDir) {
		return nil
	}
	path := filepath.Join(profileDir, "local-folder-access.json")
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW_ANY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0022 != 0 {
		return nil
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Getuid() || stat.Nlink != 1 {
		return nil
	}
	const maxSize = 2 << 20
	data, err := io.ReadAll(io.LimitReader(file, maxSize+1))
	if err != nil || len(data) > maxSize {
		return nil
	}
	// Match the exact key used by loadAccessState. Discovery is not a read grant.
	var record map[string]json.RawMessage
	var roots []string
	if json.Unmarshal(data, &record) != nil || json.Unmarshal(record["allowedRoots"], &roots) != nil {
		return nil
	}
	grants := make(map[string]bool, len(roots))
	for _, root := range roots {
		if filepath.IsAbs(root) {
			grants[filepath.Clean(root)] = true
		}
	}
	return grants
}
