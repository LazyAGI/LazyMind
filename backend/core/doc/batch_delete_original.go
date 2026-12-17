package doc

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"lazymind/core/acl"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/store"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Prepare identity outside the writer lock. Resolve the live ACL again inside
// the transaction and lock the affected libraries in a consistent order.
func withDocumentAccess(ctx context.Context, db *gorm.DB, caller DatasetCatalogCaller, requests []ResourceAuthorizationRequest, apply func(*gorm.DB, map[string]orm.Dataset) error) error {
	ctx = (&ResourceService{db: db}).prepareGroups(ctx, caller, requests)
	ctx, err := PrepareResourceAuthorization(ctx, caller, requests)
	if err != nil {
		return err
	}
	return common.ImmediateTransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		ids := make([]string, 0, len(requests))
		for _, request := range requests {
			ids = append(ids, request.DatasetID)
		}
		var locked []orm.Dataset
		if err := tx.Select("id").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id IN ? AND deleted_at IS NULL", ids).Order("id").Find(&locked).Error; err != nil {
			return err
		}
		resolved := map[string]orm.Dataset{}
		for _, request := range requests {
			dataset, err := ResolveResourceDataset(ctx, tx, caller, request.DatasetID, request.Action)
			if err != nil {
				return err
			}
			resolved[dataset.ID] = dataset
		}
		return apply(tx, resolved)
	})
}

// Validate both directions: every original member is unchanged, and every
// current child of a selected folder belongs to the confirmed set.
func lockDocumentMembership(tx *gorm.DB, dataset string, docs []orm.Document) error {
	expected := make(map[string]orm.Document, len(docs))
	var folders []string
	for _, doc := range docs {
		expected[doc.ID] = doc
		if isFolderLikeDocument(doc) {
			folders = append(folders, doc.ID)
		}
	}
	changed := resourceErr("CONFLICT", "文档或目录内容已经变化，请刷新后重试")
	var locked []orm.Document
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("dataset_id = ? AND id IN ? AND deleted_at IS NULL", dataset, documentIDsFromRows(docs)).Order("id").Find(&locked).Error; err != nil {
		return err
	}
	if len(locked) != len(docs) {
		return changed
	}
	for _, row := range locked {
		src := expected[row.ID]
		if row.ResourceVersion != src.ResourceVersion || row.PID != src.PID || !row.UpdatedAt.Equal(src.UpdatedAt) || row.LazyllmDocID != src.LazyllmDocID ||
			row.DocumentType != src.DocumentType || row.DisplayName != src.DisplayName || string(row.Ext) != string(src.Ext) {
			return changed
		}
	}
	if len(folders) > 0 {
		var children []string
		if err := tx.Model(&orm.Document{}).Where("dataset_id = ? AND p_id IN ? AND deleted_at IS NULL", dataset, folders).Pluck("id", &children).Error; err != nil {
			return err
		}
		for _, id := range children {
			if _, found := expected[id]; !found {
				return changed
			}
		}
	}
	return nil
}

func deleteDocumentBatch(r *http.Request, ds orm.Dataset, docs []orm.Document) ([]orm.UploadedFile, error) {
	caller, err := resolveDatasetCatalogCallerFromRequest(r)
	if err != nil {
		return nil, resourceErr("FORBIDDEN", "account unavailable")
	}
	ids := documentIDsFromRows(docs)
	var uploads []orm.UploadedFile
	err = withDocumentAccess(r.Context(), store.DB(), caller, []ResourceAuthorizationRequest{{ds.ID, acl.PermissionDatasetWrite}}, func(tx *gorm.DB, datasets map[string]orm.Dataset) error {
		current := datasets[ds.ID]
		if current.TenantID != ds.TenantID || current.KbID != ds.KbID {
			return resourceErr("CONFLICT", "资料库已变化，请刷新后重试")
		}
		if err := lockDocumentMembership(tx, ds.ID, docs); err != nil {
			return err
		}
		var attached int64
		if err := tx.Model(&orm.PaperLibraryAttachment{}).Where("dataset_id = ? AND document_id IN ? AND detached_at IS NULL", ds.ID, ids).Count(&attached).Error; err != nil {
			return err
		}
		if attached > 0 {
			return resourceErr("CONFLICT", "文档仍关联论文，请在论文集中核对附件后删除")
		}
		lazy := store.LazyLLMDB()
		if lazy != nil {
			a, _ := store.DB().DB()
			b, _ := lazy.DB()
			if a != nil && a == b {
				lazy = tx
			}
		}
		if err := guardLibraryOriginalDeletion(context.WithValue(tx.Statement.Context, processingReadInTransaction{}, tx), tx, lazy, ds.ID, docs); err != nil {
			return err
		}
		if err := lockResourceDataset(tx, current); err != nil {
			return err
		}
		now := time.Now().UTC()
		changes := map[string]any{"deleted_at": now, "updated_at": now}
		update := tx.Model(&orm.Document{}).Where("dataset_id = ? AND id IN ? AND deleted_at IS NULL", ds.ID, ids).Updates(changes)
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != int64(len(ids)) {
			return resourceErr("CONFLICT", "文档已变化，请刷新后重试")
		}
		if err := tx.Model(&orm.Task{}).Where("dataset_id = ? AND doc_id IN ? AND deleted_at IS NULL", ds.ID, ids).Updates(changes).Error; err != nil {
			return err
		}
		if err := tx.Where("dataset_id = ? AND document_id IN ?", ds.ID, ids).Delete(&orm.DocumentProcessingState{}).Error; err != nil {
			return err
		}
		retired, err := retireDeletedUploads(tx, ds.TenantID, ds.ID, ids, now)
		if err != nil {
			return err
		}
		uploads = nil
		// Files with no external identity need no Worker acknowledgement.
		// For all others commit the cleanup intent alongside the tombstones.
		bindings := map[string][]string{}
		for _, u := range retired {
			bindings[u.DocumentID] = append(bindings[u.DocumentID], u.UploadFileID)
		}
		remote := make(map[string]string)
		var pending []string
		seen := map[string]bool{}
		for _, row := range docs {
			if row.LazyllmDocID != "" {
				key := strings.TrimSpace(row.LazyllmDocID)
				if key == "" || key != row.LazyllmDocID || seen[key] {
					return resourceErr("CONFLICT", "文档索引归属不明确，请核对资料库")
				}
				seen[key] = true
				pending = append(pending, row.ID)
				remote[row.ID] = key
			}
		}
		for _, u := range retired {
			if remote[u.DocumentID] == "" {
				uploads = append(uploads, u)
			}
		}
		for batch := range slices.Chunk(pending, 250) {
			if err := enqueueBatchCleanup(tx, current, caller.UserID, batch, remote, bindings); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return uploads, nil
}
