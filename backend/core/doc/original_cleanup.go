package doc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"lazymind/core/common"
	"lazymind/core/common/orm"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ResourceService commits document removal before file cleanup. Never
// retire a binding based solely on a stale list of document IDs.
func deleteUploadedFilesWithDB(ctx context.Context, db *gorm.DB, tenant, dataset string, docs []orm.Document) error {
	ids := documentIDsFromRows(docs)
	if len(ids) == 0 {
		return nil
	}
	var uploads []orm.UploadedFile
	err := common.ImmediateTransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		var err error
		uploads, err = retireDeletedUploads(tx, tenant, dataset, ids, time.Now().UTC())
		return err
	})
	if err != nil {
		return err
	}
	return cleanupResourceOriginals(ctx, db, tenant, dataset, uploads)
}

// Return the verified cleanup plan, for use only after commit. Scope both
// reads and writes to the tombstone's owner, even for legacy upload rows.
func retireDeletedUploads(tx *gorm.DB, tenant, dataset string, ids []string, now time.Time) ([]orm.UploadedFile, error) {
	var uploads []orm.UploadedFile
	for batch := range slices.Chunk(ids, 500) {
		deleted := tx.Model(&orm.Document{}).Select("id").
			Where("dataset_id = ? AND id IN ? AND deleted_at IS NOT NULL", dataset, batch)
		bound := func() *gorm.DB {
			return tx.Model(&orm.UploadedFile{}).
				Where("tenant_id = ? AND dataset_id = ? AND document_id IN (?) AND deleted_at IS NULL", tenant, dataset, deleted)
		}
		var rows []orm.UploadedFile
		if err := bound().Clauses(clause.Locking{Strength: "UPDATE"}).Order("id").Find(&rows).Error; err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			continue
		}
		update := bound().Updates(map[string]any{"deleted_at": now, "updated_at": now})
		if update.Error != nil {
			return nil, update.Error
		}
		if update.RowsAffected != int64(len(rows)) {
			return nil, errors.New("upload binding changed")
		}
		uploads = append(uploads, rows...)
	}
	return uploads, nil
}

var batchUploadID = regexp.MustCompile("upload_[0-9a-f]{32}")

func cleanupBatchOriginals(ctx context.Context, db *gorm.DB, tenant, dataset string, uploads []orm.UploadedFile) error {
	return cleanupOriginals(ctx, db, tenant, dataset, uploads, false)
}

// Existing resource deletions also support historical file IDs. Require the
// matching tombstoned document.file_id in addition to the exact path binding.
func cleanupResourceOriginals(ctx context.Context, db *gorm.DB, tenant, dataset string, uploads []orm.UploadedFile) error {
	return cleanupOriginals(ctx, db, tenant, dataset, uploads, true)
}

var legacyUploadID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
var uploadPathID = regexp.MustCompile(`[A-Za-z0-9_-]+`)

func cleanupOriginals(ctx context.Context, db *gorm.DB, tenant, dataset string, uploads []orm.UploadedFile, allowLegacy bool) error {
	legacy := map[string]string{}
	if allowLegacy {
		var docs []string
		for _, upload := range uploads {
			if id := upload.UploadFileID; batchUploadID.FindString(id) != id {
				docs = append(docs, upload.DocumentID)
			}
		}
		for batch := range slices.Chunk(docs, 500) {
			var rows []orm.Document
			if err := db.WithContext(ctx).Select("id", "file_id").Where("dataset_id = ? AND id IN ? AND deleted_at IS NOT NULL", dataset, batch).Find(&rows).Error; err != nil {
				return err
			}
			for _, row := range rows {
				if row.FileID != "root" && legacyUploadID.MatchString(row.FileID) {
					legacy[row.ID] = row.FileID
				}
			}
		}
	}
	candidates := make(map[string]string, len(uploads))
	ids := make([]string, 0, len(uploads))
	for _, upload := range uploads {
		id := upload.UploadFileID
		var meta uploadedFileExt
		if upload.TenantID != tenant || upload.DatasetID != dataset || id == "" || (batchUploadID.FindString(id) != id && legacy[upload.DocumentID] != id) ||
			json.Unmarshal(upload.Ext, &meta) != nil {
			continue
		}
		dir := buildDatasetDocFileDir(tenant, dataset, "", id)
		if filepath.Dir(meta.StoredPath) != dir || filepath.Base(meta.StoredPath) != meta.StoredName || meta.StoredName == "." || meta.StoredName == ".." {
			continue // Unknown layout: never derive a removal target from metadata alone.
		}
		ids = append(ids, id)
		candidates[id] = dir
	}
	if len(candidates) == 0 {
		return nil
	}
	for batch := range slices.Chunk(ids, 500) {
		var shared []string
		if err := db.WithContext(ctx).Model(&orm.Document{}).Where("deleted_at IS NULL AND file_id IN ?", batch).
			Pluck("file_id", &shared).Error; err != nil {
			return err
		}
		for _, id := range shared {
			delete(candidates, id)
		}
	}
	// Legacy transfers retain the original dataset path in ext. Search across
	// destination datasets and include converted originals and nested artifacts.
	for _, model := range []any{&orm.Document{}, &orm.UploadedFile{}, &orm.Task{}} {
		if err := excludeReferencedUploads(ctx, db, model, dataset, candidates); err != nil {
			return err
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	realRoot, err := filepath.EvalSymlinks(uploadRoot())
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(realRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, dir := range candidates {
		rel, err := filepath.Rel(uploadRoot(), dir)
		if err != nil || !filepath.IsLocal(rel) || rel == "." {
			return errors.New("unexpected upload directory")
		}
		// os.Root confines removal to the upload root. Also reject internal
		// symlink redirection to a different dataset's directory.
		resolved, err := filepath.EvalSymlinks(dir)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || resolved != filepath.Join(realRoot, rel) {
			return errors.New("upload path could not be verified")
		}
		if err := root.RemoveAll(rel); err != nil {
			return err
		}
	}
	return nil
}

func excludeReferencedUploads(ctx context.Context, db *gorm.DB, model any, dataset string, candidates map[string]string) error {
	if len(candidates) == 0 {
		return nil
	}
	matcher := batchUploadID
	for id := range candidates {
		if batchUploadID.FindString(id) != id {
			matcher = uploadPathID
			break
		}
	}
	cast := "CAST(ext AS TEXT)"
	if db.Dialector.Name() == "mysql" {
		cast = "CAST(ext AS CHAR)"
	}
	rows, err := db.WithContext(ctx).Model(model).Select("ext").
		Where("deleted_at IS NULL AND "+cast+" LIKE ?", "%"+safePathPart(dataset)+"%").Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		for _, match := range matcher.FindAll(raw, -1) {
			delete(candidates, string(match))
			if len(candidates) == 0 {
				return nil
			}
		}
	}
	return rows.Err()
}
