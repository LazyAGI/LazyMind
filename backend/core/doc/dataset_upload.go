package doc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"lazymind/core/acl"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/store"
)

// A committed session references immutable part versions. Replacing a part
// never overwrites bytes being read by a concurrent completion. Old sessions
// without a version map still refer to their original numbered part files.
type datasetUploadMeta struct {
	uploadMeta
	Versions map[int]string `json:"part_versions,omitempty"`
	FileID   string         `json:"completed_upload_file_id,omitempty"`
}

type datasetUpload struct {
	caller  DatasetCatalogCaller
	dataset orm.Dataset
	row     orm.UploadSession
	meta    datasetUploadMeta
}

func (u *datasetUpload) load(db *gorm.DB, id string, locked bool) error {
	if locked {
		db = db.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	missing := resourceErr("NOT_FOUND", "upload session not found")
	if id == "" || batchUploadID.FindString(id) != id {
		return missing
	}
	if err := db.Where("upload_id=? AND dataset_id=? AND tenant_id=? AND create_user_id=? AND deleted_at IS NULL", id, u.dataset.ID, u.dataset.TenantID, u.caller.UserID).Take(&u.row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return missing
		}
		return err
	}
	m := &u.meta
	if err := json.Unmarshal(u.row.Ext, m); err != nil || m.UploadID != id || m.UploadScope != uploadScopeDataset || m.DatasetID != u.dataset.ID || m.TenantID != u.dataset.TenantID || m.CreateUserID != u.caller.UserID || m.UploadState != u.row.UploadState || m.StoredName != storedFileName(m.OriginalFilename, id) || filepath.Base(m.StoredName) != m.StoredName || m.StoredName == "." || m.StoredName == ".." {
		return missing
	}
	if m.FileSize <= 0 || m.FileSize > OriginalFileMaxBytes || m.PartSize <= 0 || int64(m.TotalParts) != 1+(m.FileSize-1)/m.PartSize {
		return resourceErr("CONFLICT", "invalid upload session metadata")
	}
	return nil
}

func beginDatasetUpload(w http.ResponseWriter, r *http.Request) *datasetUpload {
	id := datasetIDFromPath(r)
	ds, _, ok := requireDatasetPermission(r, id, acl.PermissionDatasetUpload)
	caller, err := resolveDatasetCatalogCallerFromRequest(r)
	if !ok || err != nil {
		replyDatasetForbidden(w)
		return nil
	}
	u := &datasetUpload{caller: caller, dataset: *ds}
	if err := u.load(store.DB().WithContext(r.Context()), uploadIDFromPath(r), false); err != nil {
		replyDatasetUploadError(w, err)
		return nil
	}
	return u
}

func (u *datasetUpload) update(ctx context.Context, apply func(*gorm.DB, *datasetUpload) error) error {
	return withDocumentAccess(ctx, store.DB(), u.caller, []ResourceAuthorizationRequest{{u.dataset.ID, acl.PermissionDatasetUpload}}, func(tx *gorm.DB, ds map[string]orm.Dataset) error {
		current := &datasetUpload{caller: u.caller, dataset: ds[u.dataset.ID]}
		if err := current.load(tx, u.row.UploadID, true); err != nil {
			return err
		}
		if current.row.ID != u.row.ID || current.meta.FileSize != u.meta.FileSize || current.meta.PartSize != u.meta.PartSize || current.meta.StoredName != u.meta.StoredName {
			return resourceErr("CONFLICT", "upload session changed")
		}
		return apply(tx, current)
	})
}

func (u *datasetUpload) save(tx *gorm.DB) error {
	return tx.Model(&u.row).Updates(map[string]any{"ext": mustJSON(u.meta), "upload_state": u.meta.UploadState, "updated_at": time.Now().UTC()}).Error
}

func (u *datasetUpload) dir() string {
	return buildDatasetUploadDir(u.dataset.TenantID, u.dataset.ID, u.row.UploadID)
}

// Walk components relative to open handles; a symlink to another directory
// inside the upload root is not a valid replacement for this session either.
func openUploadDirectory(dir string, create bool) (*os.Root, error) {
	base := uploadRoot()
	rel, err := filepath.Rel(base, dir)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return nil, errors.New("invalid upload directory")
	}
	if create {
		if err := os.MkdirAll(base, 0700); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	for _, name := range strings.Split(rel, string(filepath.Separator)) {
		if create {
			if err := root.Mkdir(name, 0700); err != nil && !os.IsExist(err) {
				root.Close()
				return nil, err
			}
		}
		info, err := root.Lstat(name)
		if err != nil || !info.IsDir() {
			root.Close()
			return nil, errors.New("upload directory unavailable")
		}
		next, err := root.OpenRoot(name)
		root.Close()
		if err != nil {
			return nil, err
		}
		root = next
	}
	return root, nil
}

func (m datasetUploadMeta) partSize(n int) int64 {
	if n <= 0 || n > m.TotalParts {
		return 0
	}
	return min(m.PartSize, m.FileSize-int64(n-1)*m.PartSize)
}

func (m datasetUploadMeta) partName(n int) (string, error) {
	if token, ok := m.Versions[n]; ok {
		if token == "" || batchUploadID.FindString(token) != token {
			return "", errors.New("invalid part version")
		}
		return token + ".part", nil
	}
	return fmt.Sprintf("%06d.part", n), nil
}

func UploadPart(w http.ResponseWriter, r *http.Request) {
	u := beginDatasetUpload(w, r)
	if u == nil {
		return
	}
	n, err := strconv.Atoi(mux.Vars(r)["part_number"])
	expected := u.meta.partSize(n)
	if err != nil || expected <= 0 {
		common.ReplyErr(w, "invalid part number", 400)
		return
	}
	if u.row.UploadState != string(TaskStateUploading) {
		common.ReplyErr(w, "upload session closed", 409)
		return
	}
	root, err := openUploadDirectory(filepath.Join(u.dir(), "parts"), false)
	if err != nil {
		common.ReplyErr(w, "upload directory unavailable", 409)
		return
	}
	defer root.Close()
	version := newUploadID()
	path := version + ".part"
	out, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		common.ReplyErr(w, "cannot create upload part", 500)
		return
	}
	keep := false
	defer func() {
		if !keep {
			_ = root.Remove(path)
		}
	}()
	size, err := io.Copy(out, io.LimitReader(r.Body, expected+1))
	if err == nil && size == expected {
		err = out.Sync()
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil || size != expected {
		common.ReplyErr(w, "incomplete or oversized part", 400)
		return
	}
	var old string
	var count int
	err = u.update(r.Context(), func(tx *gorm.DB, current *datasetUpload) error {
		keep = false
		m := &current.meta
		if m.UploadState != string(TaskStateUploading) {
			return resourceErr("CONFLICT", "upload session closed")
		}
		previous, err := m.partName(n)
		if err != nil {
			return err
		}
		old = previous
		if m.Versions == nil {
			m.Versions = map[int]string{}
		}
		m.Versions[n] = version
		m.UploadedParts = appendUniquePart(m.UploadedParts, n)
		slices.Sort(m.UploadedParts)
		count = len(m.UploadedParts)
		if err := current.save(tx); err != nil {
			return err
		}
		keep = true // An uncertain commit must not remove a possibly committed part.
		return nil
	})
	if err != nil {
		replyDatasetUploadError(w, err)
		return
	}
	_ = root.Remove(old)
	common.ReplyJSON(w, map[string]any{"upload_id": u.row.UploadID, "part_number": n, "part_size": size, "uploaded_parts": count, "total_parts": u.meta.TotalParts, "upload_state": u.meta.UploadState})
}

func (u *datasetUpload) merge(ctx context.Context, dir string) (orm.UploadedFile, error) {
	var row orm.UploadedFile
	m := u.meta
	parts, err := openUploadDirectory(filepath.Join(u.dir(), "parts"), false)
	if err != nil {
		return row, err
	}
	defer parts.Close()
	target, err := openUploadDirectory(dir, true)
	if err != nil {
		return row, err
	}
	defer target.Close()
	file, err := target.OpenFile(m.StoredName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return row, err
	}
	completed := false
	defer func() {
		if !completed {
			file.Close()
			_ = target.Remove(m.StoredName)
		}
	}()
	for i, n := range m.UploadedParts {
		if n != i+1 {
			return row, resourceErr("INVALID_ARGUMENT", "invalid part order")
		}
		name, err := m.partName(n)
		if err != nil {
			return row, err
		}
		expected := m.partSize(n)
		info, err := parts.Lstat(name)
		if err != nil || !info.Mode().IsRegular() || info.Size() != expected {
			return row, resourceErr("CONFLICT", "upload part missing or changed")
		}
		input, err := parts.Open(name)
		if err != nil {
			return row, err
		}
		written, err := io.Copy(file, io.LimitReader(originalContextReader{ctx, input}, expected+1))
		input.Close()
		if err != nil || written != expected {
			return row, resourceErr("CONFLICT", "upload part changed")
		}
	}
	if err := file.Close(); err != nil {
		return row, err
	}
	path := filepath.Join(dir, m.StoredName)
	size, err := normalizeUploadedTextFileInPlace(path, m.OriginalFilename, m.FileSize)
	if err != nil || size > OriginalFileMaxBytes {
		return row, resourceErr("INVALID_ARGUMENT", "invalid normalized upload")
	}
	normalized, err := target.OpenFile(m.StoredName, os.O_RDWR, 0)
	if err != nil {
		return row, err
	}
	defer normalized.Close()
	if err := normalized.Sync(); err != nil {
		return row, err
	}
	n, hash, err := copyWithSHA256(io.Discard, originalContextReader{ctx, normalized})
	if err != nil || n != size {
		return row, errors.New("cannot verify uploaded file")
	}
	meta := uploadedFileExt{StoredPath: path, StoredName: m.StoredName, OriginalFilename: m.OriginalFilename, FileSize: size, ContentType: m.ContentType, RelativePath: m.RelativePath, DocumentPID: m.DocumentPID}
	now := time.Now().UTC()
	completed = true
	return orm.UploadedFile{UploadFileID: filepath.Base(dir), ContentHash: hash, DatasetID: m.DatasetID, TenantID: m.TenantID, Status: UploadedFileStateUploaded, Ext: mustJSON(meta), BaseModel: orm.BaseModel{CreateUserID: u.row.CreateUserID, CreateUserName: u.row.CreateUserName, CreatedAt: now, UpdatedAt: now}}, nil
}

func (u *datasetUpload) discardParts() {
	root, err := openUploadDirectory(u.dir(), false)
	if err != nil {
		return
	}
	defer root.Close()
	_ = root.RemoveAll("parts")
	_ = root.Remove("meta.json")
}

func (u *datasetUpload) reply(w http.ResponseWriter, row orm.UploadedFile) {
	var meta uploadedFileExt
	if err := json.Unmarshal(row.Ext, &meta); err != nil {
		common.ReplyErr(w, "invalid upload metadata", 409)
		return
	}
	id := row.UploadFileID
	common.ReplyJSON(w, CompleteUploadResponse{UploadID: u.row.UploadID, UploadFileID: id, DatasetID: row.DatasetID, ContentHash: row.ContentHash, StoredPath: meta.StoredPath, FileSize: meta.FileSize, ContentURL: uploadedFileContentPath(row.DatasetID, id), DownloadURL: uploadedFileDownloadPath(row.DatasetID, id), FileURL: staticFileURLFromFullPath(meta.StoredPath), UploadScope: uploadScopeDataset})
}

func CompleteUpload(w http.ResponseWriter, r *http.Request) {
	u := beginDatasetUpload(w, r)
	if u == nil {
		return
	}
	var candidate, final orm.UploadedFile
	var mergeErr error
	keep := false
	switch u.row.UploadState {
	case string(TaskStateUploaded):
	case string(TaskStateUploading):
		if len(u.meta.UploadedParts) != u.meta.TotalParts {
			common.ReplyErr(w, "uploaded parts are incomplete", 400)
			return
		}
		dir := buildDatasetDocFileDir(u.dataset.TenantID, u.dataset.ID, "", newUploadID())
		// A concurrent finish may already have removed the parts. Re-read
		// the locked session before deciding whether the merge failed.
		candidate, mergeErr = u.merge(r.Context(), dir)
		defer func() {
			if !keep && candidate.UploadFileID != "" {
				removeDatasetCandidate(dir, u.meta.StoredName)
			}
		}()
	default:
		common.ReplyErr(w, "upload session closed", 409)
		return
	}
	err := u.update(r.Context(), func(tx *gorm.DB, current *datasetUpload) error {
		keep = false
		if current.row.UploadState == string(TaskStateUploaded) {
			final = orm.UploadedFile{}
			if current.meta.FileID == "" || tx.Where("upload_file_id=? AND create_user_id=? AND dataset_id=? AND tenant_id=? AND deleted_at IS NULL", current.meta.FileID, current.row.CreateUserID, current.row.DatasetID, current.row.TenantID).Take(&final).Error != nil {
				return resourceErr("CONFLICT", "completed upload no longer available")
			}
			return nil
		}
		if current.row.UploadState != string(TaskStateUploading) || !bytes.Equal(current.row.Ext, u.row.Ext) {
			return resourceErr("CONFLICT", "upload parts changed or are unavailable")
		}
		if mergeErr != nil {
			var typed *ResourceError
			if errors.As(mergeErr, &typed) {
				return typed
			}
			return resourceErr("CONFLICT", "upload parts changed or are unavailable")
		}
		final = candidate
		if err := tx.Create(&final).Error; err != nil {
			return err
		}
		current.meta.FileID = final.UploadFileID
		current.meta.UploadState = string(TaskStateUploaded)
		if err := current.save(tx); err != nil {
			return err
		}
		keep = true
		return nil
	})
	if err != nil {
		replyDatasetUploadError(w, err)
		return
	}
	u.discardParts()
	u.reply(w, final)
}

func removeDatasetCandidate(dir, name string) {
	root, err := openUploadDirectory(dir, false)
	if err != nil {
		return
	}
	defer root.Close()
	_ = root.Remove(name)
}

func AbortUpload(w http.ResponseWriter, r *http.Request) {
	u := beginDatasetUpload(w, r)
	if u == nil {
		return
	}
	err := u.update(r.Context(), func(tx *gorm.DB, current *datasetUpload) error {
		if current.row.UploadState == string(TaskStateCancelled) {
			return nil
		}
		if current.row.UploadState != string(TaskStateUploading) {
			return resourceErr("CONFLICT", "upload already completed")
		}
		current.meta.UploadState = string(TaskStateCancelled)
		return current.save(tx)
	})
	if err != nil {
		replyDatasetUploadError(w, err)
		return
	}
	u.discardParts()
	common.ReplyJSON(w, map[string]string{"upload_id": u.row.UploadID, "upload_state": string(TaskStateCancelled)})
}

func replyDatasetUploadError(w http.ResponseWriter, err error) {
	var typed *ResourceError
	if errors.As(err, &typed) {
		replyResourceError(w, typed)
		return
	}
	common.ReplyErr(w, "upload transaction failed", http.StatusInternalServerError)
}
