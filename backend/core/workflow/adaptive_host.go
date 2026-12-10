package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/controlstore"
	"lazymind/core/workflow/executor"
)

func adaptiveHostSupported(s orm.WorkflowSession) bool {
	return s.ControllerHost != "external-agent" || controlstore.Controlled(s)
}

// The execution transaction persists the boundary before releasing its lease.
// Both completion replay and recovery enter the same native evaluator; the host
// cannot submit its own acceptance verdict or bypass the assessment barrier.
func SettleControlledAdaptiveBoundary(ctx context.Context, db *gorm.DB, sessionID string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), workflowEvaluationTimeout)
	defer cancel()
	return settleControlledAdaptiveBoundary(ctx, db.WithContext(ctx), sessionID)
}

func settleControlledAdaptiveBoundary(ctx context.Context, db *gorm.DB, sessionID string) error {
	var s orm.WorkflowSession
	if err := db.First(&s, "id=?", sessionID).Error; err != nil {
		return err
	}
	if !controlstore.Controlled(s) || s.AdaptiveVersionID == "" || s.Dismissed || s.Status == "stopped" || s.Status == "pausing" || controlstore.EditPaused(s) {
		return nil
	}
	var running int64
	if err := db.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND validity='effective' AND status IN ?", s.ID, []string{"pending", "queued", "claimed", "running"}).Count(&running).Error; err != nil || running != 0 {
		return err
	}
	state, err := controlstore.Read(db, s)
	if err != nil {
		return err
	}
	if state.InputRequest != nil {
		return nil
	}
	for _, review := range state.Reviews {
		if review.Status == "pending" {
			return nil
		}
	}
	var boundaries []orm.WorkflowSessionStep
	if err = db.Where("session_id=? AND validity='effective' AND adaptive_boundary_pending=? AND status IN ?", s.ID, true, []string{"succeeded", "failed"}).Order("updated_at DESC,id DESC").Find(&boundaries).Error; err != nil {
		return err
	}
	if len(boundaries) == 0 {
		return nil
	}
	ids := make([]string, 0, len(boundaries))
	for _, row := range boundaries {
		ids = append(ids, row.ID)
	}
	boundary := boundaries[0]
	// A duplicate completion must retain a failed assessment's Hold. Bind this
	// to the assessed boundary and state, not a session-wide display message:
	// an explicit user resume/edit advances the state and keeps its semantics.
	if s.WorkflowMode != "auto" && s.Status != SessionStatusCompleted {
		var failures []orm.WorkflowAdaptiveAssessment
		if err := db.Where("session_id=? AND boundary_task_id=? AND task_id=? AND claim_state_version=? AND phase='error'", s.ID, boundary.TaskID, s.AdaptiveAttemptID, s.StateVersion).Limit(1).Find(&failures).Error; err != nil {
			return err
		}
		if len(failures) != 0 {
			return fmt.Errorf("adaptive boundary assessment failed: %s", failures[0].Summary)
		}
	}
	if pending, err := adaptiveBoundaryAssessmentPending(ctx, db, s.ID, boundary.TaskID); err != nil || pending {
		return err
	}
	var result executor.Result
	if err := json.Unmarshal([]byte(boundary.ResultJSON), &result); err != nil {
		return err
	}
	view, err := projectSession(ctx, db, &s)
	if err != nil {
		return err
	}
	decision, err := coordinateAdaptiveBoundary(ctx, db, s.ID, boundary.TaskID, boundary.StepID, boundary.Status, boundary.Status, result.Summary, view.Projection.Completed, boundary.Status == "failed", false)
	if err != nil || decision.AssessmentPending {
		return err
	}
	if decision.Action == adaptiveBoundaryHold {
		return decision.Warning
	}
	return finishControlledAdaptiveBoundary(ctx, db, s.ID, boundary.TaskID, ids, decision.StateVersion)
}

// Never dispatch the native Chat controller for an external run. Once the shared
// assessor has settled, refresh review manifests and notify the existing host.
func finishControlledAdaptiveBoundary(ctx context.Context, db *gorm.DB, sessionID, taskID string, boundaryIDs []string, expectedVersion int64) error {
	finished := false
	err := controlstore.Transaction(ctx, db, sessionID, func(tx *gorm.DB, s *orm.WorkflowSession) error {
		finished = false
		if s.StateVersion != expectedVersion {
			return errAdaptiveConflict
		}
		if s.Dismissed || s.Status == "stopped" || s.Status == "pausing" || controlstore.EditPaused(*s) {
			return nil
		}
		if pending, err := adaptiveBoundaryAssessmentPending(ctx, tx, s.ID, taskID); err != nil || pending {
			return err
		}
		state, err := controlstore.Read(tx, *s)
		if err != nil || state.ActiveExecutions != 0 || state.InputRequest != nil {
			return err
		}
		for _, review := range state.Reviews {
			if review.Status == "pending" {
				return nil
			}
		}
		if err := tx.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND id IN ? AND status IN ? AND adaptive_boundary_pending=?", s.ID, boundaryIDs, []string{"succeeded", "failed"}, true).Update("adaptive_boundary_pending", false).Error; err != nil {
			return err
		}
		if err := controlstore.RefreshReviews(tx, s); err != nil {
			return err
		}
		state, err = controlstore.Read(tx, *s)
		if err != nil {
			return err
		}
		if state.Binding.Bound && state.ActiveExecutions == 0 && (state.Admission.CanBegin || state.Continuation == "completed" || state.Continuation == "failed") {
			_, err = controlstore.EnqueueHostAction(tx, *s, "adaptive:"+taskID, "continue", "")
		}
		finished = err == nil
		return err
	})
	if err == nil && finished {
		NotifyWorkflowRuntimeUpdated(ctx, db, sessionID, taskID, "adaptive_settled")
	}
	return err
}

func recoverControlledAdaptiveBoundaries(ctx context.Context, db *gorm.DB, after *string) error {
	var sessions []string
	if err := db.Table("plugin_sessions AS s").Distinct("s.id").Joins("JOIN plugin_session_steps AS a ON a.session_id=s.id").
		Where("s.controller_host='external-agent' AND s.adaptive_version_id<>'' AND s.dismissed=? AND s.status NOT IN ? AND a.adaptive_boundary_pending=? AND a.validity='effective' AND a.status IN ?", false, []string{"stopped", "pausing"}, true, []string{"succeeded", "failed"}).Where("s.id > ?", *after).Order("s.id").Limit(32).Pluck("s.id", &sessions).Error; err != nil { // workflow-naming: persistence
		return err
	}
	if len(sessions) == 0 {
		*after = ""
		return nil
	}
	var failures []error
	for _, id := range sessions {
		if ctx.Err() != nil {
			return errors.Join(append(failures, ctx.Err())...)
		}
		// Advance even for paused/failed candidates; one bounded serial page per
		// sweep prevents the first waiting sessions from starving later work.
		*after = id
		boundaryCtx, cancel := context.WithTimeout(ctx, workflowEvaluationTimeout)
		err := settleControlledAdaptiveBoundary(boundaryCtx, db.WithContext(boundaryCtx), id)
		cancel()
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
