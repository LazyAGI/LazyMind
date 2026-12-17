package desktopupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"

	"github.com/mesotron7x/LazyMind/local/local-runtime-manager/internal/desktopupdate/cdc"
)

// Keep one copy of each necessary block, not an open file per Python dependency.
// Only the completed, file-hash-verified directory crosses the prepare boundary.
type cdcStore struct {
	file    *os.File
	chunks  map[string]CDCSpan
	offsets map[string]int64
	size    int64
}

func (s *cdcStore) put(id string, data []byte) error {
	if _, err := s.file.Write(data); err != nil {
		return failure("cache_write", err)
	}
	s.offsets[id] = s.size
	s.size += int64(len(data))
	return nil
}

func (s *cdcStore) reuse(ctx context.Context, app string, files []CDCFile) error {
	info, err := os.Lstat(app)
	if err != nil || !info.IsDir() || policyCacheDirectoryIsReparsePoint(info) {
		return failure("delta_base_unavailable", err)
	}
	root, err := os.OpenRoot(app)
	if err != nil {
		return failure("delta_base_unavailable", err)
	}
	defer root.Close()
	var splitter cdc.Splitter
	for _, entry := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(s.offsets) == len(s.chunks) {
			break
		}
		f, err := OpenCDCFile(root, entry.Path)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, errCDCShape) {
			continue
		}
		if err != nil {
			return failure("delta_base_unavailable", err)
		}
		err = splitter.Split(contextReader{ctx: ctx, reader: f}, func(data []byte) error {
			id := CDCDigest(data)
			if _, ok := s.offsets[id]; ok || s.chunks[id].Size != int64(len(data)) {
				return nil
			}
			return s.put(id, data)
		})
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *cdcStore) assemble(ctx context.Context, dir string, files []CDCFile) error {
	created := map[string]bool{}
	buf := make([]byte, 128<<10)
	for _, entry := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if created[entry.SHA256] {
			continue
		}
		f, err := os.OpenFile(filepath.Join(dir, entry.SHA256), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return failure("cache_write", err)
		}
		h := sha256.New()
		out := io.MultiWriter(f, h)
		for _, id := range entry.Chunks {
			if err = ctx.Err(); err != nil {
				break
			}
			data := buf[:s.chunks[id].Size]
			if _, err = s.file.ReadAt(data, s.offsets[id]); err != nil {
				break
			}
			if _, err = out.Write(data); err != nil {
				break
			}
		}
		if err = errors.Join(err, f.Close()); err != nil {
			return failure("cache_write", err)
		}
		if hex.EncodeToString(h.Sum(nil)) != entry.SHA256 {
			return failure("artifact_hash", nil)
		}
		created[entry.SHA256] = true
	}
	return ctx.Err()
}

func cdcApplication(root, runtimeResources string, c Config) (string, error) {
	if c.Platform == "windows" && c.Mode == "windows-policy" {
		app, _, err := WindowsUpdateApp(root, runtimeResources)
		return app, err
	}
	app := filepath.Dir(filepath.Dir(filepath.Dir(runtimeResources)))
	if c.Platform != "darwin" || !filepath.IsAbs(app) || filepath.Base(app) != "LazyMind.app" || runtimeResources != filepath.Join(app, "Contents", "Resources", "runtime") {
		return "", failure("native_install_location_mismatch", nil)
	}
	return app, nil
}

func stageCDC(ctx context.Context, c Config, d Decision, root, cache, installation string, receipt DownloadReceipt, index Artifact, client *http.Client, progress func(Progress), prepare desktopDeliveryPreparer) (string, error) {
	m, total, err := readCDCTarget(receipt.cdcManifestPath, index, d.Next)
	if err != nil {
		return "", err
	}
	receipt.cdcTarget = m
	app, err := cdcApplication(root, installation, c)
	if err != nil {
		return "", err
	}
	if err := ValidateWindowsPolicyDownloadCache(root, c); err != nil {
		return "", err
	}
	final := filepath.Join(cache, index.SHA256+".cdc")
	if info, err := os.Lstat(final); err == nil {
		if !info.IsDir() || policyCacheDirectoryIsReparsePoint(info) {
			return "", failure("path_invalid", nil)
		}
		if err := verifyCDCStage(ctx, final, m.Files); err == nil {
			return prepare(ctx, c, d, cache, installation, receipt)
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		// The previous native handoff may have stopped halfway through
		// reclaiming this store. Never reuse a partial set or touch aliases.
		if err := removeCDCStore(ctx, final, m); err != nil {
			return "", failure("cache_write", err)
		}
		if _, err := os.Lstat(final); !errors.Is(err, os.ErrNotExist) {
			return "", failure("cache_stage_unknown", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", failure("cache_read", err)
	}
	free, err := downloadSpaceAvailable(cache)
	if err != nil {
		return "", failure("native_space_unknown", err)
	}
	if free < uint64(total)*2 {
		return "", failure("native_space_insufficient", nil)
	}
	temp, err := os.MkdirTemp(cache, ".cdc-stage-"+index.SHA256+"-")
	if err != nil {
		return "", failure("cache_write", err)
	}
	defer removeCDCStore(context.Background(), temp, m)
	spool, err := os.OpenFile(filepath.Join(temp, ".blocks"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return "", failure("cache_write", err)
	}
	defer spool.Close()
	s := cdcStore{file: spool, chunks: m.Chunks, offsets: make(map[string]int64)}
	if err := s.reuse(ctx, app, m.Files); err != nil {
		return "", err
	}
	if err := s.download(ctx, c, client, index, receipt.TransferStats, progress); err != nil {
		return "", err
	}
	if err := s.assemble(ctx, temp, m.Files); err != nil {
		return "", err
	}
	if err := spool.Close(); err != nil {
		return "", failure("cache_write", err)
	}
	if err := os.Remove(spool.Name()); err != nil {
		return "", failure("cache_write", err)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := os.Rename(temp, final); err != nil {
		return "", failure("cache_write", err)
	}
	result, err := prepare(ctx, c, d, cache, installation, receipt)
	if err != nil || ctx.Err() != nil {
		_ = removeCDCStore(context.Background(), final, m)
		return "", errors.Join(ctx.Err(), err)
	}
	return result, nil
}

var cdcPartialName = regexp.MustCompile(`^\.cdc-stage-([0-9a-f]{64})-[0-9]{1,20}$`)

// Called under the download lock, before any capacity check. A partial stage
// is disposable only when the pinned index accounts for the entire flat tree.
// Never recurse through an unknown directory or unlink an alias.
func cleanInterruptedCDC(ctx context.Context, cache, name string) error {
	match := cdcPartialName.FindStringSubmatch(name)
	if match == nil {
		return nil
	}
	dir := filepath.Join(cache, name)
	before, err := os.Lstat(dir)
	if err != nil || !before.IsDir() || policyCacheDirectoryIsReparsePoint(before) {
		return nil
	}
	pin := filepath.Join(cache, match[1]+".cdc-manifest.json.gz")
	info, err := os.Lstat(pin)
	if err != nil || !info.Mode().IsRegular() || policyCacheDirectoryIsReparsePoint(info) {
		return nil
	}
	m, _, err := ReadCDCManifest(pin, info.Size(), match[1])
	if err != nil {
		return nil
	}
	return removeCDCStore(ctx, dir, m)
}

func removeCDCStore(ctx context.Context, dir string, m *CDCManifest) error {
	before, err := os.Lstat(dir)
	if err != nil || !before.IsDir() || policyCacheDirectoryIsReparsePoint(before) {
		return nil
	}
	owned := map[string]bool{".blocks": true}
	for _, file := range m.Files {
		owned[file.SHA256] = true
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if opened, err := root.Stat("."); err != nil || !os.SameFile(before, opened) {
		return nil
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !owned[entry.Name()] {
			return nil
		}
		f, err := OpenCDCFile(root, entry.Name())
		if err != nil {
			return nil
		}
		f.Close()
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := root.Remove(entry.Name()); err != nil {
			return err
		}
	}
	root.Close()
	if now, err := os.Lstat(dir); err != nil || !os.SameFile(before, now) {
		return nil
	}
	return os.Remove(dir)
}

func verifyCDCStage(ctx context.Context, dir string, files []CDCFile) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return failure("cache_read", err)
	}
	defer root.Close()
	seen := map[string]bool{}
	for _, file := range files {
		if seen[file.SHA256] {
			continue
		}
		f, err := OpenCDCFile(root, file.SHA256)
		if err != nil {
			return failure("cache_read", err)
		}
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(contextReader{ctx: ctx, reader: f}, file.Size+1))
		f.Close()
		if err != nil || n != file.Size || hex.EncodeToString(h.Sum(nil)) != file.SHA256 {
			return failure("artifact_hash", err)
		}
		seen[file.SHA256] = true
	}
	return ctx.Err()
}
