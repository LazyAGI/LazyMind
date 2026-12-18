package desktopupdate

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"

	"golang.org/x/sys/unix"
)

type handoffFile struct {
	path              string
	device            int32
	inode             uint64
	changed, modified unix.Timespec
	size              int64
	mode, links       uint16
}

func handoffIdentity(path string) (handoffFile, error) {
	var st unix.Stat_t
	if err := unix.Lstat(path, &st); err != nil {
		return handoffFile{}, err
	}
	return handoffFile{path, st.Dev, st.Ino, st.Ctim, st.Mtim, st.Size, st.Mode, st.Nlink}, nil
}

// RememberMacFiles captures file identities for one in-process verification.
// Include directories (added/removed entries) and links without following
// them. These stamps supplement, never replace, the ZIP and signature checks.
func RememberMacFiles(ctx context.Context, roots ...string) (func(context.Context) error, error) {
	var files []handoffFile
	for _, root := range roots {
		if err := NoUnsignedPathAliases(root); err != nil {
			return nil, err
		}
		err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			file, err := handoffIdentity(path)
			if err != nil {
				return err
			}
			files = append(files, file)
			return ctx.Err()
		})
		if err != nil {
			return nil, err
		}
	}
	return func(ctx context.Context) error {
		for _, before := range files {
			if err := ctx.Err(); err != nil {
				return err
			}
			if current, err := handoffIdentity(before.path); err != nil || current != before {
				return errors.New("unsigned_test_package_changed")
			}
		}
		return nil
	}, nil
}
