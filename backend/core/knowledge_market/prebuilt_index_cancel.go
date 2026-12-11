package knowledge_market

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"lazymind/core/asyncjob"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/doc"
)

func cancelMarketInstallIndex(w http.ResponseWriter, r *http.Request, db *gorm.DB, job orm.AsyncJob) {
	if job.JobType != installJobType || job.Status != string(asyncjob.StatusSucceeded) {
		marketConflict(w)
		return
	}
	installed, err := loadInstall(r, db, job.CreateUserID, job.ResourceID)
	if err != nil {
		replyServiceError(w, err)
		return
	}
	if installed == nil || installed.DatasetID == "" {
		marketConflict(w)
		return
	}
	if !doc.RequireMarketDatasetPermission(w, r, installed.DatasetID) {
		return
	}
	_, parse := taskProgress(r, db, job, installed)
	if marketDisplay(job, parse) != "done" {
		marketConflict(w)
		return
	}
	plan, stopped, err := stopMarketIndexDispatch(r.Context(), db, job, installed.DatasetID)
	if err != nil {
		if errors.Is(err, errMarketBusy) || errors.Is(err, gorm.ErrRecordNotFound) {
			marketConflict(w)
		} else {
			replyServiceError(w, err)
		}
		return
	}
	result, err := doc.CancelPrebuiltMarketIndexes(r, plan)
	if err != nil && !stopped {
		marketUnavailable(w)
		return
	}
	common.ReplyOK(w, map[string]any{"job_id": job.ID, "stop_requested": stopped,
		"canceled": result.Canceled, "running": result.Running, "unknown": result.Unknown})
}

func stopMarketIndexDispatch(ctx context.Context, db *gorm.DB, job orm.AsyncJob, datasetID string) (doc.MarketIndexCancelPlan, bool, error) {
	var plan doc.MarketIndexCancelPlan
	var stopped bool
	err := common.ImmediateTransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		stopped = false
		lock := clause.Locking{Strength: "UPDATE"}
		var item orm.KnowledgeMarketItem
		if err := tx.Clauses(lock).Select("id").Take(&item, "id = ?", job.ResourceID).Error; err != nil {
			return err
		}
		installed, err := doc.LockMarketInstall(ctx, tx, job.CreateUserID, job.ResourceID)
		if err != nil {
			return err
		}
		if installed == nil || installed.DatasetID != datasetID {
			return errMarketBusy
		}
		var parent orm.AsyncJob
		if err := tx.Clauses(lock).Take(&parent, "id = ? AND job_type = ? AND resource_id = ? AND create_user_id = ? AND status = ?",
			job.ID, installJobType, job.ResourceID, job.CreateUserID, asyncjob.StatusSucceeded).Error; err != nil {
			return err
		}
		confirmed, ok := confirmedMarketIndexInstall(parent)
		if !ok {
			return errMarketBusy
		}
		cfg := decodeInstallConfig(installed)
		children, err := loadMarketIndexChildren(ctx, tx, job.CreateUserID, []marketIndexProgressParent{{parent, confirmed, installed, cfg}})
		if err != nil {
			return err
		}
		child, ok := children[parent.ID]
		if !ok {
			return errMarketBusy
		}
		var current orm.AsyncJob
		// The batch send marker takes a shared lock on this same row before
		// sending. A winning stop prevents any later batch from crossing it.
		if err := tx.Clauses(lock).Take(&current, "id = ?", child.job.ID).Error; err != nil {
			return err
		}
		// Freeze the attempts before releasing the install lock. Reloading the
		// latest document jobs after commit could target a concurrent retry.
		plan, err = doc.PreparePrebuiltMarketIndexCancel(ctx, tx, child.readScope())
		if err != nil || !marketIndexChildActive(current) {
			return err
		}
		// A canceled initial dispatch or retry can be continued even when it
		// was stopped before claiming the installed configuration.
		if cfg.IndexDispatchJobID != current.ID {
			cfg.IndexDispatchJobID = current.ID
			data, err := json.Marshal(cfg)
			if err != nil {
				return err
			}
			if err := tx.Model(installed).UpdateColumn("config", json.RawMessage(data)).Error; err != nil {
				return err
			}
		}
		// Keep a running attempt's lease until the runner finishes, including
		// binding any receipts that crossed the send boundary before the stop.
		stopped = true
		return tx.Model(&current).Updates(map[string]any{"status": asyncjob.StatusCanceled,
			"error_code": "canceled", "error_message": "", "finished_at": time.Now().UTC()}).Error
	})
	return plan, stopped, err
}
