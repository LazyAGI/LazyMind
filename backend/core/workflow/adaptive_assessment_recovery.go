package workflow

import (
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/log"
	"lazymind/core/state"
	"lazymind/core/subagent"
	"lazymind/core/workflow/controlstore"
)

// Persisted leases cover claimed assessments. Recovery never retries the
// model or refunds a budget; unknown evidence cannot become a passing verdict.
func StartAdaptiveAssessmentRecovery(ctx context.Context, db *gorm.DB, cache state.Store, reconcileController func(context.Context, orm.WorkflowSession) error) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		controlledDone := make(chan struct{})
		controlledAfter := ""
		close(controlledDone)
		for {
			// External evaluations may wait for a model. Keep one bounded scan in
			// flight without delaying native lease recovery or spawning duplicates.
			select {
			case <-controlledDone:
				controlledDone = make(chan struct{})
				go func(done chan struct{}) {
					defer close(done)
					if err := recoverControlledAdaptiveBoundaries(ctx, db, &controlledAfter); err != nil && ctx.Err() == nil {
						log.Logger.Warn().Err(err).Msg("controlled adaptive boundary recovery failed")
					}
				}(controlledDone)
			default:
			}
			if err := recoverAdaptiveAssessments(ctx, db, func(ctx context.Context, s orm.WorkflowSession, a orm.WorkflowAdaptiveAssessment) error {
				if !controlstore.Controlled(s) {
					if err := reconcileController(ctx, s); err != nil {
						return err
					}
				}
				return resumeAdaptiveAssessmentBoundary(ctx, db, cache, s, a)
			}); err != nil && ctx.Err() == nil {
				log.Logger.Warn().Err(err).Msg("adaptive assessment recovery failed")
			}
			select {
			case <-ctx.Done():
				<-controlledDone
				return
			case <-ticker.C:
			}
		}
	}()
	return done
}

func recoverAdaptiveAssessments(ctx context.Context, db *gorm.DB, resume func(context.Context, orm.WorkflowSession, orm.WorkflowAdaptiveAssessment) error) error {
	ctx, cancel := context.WithTimeout(ctx, workflowEvaluationTimeout)
	defer cancel()
	db = db.WithContext(ctx)
	now := time.Now().UTC().Truncate(time.Microsecond)
	var rows []orm.WorkflowAdaptiveAssessment
	if err := db.Where("phase IN ? AND (lease_expires_at <= ? OR (lease_expires_at IS NULL AND created_at <= ?))", []string{"evaluating", "recovering", "reuse_evaluating"}, now, now.Add(-workflowEvaluationTimeout)).Order("created_at,id").Limit(32).Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		var s orm.WorkflowSession
		var a orm.WorkflowAdaptiveAssessment
		admitted := false
		err := common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
			admitted = false
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&s, "id=?", row.SessionID).Error; err != nil {
				return err
			}
			if err := tx.First(&a, "id=?", row.ID).Error; err != nil {
				return err
			}
			if (a.Phase != "evaluating" && a.Phase != "recovering" && a.Phase != "reuse_evaluating") || (a.LeaseExpiresAt != nil && a.LeaseExpiresAt.After(now)) {
				return nil
			}
			// Editing, stopping or dispatching a newer operation wins over an
			// interrupted evaluator, including assessments from before leases existed.
			if s.StateVersion != a.ClaimStateVersion || s.AdaptiveAttemptID != a.TaskID || s.Dismissed || s.Status == "stopped" || s.Status == "pausing" {
				return abandonAdaptiveAssessment(tx, s, a)
			}
			if a.Phase == "reuse_evaluating" {
				a.Summary = "复用评估已超时或中断，未确认复用的步骤按原计划重跑。"
				if err := expireAdaptiveReuse(tx, s, a); err != nil {
					return err
				}
				s.StateVersion++
				if err := tx.Model(&s).Updates(map[string]any{"state_version": s.StateVersion, "adaptive_error": a.Summary}).Error; err != nil {
					return err
				}
			} else if a.Phase == "evaluating" {
				a.Summary = "评估准备或模型调用已超时/中断，未完成验收，保留已有结果。"
				var v orm.WorkflowConversationVersion
				if err := tx.First(&v, "id=?", s.AdaptiveVersionID).Error; err != nil {
					return err
				}
				if v.Selection == "trial" {
					if _, err := settleAdaptiveTrial(ctx, tx, s, v, a, adaptiveDecision{AssessmentID: a.ID, Selection: "unverified", Reason: a.Summary}); err != nil {
						return err
					}
					if err := tx.First(&s, "id=?", s.ID).Error; err != nil {
						return err
					}
				}
				s.StateVersion++
				if err := tx.Model(&s).Updates(map[string]any{"state_version": s.StateVersion, "adaptive_error": a.Summary}).Error; err != nil {
					return err
				}
			}
			a.Phase, a.Verdict, a.ClaimStateVersion = "recovering", "unknown", s.StateVersion
			expires := now.Add(workflowEvaluationTimeout)
			a.LeaseExpiresAt = &expires
			if err := tx.Save(&a).Error; err != nil {
				return err
			}
			admitted = true
			return nil
		})
		if err != nil {
			return err
		}
		if !admitted {
			continue
		}
		if err := resume(ctx, s, a); err != nil {
			return err
		}
		if err := common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
			var current orm.WorkflowSession
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, "id=?", s.ID).Error; err != nil {
				return err
			}
			if current.StateVersion != a.ClaimStateVersion || current.AdaptiveAttemptID != a.TaskID {
				return abandonAdaptiveAssessment(tx, current, a)
			}
			updated := tx.Model(&orm.WorkflowAdaptiveAssessment{}).Where("id=? AND phase='recovering' AND claim_state_version=? AND lease_expires_at=?", a.ID, a.ClaimStateVersion, a.LeaseExpiresAt).Updates(map[string]any{"phase": "error", "lease_expires_at": nil})
			if updated.Error != nil || updated.RowsAffected == 0 {
				return updated.Error
			}
			if controlstore.Controlled(current) {
				return nil // Only the coordinator may release the external barrier.
			}
			return tx.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND task_id=?", s.ID, a.BoundaryTaskID).Update("adaptive_boundary_pending", false).Error
		}); err != nil {
			return err
		}
		if controlstore.Controlled(s) {
			if err := settleControlledAdaptiveBoundary(ctx, db, s.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// Callers hold the session lock. Superseded assessments cannot retain ownership
// of a newer boundary, even if their original process never returns.
func abandonAdaptiveAssessment(tx *gorm.DB, s orm.WorkflowSession, a orm.WorkflowAdaptiveAssessment) error {
	if err := tx.Model(&a).Updates(map[string]any{"phase": "error", "verdict": "unknown", "lease_expires_at": nil, "summary": "评估已中断或运行状态已改变，本次结果未应用。"}).Error; err != nil {
		return err
	}
	if controlstore.Controlled(s) {
		return nil
	}
	return tx.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND task_id=?", s.ID, a.BoundaryTaskID).Update("adaptive_boundary_pending", false).Error
}

func resumeAdaptiveAssessmentBoundary(ctx context.Context, db *gorm.DB, cache state.Store, s orm.WorkflowSession, a orm.WorkflowAdaptiveAssessment) error {
	if controlstore.Controlled(s) {
		current, err := GetSession(ctx, db, s.ID)
		if err != nil {
			return err
		}
		if current.StateVersion != a.ClaimStateVersion || current.Dismissed || current.Status == "stopped" || current.Status == "pausing" {
			return nil
		}
		view, err := projectSession(ctx, db, current)
		if err != nil {
			return err
		}
		_, err = settleAdaptiveBoundary(ctx, db, s.ID, adaptiveBoundaryDecision{AssessmentTaskID: a.TaskID, Summary: a.Summary, Completed: view.Projection.Completed, Failed: current.Status == "failed"})
		return err
	}
	current, err := GetSession(ctx, db, s.ID)
	if err != nil {
		return err
	}
	if current.StateVersion != a.ClaimStateVersion || current.Dismissed || current.Status == "stopped" || current.Status == "pausing" {
		return nil
	}
	var step orm.WorkflowSessionStep
	// A comparison rollback may have invalidated the candidate attempt. Resume
	// from the selected runtime's terminal boundary, never replay its graph edits.
	if err := db.WithContext(ctx).Where("session_id=? AND validity='effective' AND status IN ?", s.ID, []string{"succeeded", "failed"}).Order(clause.OrderBy{Expression: clause.Expr{SQL: "CASE WHEN task_id = ? THEN 0 ELSE 1 END", Vars: []any{a.BoundaryTaskID}}}).Order("updated_at DESC,id DESC").First(&step).Error; err != nil {
		return err
	}
	pctx := loadWorkflowChatContextFromDB(ctx, db, step.TaskID)
	if pctx == nil {
		return gorm.ErrRecordNotFound
	}
	onSSE := func(kind string, payload map[string]any) {
		if subagent.EventHooks != nil {
			subagent.EventHooks.CallConversationEvent(ctx, cache, s.ConversationID, "", kind, payload)
		}
	}
	view, err := projectSession(ctx, db, current)
	if err != nil {
		return err
	}
	decision, err := settleAdaptiveBoundary(ctx, db, s.ID, adaptiveBoundaryDecision{
		AssessmentTaskID: a.TaskID, Summary: a.Summary,
		Completed: view.Projection.Completed, Failed: step.Status == "failed",
		Changed: current.WorkflowRevisionID != a.RevisionID,
	})
	if err != nil {
		return err
	}
	return dispatchWorkflowBoundary(ctx, db, cache, step.TaskID, step.Status, decision, onSSE, pctx)
}
