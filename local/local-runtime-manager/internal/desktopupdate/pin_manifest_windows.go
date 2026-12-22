package desktopupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// ReadWindowsLaunchRecord serializes the launcher's background observation
// with activation and commit. An open active.json can prevent a Windows rename.
func ReadWindowsLaunchRecord(ctx context.Context, root string) (*NativeRecord, error) {
	lock, err := nativeStateLock(ctx, root)
	if err != nil {
		return nil, err
	}
	defer releaseLock(lock)
	return ReadNativeRecord(root)
}

// PinWindowsCDCSource keeps the signed source tree immutable through dispatch.
// The worker rechecks the policy and staged delivery before it may write.
func PinWindowsCDCSource(ctx context.Context, root string, c Config, r *NativeRecord) (func(), error) {
	envelope, err := ReadAcceptedEnvelope(c, root)
	if err != nil {
		return nil, err
	}
	decision, err := windowsDeltaDecision(envelope, c, r, time.Now())
	if err != nil {
		return nil, err
	}
	return PinWindowsManifest(ctx, r.InstallationRoot, decision.Source.InstalledManifest.SHA256)
}

// Keep the manifest, its files and their directory chain stable from before
// verify-identity opens them until the last shared reply has been delivered.
func PinWindowsManifest(ctx context.Context, resourcesRoot, expected string) (func(), error) {
	app := filepath.Dir(filepath.Dir(resourcesRoot))
	volume := filepath.VolumeName(app)
	if !filepath.IsAbs(app) || len(volume) != 2 || !strings.EqualFold(filepath.Base(resourcesRoot), "runtime") ||
		!strings.EqualFold(filepath.Base(filepath.Dir(resourcesRoot)), "resources") {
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
	raw, err := io.ReadAll(io.LimitReader(f, MaxInstalledManifestBytes+1))
	f.Close()
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(raw)
	if len(raw) > MaxInstalledManifestBytes || hex.EncodeToString(hash[:]) != expected {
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
