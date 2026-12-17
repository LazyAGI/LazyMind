package doc

import (
	"context"
	"encoding/json"
	"lazymind/core/common/orm"
)

// Resource visibility has committed. Preserve per-tree external failures, then
// scan shared originals once per source library, even for a multi-paper delete.
// A move within the destination library does not retire any originals.
func (s *ResourceService) cleanupResourceTrees(ctx context.Context, caller DatasetCatalogCaller, trees []resourceTree, items []ResourceOperationItem, destination string) {
	type owner struct{ tenant, dataset string }
	type plan struct {
		rows    []orm.Document
		indices []int
	}
	groups := map[owner]*plan{}
	report := func(i int, err error) {
		if err != nil {
			items[i].CleanupStatus = "failed"
			items[i].Error = resourceErr("CLEANUP_FAILED", err.Error())
			return
		}
		items[i].CleanupStatus = "submitted"
	}
	for i, tree := range trees {
		ds := tree.dataset
		if ds.ID == destination {
			continue
		}
		var err error
		if tree.root.Kind == "knowledge_base" {
			if err = deleteScanSourceForDataset(ctx, ds.ID); err == nil {
				err = deleteDatasetAlgoKB(ctx, s.db, &ds, caller.UserID)
			}
		} else {
			err = deleteExternalDocsWithContext(ctx, ds.ID, ds.KbID, tree.rows)
		}
		if err != nil {
			report(i, err)
			continue
		}
		key := owner{ds.TenantID, ds.ID}
		if groups[key] == nil {
			groups[key] = &plan{}
		}
		group := groups[key]
		group.rows = append(group.rows, tree.rows...)
		group.indices = append(group.indices, i)
	}
	for key, group := range groups {
		err := deleteUploadedFilesWithDB(ctx, s.db, key.tenant, key.dataset, group.rows)
		for _, i := range group.indices {
			report(i, err)
		}
	}
}

func (s *ResourceService) updateReceiptResult(ctx context.Context, op ResourceOperationContext, result ResourceOperationResult) {
	if op.OperationKey == "" {
		return
	}
	raw, _ := json.Marshal(result)
	_ = s.db.WithContext(ctx).Model(&orm.ResourceOperationReceipt{}).Where("tenant_id = ? AND user_id = ? AND operation_key = ?", resourceTenant(op.Caller.TenantID), op.Caller.UserID, op.OperationKey).Update("result", raw).Error
}
