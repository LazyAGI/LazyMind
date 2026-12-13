package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf16"
	"unsafe"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/storagepath"
	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/winfile"
	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/winprocess"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const uninstallKey = "Software\\Microsoft\\Windows\\CurrentVersion\\Uninstall\\412e5ec7-d7ee-55e2-b3e8-1ea8840a484e"

type payloadFile = storagepath.ProgramFile
type payloadManifest = storagepath.ProgramManifest

func readPayloadManifest(name string) (payloadManifest, error) {
	var manifest payloadManifest
	if !filepath.IsAbs(name) {
		return manifest, errors.New("payload manifest must have an absolute path")
	}
	if err := noReparsePath(name); err != nil {
		return manifest, err
	}
	file, err := os.Open(name)
	if err != nil {
		return manifest, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return manifest, err
	}
	if !info.Mode().IsRegular() || info.Size() > storagepath.MaxProgramManifestBytes {
		return manifest, errors.New("invalid or oversized payload manifest")
	}
	return storagepath.DecodeProgramManifest(file)
}

func verifyPayload(opts commandOptions) error {
	if !filepath.IsAbs(opts.PayloadDir) || !filepath.IsAbs(opts.Manifest) {
		return errors.New("payload verification requires absolute paths")
	}
	if err := noReparsePath(opts.PayloadDir); err != nil {
		return err
	}
	info, err := os.Stat(opts.PayloadDir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("payload root is not a directory")
	}
	manifest, err := readPayloadManifest(opts.Manifest)
	if err != nil {
		return err
	}
	for _, entry := range manifest.Files {
		name := filepath.Join(opts.PayloadDir, filepath.FromSlash(entry.Path))
		if err := noReparsePath(name); err != nil {
			return err
		}
		info, err := os.Lstat(name)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() != entry.Size {
			return fmt.Errorf("payload file size/type mismatch: %s", entry.Path)
		}
		file, err := os.Open(name)
		if err != nil {
			return err
		}
		hash := sha256.New()
		length, readErr := io.Copy(hash, io.LimitReader(file, entry.Size+1))
		closeErr := file.Close()
		if readErr != nil {
			return readErr
		}
		if closeErr != nil {
			return closeErr
		}
		if length != entry.Size || hex.EncodeToString(hash.Sum(nil)) != entry.SHA256 {
			return fmt.Errorf("payload checksum mismatch: %s", entry.Path)
		}
	}
	return rememberVerifiedInstallPayload(opts, manifest)
}

type installLayout struct {
	Mode, App, Data, Storage, Stage string
	MutationSlot                    string
	Registered                      bool
	ProtectedLegacy                 bool
	RetainedData                    string
	LegacyInstallerPID              uint32
	LegacyInstallerStart            uint64
	LegacyPayload                   []payloadFile
	Fresh                           *freshInstallState
}

// This receipt is temporary, private and limited to a single installer run.
// DataRoot remains the only additional persistent location setting.
type installSession struct {
	App, Data, Owner     string
	Program, Uninstall   map[string]string
	UninstallNumbers     map[string]uint64
	ProtectedLegacy      bool                `json:",omitempty"`
	RetainedData         string              `json:",omitempty"`
	LegacyUpgrade        *legacyUpgradeState `json:",omitempty"`
	LegacyInstallerPID   uint32              `json:",omitempty"`
	LegacyInstallerStart uint64              `json:",omitempty"`
	LegacyPayload        []payloadFile       `json:",omitempty"`
	PurgeComplete        bool
	Fresh                *freshInstallState
	Removal              *uninstallState
}

func currentUserSID() (string, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	return user.User.Sid.String(), nil
}

func readInstallString(keyPath, name string) (string, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, keyPath, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer key.Close()
	value, kind, err := key.GetStringValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if kind != registry.SZ || strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("invalid registered %s", name)
	}
	return filepath.Clean(value), nil
}

func samePath(left, right string) bool {
	return strings.EqualFold(filepath.Clean(left), filepath.Clean(right))
}

func noReparsePath(name string) error {
	if !filepath.IsAbs(name) || strings.ContainsAny(name, "\x00\r\n\t") {
		return fmt.Errorf("invalid absolute path %q", name)
	}
	for _, component := range strings.Split(strings.TrimPrefix(filepath.Clean(name), filepath.VolumeName(name)), "\\") {
		if strings.HasSuffix(component, ".") || strings.HasSuffix(component, " ") || strings.Contains(component, ":") {
			return fmt.Errorf("ambiguous Windows path component: %q", component)
		}
	}
	for current := filepath.Clean(name); ; current = filepath.Dir(current) {
		attrs, err := windows.GetFileAttributes(windows.StringToUTF16Ptr(current))
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if err == nil && attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return fmt.Errorf("reparse-point path is not supported: %s", current)
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
	}
	return nil
}

func physicalStoragePath(name string) (string, error) {
	current, suffix := filepath.Clean(name), ""
	for {
		if _, err := os.Stat(current); err == nil {
			break
		} else if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return "", errors.New("storage volume is unavailable")
		}
		suffix = filepath.Join(filepath.Base(current), suffix)
		current = parent
	}
	handle, err := windows.CreateFile(windows.StringToUTF16Ptr(current), windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(handle)
	buffer := make([]uint16, 32768)
	length, err := windows.GetFinalPathNameByHandle(handle, &buffer[0], uint32(len(buffer)), 0)
	if err != nil {
		return "", err
	}
	if length >= uint32(len(buffer)) {
		return "", errors.New("resolved storage path is too long")
	}
	return filepath.Join(strings.TrimPrefix(windows.UTF16ToString(buffer[:length]), "\\\\?\\"), suffix), nil
}

func storageVolume(name string) error {
	if err := requireReliableLocalVolume(name); err != nil {
		return err
	}
	root := filepath.VolumeName(name) + "\\"
	if windows.GetDriveType(windows.StringToUTF16Ptr(root)) != windows.DRIVE_FIXED {
		return errors.New("storage requires a local fixed disk")
	}
	var fsName [32]uint16
	if err := windows.GetVolumeInformation(windows.StringToUTF16Ptr(root), nil, 0, nil, nil, nil, &fsName[0], uint32(len(fsName))); err != nil {
		return err
	}
	if !strings.EqualFold(windows.UTF16ToString(fsName[:]), "NTFS") {
		return errors.New("storage requires NTFS")
	}
	return noReparsePath(name)
}

func privateOwner(name, sid string) error {
	if err := noReparsePath(name); err != nil {
		return err
	}
	sd, err := windows.GetNamedSecurityInfo(name, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	return winfile.CheckStorageACL(sd, name, sid, false)
}

func createPrivateDirectory(name, sid string) error {
	if err := noReparsePath(name); err != nil {
		return err
	}
	if info, err := os.Stat(name); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("storage path is not a directory: %s", name)
		}
		if err := privateOwner(name, sid); err == nil {
			return nil
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	parent := filepath.Dir(name)
	if _, err := os.Stat(parent); os.IsNotExist(err) {
		if err := createPrivateDirectory(parent, sid); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	sd, err := createDirectoryWithPrivateACL(name, sid)
	if err == nil {
		return privateOwner(name, sid)
	} else if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return err
	}
	// Browse may create an empty folder first. Hold its namespace stable while
	// verifying ownership and restricting only that same empty directory.
	handle, err := windows.CreateFile(windows.StringToUTF16Ptr(name), windows.FILE_READ_ATTRIBUTES|windows.READ_CONTROL|windows.WRITE_DAC, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &info); err != nil {
		return err
	}
	if info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		return errors.New("storage folder was replaced")
	}
	actual, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return err
	}
	owner, _, err := actual.Owner()
	if err != nil || owner == nil || owner.String() != sid {
		return fmt.Errorf("existing storage has another owner: %s", name)
	}
	entries, err := os.ReadDir(name)
	if err != nil {
		return err
	}
	if len(entries) != 0 {
		return fmt.Errorf("existing storage is not private and empty: %s", name)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if err := windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil); err != nil {
		return err
	}
	return privateOwner(name, sid)
}

func createDirectoryWithPrivateACL(name, sid string) (*windows.SECURITY_DESCRIPTOR, error) {
	attributes, err := privateStorageSecurityAttributes(sid)
	if err != nil {
		return nil, err
	}
	return attributes.SecurityDescriptor, windows.CreateDirectory(windows.StringToUTF16Ptr(name), &attributes)
}

func privateStorageSecurityAttributes(sid string) (windows.SecurityAttributes, error) {
	// Windows may otherwise make Administrators the owner even when the
	// object's access rules are inherited from a private parent.
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;OICI;FA;;;" + sid + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return windows.SecurityAttributes{}, err
	}
	return windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}, nil
}

func createPrivateStorageFile(name, sid string) (*os.File, error) {
	attributes, err := privateStorageSecurityAttributes(sid)
	if err != nil {
		return nil, err
	}
	filename, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(filename, windows.GENERIC_WRITE, 0, &attributes,
		windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "create", Path: name, Err: err}
	}
	return os.NewFile(uintptr(handle), name), nil
}

func installerTempName(parent, prefix, suffix string) string {
	return filepath.Join(parent, fmt.Sprintf("%s%d%s", prefix, rand.Uint32(), suffix))
}

func createPrivateInstallStage(parent, sid string) (string, error) {
	for range 100 {
		stage := installerTempName(parent, "install-", "")
		_, err := createDirectoryWithPrivateACL(stage, sid)
		if err == nil {
			return stage, nil
		}
		if !os.IsExist(err) {
			return "", &os.PathError{Op: "mkdir", Path: stage, Err: err}
		}
	}
	return "", &os.PathError{Op: "mkdir staging directory", Path: parent, Err: os.ErrExist}
}

func createInstallAppIfMissing(app string) error {
	if _, err := os.Stat(app); !os.IsNotExist(err) {
		return err
	}
	sid, err := currentUserSID()
	if err != nil {
		return err
	}
	return createPrivateDirectory(app, sid)
}

func safeStorageAncestors(root, sid string) error {
	trusted := func(value string) bool {
		return value == sid || value == "S-1-5-18" || value == "S-1-5-32-544" || strings.HasPrefix(value, "S-1-5-80-")
	}
	for name := filepath.Dir(root); ; name = filepath.Dir(name) {
		if _, err := os.Stat(name); err == nil {
			sd, err := windows.GetNamedSecurityInfo(name, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
			if err != nil {
				return err
			}
			owner, _, err := sd.Owner()
			if err != nil {
				return err
			}
			if owner == nil || !trusted(owner.String()) {
				return fmt.Errorf("storage ancestor has another user as owner: %s", name)
			}
			dacl, _, err := sd.DACL()
			if err != nil {
				return err
			}
			if dacl == nil {
				return fmt.Errorf("storage ancestor has an unrestricted ACL: %s", name)
			}
			dangerous := windows.ACCESS_MASK(0x40 /* FILE_DELETE_CHILD; absent in x/sys v0.30 */ | windows.WRITE_DAC | windows.WRITE_OWNER | windows.GENERIC_ALL)
			if filepath.Dir(name) != name {
				dangerous |= windows.DELETE
			}
			for index := uint32(0); index < uint32(dacl.AceCount); index++ {
				var ace *windows.ACCESS_ALLOWED_ACE
				if err := windows.GetAce(dacl, index, &ace); err != nil {
					return err
				}
				if ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 || ace.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE {
					continue
				}
				if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
					return fmt.Errorf("unsupported ancestor ACL: %s", name)
				}
				trustee := (*windows.SID)(unsafe.Pointer(&ace.SidStart)).String()
				if !trusted(trustee) && trustee != "S-1-3-0" && trustee != "S-1-3-4" && ace.Mask&dangerous != 0 {
					return fmt.Errorf("storage ancestor ACL cannot guarantee user isolation: %s", name)
				}
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		if filepath.Dir(name) == name {
			return nil
		}
	}
}

func safeStorageRoot(root string) error {
	if err := storageVolume(root); err != nil {
		return err
	}
	resolved, err := physicalStoragePath(root)
	if err != nil {
		return err
	}
	if filepath.Dir(resolved) == resolved {
		return errors.New("a drive root cannot be application storage")
	}
	sid, err := currentUserSID()
	if err != nil {
		return err
	}
	if err := safeStorageAncestors(root, sid); err != nil {
		return err
	}
	for _, folder := range []*windows.KNOWNFOLDERID{windows.FOLDERID_Windows, windows.FOLDERID_ProgramFiles, windows.FOLDERID_ProgramFilesX86, windows.FOLDERID_ProgramData} {
		base, err := windows.KnownFolderPath(folder, 0)
		if err == nil {
			if physical, err := physicalStoragePath(base); err == nil {
				base = physical
			}
		}
		if err == nil && (samePath(resolved, base) || strings.HasPrefix(strings.ToLower(resolved), strings.ToLower(filepath.Clean(base))+string(filepath.Separator))) {
			return fmt.Errorf("system directory cannot be application storage: %s", root)
		}
	}
	for _, folder := range []*windows.KNOWNFOLDERID{windows.FOLDERID_Profile, windows.FOLDERID_LocalAppData, windows.FOLDERID_RoamingAppData, windows.FOLDERID_Documents, windows.FOLDERID_Desktop, windows.FOLDERID_Downloads} {
		base, err := windows.KnownFolderPath(folder, 0)
		if err == nil {
			if physical, err := physicalStoragePath(base); err == nil {
				base = physical
			}
		}
		if err == nil && samePath(resolved, base) {
			return fmt.Errorf("choose a dedicated application subdirectory: %s", root)
		}
	}
	return nil
}

func validateOwnedData(data string) error {
	sid, err := currentUserSID()
	if err != nil {
		return err
	}
	if !strings.EqualFold(filepath.Base(data), "Data") {
		return errors.New("new storage root must be the fixed Data child")
	}
	if err := safeStorageRoot(filepath.Dir(data)); err != nil {
		return err
	}
	for _, name := range []string{filepath.Dir(data), data, filepath.Join(data, storagepath.OwnerMarker)} {
		if err := privateOwner(name, sid); err != nil {
			return err
		}
	}
	marker, err := os.ReadFile(filepath.Join(data, storagepath.OwnerMarker))
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(marker)) != sid {
		return errors.New("Data ownership marker does not match the current user")
	}
	return nil
}

func writeAppFlag(app, sid string) error {
	name := filepath.Join(app, storagepath.AppMarker)
	if err := noReparsePath(name); err != nil {
		return err
	}
	if info, err := os.Lstat(name); err == nil {
		if !info.Mode().IsRegular() || info.Size() != 0 {
			return errors.New("App installation flag is damaged")
		}
		return privateOwner(name, sid)
	} else if !os.IsNotExist(err) {
		return err
	}
	file, err := createPrivateStorageFile(name, sid)
	if err != nil {
		return err
	}
	return file.Close()
}

func meaningfulLegacyData(root string) (bool, error) {
	if err := noReparsePath(root); err != nil {
		return false, err
	}
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var candidates []string
	for _, entry := range entries {
		dir := filepath.Join(root, entry.Name())
		if entry.IsDir() && (strings.EqualFold(entry.Name(), "Logs") || strings.EqualFold(entry.Name(), "Cache")) {
			candidates = append(candidates, dir)
			continue
		}
		if entry.IsDir() {
			children, err := os.ReadDir(dir)
			if err != nil {
				return false, err
			}
			if len(children) > 0 {
				return true, nil
			}
		} else {
			return true, nil
		}
	}
	for _, dir := range candidates {
		onlyDisposable, err := containsOnlyDisposableRuntimeFiles(dir)
		if err != nil || !onlyDisposable {
			return !onlyDisposable, err
		}
	}
	return false, nil
}

func containsOnlyDisposableRuntimeFiles(root string) (bool, error) {
	onlyDisposable := true
	logs := strings.EqualFold(filepath.Base(root), "Logs")
	err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		flags, err := windows.GetFileAttributes(windows.StringToUTF16Ptr(name))
		if err != nil {
			return err
		}
		if flags&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
			if entry.IsDir() {
				return nil
			}
			relative, err := filepath.Rel(root, name)
			if err != nil {
				return err
			}
			if entry.Type().IsRegular() && isDisposableRuntimeFile(filepath.ToSlash(relative), logs) {
				return nil
			}
		}
		onlyDisposable = false
		return fs.SkipAll
	})
	return onlyDisposable, err
}

// NUMBA_CACHE_DIR points to Cache/xdg/numba. Numba uses a source-directory hash
// and filenames derived from the function, source line, and Python version.
var numbaRuntimeCacheFile = regexp.MustCompile(`^xdg/numba/[^/]+_[0-9a-f]{40}/[^/]+-[0-9]+\.py[0-9]{2,3}t?(\.nbi|\.[0-9]+\.nbc)$`)

func isDisposableRuntimeFile(relative string, logs bool) bool {
	relative = strings.ToLower(relative)
	if !logs {
		return numbaRuntimeCacheFile.MatchString(relative)
	}
	switch relative {
	case "process-compose.log", "local-proxy.log", "auth-service.log", "channel-gateway.log",
		"core.log", "frontend.log", "scan-control-plane.log", "file-watcher.log", "sqlite-server.log",
		"lazyllm-doc-server.log", "lazyllm-parse-server.log", "lazyllm-parse-worker.log",
		"lazyllm-algo.log", "chat.log", "evo-api.log", "milvus-lite.log", "update-bootstrap.log",
		"desktop/desktop-launcher.log", "desktop/desktop-startup.log", "desktop/desktop-shutdown.log",
		"desktop/desktop-update-recovery.log", "desktop/installer-maintenance.log", "desktop/installer-warmup.log",
		"desktop/installer-nsis.log", "desktop/startup-metrics.jsonl":
		return true
	}
	return false
}

func planInstallation(opts commandOptions, final bool) (installLayout, error) {
	legacy, err := localAppDataRoot()
	if err != nil {
		return installLayout{}, err
	}
	data, modern, err := resolveInstallerStorage(legacy)
	if err != nil {
		return installLayout{}, err
	}
	registered, err := readInstallString(storagepath.InstallKey, "InstallLocation")
	if err != nil {
		return installLayout{}, err
	}
	uninstaller, err := readInstallString(uninstallKey, "UninstallString")
	if err != nil {
		return installLayout{}, err
	}
	layout := installLayout{Registered: registered != "" || uninstaller != ""}
	if modern {
		if err := validateOwnedData(data); err != nil {
			return layout, err
		}
		layout.Data, layout.App, layout.Storage = data, filepath.Join(filepath.Dir(data), "App"), filepath.Dir(data)
		layout.Mode = "restore"
		if registered != "" {
			layout.Mode = "installed"
			if _, err := trustedInstallDir(legacy, registered); err != nil {
				return layout, err
			}
		}
	} else {
		legacyApp := legacyProgramDirectory(legacy)
		_, appErr := os.Stat(filepath.Join(legacyApp, "LazyMind.exe"))
		existing := registered != "" || uninstaller != "" || appErr == nil
		if !existing {
			existing, err = meaningfulLegacyData(legacy)
			if err != nil {
				return layout, err
			}
		}
		if existing {
			layout.Mode, layout.App, layout.Data, layout.Storage = "legacy", legacyApp, legacy, legacyApp
			if registered != "" && !samePath(registered, legacyApp) {
				return layout, errors.New("legacy installation is outside its supported registered directory")
			}
			layout.RetainedData, err = registeredRetainedData(legacyApp)
			if err != nil {
				return layout, err
			}
			layout.ProtectedLegacy = true
		} else {
			root := filepath.Clean(opts.InstallDir)
			if final {
				if !strings.EqualFold(filepath.Base(root), "App") {
					return layout, errors.New("installation must use the fixed App child")
				}
				root = filepath.Dir(root)
			}
			layout.Mode, layout.Storage, layout.App, layout.Data = "new", root, filepath.Join(root, "App"), filepath.Join(root, "Data")
			if final {
				if _, err := disjointUpdaterRoot(layout.App, layout.Data, filepath.Join(root, ".install-tmp")); err != nil {
					return layout, err
				}
			}
		}
	}
	if final && !samePath(opts.InstallDir, layout.App) {
		return layout, errors.New("installation conflicts with the retained program location")
	}
	if opts.RequestedDir != "" && layout.Mode != "new" &&
		!samePath(opts.RequestedDir, layout.Storage) && !samePath(opts.RequestedDir, layout.App) {
		return layout, errors.New("upgrades and retained-data reinstalls cannot change installation directory")
	}
	return layout, nil
}

func writeLayoutFile(name string, layout installLayout) error {
	content := fmt.Sprintf("[layout]\r\nmode=%s\r\napp=%s\r\ndata=%s\r\nstorage=%s\r\nstage=%s\r\nregistered=%t\r\nprotectedLegacy=%t\r\n", layout.Mode, layout.App, layout.Data, layout.Storage, layout.Stage, layout.Registered, layout.ProtectedLegacy)
	if layout.MutationSlot != "" {
		content += "mutationSlot=" + layout.MutationSlot + "\r\n"
	}
	return writeInstallerINI(name, content)
}

func writeInstallerINI(name, content string) error {
	if !filepath.IsAbs(name) {
		return errors.New("installer output must be an absolute temporary file")
	}
	if err := noReparsePath(name); err != nil {
		return err
	}
	encoded := []byte{0xff, 0xfe}
	for _, value := range utf16.Encode([]rune(content)) {
		encoded = binary.LittleEndian.AppendUint16(encoded, value)
	}
	return os.WriteFile(name, encoded, 0600)
}

func prepareInstallation(opts commandOptions) error {
	return withInstallRecoveryLock(func() error {
		return prepareInstallationLocked(opts)
	})
}

func prepareInstallationLocked(opts commandOptions) error {
	if pending, err := readPendingUninstall(); err != nil {
		return err
	} else if pending.Stage != "" {
		return errors.New("finish the pending uninstall before installing LazyMind again")
	}
	pending, err := pendingFreshSession()
	if err != nil {
		return err
	}
	if pending.Stage != "" {
		return errors.New("another installation still has a recovery session")
	}
	if pending, err := readPendingLegacyUpgrade(); err != nil || pending.Stage != "" {
		return errors.Join(errors.New("finish the pending legacy upgrade before installing"), err)
	}
	layout, err := planInstallation(opts, true)
	if err != nil {
		return err
	}
	sid, err := currentUserSID()
	if err != nil {
		return err
	}
	if layout.Mode == "new" {
		if err := safeStorageRoot(layout.Storage); err != nil {
			return err
		}
		// Never adopt an existing nonempty App/Data without the locator.
		for _, name := range []string{layout.App, layout.Data} {
			if entries, err := os.ReadDir(name); err == nil && len(entries) != 0 {
				return fmt.Errorf("unregistered data/program files already exist: %s", name)
			} else if err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		if err := createPrivateDirectory(layout.Storage, sid); err != nil {
			return err
		}
	}
	stageParent := filepath.Join(filepath.Dir(layout.App), ".install-tmp")
	if err := createPrivateDirectory(stageParent, sid); err != nil {
		return err
	}
	layout.Stage, err = createPrivateInstallStage(stageParent, sid)
	if err != nil {
		return err
	}
	// This directory is still empty and unique to this attempt. Path rejection
	// removes only it, never any retained program or data.
	keepStage := false
	defer func() {
		if !keepStage {
			_ = os.Remove(layout.Stage)
		}
	}()
	opts.StageDir = layout.Stage
	if layout.Mode == "new" {
		layout.Fresh, err = planFreshInstall(opts)
		if err != nil {
			return err
		}
		if err := createSession(layout); err != nil {
			return err
		}
		keepStage = true
		pending, err := pendingFreshSession()
		if err != nil {
			return err
		}
		if err := prepareFreshDirectories(layout, sid); err != nil {
			return recoverFailedPreparation(pending, err)
		}
		if err := installerPreflight(opts); err != nil {
			return recoverFailedPreparation(pending, err)
		}
		if err := writeLayoutFile(opts.Output, layout); err != nil {
			return recoverFailedPreparation(pending, err)
		}
		return nil
	}
	if err := installerPreflight(opts); err != nil {
		return err
	}
	if layout.ProtectedLegacy && opts.InstallerPID != 0 {
		layout.LegacyInstallerPID = opts.InstallerPID
		layout.LegacyInstallerStart, err = installerCreationTime(opts.InstallerPID)
		if err != nil || layout.LegacyInstallerStart == 0 {
			return errors.Join(errors.New("cannot authenticate the installer process"), err)
		}
	}
	if layout.ProtectedLegacy {
		manifest, err := readPayloadManifest(opts.Manifest)
		if err != nil {
			return err
		}
		if err := validateLegacyPayload(manifest.Files); err != nil {
			return err
		}
		uninstaller, err := readUninstallerPayload(opts.Uninstaller)
		if err != nil {
			return err
		}
		layout.LegacyPayload = append(manifest.Files, uninstaller)
	}
	if layout.Mode != "legacy" {
		if layout.Mode == "restore" {
			if entries, err := os.ReadDir(layout.App); err == nil && len(entries) != 0 {
				if _, err := os.Stat(filepath.Join(layout.App, storagepath.AppMarker)); err != nil {
					return errors.New("retained App directory contains unmarked files; repair explicitly")
				}
			} else if err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		for _, name := range []string{layout.App, layout.Data} {
			if err := createPrivateDirectory(name, sid); err != nil {
				return err
			}
			if err := ensureWritableDirectory(name); err != nil {
				return err
			}
		}
		if err := writeAppFlag(layout.App, sid); err != nil {
			return err
		}
	}
	if err := createSession(layout); err != nil {
		return err
	}
	if err := writeLayoutFile(opts.Output, layout); err != nil {
		return err
	}
	keepStage = true
	return nil
}

func createSession(layout installLayout) error {
	sid, err := currentUserSID()
	if err != nil {
		return err
	}
	session := installSession{
		App: layout.App, Data: layout.Data, Owner: sid, ProtectedLegacy: layout.ProtectedLegacy, RetainedData: layout.RetainedData,
		LegacyInstallerPID: layout.LegacyInstallerPID, LegacyInstallerStart: layout.LegacyInstallerStart,
		LegacyPayload: layout.LegacyPayload,
		Program:       map[string]string{}, Uninstall: map[string]string{}, UninstallNumbers: map[string]uint64{},
	}
	for path, values := range map[string]map[string]string{storagepath.InstallKey: session.Program, uninstallKey: session.Uninstall} {
		key, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE|registry.WOW64_64KEY)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		names := []string{"InstallLocation", "KeepShortcuts", "ShortcutName", "MenuDirectory", legacyProgramDigestValue}
		if path == uninstallKey {
			names = []string{"DisplayName", "UninstallString", "QuietUninstallString", "DisplayVersion", "DisplayIcon", "Publisher"}
		}
		for _, name := range names {
			if value, kind, err := key.GetStringValue(name); err == nil {
				if layout.Mode == "new" && kind != registry.SZ {
					key.Close()
					return fmt.Errorf("unexpected registry type for %s", name)
				}
				values[name] = value
			} else if !errors.Is(err, registry.ErrNotExist) {
				key.Close()
				return err
			}
		}
		if path == uninstallKey {
			for _, name := range []string{"NoModify", "NoRepair", "EstimatedSize"} {
				if value, kind, err := key.GetIntegerValue(name); err == nil {
					if layout.Mode == "new" && kind != registry.DWORD {
						key.Close()
						return fmt.Errorf("unexpected registry type for %s", name)
					}
					session.UninstallNumbers[name] = value
				} else if layout.Mode == "new" && !errors.Is(err, registry.ErrNotExist) {
					key.Close()
					return err
				}
			}
		}
		key.Close()
	}
	if layout.Mode == "new" {
		return createFreshInstallSession(layout, session)
	}
	return writeInstallSession(layout.Stage, session)
}

func loadPrivateSession(stage, app string) (installSession, error) {
	var session installSession
	sid, err := currentUserSID()
	if err != nil {
		return session, err
	}
	expectedParent := filepath.Join(filepath.Dir(filepath.Clean(app)), ".install-tmp")
	if !filepath.IsAbs(stage) || !samePath(filepath.Dir(stage), expectedParent) || !strings.HasPrefix(filepath.Base(stage), "install-") {
		return session, errors.New("untrusted installation staging path")
	}
	for _, name := range []string{expectedParent, stage, filepath.Join(stage, "session.json")} {
		if err := privateOwner(name, sid); err != nil {
			return session, err
		}
	}
	content, err := os.ReadFile(filepath.Join(stage, "session.json"))
	if err != nil {
		return session, err
	}
	if err := json.Unmarshal(content, &session); err != nil {
		return session, err
	}
	if session.Owner != sid || !samePath(session.App, app) {
		return session, errors.New("installation session belongs to another user or program")
	}
	return session, nil
}

func readSession(stage, app string) (installSession, error) {
	session, err := loadPrivateSession(stage, app)
	if err != nil {
		return session, err
	}
	if session.PurgeComplete {
		return session, errors.New("this session already completed data removal")
	}
	if session.ProtectedLegacy {
		return session, validateProtectedLegacySession(session)
	}
	data, modern, err := storagepath.Resolve("")
	if err != nil {
		return session, err
	}
	if modern {
		if !samePath(data, session.Data) || !samePath(app, filepath.Join(filepath.Dir(data), "App")) {
			return session, errors.New("staging session conflicts with retained storage")
		}
	} else {
		legacy, err := localAppDataRoot()
		if err != nil {
			return session, err
		}
		if !samePath(session.Data, legacy) || !samePath(app, filepath.Join(filepath.Dir(legacy), "Programs", appDataLeaf)) {
			return session, errors.New("staging session is not a legacy installation")
		}
	}
	return session, nil
}

func markInstallation(opts commandOptions) error {
	pending, err := pendingFreshSession()
	if err != nil {
		return err
	}
	if pending.Stage != "" {
		if !samePath(opts.StageDir, pending.Stage) || !samePath(opts.InstallDir, pending.app()) {
			return errors.New("payload target does not match the pending installation")
		}
		return withInstallRecoveryLock(func() error {
			session, err := authenticatedFreshSession(pending)
			if err != nil {
				return err
			}
			// NSIS extracts into this directory under its own process token.
			return createPrivateDirectory(filepath.Join(pending.Stage, "7z-out"), session.Owner)
		})
	}
	session, err := readSession(opts.StageDir, opts.InstallDir)
	if err != nil {
		return err
	}
	if session.ProtectedLegacy {
		return createPrivateDirectory(filepath.Join(opts.StageDir, "7z-out"), session.Owner)
	}
	data, modern, err := storagepath.Resolve("")
	if err != nil {
		return err
	}
	if modern {
		if !samePath(data, session.Data) || !samePath(filepath.Join(filepath.Dir(data), "App"), opts.InstallDir) {
			return errors.New("installation session conflicts with DataRoot")
		}
		if err := validateOwnedData(data); err != nil {
			return err
		}
		if err := leaveAppForMutation(opts.InstallDir, opts.StageDir); err != nil {
			return err
		}
		registered, err := readInstallString(storagepath.InstallKey, "InstallLocation")
		if err != nil {
			return err
		}
		if registered == "" {
			entries, err := os.ReadDir(opts.InstallDir)
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			hasPartialFiles := false
			for _, entry := range entries {
				if entry.Name() != storagepath.AppMarker {
					hasPartialFiles = true
				}
			}
			if hasPartialFiles {
				if err := privateOwner(opts.InstallDir, session.Owner); err != nil {
					return err
				}
				ctx, cancel := context.WithTimeout(context.Background(), processScanLimit)
				processes, scanErr := winprocess.Snapshot(ctx)
				cancel()
				if scanErr != nil {
					return scanErr
				}
				for _, process := range processes {
					if executableMatchesRoots(winprocess.Text(process.ExecutablePath), compactRoots(opts.InstallDir)) {
						return errors.New("retained unregistered App is running; close it before reinstalling")
					}
				}
				if err := os.Rename(opts.InstallDir, filepath.Join(opts.StageDir, "old-app")); err != nil {
					return err
				}
			}
		}
		if err := createPrivateDirectory(opts.InstallDir, session.Owner); err != nil {
			return err
		}
		return writeAppFlag(opts.InstallDir, session.Owner)
	}
	return createInstallAppIfMissing(opts.InstallDir)
}

func removeUpgradeProgram(opts commandOptions, stop func(string, string) ([]runningProcess, error)) error {
	legacy, err := localAppDataRoot()
	if err != nil {
		return err
	}
	if _, err := trustedInstallDir(legacy, opts.InstallDir); err != nil {
		return err
	}
	root, modern, err := resolveInstallerStorage(legacy)
	if err != nil {
		return err
	}
	if !modern {
		root = legacy
	}
	if _, err := stop(root, opts.InstallDir); err != nil {
		return err
	}
	stage := opts.StageDir
	session, err := readSession(stage, opts.InstallDir)
	if err != nil {
		return err
	}
	if session.ProtectedLegacy {
		return stageProtectedLegacyProgram(opts, session)
	}
	old := filepath.Join(stage, "old-app")
	if _, err := os.Stat(old); err == nil {
		return errors.New("old program backup already exists; inspect it before retrying")
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := noReparsePath(opts.InstallDir); err != nil {
		return err
	}
	if err := leaveAppForMutation(opts.InstallDir, stage); err != nil {
		return err
	}
	if err := winfile.RetryOperation(context.Background(), func() error { return os.Rename(opts.InstallDir, old) }, winfile.RetryOptions{MaxWait: purgeRetryLimit}); err != nil {
		return err
	}
	return nil
}

func finishInstallation(opts commandOptions, rollback bool) error {
	session, err := readSession(opts.StageDir, opts.InstallDir)
	if err != nil {
		return err
	}
	if err := leaveAppForMutation(opts.InstallDir, opts.StageDir); err != nil {
		return err
	}
	if session.ProtectedLegacy {
		return finishProtectedLegacyUpgrade(opts, session, rollback)
	}
	old := filepath.Join(opts.StageDir, "old-app")
	if !rollback {
		legacy, err := localAppDataRoot()
		if err != nil {
			return err
		}
		if _, err := trustedInstallDir(legacy, opts.InstallDir); err != nil {
			return err
		}
		if _, err := os.Stat(filepath.Join(opts.InstallDir, "LazyMind.exe")); err != nil {
			return err
		}
		if err := os.RemoveAll(opts.StageDir); err != nil {
			// Program replacement succeeded and no service has started yet.
			// Cleanup failure must not roll back a partially removed backup.
			fmt.Fprintf(os.Stderr, "Program installed; temporary cleanup deferred at %s: %v\n", opts.StageDir, err)
		}
		return nil
	}
	if rollback {
		if _, err := os.Stat(old); os.IsNotExist(err) {
			return nil
		} else if err != nil {
			return err
		}
		if err := noReparsePath(opts.InstallDir); err != nil {
			return err
		}
		if err := os.RemoveAll(opts.InstallDir); err != nil {
			return err
		}
		if err := os.Rename(old, opts.InstallDir); err != nil {
			return err
		}
		if err := restoreProgramRegistration(session); err != nil {
			return err
		}
	}
	return os.RemoveAll(opts.StageDir)
}

func restoreProgramRegistration(session installSession) error {
	if session.ProtectedLegacy && session.Program["InstallLocation"] == "" {
		for _, path := range []string{storagepath.InstallKey, uninstallKey} {
			if err := registry.DeleteKey(registry.CURRENT_USER, path); err != nil && !errors.Is(err, registry.ErrNotExist) {
				return err
			}
		}
		return nil
	}
	for path, values := range map[string]map[string]string{storagepath.InstallKey: session.Program, uninstallKey: session.Uninstall} {
		if len(values) == 0 && (path != uninstallKey || len(session.UninstallNumbers) == 0) {
			continue
		}
		key, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE|registry.WOW64_64KEY)
		if err != nil {
			return err
		}
		for name, value := range values {
			if err := key.SetStringValue(name, value); err != nil {
				key.Close()
				return err
			}
		}
		if path == storagepath.InstallKey && session.ProtectedLegacy && values[legacyProgramDigestValue] == "" {
			if err := key.DeleteValue(legacyProgramDigestValue); err != nil && !errors.Is(err, registry.ErrNotExist) {
				key.Close()
				return err
			}
		}
		if path == uninstallKey {
			for name, value := range session.UninstallNumbers {
				if err := key.SetDWordValue(name, uint32(value)); err != nil {
					key.Close()
					return err
				}
			}
		}
		if err := flushInstallRegistry(key); err != nil {
			key.Close()
			return err
		}
		key.Close()
	}
	return nil
}

func leaveAppForMutation(app, stage string) error {
	if !filepath.IsAbs(app) || filepath.Dir(app) == app {
		return errors.New("invalid App mutation target")
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	executable, err = physicalStoragePath(executable)
	if err != nil {
		return err
	}
	for _, target := range []string{app, stage} {
		if target != "" {
			target, err = physicalStoragePath(target)
			if err != nil {
				return err
			}
		}
		if target != "" && (samePath(executable, target) || strings.HasPrefix(strings.ToLower(filepath.Clean(executable)), strings.ToLower(filepath.Clean(target))+string(filepath.Separator))) {
			return errors.New("maintenance executable must run outside App and its staging directory")
		}
	}
	parent := filepath.Dir(app)
	if err := noReparsePath(parent); err != nil {
		return err
	}
	// This releases a helper cwd inherited from a command-line caller as well
	// as NSIS. NSIS itself must independently release its cwd before launching us.
	return os.Chdir(parent)
}

func processOwnedByCurrentUser(pid uint32) (bool, error) {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(handle)
	return handleOwnedByCurrentUser(handle)
}

func handleOwnedByCurrentUser(handle windows.Handle) (bool, error) {
	var token windows.Token
	if err := windows.OpenProcessToken(handle, windows.TOKEN_QUERY, &token); err != nil {
		return false, err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	sid, sidErr := currentUserSID()
	if err != nil {
		return false, err
	}
	if sidErr != nil {
		return false, sidErr
	}
	return user.User.Sid.String() == sid, nil
}

// Keep termination tied to the same verified handle and creation identity.
// taskkill /T would also select children belonging to a different Windows user.
func stopCurrentUserTree(ctx context.Context, pid int, expected uint64) error {
	inventory, err := winprocess.Snapshot(ctx)
	if err != nil {
		return err
	}
	var root winprocess.Info
	children := map[uint32][]winprocess.Info{}
	for _, info := range inventory {
		children[info.ParentProcessID] = append(children[info.ParentProcessID], info)
		if info.ProcessID == uint32(pid) {
			root = info
		}
	}
	if root.ProcessID == 0 {
		return nil
	}
	if expected == 0 || root.StartID != expected {
		return winprocess.ErrProcessIdentityChanged
	}
	selected := []winprocess.Info{root}
	seen := map[uint32]bool{root.ProcessID: true}
	for index := 0; index < len(selected); index++ {
		parent := selected[index]
		for _, child := range children[parent.ProcessID] {
			if !seen[child.ProcessID] && child.StartID >= parent.StartID {
				selected = append(selected, child)
				seen[child.ProcessID] = true
			}
		}
	}
	handles := make([]windows.Handle, 0, len(selected))
	defer func() {
		for _, handle := range handles {
			windows.CloseHandle(handle)
		}
	}()
	for _, info := range selected {
		if err := ctx.Err(); err != nil {
			return err
		}
		handle, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, info.ProcessID)
		if err != nil {
			if !winprocess.Alive(int(info.ProcessID)) {
				continue
			}
			return err
		}
		handles = append(handles, handle)
		var created, exited, kernel, user windows.Filetime
		if err := windows.GetProcessTimes(handle, &created, &exited, &kernel, &user); err != nil {
			return err
		}
		if info.StartID == 0 || uint64(created.HighDateTime)<<32|uint64(created.LowDateTime) != info.StartID {
			return winprocess.ErrProcessIdentityChanged
		}
		owned, err := handleOwnedByCurrentUser(handle)
		if err != nil {
			return err
		}
		if !owned {
			return errors.New("process tree includes another Windows user; close it before setup")
		}
	}
	// Stop the parent first so it cannot continuously respawn captured children.
	for _, handle := range handles {
		if err := ctx.Err(); err != nil {
			return err
		}
		var code uint32
		if err := windows.GetExitCodeProcess(handle, &code); err != nil {
			return err
		}
		if code == 259 {
			if err := windows.TerminateProcess(handle, 1); err != nil {
				return err
			}
			if result, err := windows.WaitForSingleObject(handle, 1000); err != nil || result == uint32(windows.WAIT_TIMEOUT) {
				return errors.New("owned process did not terminate promptly")
			}
		}
	}
	return nil
}

// Keep the old location policy for legacy callers, while requiring the actual
// fixed product registration before a new App can authorize process handling.
func authenticateInstallDir(legacyRoot, candidate string) (string, error) {
	if strings.TrimSpace(candidate) == "" {
		return "", nil
	}
	data, modern, err := resolveInstallerStorage(legacyRoot)
	if err != nil {
		return "", err
	}
	if modern {
		if err := validateOwnedData(data); err != nil {
			return "", err
		}
		expected := filepath.Join(filepath.Dir(data), "App")
		registered, err := readInstallString(storagepath.InstallKey, "InstallLocation")
		if err != nil {
			return "", err
		}
		if registered == "" || !samePath(candidate, expected) || !samePath(registered, expected) {
			return "", errors.New("candidate is not the registered App")
		}
		sid, err := currentUserSID()
		if err != nil {
			return "", err
		}
		for _, name := range []string{expected, filepath.Join(expected, storagepath.AppMarker)} {
			if err := privateOwner(name, sid); err != nil {
				return "", err
			}
		}
		flag, err := os.ReadFile(filepath.Join(expected, storagepath.AppMarker))
		if err != nil || len(flag) != 0 {
			return "", errors.New("registered App has no valid installation flag")
		}
		return expected, nil
	}
	expected := legacyProgramDirectory(legacyRoot)
	if !filepath.IsAbs(legacyRoot) || !strings.EqualFold(filepath.Base(legacyRoot), appDataLeaf) || !samePath(candidate, expected) {
		return "", fmt.Errorf("untrusted legacy installation directory %q", candidate)
	}
	if err := noReparsePath(expected); err != nil {
		return "", err
	}
	if _, err := os.Stat(expected); err == nil {
		sid, err := currentUserSID()
		if err != nil {
			return "", err
		}
		if err := privateOwner(expected, sid); err != nil {
			return "", err
		}
	} else if !os.IsNotExist(err) {
		return "", err
	}
	return expected, nil
}
