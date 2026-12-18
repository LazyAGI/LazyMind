package desktopupdate

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func stagePlatformDelivery(ctx context.Context, c Config, d Decision, cache, runtimeRoot string, receipt DownloadReceipt) (string, error) {
	return stageMacCDC(ctx, c, d, cache, runtimeRoot, receipt, verifyMacTarget)
}

func stageMacCDC(ctx context.Context, c Config, d Decision, cache, runtimeRoot string, r DownloadReceipt, verify func(context.Context, string, Config) error) (string, error) {
	if r.CDC == nil || r.CDC.recipe == nil || r.cdcTarget == nil {
		return "", failure("delta_index_invalid", nil)
	}
	recipe := r.CDC.recipe
	files := make(map[string]CDCFile, len(r.cdcTarget.Files))
	for _, file := range r.cdcTarget.Files {
		files[file.Path] = file
	}
	if len(recipe.Files) != len(files) {
		return "", failure("delta_archive_invalid", nil)
	}
	return stageMacPackage(ctx, c, d, cache, runtimeRoot, recipe.PreparedMacPackage, verify, func(dst io.Writer) (int64, error) {
		store, err := os.OpenRoot(filepath.Join(cache, r.CDC.Manifest.SHA256+".cdc"))
		if err != nil {
			return 0, err
		}
		defer store.Close()
		return writeMacLayout(ctx, *recipe, dst, func(name string, size int64) (io.ReadCloser, error) {
			file, ok := files[name]
			if !ok || file.Size != size {
				return nil, failure("delta_archive_invalid", nil)
			}
			delete(files, name)
			return OpenCDCFile(store, file.SHA256)
		})
	})
}

func stageMacPackage(ctx context.Context, c Config, d Decision, cache, runtimeRoot string, pkg PreparedMacPackage, verify func(context.Context, string, Config) error, assemble func(io.Writer) (int64, error)) (path string, err error) {
	// Filesystem capacity can change after preflight (including user quotas).
	defer func() {
		if errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT) {
			err = failure("native_space_insufficient", err)
		}
	}()
	app := filepath.Dir(filepath.Dir(filepath.Dir(runtimeRoot)))
	if filepath.Base(app) != "LazyMind.app" || runtimeRoot != filepath.Join(app, "Contents", "Resources", "runtime") {
		return "", failure("delta_base_unavailable", nil)
	}
	expected := Artifact{Size: pkg.Size, SHA256: pkg.SHA256}
	output := filepath.Join(cache, expected.SHA256+".mac.zip")
	found, err := verifyCachedArtifact(ctx, output, expected)
	if err != nil {
		return "", err
	}
	// Match the native prepare/install budget on both volumes. Creating a
	// new stored ZIP consumes additional space in the download cache first.
	needed := 2*uint64(d.Next.Package.UnpackedBytes) + 2*uint64(expected.Size) + (256 << 20)
	for _, dir := range []string{app, cache} {
		budget := needed
		if dir == cache && !found {
			budget += uint64(expected.Size)
		}
		free, err := downloadSpaceAvailable(dir)
		if err != nil {
			return "", failure("native_space_unknown", err)
		}
		if free < budget {
			return "", failure("native_space_insufficient", nil)
		}
	}
	archive := output
	if !found {
		tmp, err := os.CreateTemp(cache, ".download-*.part")
		if err != nil {
			return "", err
		}
		defer os.Remove(tmp.Name())
		hash := sha256.New()
		n, writeErr := assemble(io.MultiWriter(tmp, hash))
		if err := errors.Join(writeErr, tmp.Sync(), tmp.Close()); err != nil {
			return "", err
		}
		if n != expected.Size || hex.EncodeToString(hash.Sum(nil)) != expected.SHA256 {
			return "", failure("delta_base_unavailable", nil)
		}
		archive = tmp.Name()
	}
	// The ad hoc helper will extract and verify this exact ZIP in its locked
	// transaction on the application volume before the source can stop.
	if !UnsignedTestBuild || c.Mode != "unsigned-test" || c.SigningIdentity != "adhoc" {
		if err := verifyMacArchive(ctx, c, d, cache, archive, verify); err != nil {
			return "", err
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !found {
		if err := replaceFile(archive, output); err != nil {
			return "", err
		}
	}
	return output, nil
}

func verifyMacArchive(ctx context.Context, c Config, d Decision, cache, archive string, verify func(context.Context, string, Config) error) error {
	work, err := os.MkdirTemp(cache, ".verify-app-")
	if err != nil {
		return err
	}
	defer removeMacVerificationDir(work)
	if err := ExtractMacInstallZIP(ctx, archive, work, d.Next.Package.UnpackedBytes+MacArchiveMetadataAllowance); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		// ditto reports filesystem errors via its exit status. Compare remaining
		// space before the partial verification tree is released.
		if free, statErr := downloadSpaceAvailable(cache); statErr == nil && free < uint64(d.Next.Package.UnpackedBytes) {
			return failure("native_space_insufficient", err)
		}
		return failure("native_package_changed", err)
	}
	candidate := filepath.Join(work, "LazyMind.app")
	build := c
	build.ReleaseID, build.Version = d.Next.ID, d.Next.Version
	return verify(ctx, candidate, build)
}

func verifyMacTarget(ctx context.Context, app string, c Config) error {
	if c.Mode == "unsigned-test" {
		return VerifyUnsignedMacBundle(ctx, app, c)
	}
	// The leaf OID is the Developer ID Application certificate extension.
	const requirement = `anchor apple generic and identifier "ai.lazymind.desktop" and certificate leaf[field.1.2.840.113635.100.6.1.13] exists`
	if c.Mode != "official" || UnsignedTestBuild {
		return failure("native_signature_invalid", nil)
	}
	if err := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", app).Run(); err != nil {
		return failure("native_signature_invalid", err)
	}
	// Nested helpers have their own identifiers. Apply the release requirement
	// to the outer app after checking all nested seals.
	pinned := requirement + " and certificate leaf[subject.OU] = " + strconv.Quote(c.SigningIdentity)
	if err := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "-R="+pinned, app).Run(); err != nil {
		return failure("native_signature_invalid", err)
	}
	return verifyMacBundleMetadata(ctx, app, c)
}

// The release builder hashed this exact installation ZIP before signing the
// feed. Only regular file bodies are spliced in; all ZIP structure, link
// records, permissions and AppleDouble metadata come from the signed recipe.
func writeMacLayout(ctx context.Context, recipe macInstallRecipe, dst io.Writer, open func(string, int64) (io.ReadCloser, error)) (int64, error) {
	inflate, err := zlib.NewReader(bytes.NewReader(recipe.Layout))
	if err != nil {
		return 0, err
	}
	defer inflate.Close()
	layout, err := io.ReadAll(io.LimitReader(contextReader{ctx, inflate}, (64<<20)+1))
	if err != nil || len(layout) > 64<<20 {
		return 0, failure("delta_archive_invalid", err)
	}
	total := int64(len(layout))
	var previous int64
	for _, f := range recipe.Files {
		if !fs.ValidPath(f.Path) || f.Path == "." || strings.ContainsAny(f.Path, "\\:\x00") ||
			f.At < previous || f.At > int64(len(layout)) || f.Size < 0 || f.Size > recipe.Size-total {
			return 0, failure("delta_archive_invalid", nil)
		}
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if _, err := dst.Write(layout[previous:f.At]); err != nil {
			return 0, err
		}
		previous = f.At
		input, err := open(f.Path, f.Size)
		if err != nil {
			return 0, err
		}
		n, copyErr := io.CopyN(dst, contextReader{ctx, input}, f.Size)
		closeErr := input.Close()
		if errors.Is(copyErr, io.EOF) || errors.Is(copyErr, io.ErrUnexpectedEOF) {
			return 0, failure("delta_base_unavailable", copyErr)
		}
		if err := errors.Join(copyErr, closeErr); err != nil {
			return 0, err
		}
		total += n
	}
	if _, err := dst.Write(layout[previous:]); err != nil {
		return 0, err
	}
	return total, ctx.Err()
}
