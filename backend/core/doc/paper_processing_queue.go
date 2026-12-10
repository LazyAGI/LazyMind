package doc

import (
	"context"
	"encoding/json"
	"fmt"
	"gorm.io/gorm"
	"lazymind/core/acl"
	"lazymind/core/asyncjob"
	"lazymind/core/common/orm"
	"lazymind/core/readingpolicy"
	"lazymind/core/store"
	"time"
)

const paperProcessingJob = "document.paper_processing"

type paperProcessingWorker struct{}
type paperProcessingPayload struct {
	DatasetID, TaskID, UserID, Level string
	Automatic                        bool
}

func init() { asyncjob.Register(paperProcessingJob, runPaperProcessing) }

// Persist submission separately from ingestion so parser availability cannot
// hold an already-saved paper in the import dialog.
func queuePaperProcessing(ctx context.Context, db *gorm.DB, user, dataset string, tasks []string, level string) ([]StartTaskResult, error) {
	results := make([]StartTaskResult, 0, len(tasks))
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		seen := map[string]bool{}
		for _, id := range tasks {
			if seen[id] {
				continue
			}
			seen[id] = true
			var task orm.Task
			if err := tx.Where("id=? AND dataset_id=? AND deleted_at IS NULL", id, dataset).Take(&task).Error; err != nil {
				return err
			}
			if err := lockReadingDocument(tx, dataset, task.DocID); err != nil {
				return err
			}
			_, err := asyncjob.EnqueueInTransaction(ctx, tx, asyncjob.EnqueueRequest{
				JobType: paperProcessingJob, ResourceType: "document", ResourceID: task.DocID,
				IdempotencyKey: "paper-processing:" + id, MaxAttempts: 1, SkipSucceeded: true,
				Payload: paperProcessingPayload{DatasetID: dataset, TaskID: id, UserID: user, Level: level, Automatic: readingpolicy.IsAutomatic(ctx)}, CreateUserID: user,
			})
			if err != nil {
				return err
			}
			var ext taskExt
			_ = json.Unmarshal(task.Ext, &ext)
			if ext.IndexRequested {
				generation, err := parsingEmbeddingGeneration(ctx, tx)
				if err != nil {
					return err
				}
				ext.IndexGeneration = generation
				ext.TaskState = string(TaskStateRunning)
				if err := tx.Model(&task).Update("ext", mustJSON(ext)).Error; err != nil {
					return err
				}
				if err := markTextIndexQueued(tx, task, ext.ProcessingRevision, ext.IndexGeneration, time.Now().UTC()); err != nil {
					return err
				}
			}
			results = append(results, StartTaskResult{TaskID: id, DocumentID: task.DocID, DisplayName: task.DisplayName, Status: "STARTED", SubmitStatus: "ACCEPTED", Message: "document saved; processing queued"})
		}
		return nil
	})
	if err != nil {
		return nil, err // The transaction accepted none of these tasks.
	}
	return results, nil
}
func runPaperProcessing(ctx context.Context, job asyncjob.Job, _ asyncjob.Reporter) (result asyncjob.Result, resultErr error) {
	var p paperProcessingPayload
	if err := json.Unmarshal(job.PayloadJSON, &p); err != nil {
		return asyncjob.Result{Permanent: true}, err
	}
	// Every execution failure, including revoked access and missing identity,
	// must release the document's parsing latch as well as fail the queue job.
	defer func() {
		if resultErr == nil {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		var task orm.Task
		db := store.DB().WithContext(cleanup)
		if db.Where("id=? AND dataset_id=? AND deleted_at IS NULL", p.TaskID, p.DatasetID).Take(&task).Error != nil {
			return
		}
		markTaskStartFailed(cleanup, p.DatasetID, task, resultErr.Error())
		// A late failure must not overwrite a newer attempt's progress.
		state := db.Model(&orm.DocumentProcessingState{}).
			Where("dataset_id=? AND document_id=?", p.DatasetID, task.DocID).
			Where(`NOT EXISTS (SELECT 1 FROM tasks newer WHERE newer.dataset_id = ? AND newer.doc_id = ?
				AND newer.deleted_at IS NULL AND `+newerProcessingAttempt+`
				AND (newer.created_at > ? OR (newer.created_at = ? AND newer.id > ?)))`, p.DatasetID, task.DocID, task.CreatedAt, task.CreatedAt, task.ID)
		var ext taskExt
		_ = json.Unmarshal(task.Ext, &ext)
		if ext.IndexRequested {
			state.Where("index_artifact_ref = ? AND index_status = ?", "core-task:"+task.ID, "queued").
				Updates(map[string]any{"index_status": "failed", "index_error_code": "INDEX_SUBMIT_FAILED", "index_error_message": SafeProcessingMessage(resultErr.Error()), "updated_at": time.Now().UTC()})
			return
		}
		state.Where("parse_status=?", "running").
			Updates(map[string]any{"parse_status": "failed", "parse_error_code": "READER_SUBMIT_FAILED", "parse_error_message": SafeProcessingMessage(resultErr.Error()), "updated_at": time.Now().UTC()})
	}()
	if p.Automatic {
		ctx = readingpolicy.AutomaticContext(ctx)
	}
	if _, err := preparationRequestWithPermission(ctx, p.UserID, readingPreparationPayload{DatasetID: p.DatasetID}, acl.PermissionDatasetRead); err != nil {
		return asyncjob.Result{Permanent: true}, err
	}
	// Before bounded preparation existed, import-origin jobs queued the empty
	// requested level and inherited the dataset default. Explicit ensure and the
	// bounded chat-preparation worker always request ProcessingLevelParsed.
	// Retire those legacy paper import jobs without starting paid work on upgrade.
	if p.Level == "" {
		var dataset orm.Dataset
		if err := store.DB().WithContext(ctx).Where("id=? AND deleted_at IS NULL", p.DatasetID).Take(&dataset).Error; err != nil {
			return asyncjob.Result{Permanent: true}, err
		}
		if dataset.Scene == "academic_papers" {
			if _, err := SubmitOriginalTask(ctx, DatasetCatalogCaller{UserID: p.UserID}, p.DatasetID, p.TaskID); err != nil {
				return asyncjob.Result{Permanent: true}, err
			}
			return asyncjob.Result{ResultJSON: mustJSON(map[string]string{"status": "not_requested", "reason": "paper import preparation is owned by the bounded reading scheduler"})}, nil
		}
	}
	results, err := startParseTasksAtLevel(context.WithValue(ctx, paperProcessingWorker{}, true), p.UserID, p.DatasetID, []string{p.TaskID}, p.Level)
	if err == nil && (len(results) != 1 || results[0].Status != "STARTED") {
		err = fmt.Errorf("processing submission failed")
		if len(results) > 0 && results[0].Message != "" {
			err = fmt.Errorf("%s", results[0].Message)
		}
	}
	if err != nil {
		return asyncjob.Result{Permanent: true}, err
	}
	return asyncjob.Result{}, nil
}
