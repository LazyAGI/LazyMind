package doc

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"lazymind/core/acl"
	"lazymind/core/common/orm"
	"lazymind/core/store"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A hash is a lookup key, never an authorization. A detached upload is not a
// reusable library original. ZIPs historically have no single bound document.
func liveHashSources(db *gorm.DB, caller DatasetCatalogCaller) *gorm.DB {
	return db.Model(&orm.UploadedFile{}).
		Where("create_user_id=? AND dataset_id<>'' AND deleted_at IS NULL", caller.UserID).
		Where("(status=? AND document_id='' AND task_id='') OR (status=? AND (document_id='' OR EXISTS (SELECT 1 FROM documents AS d WHERE d.id=uploaded_files.document_id AND d.dataset_id=uploaded_files.dataset_id AND d.deleted_at IS NULL)))", UploadedFileStateUploaded, UploadedFileStateBound)
}

func findAvailableUploadedFilesByHash(ctx context.Context, caller DatasetCatalogCaller, hashes []string) (map[string]orm.UploadedFile, error) {
	available := make(map[string]orm.UploadedFile, len(hashes))
	if len(hashes) == 0 {
		return available, nil
	}
	db := store.DB().WithContext(ctx)
	var rows []orm.UploadedFile
	if err := liveHashSources(db, caller).Where("content_hash IN ?", hashes).Order("created_at ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	allowed := map[string]bool{}
	for _, row := range rows {
		if _, ok := available[row.ContentHash]; ok || resourceTenant(row.TenantID) != resourceTenant(caller.TenantID) {
			continue
		}
		if _, seen := allowed[row.DatasetID]; !seen {
			_, err := ResolveResourceDataset(ctx, db, caller, row.DatasetID, acl.PermissionDatasetRead)
			allowed[row.DatasetID] = err == nil
		}
		if !allowed[row.DatasetID] {
			continue
		}
		var meta originalMetadata
		if json.Unmarshal(row.Ext, &meta) != nil || (!meta.ExpiresAt.IsZero() && !time.Now().Before(meta.ExpiresAt)) {
			continue
		}
		if row.Status == UploadedFileStateBound && row.DocumentID == "" && !strings.EqualFold(filepath.Ext(meta.OriginalFilename), ".zip") {
			continue
		}
		info, err := os.Lstat(meta.StoredPath)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		available[row.ContentHash] = row
	}
	return available, nil
}

func sameUploadSnapshot(row, previous orm.UploadedFile) bool {
	return row.ID == previous.ID && row.UploadFileID == previous.UploadFileID && row.CreateUserID == previous.CreateUserID &&
		row.DatasetID == previous.DatasetID && row.TenantID == previous.TenantID && row.ContentHash == previous.ContentHash &&
		row.Status == previous.Status && row.DocumentID == previous.DocumentID && row.TaskID == previous.TaskID &&
		row.UpdatedAt.Equal(previous.UpdatedAt) && bytes.Equal(row.Ext, previous.Ext)
}

func validateHashSource(tx *gorm.DB, caller DatasetCatalogCaller, source orm.UploadedFile) error {
	var row orm.UploadedFile
	if err := liveHashSources(tx, caller).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=?", source.ID).Take(&row).Error; err != nil {
		return err
	}
	var meta originalMetadata
	if !sameUploadSnapshot(row, source) || json.Unmarshal(row.Ext, &meta) != nil || (!meta.ExpiresAt.IsZero() && !time.Now().Before(meta.ExpiresAt)) {
		return originalError("SOURCE_CHANGED", "reusable original changed")
	}
	return nil
}
