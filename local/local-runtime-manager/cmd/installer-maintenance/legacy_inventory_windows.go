package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/storagepath"
	"golang.org/x/sys/windows"
)

const (
	legacyProgramDigestValue = storagepath.LegacyProgramDigestValue
	legacyProgramManifest    = storagepath.LegacyProgramManifest
)

// Each inventory is keyed by digests of the launcher and app.asar from a
// verified historical release. Releases can share an unchanged launcher.
//
//go:embed legacy_payloads/*.json.gz
var historicalLegacyPayloads embed.FS

func validateLegacyPayload(files []payloadFile) error {
	for _, file := range files {
		name := filepath.FromSlash(file.Path)
		if !legacyProgramEntry(name) || strings.EqualFold(name, legacyProgramManifest) || strings.EqualFold(name, freshUninstaller) {
			return fmt.Errorf("installer payload overlaps a reserved path: %s", file.Path)
		}
	}
	return nil
}

func legacyProgramEntry(relative string) bool {
	first, _, _ := strings.Cut(relative, string(filepath.Separator))
	return filepath.IsLocal(relative) && filepath.Clean(relative) == relative && relative != "." &&
		!strings.EqualFold(first, "Data") && !strings.EqualFold(first, "App")
}

func readUninstallerPayload(name string) (payloadFile, error) {
	return readLegacyPayloadFile(name, freshUninstaller)
}

func readLegacyPayloadFile(name, relative string) (payloadFile, error) {
	if err := noReparsePath(name); err != nil {
		return payloadFile{}, err
	}
	file, err := os.Open(name)
	if err != nil {
		return payloadFile{}, err
	}
	defer file.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, file)
	return payloadFile{Path: relative, Size: size, SHA256: fmt.Sprintf("%x", hash.Sum(nil))}, err
}

func decodeHistoricalLegacyManifest(name string) (payloadManifest, error) {
	compressed, err := historicalLegacyPayloads.Open("legacy_payloads/" + name)
	if err != nil {
		return payloadManifest{}, err
	}
	defer compressed.Close()
	input, err := gzip.NewReader(compressed)
	if err != nil {
		return payloadManifest{}, err
	}
	defer input.Close()
	return storagepath.DecodeProgramManifest(input)
}

func historicalLegacyManifest(name string) (payloadManifest, error) {
	manifest, err := decodeHistoricalLegacyManifest(name)
	if err != nil {
		return manifest, err
	}
	// Exact matches present in every historical package share one copy.
	common, err := decodeHistoricalLegacyManifest("common.json.gz")
	manifest.Files = append(manifest.Files, common.Files...)
	return manifest, err
}

func legacyProgramInventory(app, digest string) ([]payloadFile, error) {
	manifest, receipt, err := readLegacyProgramInventory(app, digest)
	if err != nil {
		return nil, err
	}
	files, err := legacyPythonAlternatives(app, manifest)
	if err != nil {
		return nil, err
	}
	if receipt.Path != "" {
		files = append(files, receipt)
	}
	// Native file updates can retain the uninstaller from the last full
	// install. Its exact bytes still have to match a known published package.
	uninstaller, err := readUninstallerPayload(filepath.Join(app, freshUninstaller))
	if errors.Is(err, fs.ErrNotExist) {
		return files, nil
	}
	if err != nil {
		return nil, err
	}
	for _, entry := range files {
		if entry == uninstaller {
			return files, nil
		}
	}
	releases, err := historicalLegacyPayloads.ReadDir("legacy_payloads")
	if err != nil {
		return nil, err
	}
	for _, release := range releases {
		old, err := decodeHistoricalLegacyManifest(release.Name())
		if err != nil {
			return nil, err
		}
		for _, entry := range old.Files {
			if entry == uninstaller {
				return append(files, uninstaller), nil
			}
		}
	}
	return files, nil
}

func readLegacyProgramInventory(app, digest string) (payloadManifest, payloadFile, error) {
	if digest == "" {
		launcher, err := readLegacyPayloadFile(filepath.Join(app, "LazyMind.exe"), "LazyMind.exe")
		if err != nil {
			return payloadManifest{}, payloadFile{}, err
		}
		asar := "resources/app.asar"
		application, err := readLegacyPayloadFile(filepath.Join(app, filepath.FromSlash(asar)), asar)
		if err != nil {
			return payloadManifest{}, payloadFile{}, err
		}
		identity := sha256.Sum256([]byte(launcher.SHA256 + application.SHA256))
		manifest, err := historicalLegacyManifest(fmt.Sprintf("%x.json.gz", identity))
		if errors.Is(err, fs.ErrNotExist) {
			err = fmt.Errorf("no verified program inventory for %s", app)
		}
		return manifest, payloadFile{}, err
	}
	name := filepath.Join(app, legacyProgramManifest)
	if err := noReparsePath(name); err != nil {
		return payloadManifest{}, payloadFile{}, err
	}
	file, err := os.Open(name)
	if err != nil {
		return payloadManifest{}, payloadFile{}, err
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, storagepath.MaxProgramManifestBytes+1))
	if err != nil {
		return payloadManifest{}, payloadFile{}, err
	}
	if len(content) > storagepath.MaxProgramManifestBytes || fmt.Sprintf("%x", sha256.Sum256(content)) != digest {
		return payloadManifest{}, payloadFile{}, fmt.Errorf("installed program inventory does not match the registration: %s", name)
	}
	manifest, err := storagepath.DecodeProgramManifest(bytes.NewReader(content))
	receipt := payloadFile{Path: legacyProgramManifest, Size: int64(len(content)), SHA256: digest}
	if err == nil {
		for _, entry := range manifest.Files {
			if entry.Path != "resources/app.asar" {
				continue
			}
			if verifyErr := checkFreshFile(filepath.Join(app, filepath.FromSlash(entry.Path)), entry, false); errors.Is(verifyErr, errPayloadIdentity) {
				manifest, _, err = readLegacyProgramInventory(app, "")
			} else if verifyErr != nil {
				err = verifyErr
			}
			break
		}
	}
	return manifest, receipt, err
}

// Missing or modified files do not establish ownership. In particular, the
// presence of a directory in the inventory never authorizes its contents.
func ownedLegacyProgramFiles(app string, inventory []payloadFile) ([]uninstallObject, error) {
	var objects []uninstallObject
	seen := make(map[string]bool)
	for _, expected := range inventory {
		relative := filepath.FromSlash(expected.Path)
		key := strings.ToLower(relative)
		if seen[key] {
			continue
		}
		if !legacyProgramEntry(relative) {
			return nil, fmt.Errorf("invalid installed program path: %s", expected.Path)
		}
		file, err := openVerifiedFreshFile(filepath.Join(app, relative), expected, windows.GENERIC_READ)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, errPayloadIdentity) {
			continue
		}
		if err != nil {
			return nil, err
		}
		id, dir, err := uninstallHandleIdentity(windows.Handle(file.Fd()))
		file.Close()
		if err != nil || dir {
			return nil, errors.Join(fmt.Errorf("invalid installed program object: %s", relative), err)
		}
		objects = append(objects, uninstallObject{Name: relative, ID: id, Content: &expected})
		seen[key] = true
	}
	return objects, nil
}

func legacyProgramParentDirs(app string, files []uninstallObject) ([]uninstallObject, error) {
	var dirs []uninstallObject
	seen := make(map[string]bool)
	for _, file := range files {
		for parent := filepath.Dir(file.Name); parent != "."; parent = filepath.Dir(parent) {
			key := strings.ToLower(parent)
			if seen[key] {
				break
			}
			id, err := directoryIdentity(filepath.Join(app, parent))
			if err != nil {
				return nil, err
			}
			dirs = append(dirs, uninstallObject{Name: parent, ID: id, Dir: true})
			seen[key] = true
		}
	}
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i].Name) > len(dirs[j].Name) })
	return dirs, nil
}

func checkLegacyPayloadDestinations(app string, payload []payloadFile, old []uninstallObject) error {
	known := make(map[string]installDirectoryID, len(old))
	for _, entry := range old {
		known[strings.ToLower(entry.Name)] = entry.ID
	}
	checkedParents := make(map[string]bool)
	for _, file := range payload {
		relative := filepath.FromSlash(file.Path)
		for parent := filepath.Dir(relative); parent != "."; parent = filepath.Dir(parent) {
			key := strings.ToLower(parent)
			if checkedParents[key] {
				break
			}
			name := filepath.Join(app, parent)
			info, err := os.Lstat(name)
			if err == nil && !info.IsDir() {
				return fmt.Errorf("existing file blocks the installation directory: %s", name)
			}
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			checkedParents[key] = true
		}
		name := filepath.Join(app, relative)
		id, dir, err := uninstallObjectIdentity(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if want, ok := known[strings.ToLower(relative)]; !ok || dir || want != id {
			return fmt.Errorf("existing file does not belong to this installation: %s", name)
		}
	}
	return nil
}

func legacyBackupEntry(index int, entry uninstallObject) uninstallObject {
	entry.Name = strconv.Itoa(index)
	return entry
}

func moveLegacyProgramToBackup(app, backup string, backupID installDirectoryID, program []uninstallObject, keepLauncher bool) error {
	for index, entry := range program {
		if !legacyProgramEntry(entry.Name) || entry.Dir {
			return errors.New("invalid protected program backup entry")
		}
		if keepLauncher && retainUninstallLauncher(entry.Name) {
			continue
		}
		source := filepath.Join(app, entry.Name)
		destination := filepath.Join(backup, legacyBackupEntry(index, entry).Name)
		if id, dir, err := uninstallObjectIdentity(destination); err == nil {
			if id != entry.ID || dir {
				return fmt.Errorf("protected program backup changed: %s", destination)
			}
			continue
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if err := moveUninstallObject(source, destination, entry, backupID); err != nil {
			return err
		}
	}
	return nil
}
