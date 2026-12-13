package systemdeps

import (
	"bytes"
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
	"unicode/utf16"
)

const selectedComponentContentMarker = ".selected-content-sha256"

func writeSelectedComponentContent(dir string, entry PythonComponent) error {
	digest, err := selectedComponentContentDigest(dir, entry.UnpackedBytes)
	if err != nil {
		return err
	}
	return componentAtomicWrite(filepath.Join(dir, selectedComponentContentMarker), []byte(entry.SHA256+"\n"+digest+"\n"))
}

func selectedComponentContentMatches(dir string, entry PythonComponent) bool {
	raw, err := componentFileBytes(filepath.Join(dir, selectedComponentContentMarker), 130)
	if err != nil || len(raw) != 130 || string(raw[:65]) != entry.SHA256+"\n" {
		return false
	}
	digest, err := selectedComponentContentDigest(dir, entry.UnpackedBytes)
	return err == nil && string(raw[65:]) == digest+"\n"
}

func realSelectedComponentDir(root string, entry PythonComponent) bool {
	dir := root
	for _, part := range []string{"deps", "python-components", entry.ID, entry.Revision, "site-packages"} {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if err != nil || info.Mode().Type() != os.ModeDir {
			return false
		}
	}
	return true
}

// A legacy overlay can prove the revision in the signed target catalog using
// the same manifest and file hashes as the packager.
func selectedComponentRevisionMatches(dir string, entry PythonComponent) bool {
	raw, err := componentFileBytes(filepath.Join(dir, "bundle-manifest.json"), 1024*1024)
	var manifest struct {
		SchemaVersion int
		SigningMode   string
	}
	if err != nil || json.Unmarshal(raw, &manifest) != nil || manifest.SchemaVersion != 1 {
		return false
	}
	files := map[string]string{}
	err = walkSelectedComponentFiles(dir, entry.UnpackedBytes, func(name string, hash []byte) {
		files[strings.TrimPrefix(name, "site-packages/")] = hex.EncodeToString(hash)
	})
	if err != nil {
		return false
	}
	identity := map[string]any{"schemaVersion": 1, "id": entry.ID, "platform": entry.Platform, "arch": entry.Arch,
		"pythonAbi": entry.PythonABI, "baseFingerprint": entry.BaseFingerprint, "packages": entry.Packages}
	if manifest.SigningMode != "" {
		identity["signingMode"] = manifest.SigningMode
	}
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(map[string]any{"manifest": identity, "files": files}); err != nil {
		return false
	}
	// Match the JSON encoder's ASCII escapes in build-python-components.py.
	var canonical strings.Builder
	for _, r := range encoded.String() {
		switch {
		case r < 0x7f:
			canonical.WriteRune(r)
		case r <= 0xffff:
			fmt.Fprintf(&canonical, "\\u%04x", r)
		default:
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&canonical, "\\u%04x\\u%04x", hi, lo)
		}
	}
	digest := sha256.Sum256([]byte(canonical.String()))
	return hex.EncodeToString(digest[:]) == entry.Revision
}

// Hash the complete payload. Python can read cached bytecode even with -B.
func selectedComponentContentDigest(dir string, budget int64) (string, error) {
	digest := sha256.New()
	err := walkSelectedComponentFiles(dir, budget, func(name string, hash []byte) {
		_, _ = io.WriteString(digest, name+"\x00")
		_, _ = digest.Write(hash)
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func walkSelectedComponentFiles(dir string, budget int64, visit func(string, []byte)) error {
	invalid := errors.New("component_file_invalid")
	info, err := os.Lstat(dir)
	if err != nil || info.Mode().Type() != os.ModeDir {
		return invalid
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	return fs.WalkDir(root.FS(), "site-packages", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Type() != os.ModeDir {
				return invalid
			}
			return nil
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > budget {
			return invalid
		}
		file, err := root.Open(filepath.FromSlash(name))
		if err != nil {
			return err
		}
		defer file.Close()
		opened, err := file.Stat()
		if err != nil || !os.SameFile(info, opened) || opened.Size() != info.Size() {
			return invalid
		}
		fileHash := sha256.New()
		size, err := io.Copy(fileHash, io.LimitReader(file, info.Size()+1))
		if err != nil || size != info.Size() {
			return invalid
		}
		budget -= size
		visit(name, fileHash.Sum(nil))
		return nil
	})
}
