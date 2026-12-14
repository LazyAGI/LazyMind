package doc

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/asyncjob"
	"lazymind/core/common/orm"
)

const readingDocumentDeletedCode = "document_deleted"

var errReadingDocumentDeleted = errors.New("论文原文件已删除")

func checkReadingDocument(db *gorm.DB, dataset, document string) error {
	var row orm.Document
	err := db.Select("id").Where("dataset_id = ? AND id = ? AND deleted_at IS NULL", dataset, document).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return errReadingDocumentDeleted
	}
	return err
}

func lockReadingDocument(tx *gorm.DB, dataset, document string) error {
	return checkReadingDocument(tx.Clauses(clause.Locking{Strength: "UPDATE"}), dataset, document)
}

// Lock originals before checking activity. An enqueue that acquired the lock
// first is visible here. A later enqueue will see the committed tombstone.
func guardLibraryOriginalDeletion(ctx context.Context, tx, lazyDB *gorm.DB, dataset string, rows []orm.Document) error {
	if len(rows) == 0 {
		return nil
	}
	ids := make([]string, 0, len(rows))
	resources := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
		resources = append(resources, pdfIRResource(dataset, row.ID))
	}
	var locked []orm.Document
	if err := tx.Select("id").Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("dataset_id = ? AND id IN ? AND deleted_at IS NULL", dataset, ids).Order("id").Find(&locked).Error; err != nil {
		return err
	}
	if len(locked) != len(ids) {
		return resourceErr("CONFLICT", "source changed during operation")
	}
	activityError := func() error {
		return resourceErr("PAPER_PARSE_ACTIVE", "所选论文有排队中或运行中的 PDF 解析或阅读准备任务，请等待任务结束后再删除")
	}
	var active []string
	err := tx.Model(&orm.AsyncJob{}).
		Where("status IN ?", []asyncjob.Status{asyncjob.StatusPending, asyncjob.StatusRunning}).
		Where(`(job_type = ? AND resource_type = ? AND resource_id IN ?)
			OR (job_type = ? AND payload_json ->> 'dataset_id' = ? AND payload_json ->> 'document_id' IN ?)
			OR (job_type = ? AND resource_type = 'document' AND payload_json ->> 'DatasetID' = ? AND resource_id IN ?)`,
			pdfIRJobType, pdfIRJobType, resources, ReadingPreparationJob, dataset, ids, paperProcessingJob, dataset, ids).
		Limit(1).Pluck("id", &active).Error
	if err != nil {
		return err
	}
	if len(active) != 0 {
		return activityError()
	}
	// The local dispatch job may finish once the Worker acknowledges receipt.
	// Read the current task/document pair while publication is still fenced.
	snapshot, err := loadProcessingSnapshotWithReceipts(ctx, tx, lazyDB, dataset, "", true, ids)
	if err != nil {
		return err
	}
	for _, document := range snapshot.documents {
		state, raw := snapshot.observe(document)
		status := NormalizeTaskStateForUI(raw)
		if state.ParseStatus == "running" && (status == "WAITING" || status == "WORKING") {
			return activityError()
		}
	}
	return nil
}
