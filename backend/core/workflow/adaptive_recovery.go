package workflow

import (
	"context"
	"errors"
	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/log"
	"lazymind/core/state"
	"lazymind/core/taskcenter"
	"time"
)

// Deadline enforcement survives Core restarts and includes long-running native
// attempts. Cancellation is cooperative; pending stop delivery stays durable.
func StartAdaptiveBudgetRecovery(ctx context.Context, db *gorm.DB, stateStore state.Store) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			if err := recoverAdaptiveBudgets(ctx, db, stateStore); err != nil && ctx.Err() == nil {
				log.Logger.Warn().Err(err).Msg("adaptive workflow budget recovery failed")
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return done
}
func recoverAdaptiveBudgets(ctx context.Context, db *gorm.DB, stateStore state.Store) error {
	var runs []orm.WorkflowAdaptiveRun
	if err := db.WithContext(ctx).Table("workflow_adaptive_runs AS r").Select("r.*").Joins("JOIN plugin_sessions AS s ON s.id=r.session_id").Where("r.deadline <= ? AND (r.result = ? OR (r.stop_reason = ? AND s.status IN ?))", time.Now().UTC(), "running", "deadline", []string{"active", "pausing"}).Find(&runs).Error; err != nil {
		return err
	}
	var failures []error
	for _, run := range runs {
		var s orm.WorkflowSession
		if err := db.First(&s, "id=?", run.SessionID).Error; err != nil {
			failures = append(failures, err)
			continue
		}
		if s.Dismissed || s.Status == "stopped" || (s.LastStoppedAt != nil && run.StopReason != "deadline") {
			continue
		}
		if run.Result == "running" {
			if _, err := finishAdaptiveRun(ctx, db, s.ID, "deadline", true); err != nil {
				failures = append(failures, err)
				continue
			}
		}
		if s.Status == SessionStatusActive || s.Status == "pausing" {
			if err := stopWorkflowSessionWithReason(ctx, db, stateStore, &s, "", "adaptive_deadline"); err != nil {
				failures = append(failures, err)
				continue
			}
		}
		if err := taskcenter.UpdateTaskStatusBySession(ctx, db, s.ID, "failed"); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
