package doc

import (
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

// Called after the document update has taken its row lock. If enqueue won the
// lock first, its active job is now visible. Otherwise enqueue will see the
// committed tombstone and reject the stale request.
func guardLibraryOriginalDeletion(tx *gorm.DB, dataset string, rows []orm.Document) error {
	if len(rows) == 0 {
		return nil
	}
	ids := make([]string, 0, len(rows))
	resources := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
		resources = append(resources, pdfIRResource(dataset, row.ID))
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
		return resourceErr("PAPER_PARSE_ACTIVE", "所选论文有排队中或运行中的 PDF 解析或阅读准备任务，请等待任务结束后再删除")
	}
	return nil
}
