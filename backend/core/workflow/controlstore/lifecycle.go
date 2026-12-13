package controlstore

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/runstate"
)

// ApplyLifecycle shares stop/resume effects across command formats. The caller
// holds the session lock and commits the version, event and receipt together.
func ApplyLifecycle(tx *gorm.DB, session *orm.WorkflowSession, commandID string, stopped bool) (actionID string, changed bool, err error) {
	controlled := Controlled(*session)
	if controlled && session.Dismissed {
		return "", false, Reject("SESSION_STOPPED", "workflow has been dismissed")
	}
	var binding Binding
	if controlled {
		binding, err = DecodeBinding(*session)
		if err != nil {
			return "", false, err
		}
	}
	now := time.Now().UTC()
	if stopped {
		if session.Status == "completed" || (!controlled && session.Status == "failed") {
			code := "WORKFLOW_TERMINAL"
			if controlled {
				code = "SESSION_TERMINAL"
			}
			return "", false, Reject(code, "the workflow is already terminal")
		}
		changed = session.Status != "stopped"
		if changed {
			attempts := tx.Model(&orm.WorkflowSessionStep{}).Where("session_id = ? AND status IN ?", session.ID,
				[]string{"queued", "claimed", "running", "pending"})
			updates := map[string]any{"status": "interrupted", "terminal_code": "WORKFLOW_STOPPED", "lease_expires_at": nil, "updated_at": now}
			if controlled {
				attempts = attempts.Where("validity = ?", "effective")
				updates = map[string]any{"status": "canceled", "terminal_code": "WORKFLOW_STOPPED", "lease_token": "", "lease_expires_at": nil,
					"fencing_generation": gorm.Expr("fencing_generation + 1"), "updated_at": now}
			}
			if controlled {
				var taskIDs []string
				if err := tx.Model(&orm.WorkflowSessionStep{}).Where("session_id = ? AND executor_host = 'lazymind' AND validity = 'effective' AND status IN ?", session.ID,
					[]string{"queued", "pending", "claimed", "running"}).Pluck("task_id", &taskIDs).Error; err != nil {
					return "", false, err
				}
				if len(taskIDs) > 0 {
					if err := tx.Model(&orm.SubAgentTask{}).Where("id IN ? AND status IN ?", taskIDs, []string{"pending", "running"}).
						Updates(map[string]any{"status": "interrupted", "updated_at": now}).Error; err != nil {
						return "", false, err
					}
				}
			}
			if err := attempts.Updates(updates).Error; err != nil {
				return "", false, err
			}
			if err := tx.Model(&orm.WorkflowOutbox{}).Where("session_id = ? AND status IN ?", session.ID, []string{"pending", "claimed"}).
				Updates(map[string]any{"status": "canceled", "updated_at": now}).Error; err != nil {
				return "", false, err
			}
			if controlled {
				if err := tx.Model(&orm.WorkflowHostAction{}).Where("session_id = ? AND consumed_at IS NULL AND kind = ?", session.ID, "continue").
					Updates(map[string]any{"consumed_at": now, "status": gorm.Expr("CASE WHEN status = 'pending' THEN 'superseded' ELSE status END"), "updated_at": now}).Error; err != nil {
					return "", false, err
				}
			}
			session.Status = "stopped"
			session.LastStoppedAt = &now
		}
	} else {
		if session.Status != "stopped" {
			return "", false, Reject("WORKFLOW_NOT_STOPPED", "the workflow is not stopped")
		}
		if controlled {
			// A pending cancel has not reached the host. Retire it atomically with
			// Resume; an already dispatched session cancellation must settle first.
			if err := tx.Model(&orm.WorkflowHostAction{}).Where("session_id = ? AND kind = 'cancel' AND consumed_at IS NULL AND status = 'pending'", session.ID).
				Updates(map[string]any{"status": "superseded", "consumed_at": now, "updated_at": now}).Error; err != nil {
				return "", false, err
			}
			var cancelling int64
			if err := tx.Model(&orm.WorkflowHostAction{}).Where("session_id = ? AND consumed_at IS NULL AND kind = 'cancel' AND status IN ?", session.ID,
				[]string{"pending", "dispatching", "unknown"}).Count(&cancelling).Error; err != nil {
				return "", false, err
			}
			if cancelling != 0 {
				return "", false, Reject("DELIVERY_PENDING", "wait for the host to acknowledge cancellation before resuming")
			}
			// Retire completed cancellation requests so the next Stop gets its own notification.
			if err := tx.Model(&orm.WorkflowHostAction{}).Where("session_id = ? AND kind = 'cancel' AND consumed_at IS NULL", session.ID).Update("consumed_at", now).Error; err != nil {
				return "", false, err
			}
		}
		var pending int64
		if controlled {
			if err := tx.Model(&orm.WorkflowReviewCheckpoint{}).Where("session_id = ? AND status = ?", session.ID, "pending").Count(&pending).Error; err != nil {
				return "", false, err
			}
		}
		session.Status = runstate.AfterControl(session.Status, "resume", pending > 0, false)
		changed = true
	}
	if changed {
		fields := map[string]any{}
		if stopped {
			fields["last_stopped_at"] = session.LastStoppedAt
		}
		if err := runstate.Write(tx, session, session.Status, fields); err != nil {
			return "", false, err
		}
	}
	if stopped && controlled && binding.DriverSession != "" {
		actionID, err = EnqueueHostAction(tx, *session, commandID, "cancel", "")
	}
	return actionID, changed, err
}

func EnqueueHostAction(tx *gorm.DB, session orm.WorkflowSession, commandID, kind, executionID string) (string, error) {
	binding, err := DecodeBinding(session)
	if err != nil {
		return "", err
	}
	if binding.DriverSession == "" || binding.ConnectorID == "" {
		return "", Reject("BINDING_REQUIRED", "a paired host is required to resume automatically")
	}
	var previous orm.WorkflowHostAction
	query := tx.Where("session_id = ? AND kind = ? AND consumed_at IS NULL AND status IN ?",
		session.ID, kind, []string{"pending", "dispatching", "unknown", "accepted"})
	if kind == "model_generate" {
		query = query.Where("execution_id = ?", executionID)
	}
	err = query.Order("created_at DESC").First(&previous).Error
	if err == nil {
		if previous.Status == "unknown" && kind == "continue" {
			return "", Reject("DELIVERY_UNKNOWN", "reconcile the previous host delivery before sending another")
		}
		if previous.ExecutionID != executionID {
			return "", Reject("DELIVERY_PENDING", "another host action is still being delivered")
		}
		return previous.ID, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	now := time.Now().UTC()
	action := orm.WorkflowHostAction{ID: uuid.NewString(), SessionID: session.ID, CommandID: commandID, Kind: kind,
		ConnectorID: binding.ConnectorID, NativeSessionID: binding.DriverSession,
		ExecutionID: executionID, Status: "pending", CreatedAt: now, UpdatedAt: now}
	if kind == "cancel" && (binding.Cancellation == "none" || binding.Provider == "workbuddy") {
		action.Status = "failed"
		action.LastError = "This host does not support interrupting the current turn; Workflow is stopped in Core."
	}
	return action.ID, tx.Create(&action).Error
}

// ConsumeContinuation records receipt of an execution notification. An empty
// execution ID means the driver has advanced, consuming notifications for settled
// executions as well as the ordinary user continuation.
func ConsumeContinuation(tx *gorm.DB, sessionID, executionID string) error {
	query := tx.Model(&orm.WorkflowHostAction{}).Where("session_id = ? AND kind = 'continue' AND status IN ?", sessionID,
		[]string{"pending", "dispatching", "accepted", "unknown"})
	if executionID != "" {
		query = query.Where("execution_id = ?", executionID)
	} else {
		settled := tx.Model(&orm.WorkflowSessionStep{}).Select("id").Where("session_id = ? AND status IN ?", sessionID,
			[]string{"succeeded", "failed", "canceled", "cancelled", "interrupted"})
		query = query.Where("execution_id = '' OR execution_id IN (?)", settled)
	}
	return query.Where("consumed_at IS NULL").Updates(map[string]any{
		"consumed_at": time.Now().UTC(), "status": gorm.Expr("CASE WHEN status = 'pending' THEN 'superseded' ELSE status END"),
	}).Error
}
