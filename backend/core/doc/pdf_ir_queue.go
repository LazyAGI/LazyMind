package doc

import (
	"context"
	"encoding/json"
	"time"

	"gorm.io/gorm"
	"lazymind/core/asyncjob"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/readingpolicy"
)

// A user action may promote a quota-deferred automatic job, but never steals an
// actual running/queued parse. The same identity keeps concurrent clicks deduped.
func enqueuePDFIR(ctx context.Context, db *gorm.DB, row orm.Document, req asyncjob.EnqueueRequest, automatic bool) (*orm.AsyncJob, error) {
	var job *orm.AsyncJob
	err := common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		if err := lockReadingDocument(tx, row.DatasetID, row.ID); err != nil {
			return err
		}
		var err error
		job, err = asyncjob.EnqueueInTransaction(ctx, tx, req)
		if err != nil || automatic || job.Status != string(asyncjob.StatusPending) || job.ErrorCode != readingpolicy.QuotaErrorCode {
			return err
		}
		payload, err := json.Marshal(req.Payload)
		if err != nil {
			return err
		}
		if err = tx.Model(&orm.AsyncJob{}).Where("id=? AND status=? AND error_code=?", job.ID, asyncjob.StatusPending, readingpolicy.QuotaErrorCode).Updates(map[string]any{
			"payload_json": json.RawMessage(payload), "create_user_id": req.CreateUserID, "next_run_at": time.Now().UTC(), "error_code": "", "error_message": "", "updated_at": time.Now().UTC(),
		}).Error; err != nil {
			return err
		}
		return tx.Where("id=?", job.ID).Take(job).Error
	})
	return job, err
}
