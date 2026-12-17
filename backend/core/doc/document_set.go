package doc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
)

// ReaderSource is a path-free description of the exact original served by
// :download. Never trust a caller-supplied path, filename or checksum.
type ReaderSource struct {
	DatasetID  string `json:"dataset_id"`
	DocumentID string `json:"document_id"`
	SHA256     string `json:"source_sha256"`
	Name       string `json:"file_name"`
	// Byte cost of this inspection, excluded from history and model input.
	Size int64 `json:"-"`
}

// ReaderDatasetName returns only current library metadata, under the same
// tenant and document ACL as InspectReaderSource.
func ReaderDatasetName(ctx context.Context, db *gorm.DB, caller DatasetCatalogCaller, dataset string) (string, error) {
	ds, err := (&DocumentService{db: db}).requireDatasetRead(ctx, caller.UserID, dataset, caller)
	return ds.DisplayName, err
}

// InspectReaderSource does not create tasks or require a parser or vector index.
func InspectReaderSource(ctx context.Context, db *gorm.DB, caller DatasetCatalogCaller, dataset, id string) (ReaderSource, error) {
	var source ReaderSource
	missing := &DocumentServiceError{Code: DocumentServiceNotFound, Message: "原件缺失或已变化，请重新选择"}
	unsupported := &DocumentServiceError{Code: DocumentServiceUnsupported, Message: "请选择可读的 PDF（最多 100 MiB）、Markdown 或 TXT（最多 8 MiB）原件"}
	_, err := (&DocumentService{db: db}).requireDatasetRead(ctx, caller.UserID, dataset, caller)
	if err != nil {
		return source, err
	}
	var row orm.Document
	if err := db.WithContext(ctx).Where("dataset_id=? AND id=? AND deleted_at IS NULL", dataset, id).Take(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return source, missing
		}
		return source, err
	}
	var ext documentExt
	if json.Unmarshal(row.Ext, &ext) != nil || strings.EqualFold(row.DocumentType, "FOLDER") || ext.PrebuiltPath != "" || ext.PrebuiltSourcePath != "" || ext.PrebuiltSourceURL != "" || ext.PrebuiltVersioned || ext.ConvertRequired || ext.StoredPath == "" || previewPathForContent(ext) != ext.StoredPath {
		return source, unsupported
	}
	suffix := strings.ToLower(filepath.Ext(firstNonEmpty(ext.OriginalFilename, ext.StoredName, ext.StoredPath)))
	var limit int64
	switch suffix {
	case ".pdf":
		limit = 100 << 20
	case ".md", ".markdown", ".txt":
		limit = 8 << 20
	default:
		return source, unsupported
	}
	name := filepath.Base(strings.ReplaceAll(firstNonEmpty(row.DisplayName, ext.OriginalFilename, ext.StoredName), "\\", "/"))
	if _, err := originalFilename(name); err != nil {
		return source, unsupported
	}
	if !strings.EqualFold(filepath.Ext(name), suffix) {
		name += suffix
	}
	file, err := openSelectedSourceFile(ResolveCanonicalUploadPath(ext.StoredPath))
	if err != nil {
		return source, missing
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || info.Size() <= 0 || ext.FileSize != 0 && ext.FileSize != info.Size() {
		return source, missing
	}
	if info.Size() > limit {
		return source, unsupported
	}
	source.Size = info.Size()
	digest := sha256.New()
	input := io.TeeReader(io.LimitReader(originalContextReader{ctx: ctx, r: file}, limit+1), digest)
	if suffix == ".pdf" {
		var header [5]byte
		if _, err = io.ReadFull(input, header[:]); err != nil || string(header[:]) != "%PDF-" {
			return source, unsupported
		}
		if n, err := io.Copy(io.Discard, input); err != nil || n+5 != info.Size() {
			return source, missing
		}
	} else {
		valid, err := validateReaderText(input, info.Size())
		if err != nil {
			return source, missing
		}
		if !valid {
			return source, unsupported
		}
	}
	after, err := file.Stat()
	if err != nil || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return source, missing
	}
	return ReaderSource{Size: info.Size(), DatasetID: dataset, DocumentID: id, SHA256: hex.EncodeToString(digest.Sum(nil)), Name: name}, nil
}

// Preserve a UTF-8 sequence across chunk boundaries.
func validateReaderText(input io.Reader, remaining int64) (bool, error) {
	buf := make([]byte, 64<<10)
	carry := 0
	content, first := false, true
	for remaining > 0 {
		n, err := io.ReadFull(input, buf[carry:min(int64(len(buf)), int64(carry)+remaining)])
		if err != nil {
			return false, err
		}
		remaining -= int64(n)
		data := buf[:carry+n]
		end := len(data)
		if remaining > 0 {
			last := end - 1
			for last > 0 && !utf8.RuneStart(data[last]) {
				last--
			}
			if !utf8.FullRune(data[last:]) {
				end = last
			}
		}
		chunk := data[:end]
		if !utf8.Valid(chunk) || bytes.IndexByte(chunk, 0) >= 0 {
			return false, nil
		}
		if first {
			chunk = bytes.TrimPrefix(chunk, []byte("\xef\xbb\xbf"))
			first = false
		}
		content = content || len(bytes.TrimSpace(chunk)) > 0
		carry = copy(buf, data[end:])
	}
	return content, nil
}
func openSelectedSourceFile(path string) (*os.File, error) {
	root, err := filepath.EvalSymlinks(uploadRoot())
	rel, relErr := filepath.Rel(uploadRoot(), path)
	real, realErr := filepath.EvalSymlinks(path)
	if err != nil || relErr != nil || realErr != nil || !filepath.IsLocal(rel) || real != filepath.Join(root, rel) {
		return nil, os.ErrNotExist
	}
	if info, err := os.Lstat(real); err != nil || !info.Mode().IsRegular() {
		return nil, os.ErrNotExist
	}
	f, err := openControlledOriginal(path)
	if err != nil {
		return nil, os.ErrNotExist
	}
	return f, nil
}
