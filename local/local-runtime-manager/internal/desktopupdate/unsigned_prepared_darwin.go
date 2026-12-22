//go:build darwin && lazymind_unsigned_test

package desktopupdate

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/text/unicode/norm"
)

// VerifyPreparedMacCDC compares the actual staged tree with the stored ZIP
// pinned by the signed feed. Ad hoc signatures alone cannot authenticate a
// replacement: a different bundle can be signed locally with the same name.
func VerifyPreparedMacCDC(ctx context.Context, archive, destination string, pin Artifact, limit int64) error {
	changed := errors.New("unsigned_test_package_changed")
	if NoUnsignedPathAliases(archive) != nil || NoUnsignedPathAliases(destination) != nil {
		return changed
	}
	before, err := os.Lstat(archive)
	if err != nil || !before.Mode().IsRegular() || before.Size() != pin.Size || before.Sys().(*syscall.Stat_t).Nlink != 1 {
		return changed
	}
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(before, opened) {
		return changed
	}
	hash := sha256.New()
	if n, err := io.Copy(hash, io.LimitReader(contextReader{ctx, file}, pin.Size+1)); err != nil || n != pin.Size || hex.EncodeToString(hash.Sum(nil)) != pin.SHA256 {
		return changed
	}
	z, err := zip.NewReader(file, pin.Size)
	if err != nil {
		return err
	}
	members := make(map[string]*zip.File, len(z.File))
	if err := validateMacArchive(ctx, z.File, limit, members); err != nil {
		return err
	}
	root, err := os.OpenRoot(destination)
	if err != nil {
		return err
	}
	defer root.Close()
	want, got := make([]byte, 128<<10), make([]byte, 128<<10)
	// Open each directory once. Resolving every deep Python path from the
	// bundle root repeatedly spends most of the handoff reopening parents.
	var check func(*os.Root, string, string) error
	check = func(parent *os.Root, name, path string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		key := norm.NFD.String(path)
		entry := members[key]
		if entry == nil || entry.Method != zip.Store {
			return changed
		}
		delete(members, key)
		info, err := parent.Lstat(name)
		if err != nil || info.Mode().Type() != entry.Mode().Type() {
			return changed
		}
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := parent.Readlink(name)
			if err != nil {
				return err
			}
			r, err := entry.Open()
			if err != nil {
				return err
			}
			defer r.Close()
			target, err := io.ReadAll(io.LimitReader(r, 4097))
			if err != nil || link != string(target) {
				return changed
			}
			return nil
		}
		if info.Mode() != entry.Mode() {
			return changed
		}
		if info.IsDir() {
			sub, err := parent.OpenRoot(name)
			if err != nil {
				return err
			}
			defer sub.Close()
			if actual, e := sub.Stat("."); e != nil || !os.SameFile(info, actual) {
				return changed
			}
			entries, err := fs.ReadDir(sub.FS(), ".")
			if err != nil {
				return err
			}
			for _, child := range entries {
				if err := check(sub, child.Name(), path+"/"+child.Name()); err != nil {
					return err
				}
			}
			end, e := parent.Lstat(name)
			if e != nil || !unchangedMacEntry(info, end) {
				return changed
			}
			return nil
		}
		if !info.Mode().IsRegular() || info.Size() != int64(entry.UncompressedSize64) {
			return changed
		}
		f, err := parent.Open(name)
		if err != nil {
			return err
		}
		defer f.Close()
		actual, err := f.Stat()
		if err != nil || !unchangedMacEntry(info, actual) || actual.Sys().(*syscall.Stat_t).Nlink != 1 {
			return changed
		}
		offset, err := entry.DataOffset()
		if err != nil || entry.CompressedSize64 != entry.UncompressedSize64 {
			return changed
		}
		// CDC recipes store regular file bodies verbatim. Compare in bounded
		// buffers without inflating or writing a second application.
		for left := info.Size(); left > 0; {
			if err := ctx.Err(); err != nil {
				return err
			}
			n := min(left, int64(len(want)))
			if _, err := file.ReadAt(want[:n], offset); err != nil {
				return err
			}
			if _, err := io.ReadFull(f, got[:n]); err != nil || !bytes.Equal(want[:n], got[:n]) {
				return changed
			}
			offset += n
			left -= n
		}
		if end, e := f.Stat(); e != nil || !unchangedMacEntry(actual, end) {
			return changed
		}
		return nil
	}
	if err := check(root, TestAppName+".app", TestAppName+".app"); err != nil {
		return err
	}
	end, err := os.Lstat(archive)
	if err != nil || len(members) != 0 || !unchangedMacEntry(opened, end) {
		return changed
	}
	return ctx.Err()
}

func unchangedMacEntry(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Sys().(*syscall.Stat_t).Ctimespec == b.Sys().(*syscall.Stat_t).Ctimespec
}

// Bind the two prepared directories to the locked workspace. These identifiers
// detect path replacement; the signed ZIP and code seals still authorize bytes.
func (w *UnsignedWorkspace) CheckPrepared(backup string, bind bool) error {
	target := filepath.Join(w.Directory, "target", TestAppName+".app")
	if w.location.SourceSeal == "" || NoUnsignedPathAliases(target) != nil || NoUnsignedPathAliases(backup) != nil {
		return failure("unsigned_test_workspace", nil)
	}
	if _, err := bindWorkspace(w.stage, w.Directory, w.location, false); err != nil {
		return err
	}
	var ids [2][2]uint64
	for i, name := range []string{target, backup} {
		info, err := os.Lstat(name)
		if err != nil || !info.IsDir() {
			return failure("unsigned_test_workspace", err)
		}
		st := info.Sys().(*syscall.Stat_t)
		ids[i] = [2]uint64{uint64(st.Dev), st.Ino}
	}
	if bind {
		w.location.Prepared = ids
		return w.save()
	}
	if w.location.Prepared != ids {
		return failure("unsigned_test_workspace", nil)
	}
	return nil
}
