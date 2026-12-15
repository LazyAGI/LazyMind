package doc

import (
	"context"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"time"

	"gorm.io/gorm"
	"lazymind/core/acl"
	"lazymind/core/common/orm"
	"lazymind/core/store"
)

func validateKnowledgeUploadBatch(files []*multipart.FileHeader) error {
	var total int64
	for _, file := range files {
		if file.Size <= 0 {
			return fmt.Errorf("invalid request: %s：空文件（0 字节），请添加内容后再上传", file.Filename)
		}
		if file.Size > OriginalFileMaxBytes {
			return fmt.Errorf("invalid request: %s：文件超过上传大小限制", file.Filename)
		}
		total += file.Size
		if total > OriginalBatchMaxBytes {
			return fmt.Errorf("upload batch exceeds 1 GiB")
		}
	}
	return nil
}

// Page upload has a separate start-task action. Commit its original and task
// through the same binding service as MCP, leaving submission to that action.
func bindPageOriginal(ctx context.Context, caller DatasetCatalogCaller, req ImportOriginalRequest) (OriginalImportResult, error) {
	return bindPageFromUpload(ctx, caller, nil, req)
}

func bindPageFromUpload(ctx context.Context, caller DatasetCatalogCaller, reuse *orm.UploadedFile, req ImportOriginalRequest) (OriginalImportResult, error) {
	service, err := NewOriginalService(OriginalServiceDeps{DB: store.DB()})
	if err != nil {
		return OriginalImportResult{}, err
	}
	row, meta, err := service.resolve(ctx, service.db, caller, req.FileRef)
	if err != nil {
		return OriginalImportResult{}, err
	}
	consume := true
	if reuse != nil && req.FileRef == reuse.UploadFileID {
		if !sameUploadSnapshot(row, *reuse) {
			return OriginalImportResult{}, originalError("SOURCE_CHANGED", "reusable original changed")
		}
		// A retry after an interrupted bind may consume its own pending upload.
		// Other hits must preserve the source record and independent original.
		consume = canAdoptPageOriginal(orm.Dataset{ID: req.DatasetID, TenantID: row.TenantID}, row, meta.uploadedFileExt) && req.DisplayName == meta.OriginalFilename && req.RelativePath == meta.RelativePath && (meta.DocumentPID == "" || req.ParentID == meta.DocumentPID)
		meta.OriginalFilename, meta.RelativePath, meta.DocumentPID, meta.DocumentTags = req.DisplayName, req.RelativePath, req.ParentID, req.Tags
	}
	prepared, err := service.prepare(ctx, caller, req, row, meta.uploadedFileExt, nil, consume)
	if err != nil {
		return OriginalImportResult{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = service.CleanupPreparedBinding(prepared)
		}
	}()
	auth := prepared.AuthorizationRequests()
	if reuse != nil {
		auth = append(auth, ResourceAuthorizationRequest{reuse.DatasetID, acl.PermissionDatasetRead})
	}
	var result OriginalImportResult
	bodyCompleted := false
	err = withDocumentAccess(ctx, store.DB(), caller, auth, func(tx *gorm.DB, _ map[string]orm.Dataset) error {
		bodyCompleted = false
		if reuse != nil {
			if err := validateHashSource(tx, caller, *reuse); err != nil {
				return err
			}
		}
		var bindErr error
		result, bindErr = service.BindOriginalTx(tx.Statement.Context, tx, caller, prepared)
		if bindErr != nil {
			return bindErr
		}
		if consume && prepared.adopted == nil {
			// Temporary and legacy references still have their own lifetime.
			updated := tx.Model(&orm.UploadedFile{}).Where("upload_file_id = ? AND status = ? AND deleted_at IS NULL", req.FileRef, UploadedFileStateUploaded).
				Updates(map[string]any{"status": UploadedFileStateBound, "task_id": result.Task.ID, "document_id": result.Document.ID, "updated_at": time.Now().UTC()})
			if updated.Error != nil {
				return updated.Error
			}
			if updated.RowsAffected != 1 {
				return resourceErr("CONFLICT", "upload was already bound")
			}
		}
		if err := recordPaperUpload(ctx, tx, result.Task, prepared.source, prepared.metadata.OriginalFilename); err != nil {
			return err
		}
		bodyCompleted = true
		return nil
	})
	committed = err == nil || bodyCompleted
	if err != nil && bodyCompleted {
		return result, resourceErr("UNCONFIRMED", "original binding outcome requires verification before retry")
	}
	return result, err
}

// Only the page workflow consumes a one-shot upload. Temporary originals,
// historical layouts and MCP references are still copied independently.
func canAdoptPageOriginal(ds orm.Dataset, row orm.UploadedFile, meta uploadedFileExt) bool {
	return row.DatasetID != "" && row.DatasetID == ds.ID && row.TenantID == ds.TenantID &&
		row.Status == UploadedFileStateUploaded && row.TaskID == "" && row.DocumentID == "" &&
		row.ContentHash != "" && row.UploadFileID != "" && batchUploadID.FindString(row.UploadFileID) == row.UploadFileID &&
		filepath.Dir(meta.StoredPath) == buildDatasetDocFileDir(ds.TenantID, ds.ID, "", row.UploadFileID) &&
		filepath.Base(meta.StoredPath) == meta.StoredName && meta.StoredName != "" && meta.StoredName != "." && meta.StoredName != ".."
}

func preparePageOriginal(ctx context.Context, req ImportOriginalRequest, row orm.UploadedFile, meta uploadedFileExt, input *os.File) (*PreparedOriginalBinding, error) {
	info, err := input.Stat()
	if err != nil {
		return nil, err
	}
	size, hash, mime, err := inspectOriginal(ctx, input, meta.OriginalFilename, meta.ContentType, input, io.Discard, row.ContentHash)
	if err != nil {
		return nil, err
	}
	if size != meta.FileSize || size != info.Size() {
		return nil, originalError("SOURCE_CHANGED", "original size changed")
	}
	if err := input.Sync(); err != nil {
		return nil, err
	}
	meta.ContentType = mime
	return &PreparedOriginalBinding{request: req, source: row, metadata: meta, uploadID: row.UploadFileID, hash: hash, adopted: info}, nil
}

func (p *PreparedOriginalBinding) claimPageUpload(tx *gorm.DB, bound orm.UploadedFile) error {
	// Recheck the path and file identity under the dataset lock. The upload
	// must not have been replaced, redirected, released or concurrently bound.
	root, err := filepath.EvalSymlinks(uploadRoot())
	if err != nil {
		return err
	}
	path := p.metadata.StoredPath
	rel, err := filepath.Rel(uploadRoot(), path)
	if err != nil || !filepath.IsLocal(rel) {
		return originalError("SOURCE_CHANGED", "original path changed")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != filepath.Join(root, rel) {
		return originalError("SOURCE_CHANGED", "original path changed")
	}
	now, err := os.Lstat(path)
	if err != nil || !os.SameFile(now, p.adopted) || now.Size() != p.adopted.Size() || !now.ModTime().Equal(p.adopted.ModTime()) {
		return originalError("SOURCE_CHANGED", "original changed during preparation")
	}
	result := tx.Model(&orm.UploadedFile{}).
		Where("id=? AND upload_file_id=? AND dataset_id=? AND tenant_id=? AND create_user_id=?", p.source.ID, bound.UploadFileID, bound.DatasetID, bound.TenantID, bound.CreateUserID).
		Where("status=? AND document_id='' AND task_id='' AND content_hash=? AND deleted_at IS NULL", UploadedFileStateUploaded, p.source.ContentHash).
		Updates(map[string]any{"status": bound.Status, "task_id": bound.TaskID, "document_id": bound.DocumentID, "updated_at": bound.UpdatedAt, "ext": bound.Ext})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return resourceErr("CONFLICT", "upload was already bound")
	}
	return nil
}
