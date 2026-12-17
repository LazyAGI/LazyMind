package doc

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/common/orm"
	"lazymind/core/common/readonlyorm"
	"lazymind/core/store"
	"lazymind/core/systemdeps"
)

// This binding is minted only by the ordinary upload path at submission.
// A historical SUCCESS, an explicit index or a media job cannot opt itself in.
type uploadReceiptBinding struct {
	KB         string `json:"kb"`
	Document   string `json:"document"`
	Task       string `json:"task"`
	Generation int64  `json:"generation"`
}

func textUploadSource(meta documentExt, doc orm.Document) bool {
	mime := strings.ToLower(strings.TrimSpace(meta.ContentType))
	if strings.HasPrefix(mime, "audio/") || strings.HasPrefix(mime, "video/") || strings.HasPrefix(mime, "image/") {
		return false
	}
	switch fileDocumentTypeFromName(firstNonEmpty(meta.OriginalFilename, doc.DisplayName)) {
	case "DOCUMENT_TYPE_UNSPECIFIED", "FOLDER":
		return false
	default:
		return true
	}
}

func bindUploadReceipt(tx *gorm.DB, task orm.Task, ext *taskExt, document, receipt string, now time.Time) error {
	binding := ext.UploadReceipt
	ext.UploadReceipt = nil
	if binding == nil || receipt == "" || document == "" || ext.IndexRequested || ext.ProcessingRevision < 1 {
		return nil
	}
	switch ext.ProcessingLevel {
	case ProcessingLevelParsed, ProcessingLevelChunked, ProcessingLevelIndexed:
	default:
		return nil
	}
	// Only a newly admitted original can acquire this marker. Never replace
	// explicit index/rebuild ownership or a retained native artifact.
	result := tx.Model(&orm.DocumentProcessingState{}).
		Where("dataset_id=? AND document_id=? AND parse_status='pending' AND chunk_status='pending' AND index_status='pending'", task.DatasetID, task.DocID).
		Where("parse_artifact_ref='' AND chunk_artifact_ref='' AND index_artifact_ref='' AND embedding_version=''").
		Where("EXISTS (SELECT 1 FROM datasets d WHERE d.id=? AND d.deleted_at IS NULL AND d.processing_revision=? AND COALESCE(NULLIF(d.kb_id,''),d.id)=?)", task.DatasetID, ext.ProcessingRevision, binding.KB).
		Updates(map[string]any{"parse_status": "queued", "updated_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 1 {
		binding.Document, binding.Task = document, receipt
		ext.UploadReceipt = binding
	}
	return nil
}

// Cloud installations do not run the local deferred embedding scheduler.
// Read one bounded page per tick, rotating past missing or incomplete receipts.
func StartProcessingReceiptPublisher(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		cursor := ""
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !systemdeps.PythonComponentActive("rag") || store.LazyLLMDB() == nil || !deferredIndexingWork.Enter() {
					continue
				}
				next, err := publishUploadReceipts(ctx, store.DB(), store.LazyLLMDB(), cursor)
				deferredIndexingWork.Leave()
				cursor = next
				if err != nil && ctx.Err() == nil {
					log.Printf("publish upload receipts: %v", err)
				}
			}
		}
	}()
	return done
}

const uploadReceiptBatch = 250

func publishUploadReceipts(ctx context.Context, db, lazy *gorm.DB, cursor string) (string, error) {
	db = db.WithContext(ctx)
	var tasks []orm.Task
	err := db.Model(&orm.Task{}).Select("tasks.*").
		Joins("JOIN document_processing_states s ON s.dataset_id=tasks.dataset_id AND s.document_id=tasks.doc_id").
		Where("s.parse_status='queued' AND tasks.deleted_at IS NULL AND tasks.id>? AND tasks.lazyllm_task_id<>''", cursor).
		Where("tasks.task_type IN ? AND tasks.ext ->> 'upload_receipt' IS NOT NULL", []TaskType{TaskTypeParseUploaded, TaskTypeParse}).
		Order("tasks.id").Limit(uploadReceiptBatch).Find(&tasks).Error
	if err != nil || len(tasks) == 0 {
		return "", err
	}
	next := ""
	if len(tasks) == uploadReceiptBatch {
		next = tasks[len(tasks)-1].ID
	}
	ids := make([]string, 0, len(tasks))
	for _, task := range tasks {
		ids = append(ids, task.LazyllmTaskID)
	}
	var rows []readonlyorm.LazyLLMDocServiceTaskRow
	if err := lazy.WithContext(ctx).Where("task_id IN ?", ids).Find(&rows).Error; err != nil {
		return next, err
	}
	receipts := map[string]*readonlyorm.LazyLLMDocServiceTaskRow{}
	for i := range rows {
		id := rows[i].TaskID
		if _, ok := receipts[id]; ok {
			receipts[id] = nil
			continue
		}
		receipts[id] = &rows[i]
	}
	var failure error
	for _, task := range tasks {
		if ctx.Err() != nil {
			return next, ctx.Err()
		}
		receipt := receipts[task.LazyllmTaskID]
		if receipt == nil || receipt.TaskType != "DOC_ADD" {
			continue
		}
		var ext taskExt
		if json.Unmarshal(task.Ext, &ext) != nil || ext.UploadReceipt == nil || ext.IndexRequested || ext.TaskState != string(TaskStateRunning) {
			continue
		}
		binding := ext.UploadReceipt
		if binding.KB != receipt.KbID || binding.Document != receipt.DocID || binding.Task != receipt.TaskID {
			continue
		}
		if err := publishUploadReceipt(db, task, ext, *receipt); err != nil && failure == nil {
			failure = err
		}
	}
	return next, failure
}

func publishUploadReceipt(db *gorm.DB, task orm.Task, ext taskExt, receipt readonlyorm.LazyLLMDocServiceTaskRow) error {
	raw, code, reason := externalProcessingResult(receipt)
	var status string
	switch NormalizeTaskStateForUI(raw) {
	case "SUCCESS":
		status = "succeeded"
		ext.TaskState = string(TaskStateSucceeded)
	case "FAILED":
		status = "failed"
		ext.TaskState = string(TaskStateFailed)
	case "CANCELED", "CANCELLED":
		status = "pending"
		ext.TaskState = string(TaskStateCancelled)
	default:
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if ext.ProcessingLevel == ProcessingLevelIndexed {
			current, err := parsingEmbeddingGeneration(tx.Statement.Context, tx.Clauses(clause.Locking{Strength: "UPDATE"}))
			if errors.Is(err, errEmbeddingStateChanged) || current != ext.UploadReceipt.Generation {
				return nil
			}
			if err != nil {
				return err
			}
		}
		var state orm.DocumentProcessingState
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("dataset_id=? AND document_id=? AND parse_status='queued' AND chunk_status='pending' AND index_status='pending'", task.DatasetID, task.DocID).
			Where("embedding_version='' AND index_artifact_ref='' AND parse_artifact_ref='' AND chunk_artifact_ref=''").Take(&state).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		updates := processingReceiptChanges(task, ext, state, ext.ProcessingRevision, raw, status, code, reason)
		now := time.Now().UTC()
		updates["updated_at"] = now
		result := tx.Model(&orm.DocumentProcessingState{}).
			Where("dataset_id=? AND document_id=? AND revision=? AND updated_at=?", task.DatasetID, task.DocID, state.Revision, state.UpdatedAt).
			Where("EXISTS (SELECT 1 FROM datasets d WHERE d.id=? AND d.deleted_at IS NULL AND d.scene='general' AND d.processing_revision=? AND COALESCE(NULLIF(d.kb_id,''),d.id)=?)", task.DatasetID, ext.ProcessingRevision, receipt.KbID).
			Where("EXISTS (SELECT 1 FROM documents f WHERE f.id=? AND f.dataset_id=? AND f.lazyllm_doc_id=? AND f.deleted_at IS NULL)", task.DocID, task.DatasetID, receipt.DocID).
			Where(`NOT EXISTS (SELECT 1 FROM tasks newer WHERE newer.dataset_id=? AND newer.doc_id=? AND newer.deleted_at IS NULL
				AND `+newerProcessingAttempt+` AND (newer.created_at > ? OR (newer.created_at = ? AND newer.id > ?)))`, task.DatasetID, task.DocID, task.CreatedAt, task.CreatedAt, task.ID).
			Updates(updates)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		var payload map[string]json.RawMessage
		if err := json.Unmarshal(task.Ext, &payload); err != nil {
			return err
		}
		payload["task_state"] = mustJSON(ext.TaskState)
		delete(payload, "error_message")
		if status == "failed" {
			payload["error_message"] = mustJSON(taskProcessingMessage(code, reason))
		}
		saved := tx.Model(&orm.Task{}).Where("id=? AND dataset_id=? AND doc_id=? AND deleted_at IS NULL AND lazyllm_task_id=? AND updated_at=? AND CAST(ext AS TEXT)=?", task.ID, task.DatasetID, task.DocID, task.LazyllmTaskID, task.UpdatedAt, string(task.Ext)).
			Updates(map[string]any{"updated_at": now, "ext": mustJSON(payload)})
		if saved.Error != nil {
			return saved.Error
		}
		if saved.RowsAffected != 1 {
			return errors.New("upload receipt binding changed")
		}
		return nil
	})
}
