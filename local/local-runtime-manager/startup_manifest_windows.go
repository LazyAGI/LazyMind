package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate"
	"golang.org/x/sys/windows"
)

// Keep the manifest, its files and their directory chain stable from before
// verify-identity opens them until the last shared reply has been delivered.
func pinStartupManifest(ctx context.Context, paths RuntimePaths, expected string) (func(), error) {
	app := filepath.Dir(filepath.Dir(paths.ResourcesRoot))
	volume := filepath.VolumeName(app)
	if !filepath.IsAbs(app) || len(volume) != 2 || !strings.EqualFold(filepath.Base(paths.ResourcesRoot), "runtime") ||
		!strings.EqualFold(filepath.Base(filepath.Dir(paths.ResourcesRoot)), "resources") {
		return nil, fs.ErrInvalid
	}
	var handles []windows.Handle
	closeAll := func() {
		for i := len(handles) - 1; i >= 0; i-- {
			windows.CloseHandle(handles[i])
		}
	}
	complete := false
	defer func() {
		if !complete {
			closeAll()
		}
	}()
	dirs := make(map[string]bool)
	var pin func(string, bool) error
	pin = func(name string, dir bool) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		parent := filepath.Dir(name)
		if parent == name || (dir && dirs[name]) {
			return nil
		}
		if err := pin(parent, true); err != nil {
			return err
		}
		ptr, err := windows.UTF16PtrFromString(name)
		if err != nil {
			return err
		}
		access := uint32(windows.FILE_READ_ATTRIBUTES)
		share := uint32(windows.FILE_SHARE_READ)
		if dir {
			// FILE_READ_ATTRIBUTES alone does not take a Windows share-access reservation.
			access |= windows.FILE_LIST_DIRECTORY
		} else {
			access = windows.GENERIC_READ
		}
		h, err := windows.CreateFile(ptr, access, share, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err != nil {
			return err
		}
		handles = append(handles, h)
		var info windows.ByHandleFileInformation
		if err := windows.GetFileInformationByHandle(h, &info); err != nil {
			return err
		}
		if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 ||
			(info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != dir || (!dir && info.NumberOfLinks != 1) {
			return fs.ErrInvalid
		}
		if dir {
			dirs[name] = true
		}
		return nil
	}
	manifest := filepath.Join(app, "resources", "installed-manifest.json")
	if err := pin(manifest, false); err != nil {
		return nil, err
	}
	f, err := os.Open(manifest)
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, desktopupdate.MaxInstalledManifestBytes+1))
	f.Close()
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(raw)
	if len(raw) > desktopupdate.MaxInstalledManifestBytes || hex.EncodeToString(hash[:]) != expected {
		return nil, fmt.Errorf("installed manifest does not match startup transaction")
	}
	var envelope struct{ Payload []byte }
	var body struct{ Files []struct{ Path string } }
	if json.Unmarshal(raw, &envelope) != nil || json.Unmarshal(envelope.Payload, &body) != nil || len(body.Files) == 0 {
		return nil, fs.ErrInvalid
	}
	for _, entry := range body.Files {
		name, err := filepath.Localize(entry.Path)
		if err != nil || !filepath.IsLocal(name) || name == "." || strings.ContainsAny(entry.Path, "\\:") {
			return nil, fs.ErrInvalid
		}
		if err := pin(filepath.Join(app, name), false); err != nil {
			return nil, err
		}
	}
	complete = true
	return closeAll, nil
}

func startupManifestBusy(err error) bool { return errors.Is(err, windows.ERROR_SHARING_VIOLATION) }
