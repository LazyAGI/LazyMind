package workflow

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/subagent"
	"lazymind/core/workflow/displaystate"
)

type adaptiveBoundaryAction uint8

const (
	adaptiveBoundaryProceed adaptiveBoundaryAction = iota
	adaptiveBoundaryHold
	adaptiveBoundaryFinished
)

// The coordinator owns adaptive decisions. The event loop owns delivery,
// task lifecycle notifications and ordinary workflow advancement.
type adaptiveBoundaryDecision struct {
	StateVersion                                                           int64
	Action                                                                 adaptiveBoundaryAction
	Changed, Completed, Failed                                             bool
	AssessmentPending                                                      bool
	AssessmentTaskID, Summary, Acceptance, Result, StopReason, WaitingStep string
	Warning                                                                error
}

func coordinateAdaptiveBoundary(ctx context.Context, db *gorm.DB, sessionID, taskID, stepID, status, feedbackStatus, summary string, completed, failed, hosted bool) (adaptiveBoundaryDecision, error) {
	d := adaptiveBoundaryDecision{Completed: completed, Failed: failed, AssessmentTaskID: taskID, Summary: summary}
	if hosted {
		return d, nil
	}
	if status == subagent.StatusSucceeded || failed {
		var err error
		d.Changed, err = optimizeAdaptiveBoundary(ctx, db, sessionID, taskID, stepID, feedbackStatus, summary, evaluateAdaptive)
		if !d.Changed {
			pending, pendingErr := adaptiveBoundaryAssessmentPending(ctx, db, sessionID, taskID)
			if pendingErr != nil {
				return d, pendingErr
			}
			if pending {
				d.Action, d.AssessmentPending = adaptiveBoundaryHold, true
				return d, nil
			}
		}
		if err != nil {
			d.Warning = err
			current, readErr := GetSession(ctx, db, sessionID)
			if readErr != nil {
				return d, readErr
			}
			if errors.Is(err, errAdaptiveConflict) || current.Status == "stopped" || current.Status == "pausing" || current.Dismissed || (current.WorkflowMode != "auto" && current.Status != SessionStatusCompleted) {
				d.Action = adaptiveBoundaryHold
				return d, nil
			}
		}
		if d.Changed {
			d.Completed, d.Failed = false, false
			d.Summary = "工作流版本及选中产物已更新。读取最新状态，继续就绪步骤；以当前采用版本为准。"
			current, err := GetSession(ctx, db, sessionID)
			if err != nil {
				return d, err
			}
			d.AssessmentTaskID = current.AdaptiveAttemptID
			pending, err := displaystate.PendingInput(db.WithContext(ctx), *current)
			if err != nil {
				return d, err
			}
			if pending != nil {
				d.Action, d.WaitingStep = adaptiveBoundaryHold, pending.StepID
				return d, nil
			}
			projected, err := projectSession(ctx, db, current)
			if err != nil {
				return d, err
			}
			d.Completed = projected.Projection.Completed
		}
	}
	return settleAdaptiveBoundary(ctx, db, sessionID, d)
}

// A duplicate terminal notification must not advance or release the inline
// tool's boundary barrier while the original evaluator still owns the claim.
func adaptiveBoundaryAssessmentPending(ctx context.Context, db *gorm.DB, sessionID, taskID string) (bool, error) {
	s, err := GetSession(ctx, db, sessionID)
	if err != nil || s.AdaptiveVersionID == "" {
		return false, err
	}
	var count int64
	err = db.WithContext(ctx).Model(&orm.WorkflowAdaptiveAssessment{}).Where("session_id=? AND boundary_task_id=? AND task_id=? AND claim_state_version=? AND phase IN ?", sessionID, taskID, s.AdaptiveAttemptID, s.StateVersion, []string{"evaluating", "recovering", "reuse_evaluating"}).Count(&count).Error
	return count > 0, err
}

func settleAdaptiveBoundary(ctx context.Context, db *gorm.DB, sessionID string, d adaptiveBoundaryDecision) (adaptiveBoundaryDecision, error) {
	settled, err := adaptiveBoundaryShouldStop(ctx, db, sessionID, d.Completed, d.Failed)
	if err != nil {
		return d, err
	}
	if settled {
		var run orm.WorkflowAdaptiveRun
		if err := db.WithContext(ctx).First(&run, "session_id=?", sessionID).Error; err != nil {
			return d, err
		}
		d.Acceptance, d.Result, d.StopReason = run.Acceptance, run.Result, run.StopReason
		if run.Result != "completed" && !d.Completed {
			d.Action = adaptiveBoundaryFinished
		}
	}
	current, err := GetSession(ctx, db, sessionID)
	if err != nil {
		return d, err
	}
	d.StateVersion = current.StateVersion
	return d, nil
}
