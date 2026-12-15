// Package plugin manages plugin sessions, steps, and slot revisions.
// SubAgent tables (sub_agent_tasks / sub_agent_steps / sub_agent_artifacts) are reused unchanged.
package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"lazymind/core/common/executionstatus"
	"lazymind/core/workflow/publication"
	"os"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"lazymind/core/algo"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/tasktiming"
	"lazymind/core/workflow/artifactgraph"
	"lazymind/core/workflow/controlstore"
	"lazymind/core/workflow/displaystate"
	"lazymind/core/workflow/document"
	"lazymind/core/workflow/runstate"
	workflowstore "lazymind/core/workflow/store"
)

// Session status constants. Interrupted attempts remain resumable as waiting, while
// a failed attempt is reflected at session level so the UI does not present it as an
// approval checkpoint.
const (
	SessionStatusActive    = runstate.Active
	SessionStatusCompleted = runstate.Completed
	SessionStatusFailed    = runstate.Failed
	SessionStatusWaiting   = runstate.Waiting
)

func normalizeSessionWorkflowMode(value string) string {
	if strings.EqualFold(strings.TrimSpace(value), "auto") {
		return "auto"
	}
	return "dynamic"
}

// Step status mirrors sub_agent_tasks.status.
const (
	StepStatusPending     = "pending"
	StepStatusRunning     = "running"
	StepStatusSucceeded   = "succeeded"
	StepStatusFailed      = "failed"
	StepStatusInterrupted = "interrupted"
)

// CreateSessionInput holds fields required to insert a new workflow_sessions row.
type CreateSessionInput struct {
	SessionID          string
	ConversationID     string
	WorkflowID         string
	WorkflowRef        string
	WorkflowRevisionID string
	WorkflowRevisionNo int64
	WorkflowTreeHash   string
	WorkflowRemoteRoot string
	WorkflowMode       string
	GraphHash          string
	GraphSchemaVersion string
	TriggerHistoryID   string
	CurrentStepID      string
	CreateUserID       string
}

// CreateSession inserts a new workflow_sessions record.
// It returns an error if any non-dismissed session already exists for the conversation.
func CreateSession(ctx context.Context, db *gorm.DB, in CreateSessionInput) (*orm.WorkflowSession, error) {
	// Guard: at most one non-dismissed session per conversation, regardless of status.
	if in.ConversationID != "" {
		var count int64
		if err := db.WithContext(ctx).Model(&orm.WorkflowSession{}).
			Where("conversation_id = ? AND dismissed = false", in.ConversationID).
			Count(&count).Error; err != nil {
			return nil, err
		}
		if count > 0 {
			return nil, errors.New("non-dismissed workflow session already exists for conversation")
		}
	}

	now := time.Now().UTC()
	s := &orm.WorkflowSession{
		ID:             in.SessionID,
		ConversationID: in.ConversationID,
		WorkflowID:     in.WorkflowID,
		WorkflowRef:    in.WorkflowRef, WorkflowRevisionID: in.WorkflowRevisionID, WorkflowRevisionNo: in.WorkflowRevisionNo, WorkflowTreeHash: in.WorkflowTreeHash, WorkflowRemoteRoot: in.WorkflowRemoteRoot,
		WorkflowMode: normalizeSessionWorkflowMode(in.WorkflowMode),
		GraphHash:    in.GraphHash, GraphSchemaVersion: in.GraphSchemaVersion,
		TriggerHistoryID: in.TriggerHistoryID,
		Status:           SessionStatusActive,
		CurrentStepID:    in.CurrentStepID,
		CreateUserID:     in.CreateUserID,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	if err := workflowstore.ApplySavedApprovalMode(db.WithContext(ctx), s); err != nil {
		return nil, err
	}
	if err := db.WithContext(ctx).Create(s).Error; err != nil {
		return nil, err
	}
	if err := tasktiming.BindWorkflow(ctx, db, *s, now); err != nil {
		return nil, err
	}
	return s, nil
}

// GetActiveSession returns the in-progress plugin session for a conversation, or nil if none.
// Pausing still owns a live executor: it must also prevent duplicate cold starts.
func GetActiveSession(ctx context.Context, db *gorm.DB, conversationID string) (*orm.WorkflowSession, error) {
	var s orm.WorkflowSession
	err := db.WithContext(ctx).
		Where("conversation_id = ? AND status IN ? AND dismissed = false", conversationID, []string{SessionStatusActive, "pausing"}).
		Order("created_at DESC").
		First(&s).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// GetLatestSession returns the most recent non-dismissed plugin session for a conversation,
// or nil if none exists. Used by the frontend to show the current active session.
// Dismissed sessions are excluded so the frontend sees a clean state after dismissal.
func GetLatestSession(ctx context.Context, db *gorm.DB, conversationID string) (*orm.WorkflowSession, error) {
	var s orm.WorkflowSession
	err := db.WithContext(ctx).
		Where("conversation_id = ? AND dismissed = false", conversationID).
		Order("created_at DESC").
		First(&s).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// DismissSession marks a plugin session as dismissed, hiding it from all active-session
// lookups. If the session has running steps, they are interrupted first. The status field
// is preserved for audit purposes; only the dismissed flag is set.
func DismissSession(ctx context.Context, db *gorm.DB, sessionID string) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Match workspace commits: session before attempts, also on SQLite.
		if err := tx.Model(&orm.WorkflowSession{}).Where("id = ?", sessionID).
			UpdateColumn("updated_at", gorm.Expr("updated_at")).Error; err != nil {
			return err
		}
		var s orm.WorkflowSession
		if err := tx.Where("id = ? AND dismissed = false", sessionID).First(&s).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("session not found or already dismissed")
			}
			return err
		}
		// If active, mark queued/running steps interrupted before dismissing.
		if s.Status == SessionStatusActive {
			if err := tx.Model(&orm.WorkflowSessionStep{}).
				Where("session_id = ? AND status IN ?", sessionID, []string{StepStatusPending, StepStatusRunning}).
				Updates(map[string]any{"status": StepStatusInterrupted, "updated_at": time.Now().UTC()}).Error; err != nil {
				return err
			}
		}
		return tx.Model(&orm.WorkflowSession{}).
			Where("id = ?", sessionID).
			Updates(map[string]any{"dismissed": true, "updated_at": time.Now().UTC()}).Error
	})
}

// RestoreSession un-dismisses a previously dismissed session. Returns an error if another
// non-dismissed session already exists for the same conversation. If the
// session was active before dismissal, it is restored to waiting (SubAgent was cancelled).
func RestoreSession(ctx context.Context, db *gorm.DB, sessionID string) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var s orm.WorkflowSession
		if err := tx.Where("id = ? AND dismissed = true", sessionID).First(&s).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("session not found or not dismissed")
			}
			return err
		}
		// Guard: no other non-dismissed session in this conversation.
		var count int64
		if err := tx.Model(&orm.WorkflowSession{}).
			Where("conversation_id = ? AND dismissed = false", s.ConversationID).
			Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return fmt.Errorf("another non-dismissed workflow session exists for this conversation")
		}
		newStatus := s.Status
		if newStatus == SessionStatusActive {
			// SubAgent was cancelled at dismiss time; restore to waiting so the user can retry.
			newStatus = SessionStatusWaiting
		}
		return tx.Model(&orm.WorkflowSession{}).
			Where("id = ?", sessionID).
			Updates(map[string]any{
				"dismissed":  false,
				"status":     newStatus,
				"updated_at": time.Now().UTC(),
			}).Error
	})
}

// healStaleActiveSession reconciles orphaned native attempts through the same
// terminal projection as live completion. An idle handoff alone is not evidence
// of failure. Controlled attempts recover through their lease/receipt protocol.
func healStaleActiveSession(ctx context.Context, db *gorm.DB, s *orm.WorkflowSession) {
	const staleThreshold = 2 * time.Minute
	if controlstore.Controlled(*s) || time.Since(s.UpdatedAt) < staleThreshold {
		return
	}
	err := common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		session, err := artifactgraph.LockSession(tx, s.ID)
		if err != nil {
			return err
		}
		if controlstore.Controlled(*session) || session.Status != SessionStatusActive {
			return nil
		}
		var orphans []struct {
			orm.WorkflowSessionStep
			TaskStatus string
		}
		if err := tx.Table("plugin_session_steps AS pss").Select("pss.*, sat.status AS task_status").
			Joins("JOIN sub_agent_tasks sat ON sat.id = pss.task_id").
			Where("pss.session_id = ? AND pss.status = 'running' AND pss.validity <> 'stale' AND sat.status IN ?", s.ID,
				[]string{"succeeded", "failed", "interrupted", "canceled"}).Scan(&orphans).Error; err != nil {
			return err
		}
		for _, orphan := range orphans {
			if err := UpdateStepStatus(ctx, tx, orphan.TaskID, orphan.TaskStatus); err != nil {
				return err
			}
			if session.WorkflowRevisionID != "" {
				if err := FinalizeHostAttempt(ctx, tx, session.ID, orphan.StepID, orphan.ID, orphan.TaskStatus); err != nil {
					return err
				}
			} else {
				status := SessionStatusWaiting
				if orphan.TaskStatus == "failed" {
					status = SessionStatusFailed
				}
				if err := UpdateSessionStatus(ctx, tx, session.ID, status); err != nil {
					return err
				}
			}
		}
		return tx.First(s, "id = ?", s.ID).Error
	})
	if err != nil {
		fmt.Printf("[plugin] reconcile orphaned attempts session=%s: %v\n", s.ID, err)
	}
}

// GetSession loads a session by ID.
func GetSession(ctx context.Context, db *gorm.DB, sessionID string) (*orm.WorkflowSession, error) {
	var s orm.WorkflowSession
	if err := db.WithContext(ctx).Where("id = ?", sessionID).First(&s).Error; err != nil {
		return nil, err
	}
	return &s, nil
}

// ListSessions returns non-dismissed sessions for a conversation ordered by creation time desc.
func ListSessions(ctx context.Context, db *gorm.DB, conversationID string) ([]orm.WorkflowSession, error) {
	var rows []orm.WorkflowSession
	if err := db.WithContext(ctx).
		Where("conversation_id = ? AND dismissed = false", conversationID).
		Order("created_at DESC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// ListDismissedSessions returns dismissed sessions for a conversation ordered by creation time desc.
// Used by the restore UI to enumerate sessions the user can bring back.
func ListDismissedSessions(ctx context.Context, db *gorm.DB, conversationID string) ([]orm.WorkflowSession, error) {
	var rows []orm.WorkflowSession
	if err := db.WithContext(ctx).
		Where("conversation_id = ? AND dismissed = true", conversationID).
		Order("created_at DESC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// prepareContinuation serializes driver admission with pause. A completion
// callback may have started before the user's pause acquired the session lock.
func prepareContinuation(ctx context.Context, db *gorm.DB, sessionID string) (bool, error) {
	admitted := false
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var session orm.WorkflowSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", sessionID).First(&session).Error; err != nil {
			return err
		}
		if controlstore.Controlled(session) {
			return nil
		}
		view, err := displaystate.Read(tx, session)
		if err != nil {
			return err
		}
		// Dynamic hand-off can continue, but edited inputs still require an explicit user command.
		inputsChanged := view.Status == "waiting" && view.Reason == "inputs_changed"
		if inputsChanged {
			projected, err := projectSession(ctx, tx, &session)
			if err != nil {
				return err
			}
			// Starting the controller is not a blanket execution grant. It needs
			// at least one ready reserved target; dispatch checks every target again.
			reserved, err := adaptiveContinuationTargets(tx, session)
			if err != nil {
				return err
			}
			for _, target := range projected.Projection.Ready {
				if reserved[target] {
					inputsChanged = false
					break
				}
			}
		}
		if view.Status == "paused" || view.ApprovalRequired() || inputsChanged || session.Status == "pausing" || session.Status == SessionStatusCompleted {
			return nil
		}
		if session.Status != SessionStatusActive {
			if err := acceptRunControl(ctx, tx, &session, "continue", map[string]any{"state_version": session.StateVersion + 1}, &session.StateVersion); err != nil {
				return err
			}
			session.StateVersion++
			if err := appendSessionStateEvent(tx, session, "workflow.patch", json.RawMessage(`{"status":"active"}`)); err != nil {
				return err
			}
		}
		admitted = true
		return nil
	})
	return admitted, err
}

// failIdleSession fences late driver callbacks against user pause, completion,
// and a newer dispatch. A failed controller must never manufacture an approval.
func failIdleSession(ctx context.Context, db *gorm.DB, sessionID string) error {
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var session orm.WorkflowSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&session, "id = ?", sessionID).Error; err != nil {
			return err
		}
		if session.Status != SessionStatusActive {
			return nil
		}
		var busy int64
		if err := tx.Model(&orm.WorkflowSessionStep{}).Where("session_id = ? AND validity <> ? AND status IN ?",
			sessionID, "stale", []string{"pending", "queued", "claimed", "running"}).Count(&busy).Error; err != nil {
			return err
		}
		if busy != 0 {
			return nil
		}
		if err := runstate.Write(tx, &session, SessionStatusFailed, map[string]any{"state_version": session.StateVersion + 1}); err != nil {
			return err
		}
		session.StateVersion++
		return appendSessionStateEvent(tx, session, "workflow.patch", json.RawMessage(`{"status":"failed"}`))
	})
	if err == nil && OnAcademicRuntimeChanged != nil {
		OnAcademicRuntimeChanged(ctx, db, sessionID)
	}
	return err
}

// UpdateSessionStatus transitions a session to a new status.
func UpdateSessionStatus(ctx context.Context, db *gorm.DB, sessionID, status string) error {
	err := common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		var session orm.WorkflowSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&session, "id = ?", sessionID).Error; err != nil {
			return err
		}
		if session.Status == status || session.Status == "pausing" {
			return nil
		}
		// A dispatch may have created a queued attempt. Read those durable facts
		// instead of trusting a status requested by a legacy adapter.
		if controlstore.Controlled(session) {
			return reconcileRunStatus(ctx, tx, &session)
		}
		if status == SessionStatusWaiting {
			if session.Status == SessionStatusCompleted || session.Status == SessionStatusFailed || session.Status == "stopped" {
				return nil
			}
			var busy int64
			if err := tx.Model(&orm.WorkflowSessionStep{}).Where("session_id = ? AND validity = ? AND status IN ?",
				sessionID, "effective", []string{"pending", "queued", "claimed", "running"}).Count(&busy).Error; err != nil {
				return err
			}
			if busy != 0 {
				return nil
			}
			if session.WorkflowRevisionID != "" {
				// An explicit post-step handoff ends controller preparation. Read
				// its durable boundary before reconciling an otherwise active run.
				candidate := session
				candidate.Status = SessionStatusWaiting
				display, err := displaystate.Read(tx, candidate)
				if err != nil {
					return err
				}
				if display.Reason != "next_step_required" {
					return reconcileRunStatus(ctx, tx, &session)
				}
			}
		}
		fields := map[string]any{}
		if status != SessionStatusActive {
			fields["state_version"] = session.StateVersion + 1
		}
		if err := runstate.Write(tx, &session, status, fields); err != nil {
			return err
		}
		if status != SessionStatusActive {
			session.StateVersion++
		}
		payload, _ := json.Marshal(map[string]any{"status": status})
		return appendSessionStateEvent(tx, session, "workflow.patch", payload)
	})
	if err == nil && OnAcademicRuntimeChanged != nil {
		OnAcademicRuntimeChanged(ctx, db, sessionID)
	}
	return err
}

// UpdateSessionCurrentStep updates current_step_id for a session.
func UpdateSessionCurrentStep(ctx context.Context, db *gorm.DB, sessionID, stepID string) error {
	return db.WithContext(ctx).Model(&orm.WorkflowSession{}).
		Where("id = ?", sessionID).
		Updates(map[string]any{
			"current_step_id": stepID,
			"updated_at":      time.Now().UTC(),
		}).Error
}

// CreateSessionStep inserts a new plugin_session_steps record.
func CreateSessionStep(ctx context.Context, db *gorm.DB, sessionID, stepID, taskID string, attempt int) (*orm.WorkflowSessionStep, error) {
	now := time.Now().UTC()
	row := &orm.WorkflowSessionStep{
		ID:        "pss_" + common.GenerateID(),
		SessionID: sessionID,
		StepID:    stepID,
		Attempt:   attempt,
		TaskID:    taskID,
		Status:    StepStatusPending,
		Validity:  "effective",
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := db.WithContext(ctx).Create(row).Error; err != nil {
		return nil, err
	}
	return row, nil
}

// UpdateStepStatus mirrors sub_agent_tasks.status changes into plugin_session_steps.
// Terminal states are first-writer-wins: once a step has been interrupted by the
// user, delayed start/done/error frames from the SubAgent stream cannot revive it.
func UpdateStepStatus(ctx context.Context, db *gorm.DB, taskID, status string) error {
	status = executionstatus.Normalize(status)
	return common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		var rows []orm.WorkflowSessionStep
		if err := tx.Where("task_id = ?", taskID).Find(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			if row.Status == status || row.Validity == "stale" || row.Status == "succeeded" || row.Status == "failed" ||
				row.Status == "interrupted" || row.Status == "canceled" {
				continue
			}
			var session orm.WorkflowSession
			if err := tx.Where("id = ?", row.SessionID).First(&session).Error; err != nil {
				return err
			}
			if controlstore.Controlled(session) {
				continue
			}
			q := tx.Model(&orm.WorkflowSessionStep{}).Where("id = ? AND status <> ?", row.ID, status).
				Where("NOT (status = ? AND terminal_code = ?)", StepStatusInterrupted, "WORKFLOW_STOPPED")
			terminal := []string{StepStatusSucceeded, StepStatusFailed, StepStatusInterrupted, "canceled", "cancelled"}
			if status == StepStatusRunning || status == StepStatusSucceeded || status == StepStatusFailed || status == StepStatusInterrupted {
				q = q.Where("status NOT IN ?", terminal)
			}
			now := time.Now().UTC()
			updated := q.Updates(map[string]any{"status": status, "updated_at": now})
			if updated.Error != nil {
				return updated.Error
			}
			if updated.RowsAffected == 0 {
				continue
			}
			payload, _ := json.Marshal(map[string]any{"attempt_id": row.ID, "status": status, "terminal_code": row.TerminalCode})
			if err := tasktiming.PersistWorkflowEvent(tx, &orm.WorkflowEvent{SessionID: row.SessionID, OwnerUserID: session.CreateUserID, ContractVersion: "workflow.v1", EventType: "attempt.patch", EntityID: row.ID, StateVersion: session.StateVersion, PayloadJSON: payload, CreatedAt: now}); err != nil {
				return err
			}
		}
		return nil
	})
}

// GetLatestStep returns the most recent execution instance of step_id within a session.
func GetLatestStep(ctx context.Context, db *gorm.DB, sessionID, stepID string) (*orm.WorkflowSessionStep, error) {
	var row orm.WorkflowSessionStep
	err := db.WithContext(ctx).
		Where("session_id = ? AND step_id = ?", sessionID, stepID).
		Order("attempt DESC").
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &row, err
}

// GetStepByTaskID returns the plugin_session_steps row for a given task_id.
func GetStepByTaskID(ctx context.Context, db *gorm.DB, taskID string) (*orm.WorkflowSessionStep, error) {
	var row orm.WorkflowSessionStep
	err := db.WithContext(ctx).Where("task_id = ?", taskID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &row, err
}

// NextAttempt returns the next attempt number for (sessionID, stepID).
func NextAttempt(ctx context.Context, db *gorm.DB, sessionID, stepID string) (int, error) {
	var maxAttempt int
	row := db.WithContext(ctx).Model(&orm.WorkflowSessionStep{}).
		Select("COALESCE(MAX(attempt), 0)").
		Where("session_id = ? AND step_id = ?", sessionID, stepID)
	if err := row.Scan(&maxAttempt).Error; err != nil {
		return 1, err
	}
	return maxAttempt + 1, nil
}

// ListSteps returns all step records for a session ordered by creation time.
func ListSteps(ctx context.Context, db *gorm.DB, sessionID string) ([]orm.WorkflowSessionStep, error) {
	var rows []orm.WorkflowSessionStep
	if err := db.WithContext(ctx).
		Where("session_id = ?", sessionID).
		Order("created_at ASC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// ListStepIntents returns all step-level intent rows for a session.
func ListStepIntents(ctx context.Context, db *gorm.DB, sessionID string) ([]orm.WorkflowStepIntent, error) {
	var rows []orm.WorkflowStepIntent
	if err := db.WithContext(ctx).
		Where("session_id = ?", sessionID).
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// WriteSlotRevision inserts a new AI slot revision and manages the selected flag.
// It resolves artifact_seq by querying the most-recent sub_agent_artifacts row for
// (taskID, artifactKey) and storing its seq as a pointer — the value is never copied
// into content_snapshot for AI revisions.
//
// cardinality=single: deselects all previous revisions of the same (sessionID, slotID).
//
// cardinality=list, listIndex=nil: appends a new item; list_index = MAX(all existing)+1.
//
// cardinality=list, listIndex!=nil: partial retry — replaces the revision at the given
// list_index by deselecting the old row for that index and inserting a new selected row.
// Revisions at other indices are untouched.
func selectedRevisionIDsForReplacement(
	tx *gorm.DB,
	sessionID, slotID, cardinality string,
	listIndex *int,
) ([]string, error) {
	if cardinality == "list" && listIndex == nil {
		return nil, nil
	}
	query := tx.Model(&orm.WorkflowSlotRevision{}).
		Where("session_id = ? AND slot_id = ? AND selected = ?", sessionID, slotID, true)
	if cardinality == "list" {
		query = query.Where("list_index = ?", *listIndex)
	}
	var rows []orm.WorkflowSlotRevision
	if err := query.Select("id").Find(&rows).Error; err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids, nil
}

func WriteSlotRevision(ctx context.Context, db *gorm.DB,
	sessionID, slotID, artifactKey, stepID string, attempt int,
	cardinality string, listIndex *int) (*orm.WorkflowSlotRevision, error) {

	now := time.Now().UTC()
	var revision int
	var revisionID string
	var finalListIndex *int

	// Resolve artifact_seq: find the task_id for this step attempt, then pick
	// the latest seq from sub_agent_artifacts for (task_id, slot).
	// This is best-effort; a nil artifactSeq causes enrichSlots to fall back
	// to content_snapshot (written later by OnSubAgentDoneSnapshot).
	var artifactSeq *int
	var step orm.WorkflowSessionStep
	if db.WithContext(ctx).
		Where("session_id = ? AND step_id = ? AND attempt = ?", sessionID, stepID, attempt).
		First(&step).Error == nil {
		var art orm.SubAgentArtifact
		if db.WithContext(ctx).
			Where("task_id = ? AND slot = ?", step.TaskID, artifactKey).
			Order("seq DESC").
			First(&art).Error == nil {
			seq := art.Seq
			artifactSeq = &seq
		}
	}

	if err := common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		revision = 0
		revisionID = ""
		finalListIndex = nil
		session, err := lockArtifactMutationSession(tx, sessionID)
		if err != nil {
			return err
		}
		replacedRevisionIDs, err := selectedRevisionIDsForReplacement(
			tx, sessionID, slotID, cardinality, listIndex,
		)
		if err != nil {
			return err
		}
		if err := artifactgraph.InvalidateConsumers(ctx, tx, sessionID, replacedRevisionIDs...); err != nil {
			return err
		}
		// Compute next revision number scoped to (session, slot, list_index) so each
		// list item has its own independent version counter starting at 1.
		// For a new list append (listIndex == nil), this is always the first revision.
		var maxRev int
		if cardinality != "list" || listIndex != nil {
			q := tx.Model(&orm.WorkflowSlotRevision{}).
				Select("COALESCE(MAX(revision), 0)").
				Where("session_id = ? AND slot_id = ?", sessionID, slotID)
			if cardinality == "list" && listIndex != nil {
				q = q.Where("list_index = ?", *listIndex)
			} else {
				q = q.Where("list_index IS NULL")
			}
			if err := q.Scan(&maxRev).Error; err != nil {
				return err
			}
		}
		revision = maxRev + 1

		if cardinality == "single" {
			// Deselect all previous revisions for this slot.
			if err := tx.Model(&orm.WorkflowSlotRevision{}).
				Where("session_id = ? AND slot_id = ? AND selected = ?", sessionID, slotID, true).
				Update("selected", false).Error; err != nil {
				return err
			}
		} else {
			// list cardinality.
			if listIndex != nil {
				// Partial retry: deselect the existing selected row for this list_index only.
				if err := tx.Model(&orm.WorkflowSlotRevision{}).
					Where("session_id = ? AND slot_id = ? AND list_index = ? AND selected = ?",
						sessionID, slotID, *listIndex, true).
					Update("selected", false).Error; err != nil {
					return err
				}
				finalListIndex = listIndex
			} else {
				// Full append: list_index = MAX(all existing list_index) + 1 (never reuse deleted indices).
				var maxIdx int
				if err := tx.Model(&orm.WorkflowSlotRevision{}).
					Select("COALESCE(MAX(list_index), -1)").
					Where("session_id = ? AND slot_id = ?", sessionID, slotID).
					Scan(&maxIdx).Error; err != nil {
					return err
				}
				idx := maxIdx + 1
				finalListIndex = &idx
			}
		}

		row := &orm.WorkflowSlotRevision{
			ID:                "psr_" + common.GenerateID(),
			SessionID:         sessionID,
			SlotID:            slotID,
			Revision:          revision,
			ListIndex:         finalListIndex,
			Selected:          true,
			ChangeSource:      "ai",
			ArtifactSeq:       artifactSeq,
			Slot:              artifactKey,
			StepID:            stepID,
			Attempt:           attempt,
			ProducerAttemptID: step.ID,
			CreatedAt:         now,
		}
		revisionID = row.ID
		if err := tx.Create(row).Error; err != nil {
			return err
		}

		// Maintain plugin_slot_order for list slots: append new list_index if not a partial retry.
		if cardinality == "list" && listIndex == nil && finalListIndex != nil {
			if err := appendSlotOrderEntry(ctx, tx, sessionID, slotID, *finalListIndex); err != nil {
				return err
			}
		}

		return appendArtifactUpsertEvent(tx, session, row, 0, now)
	}); err != nil {
		return nil, err
	}

	var result orm.WorkflowSlotRevision
	err := db.WithContext(ctx).
		Where("id = ?", revisionID).
		First(&result).Error
	return &result, err
}

// WriteSlotRevisionWithSnapshot writes a new human revision and records content_snapshot
// atomically. Used by PatchSlotItemByIndex (human edits).
// ArtifactSeq is intentionally left nil — human revisions carry their value in
// ContentSnapshot; the unified read path in enrichSlots falls back to ContentSnapshot
// when ArtifactSeq is nil.
func WriteSlotRevisionWithSnapshot(ctx context.Context, db *gorm.DB,
	sessionID, slotID, artifactKey, stepID string, attempt int,
	cardinality string, listIndex *int,
	contentSnapshot json.RawMessage, changeSource string) (*orm.WorkflowSlotRevision, error) {

	src := changeSource
	if src == "" {
		src = "ai"
	}

	now := time.Now().UTC()
	var revision int
	var revisionID string
	var finalListIndex *int

	if err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Compute next revision number scoped to (session, slot, list_index) so each
		// list item has its own independent version counter starting at 1.
		// For a new list append (listIndex == nil), this is always the first revision.
		var maxRev int
		if cardinality != "list" || listIndex != nil {
			q := tx.Model(&orm.WorkflowSlotRevision{}).
				Select("COALESCE(MAX(revision), 0)").
				Where("session_id = ? AND slot_id = ?", sessionID, slotID)
			if cardinality == "list" && listIndex != nil {
				q = q.Where("list_index = ?", *listIndex)
			} else {
				q = q.Where("list_index IS NULL")
			}
			if err := q.Scan(&maxRev).Error; err != nil {
				return err
			}
		}
		revision = maxRev + 1

		if cardinality == "single" {
			if err := tx.Model(&orm.WorkflowSlotRevision{}).
				Where("session_id = ? AND slot_id = ? AND selected = ?", sessionID, slotID, true).
				Update("selected", false).Error; err != nil {
				return err
			}
		} else {
			if listIndex != nil {
				if err := tx.Model(&orm.WorkflowSlotRevision{}).
					Where("session_id = ? AND slot_id = ? AND list_index = ? AND selected = ?",
						sessionID, slotID, *listIndex, true).
					Update("selected", false).Error; err != nil {
					return err
				}
				finalListIndex = listIndex
			} else {
				var maxIdx int
				if err := tx.Model(&orm.WorkflowSlotRevision{}).
					Select("COALESCE(MAX(list_index), -1)").
					Where("session_id = ? AND slot_id = ?", sessionID, slotID).
					Scan(&maxIdx).Error; err != nil {
					return err
				}
				idx := maxIdx + 1
				finalListIndex = &idx
			}
		}

		row := &orm.WorkflowSlotRevision{
			ID:              "psr_" + common.GenerateID(),
			SessionID:       sessionID,
			SlotID:          slotID,
			Revision:        revision,
			ListIndex:       finalListIndex,
			Selected:        true,
			ChangeSource:    src,
			ContentSnapshot: contentSnapshot,
			Slot:            artifactKey,
			StepID:          stepID,
			Attempt:         attempt,
			CreatedAt:       now,
		}
		revisionID = row.ID
		if err := tx.Create(row).Error; err != nil {
			return err
		}

		if cardinality == "list" && listIndex == nil && finalListIndex != nil {
			if err := appendSlotOrderEntry(ctx, tx, sessionID, slotID, *finalListIndex); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}

	var result orm.WorkflowSlotRevision
	err := db.WithContext(ctx).
		Where("id = ?", revisionID).
		First(&result).Error
	return &result, err
}

// appendSlotOrderEntry adds idx to the end of plugin_slot_order.order_list for the slot.
// Must be called from within an existing transaction; db should be the tx handle.
// Uses SELECT FOR UPDATE to prevent concurrent appends from losing updates.
func appendSlotOrderEntry(ctx context.Context, db *gorm.DB, sessionID, slotID string, idx int) error {
	now := time.Now().UTC()
	var existing orm.WorkflowSlotOrder
	err := db.WithContext(ctx).
		Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("session_id = ? AND slot_id = ?", sessionID, slotID).
		First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		list, _ := json.Marshal([]int{idx})
		row := orm.WorkflowSlotOrder{
			SessionID:    sessionID,
			SlotID:       slotID,
			OrderList:    list,
			OrderVersion: 0,
			UpdatedAt:    now,
		}
		return db.WithContext(ctx).Create(&row).Error
	}
	if err != nil {
		return err
	}
	var current []int
	_ = json.Unmarshal(existing.OrderList, &current)
	// Avoid duplicates (idempotent on retry).
	for _, v := range current {
		if v == idx {
			return nil
		}
	}
	current = append(current, idx)
	newList, _ := json.Marshal(current)
	return db.WithContext(ctx).Model(&orm.WorkflowSlotOrder{}).
		Where("session_id = ? AND slot_id = ?", sessionID, slotID).
		Updates(map[string]any{
			"order_list":    newList,
			"order_version": existing.OrderVersion + 1,
			"updated_at":    now,
		}).Error
}

// GetSlotOrder returns the plugin_slot_order row for a slot, or nil if not found.
func GetSlotOrder(ctx context.Context, db *gorm.DB, sessionID, slotID string) (*orm.WorkflowSlotOrder, error) {
	var row orm.WorkflowSlotOrder
	err := db.WithContext(ctx).
		Where("session_id = ? AND slot_id = ?", sessionID, slotID).
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &row, err
}

// ReorderSlot atomically replaces order_list with a new permutation.
// sortOrderSeq is the desired new sequence of sort_order values (1-based) computed from
// the current order; the caller must have already translated them to list_index values.
// version is used for optimistic locking; a mismatch returns ErrConflict.
var (
	ErrConflict             = errors.New("version conflict")
	ErrInvalidOrder         = errors.New("order must be a complete permutation")
	ErrRevisionRequired     = errors.New("revision required")
	ErrDraftVersionConflict = errors.New("draft version conflict")
	ErrDraftVersionRequired = errors.New("draft version required")
	ErrArtifactInUse        = artifactgraph.ErrArtifactInUse
)

func ReorderSlot(ctx context.Context, db *gorm.DB,
	sessionID, slotID string, newListIndexOrder []int, version int) error {

	now := time.Now().UTC()
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing orm.WorkflowSlotOrder
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("session_id = ? AND slot_id = ?", sessionID, slotID).
			First(&existing).Error; err != nil {
			return err
		}
		if existing.OrderVersion != version {
			return ErrConflict
		}
		// Validate: none of the provided list_index values should correspond to a hidden item.
		// A hidden item's list_index is absent from plugin_slot_order.order_list, so if the
		// caller's newListIndexOrder contains any list_index that is NOT in the current
		// (just-locked) order_list, reject. This is the correct guard: hidden items were
		// already removed from order_list by HideSlotItem.
		currentList := existing.OrderList
		var currentListIndexes []int
		_ = json.Unmarshal(currentList, &currentListIndexes)
		currentSet := make(map[int]struct{}, len(currentListIndexes))
		for _, v := range currentListIndexes {
			currentSet[v] = struct{}{}
		}
		if len(newListIndexOrder) != len(currentListIndexes) {
			return ErrInvalidOrder
		}
		for _, li := range newListIndexOrder {
			if _, ok := currentSet[li]; !ok {
				return ErrInvalidOrder
			}
			delete(currentSet, li)
		}
		newList, _ := json.Marshal(newListIndexOrder)
		return tx.Model(&orm.WorkflowSlotOrder{}).
			Where("session_id = ? AND slot_id = ?", sessionID, slotID).
			Updates(map[string]any{
				"order_list":    newList,
				"order_version": existing.OrderVersion + 1,
				"updated_at":    now,
			}).Error
	})
}

// HideSlotItem logically deletes the revision at list_index and removes it from order_list.
// It sets hidden=TRUE on all sub_agent_artifacts rows that share the same (task_id, slot)
// and are associated with this session/slot/list_index, and deselects all plugin_slot_revisions rows.
func HideSlotItem(ctx context.Context, db *gorm.DB, sessionID, slotID string, listIndex int) error {
	now := time.Now().UTC()
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Deselect all revisions at this list_index.
		if err := tx.Model(&orm.WorkflowSlotRevision{}).
			Where("session_id = ? AND slot_id = ? AND list_index = ?", sessionID, slotID, listIndex).
			Updates(map[string]any{"selected": false}).Error; err != nil {
			return err
		}

		// Mark the corresponding sub_agent_artifacts rows as hidden.
		// We collect the artifact_seq values recorded in plugin_slot_revisions for this
		// list_index, then hide exactly those sub_agent_artifacts rows by (task_id, slot, seq).
		// This avoids the old value-JSON matching approach which could incorrectly hide artifacts
		// whose value happened to carry the same list_index number (a write-time ordinal, not the
		// stable DB list_index).
		type artifactRef struct {
			taskID string
			slot   string
			seq    int
		}
		var refs []artifactRef
		var revRows []orm.WorkflowSlotRevision
		if err := tx.Where("session_id = ? AND slot_id = ? AND list_index = ?", sessionID, slotID, listIndex).
			Find(&revRows).Error; err != nil {
			return err
		}
		// Build task_id lookup for this session.
		var stepRows []orm.WorkflowSessionStep
		if err := tx.Where("session_id = ?", sessionID).Find(&stepRows).Error; err != nil {
			return err
		}
		taskByStep := map[string]string{}
		for _, s := range stepRows {
			taskByStep[s.StepID+"/"+fmt.Sprint(s.Attempt)] = s.TaskID
		}
		for _, rev := range revRows {
			if rev.ArtifactSeq == nil {
				continue
			}
			tid := taskByStep[rev.StepID+"/"+fmt.Sprint(rev.Attempt)]
			if tid == "" {
				continue
			}
			refs = append(refs, artifactRef{taskID: tid, slot: rev.Slot, seq: *rev.ArtifactSeq})
		}
		for _, ref := range refs {
			if err := tx.Model(&orm.SubAgentArtifact{}).
				Where("task_id = ? AND slot = ? AND seq = ?", ref.taskID, ref.slot, ref.seq).
				Updates(map[string]any{"hidden": true}).Error; err != nil {
				return err
			}
		}

		// Remove list_index from order_list.
		var existing orm.WorkflowSlotOrder
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("session_id = ? AND slot_id = ?", sessionID, slotID).
			First(&existing).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if existing.SessionID != "" {
			var current []int
			_ = json.Unmarshal(existing.OrderList, &current)
			filtered := current[:0]
			for _, v := range current {
				if v != listIndex {
					filtered = append(filtered, v)
				}
			}
			newList, _ := json.Marshal(filtered)
			if err := tx.Model(&orm.WorkflowSlotOrder{}).
				Where("session_id = ? AND slot_id = ?", sessionID, slotID).
				Updates(map[string]any{
					"order_list":    newList,
					"order_version": existing.OrderVersion + 1,
					"updated_at":    now,
				}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// SortOrderToListIndex converts a 1-based sort_order to the list_index stored in plugin_slot_order.
// Returns -1 if not found.
func SortOrderToListIndex(ctx context.Context, db *gorm.DB, sessionID, slotID string, sortOrder int) (int, error) {
	row, err := GetSlotOrder(ctx, db, sessionID, slotID)
	if err != nil {
		return -1, err
	}
	if row == nil {
		return -1, nil
	}
	var list []int
	if err := json.Unmarshal(row.OrderList, &list); err != nil {
		return -1, err
	}
	if sortOrder < 1 || sortOrder > len(list) {
		return -1, nil
	}
	return list[sortOrder-1], nil
}

// ListIndexToSortOrder converts a list_index to its current 1-based sort_order.
// Returns -1 if not found (e.g. item is hidden).
func ListIndexToSortOrder(ctx context.Context, db *gorm.DB, sessionID, slotID string, listIndex int) (int, error) {
	row, err := GetSlotOrder(ctx, db, sessionID, slotID)
	if err != nil {
		return -1, err
	}
	if row == nil {
		return -1, nil
	}
	var list []int
	if err := json.Unmarshal(row.OrderList, &list); err != nil {
		return -1, err
	}
	for i, idx := range list {
		if idx == listIndex {
			return i + 1, nil
		}
	}
	return -1, nil
}

// LoadSlotVersions returns all revisions for (sessionID, slotID, listIndex) ordered by revision ASC.
func LoadSlotVersions(ctx context.Context, db *gorm.DB,
	sessionID, slotID string, listIndex *int) ([]orm.WorkflowSlotRevision, error) {
	q := db.WithContext(ctx).
		Where("session_id = ? AND slot_id = ?", sessionID, slotID)
	if listIndex == nil {
		q = q.Where("list_index IS NULL")
	} else {
		q = q.Where("list_index = ?", *listIndex)
	}
	var rows []orm.WorkflowSlotRevision
	if err := q.Order("revision ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// RollbackSlotRevision restores a Writer final as a new version. Other slots select the target revision.
func RollbackSlotRevision(ctx context.Context, db *gorm.DB,
	sessionID, slotID string, listIndex *int,
	targetRevision int, _ string) (*orm.WorkflowSlotRevision, error) {

	return selectSlotRevision(ctx, db, sessionID, slotID, listIndex, targetRevision, "rollback")
}

func selectSlotRevision(ctx context.Context, db *gorm.DB,
	sessionID, slotID string, listIndex *int,
	targetRevision int, changeSource string) (*orm.WorkflowSlotRevision, error) {
	var target orm.WorkflowSlotRevision
	err := common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		target = orm.WorkflowSlotRevision{}
		session, err := lockArtifactMutationSession(tx, sessionID)
		if err != nil {
			return err
		}
		itemQuery := func() *gorm.DB {
			q := tx.Model(&orm.WorkflowSlotRevision{}).
				Where("session_id = ? AND slot_id = ?", sessionID, slotID)
			if listIndex == nil {
				return q.Where("list_index IS NULL")
			}
			return q.Where("list_index = ?", *listIndex)
		}
		if err := itemQuery().Where("revision = ? AND validity = ?", targetRevision, "effective").
			First(&target).Error; err != nil {
			return err
		}
		if target.PPTNotesRevisionID != nil && slotID == "preview_html" {
			var notes orm.WorkflowSlotRevision
			if err := tx.Where("id = ? AND session_id = ? AND slot_id = ?", *target.PPTNotesRevisionID, sessionID, "preview_notes").First(&notes).Error; err != nil {
				return err
			}
			if _, err := selectSlotRevision(ctx, tx, sessionID, notes.SlotID, notes.ListIndex, notes.Revision, changeSource); err != nil {
				return err
			}
			// Selecting the notes may advance the session event version.
			session, err = lockArtifactMutationSession(tx, sessionID)
			if err != nil {
				return err
			}
		}
		if target.Selected {
			return nil
		}
		if changeSource == "rollback" && session.WorkflowID == "writer-workflow" && listIndex == nil && isWriterFinalSlot(slotID) {
			if target.ChangeSource == "human" {
				return ErrConflict
			}
			raw, err := LoadSlotRevisionValue(ctx, tx, target)
			if err != nil {
				return err
			}
			content, failure := document.ReadContent(raw, "", func() (bool, error) { return true, nil })
			if failure != nil || content == nil {
				return documentFailure("DOCUMENT_INVALID", 400)
			}
			restored, err := json.Marshal(map[string]any{"schema": content.Schema, "data": content.Value})
			if err != nil {
				return err
			}
			var current orm.WorkflowSlotRevision
			if err := itemQuery().Where("selected = ?", true).First(&current).Error; err != nil {
				return err
			}
			if current.RestoredFromRevision != nil && *current.RestoredFromRevision == targetRevision {
				target = current
				return nil
			}
			var draft int64
			if current.HumanArtifactID != nil {
				if err := tx.Model(&orm.WorkflowHumanArtifact{}).Where("id = ?", *current.HumanArtifactID).Pluck("draft_version", &draft).Error; err != nil {
					return err
				}
			}
			ct := "json"
			if content.Representation == "markdown" {
				ct = "text/markdown"
			}
			row, err := writeSlotRevisionWithHumanArtifact(ctx, tx, sessionID, slotID, current.Slot, current.StepID, current.Attempt, "single", nil, ct, restored, nil, "writer_restore", &current.Revision, &draft, false, nil, slotWriteOptions{restoredFromRevision: &targetRevision})
			if err != nil {
				return err
			}
			target = *row
			return nil
		}
		var currentIDs []string
		if err := itemQuery().Where("selected = ?", true).Pluck("id", &currentIDs).Error; err != nil {
			return err
		}
		if err := artifactgraph.InvalidateConsumers(ctx, tx, sessionID, currentIDs...); err != nil {
			return err
		}
		if err := itemQuery().Where("selected = ?", true).Update("selected", false).Error; err != nil {
			return err
		}
		selected := tx.Model(&orm.WorkflowSlotRevision{}).
			Where("id = ? AND validity = ?", target.ID, "effective").Update("selected", true)
		if selected.Error != nil {
			return selected.Error
		}
		if selected.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		target.Selected = true
		var draftVersion int64
		if target.HumanArtifactID != nil && *target.HumanArtifactID != "" {
			var human orm.WorkflowHumanArtifact
			if err := tx.First(&human, "id = ?", *target.HumanArtifactID).Error; err != nil {
				return err
			}
			draftVersion = human.DraftVersion
		}
		eventRevision := target
		eventRevision.ChangeSource = changeSource
		return appendArtifactUpsertEvent(tx, session, &eventRevision, draftVersion, time.Now().UTC())
	})
	if err != nil {
		return nil, err
	}
	return &target, nil
}

// LoadSelectedSlots returns the currently-selected slot revisions for a session,
// ordered by (slot_id, sort_order) derived from plugin_slot_order.order_list.
// Falls back to list_index ASC for slots that have no order row.
func LoadSelectedSlots(ctx context.Context, db *gorm.DB, sessionID string) ([]orm.WorkflowSlotRevision, error) {
	var rows []orm.WorkflowSlotRevision
	if err := workflowstore.WithSelectionVersion(db.WithContext(ctx)).
		Where("session_id = ? AND selected = ?", sessionID, true).
		Order("slot_id ASC, list_index ASC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return orderSlotRevisions(ctx, db, sessionID, rows), nil
}

func orderSlotRevisions(ctx context.Context, db *gorm.DB, sessionID string, rows []orm.WorkflowSlotRevision) []orm.WorkflowSlotRevision {
	// Re-sort each slot's items by their position in plugin_slot_order.order_list.
	var orders []orm.WorkflowSlotOrder
	if err := db.WithContext(ctx).Where("session_id = ?", sessionID).Find(&orders).Error; err != nil {
		// On error fall back to the already-loaded list_index order.
		return rows
	}
	orderListBySlot := map[string][]int{}
	for i := range orders {
		var list []int
		if err := json.Unmarshal(orders[i].OrderList, &list); err == nil {
			orderListBySlot[orders[i].SlotID] = list
		}
	}
	if len(orderListBySlot) == 0 {
		return rows
	}

	// Build position map: slotID + list_index → sort_order (1-based).
	type posKey struct {
		slotID    string
		listIndex int
	}
	pos := map[posKey]int{}
	for slotID, list := range orderListBySlot {
		for i, li := range list {
			pos[posKey{slotID, li}] = i + 1
		}
	}

	// Group rows by slot_id, re-order each group, then flatten.
	type group struct {
		slotID string
		items  []orm.WorkflowSlotRevision
	}
	var groups []group
	slotIdx := map[string]int{}
	for _, row := range rows {
		if idx, ok := slotIdx[row.SlotID]; ok {
			groups[idx].items = append(groups[idx].items, row)
		} else {
			slotIdx[row.SlotID] = len(groups)
			groups = append(groups, group{slotID: row.SlotID, items: []orm.WorkflowSlotRevision{row}})
		}
	}
	for g := range groups {
		slotID := groups[g].slotID
		if _, hasOrder := orderListBySlot[slotID]; !hasOrder {
			continue
		}
		sort.Slice(groups[g].items, func(i, j int) bool {
			li := 0
			if groups[g].items[i].ListIndex != nil {
				li = *groups[g].items[i].ListIndex
			}
			lj := 0
			if groups[g].items[j].ListIndex != nil {
				lj = *groups[g].items[j].ListIndex
			}
			pi := pos[posKey{slotID, li}]
			pj := pos[posKey{slotID, lj}]
			if pi != pj {
				return pi < pj
			}
			return li < lj
		})
	}
	result := make([]orm.WorkflowSlotRevision, 0, len(rows))
	for _, g := range groups {
		result = append(result, g.items...)
	}
	return result
}

// LoadDisplaySlots returns the selected slot revisions plus the latest revision written
// by each step attempt. The selected rows still define the current artifact value; the
// extra step-scoped rows let the UI render each step tab as it looked when that step ran.
func LoadDisplaySlots(ctx context.Context, db *gorm.DB, sessionID string) ([]orm.WorkflowSlotRevision, error) {
	var session orm.WorkflowSession
	if err := db.WithContext(ctx).First(&session, "id = ?", sessionID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if controlstore.Controlled(session) {
		var rows []orm.WorkflowSlotRevision
		if err := workflowstore.WithSelectionVersion(db.WithContext(ctx)).Where("session_id = ? AND selected = ? AND validity = ?", sessionID, true, "effective").Order("slot_id ASC, list_index ASC").Find(&rows).Error; err != nil {
			return nil, err
		}
		rows, err := controlstore.PresentationSlots(db.WithContext(ctx), rows)
		if err != nil {
			return nil, err
		}
		return orderSlotRevisions(ctx, db, sessionID, rows), nil
	}

	selected, err := LoadSelectedSlots(ctx, db, sessionID)
	if err != nil {
		return nil, err
	}

	var revisions []orm.WorkflowSlotRevision
	if err := db.WithContext(ctx).
		Where("session_id = ?", sessionID).
		Order("step_id ASC, slot_id ASC, list_index ASC, attempt DESC, revision DESC").
		Find(&revisions).Error; err != nil {
		return nil, err
	}

	result := make([]orm.WorkflowSlotRevision, 0, len(selected)+len(revisions))
	seenIDs := make(map[string]bool, len(selected)+len(revisions))
	seenDisplayItem := map[string]bool{}
	for _, row := range selected {
		result = append(result, row)
		seenIDs[row.ID] = true
		seenDisplayItem[slotDisplayKey(row)] = true
	}

	for _, row := range revisions {
		if row.StepID == "__end__" {
			continue
		}
		key := slotDisplayKey(row)
		if seenDisplayItem[key] {
			continue
		}
		seenDisplayItem[key] = true
		if seenIDs[row.ID] {
			continue
		}
		result = append(result, row)
		seenIDs[row.ID] = true
	}

	result, err = controlstore.PresentationSlots(db.WithContext(ctx), result)
	if err != nil {
		return nil, err
	}
	return orderSlotRevisions(ctx, db, sessionID, result), nil
}

func slotDisplayKey(row orm.WorkflowSlotRevision) string {
	key := row.StepID + "|" + row.SlotID + "|"
	if row.ListIndex != nil {
		key += fmt.Sprint(*row.ListIndex)
	}
	return key
}

// IsNotFound reports whether err is a gorm record-not-found error.
func IsNotFound(err error) bool {
	return errors.Is(err, gorm.ErrRecordNotFound)
}

// ResolveContentType returns the true render content type for an artifact.
//
// The DB content_type column is authoritative:
//   - "text", "image", "html", "json", etc. → returned as-is.
//   - "file" → the value column is JSON {"type":"<real>","path":"...","size":N}
//     where "type" carries the actual content type (e.g. "text", "json", "pdf", "pptx").
//     Parse the JSON and return value["type"], falling back to "file" if absent.
//
// snapshot is the raw artifact value bytes (stored in content_snapshot or read directly
// from sub_agent_artifacts.value).
func ResolveContentType(contentType string, snapshot []byte) string {
	return resolveContentType(contentType, snapshot)
}

// resolveContentType is the internal implementation of ResolveContentType.
func resolveContentType(contentType string, snapshot []byte) string {
	if contentType != "file" {
		return contentType
	}
	// content_type == "file": parse the JSON value to get the real type.
	if len(snapshot) == 0 {
		return "file"
	}
	var v map[string]any
	if json.Unmarshal(snapshot, &v) != nil {
		return "file"
	}
	if t, ok := v["type"].(string); ok && t != "" {
		return t
	}
	return "file"
}

// UpdateSelectedHumanArtifactValue overwrites the selected human revision's artifact
// in place without creating a new revision. Returns (nil, 0, false, nil) when the
// selected revision requires copy-on-write, including non-human sources and any
// human revision already pinned by an Attempt input binding.
func UpdateSelectedHumanArtifactValue(
	ctx context.Context, db *gorm.DB,
	sessionID, slotID string, listIndex *int,
	contentType string, value json.RawMessage, caption *string,
	expectedRevision *int, expectedDraftVersion *int64,
) (*orm.WorkflowSlotRevision, int64, bool, error) {
	return updateSelectedHumanArtifactValue(ctx, db, sessionID, slotID, listIndex, contentType, value, caption, expectedRevision, expectedDraftVersion, false, false)
}

func updateSelectedHumanArtifactValue(
	ctx context.Context, db *gorm.DB,
	sessionID, slotID string, listIndex *int,
	contentType string, value json.RawMessage, caption *string,
	expectedRevision *int, expectedDraftVersion *int64,
	outlineScope, numberingOnly bool,
) (*orm.WorkflowSlotRevision, int64, bool, error) {
	value = common.CanonicalizeTextArtifactValue(contentType, value)
	var selected orm.WorkflowSlotRevision
	var draftVersion int64
	updated := false

	err := common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		selected = orm.WorkflowSlotRevision{}
		draftVersion = 0
		updated = false
		session, err := lockArtifactMutationSession(tx, sessionID)
		if err != nil {
			return err
		}
		q := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("session_id = ? AND slot_id = ? AND selected = ?", sessionID, slotID, true)
		if listIndex == nil {
			q = q.Where("list_index IS NULL")
		} else {
			q = q.Where("list_index = ?", *listIndex)
		}
		if err := q.First(&selected).Error; err != nil {
			if expectedRevision != nil && errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrConflict
			}
			return err
		}
		if expectedRevision != nil && selected.Revision != *expectedRevision {
			return ErrConflict
		}
		if selected.HumanArtifactID == nil || *selected.HumanArtifactID == "" {
			return nil
		}
		if expectedDraftVersion == nil {
			return ErrDraftVersionRequired
		}
		transactionalOutputs, err := publication.PublicationEnabled(tx, *session)
		if err != nil {
			return err
		}
		requiresCopyOnWrite := selected.ChangeSource != "human" || transactionalOutputs
		if controlstore.Controlled(*session) {
			sealed, err := controlstore.IsSealedRevision(tx, sessionID, selected.ID)
			if err != nil {
				return err
			}
			requiresCopyOnWrite = requiresCopyOnWrite || sealed
		}
		if !requiresCopyOnWrite {
			var binding orm.WorkflowAttemptInputBinding
			err := tx.Select("id").
				Where("material_revision_id = ?", selected.ID).
				Take(&binding).Error
			switch {
			case err == nil:
				requiresCopyOnWrite = true
			case errors.Is(err, gorm.ErrRecordNotFound):
			default:
				return err
			}
		}
		if requiresCopyOnWrite {
			var artifact orm.WorkflowHumanArtifact
			if err := tx.Select("draft_version").
				Where("id = ?", *selected.HumanArtifactID).
				First(&artifact).Error; err != nil {
				return err
			}
			if artifact.DraftVersion != *expectedDraftVersion {
				return ErrDraftVersionConflict
			}
			return nil
		}
		revisionIDs, err := outlineSaveRevisionIDs(tx, sessionID, outlineScope, selected.ID)
		if err != nil {
			return err
		}
		if numberingOnly {
			err = artifactgraph.CheckConsumers(ctx, tx, sessionID, revisionIDs...)
		} else {
			err = artifactgraph.InvalidateConsumers(ctx, tx, sessionID, revisionIDs...)
		}
		if err != nil {
			return err
		}

		previous, err := LoadSlotRevisionValue(ctx, tx, selected)
		if err != nil {
			return err
		}
		value, err = document.PreserveProviderMetadata(previous, value, contentType)
		if err != nil {
			return err
		}
		updates := map[string]any{
			"content_type":  contentType,
			"draft_version": gorm.Expr("draft_version + 1"),
			"value":         value,
		}
		if caption != nil {
			updates["caption"] = caption
		}
		result := tx.Model(&orm.WorkflowHumanArtifact{}).
			Where("id = ? AND draft_version = ?", *selected.HumanArtifactID, *expectedDraftVersion).
			Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrDraftVersionConflict
		}
		draftVersion = *expectedDraftVersion + 1
		updated = true
		err = appendArtifactUpsertEvent(tx, session, &selected, draftVersion, time.Now().UTC())
		selected.SelectionVersion = session.StateVersion
		return err
	})
	if err != nil {
		return nil, 0, false, err
	}
	return &selected, draftVersion, updated, nil
}

// WriteSlotRevisionWithHumanArtifact inserts a plugin_human_artifacts row and a new
// 'human' slot revision that points to it.  This is the write path for PatchSlotItemByIndex.
//
// contentType must be the explicit type declared by the caller ('text','json','image','file').
// value is the cleaned artifact value (path-only for files/images, inline for text/json).
// caption is optional and stored on the artifact row only.
func WriteSlotRevisionWithHumanArtifact(
	ctx context.Context, db *gorm.DB,
	sessionID, slotID, artifactKey, stepID string, attempt int,
	cardinality string, listIndex *int,
	contentType string, value json.RawMessage, caption *string,
	changeSource string,
	expectedRevision *int, expectedDraftVersion *int64,
) (*orm.WorkflowSlotRevision, error) {
	return writeSlotRevisionWithHumanArtifact(ctx, db, sessionID, slotID, artifactKey, stepID, attempt, cardinality, listIndex, contentType, value, caption, changeSource, expectedRevision, expectedDraftVersion, false, nil)
}

type slotWriteOptions struct {
	verifiedAdaptiveRepair bool
	writerCheckpoint       bool
	outlineScope           bool
	numberingOnly          bool
	preserveNotesFile      bool
	restoredFromRevision   *int
}

func writeSlotRevisionWithHumanArtifact(
	ctx context.Context, db *gorm.DB,
	sessionID, slotID, artifactKey, stepID string, attempt int,
	cardinality string, listIndex *int,
	contentType string, value json.RawMessage, caption *string,
	changeSource string,
	expectedRevision *int, expectedDraftVersion *int64,
	preserveConsumers bool,
	preservedProducer *orm.WorkflowSlotRevision,
	options ...slotWriteOptions,
) (*orm.WorkflowSlotRevision, error) {
	var opts slotWriteOptions
	if len(options) > 0 {
		opts = options[0]
	}

	if changeSource == "" {
		changeSource = "human"
	}
	value = common.CanonicalizeTextArtifactValue(contentType, value)
	now := time.Now().UTC()
	artifactID := "pha_" + common.GenerateID()
	humanArt := &orm.WorkflowHumanArtifact{
		ID:           artifactID,
		SessionID:    sessionID,
		Slot:         artifactKey,
		ContentType:  contentType,
		Value:        value,
		DraftVersion: 1,
		Caption:      caption,
		CreatedAt:    now,
	}

	var revision int
	var revisionID string
	var finalListIndex *int
	if err := common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		revision = 0
		revisionID = ""
		finalListIndex = nil
		session, err := lockArtifactMutationSession(tx, sessionID)
		if err != nil {
			return err
		}
		if opts.writerCheckpoint && session.WorkflowID == "writer-workflow" {
			changeSource = "writer_edit"
		}
		if expectedRevision == nil && changeSource != "provider_sync" {
			value, err = document.PreserveProviderMetadata(nil, value, contentType)
			if err != nil {
				return err
			}
			humanArt.Value = value
		}
		if expectedRevision != nil {
			var current orm.WorkflowSlotRevision
			q := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("session_id = ? AND slot_id = ? AND selected = ?", sessionID, slotID, true)
			if listIndex == nil {
				q = q.Where("list_index IS NULL")
			} else {
				q = q.Where("list_index = ?", *listIndex)
			}
			if err := q.First(&current).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrConflict
				}
				return err
			}
			if changeSource != "provider_sync" {
				previous, err := LoadSlotRevisionValue(ctx, tx, current)
				if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
				if opts.preserveNotesFile {
					// The page editor has verified this upload and retained the original carrier metadata.
					value = common.PreserveDocumentProviderMetadata(previous, value)
				} else {
					value, err = document.PreserveProviderMetadata(previous, value, contentType)
				}
				if err != nil {
					return err
				}
				humanArt.Value = value
			}
			if current.Revision != *expectedRevision {
				return ErrConflict
			}
			if current.HumanArtifactID != nil && *current.HumanArtifactID != "" {
				if expectedDraftVersion == nil {
					return ErrDraftVersionRequired
				}
				guard := tx.Model(&orm.WorkflowHumanArtifact{}).
					Where("id = ? AND draft_version = ?", *current.HumanArtifactID, *expectedDraftVersion).
					UpdateColumn("draft_version", gorm.Expr("draft_version"))
				if guard.Error != nil {
					return guard.Error
				}
				if guard.RowsAffected != 1 {
					return ErrDraftVersionConflict
				}
			}
			if changeSource == "writer_edit" {
				previous, err := matchingWriterVersion(ctx, tx, current, contentType, value)
				if err != nil {
					return err
				}
				if previous != nil {
					if !previous.Selected {
						if _, err := selectSlotRevision(ctx, tx, sessionID, slotID, nil, previous.Revision, "writer_edit"); err != nil {
							return err
						}
					}
					revisionID = previous.ID
					return nil
				}
			}
		}
		replacedRevisionIDs, err := selectedRevisionIDsForReplacement(
			tx, sessionID, slotID, cardinality, listIndex,
		)
		if err != nil {
			return err
		}
		replacedRevisionIDs, err = outlineSaveRevisionIDs(tx, sessionID, opts.outlineScope, replacedRevisionIDs...)
		if err != nil {
			return err
		}
		if opts.verifiedAdaptiveRepair || opts.numberingOnly || preserveConsumers && slotID == "target_document" && changeSource == "provider_sync" {
			err = artifactgraph.CheckConsumers(ctx, tx, sessionID, replacedRevisionIDs...)
		} else if preservedProducer == nil {
			err = artifactgraph.InvalidateConsumers(ctx, tx, sessionID, replacedRevisionIDs...)
		} else {
			err = artifactgraph.InvalidateConsumersPreservingProducer(ctx, tx, sessionID, *preservedProducer, replacedRevisionIDs...)
		}
		if err != nil {
			return err
		}
		if err := tx.Create(humanArt).Error; err != nil {
			return err
		}
		var maxRev int
		if cardinality != "list" || listIndex != nil {
			q := tx.Model(&orm.WorkflowSlotRevision{}).
				Select("COALESCE(MAX(revision), 0)").
				Where("session_id = ? AND slot_id = ?", sessionID, slotID)
			if cardinality == "list" && listIndex != nil {
				q = q.Where("list_index = ?", *listIndex)
			} else {
				q = q.Where("list_index IS NULL")
			}
			if err := q.Scan(&maxRev).Error; err != nil {
				return err
			}
		}
		revision = maxRev + 1
		if cardinality == "single" {
			if err := tx.Model(&orm.WorkflowSlotRevision{}).
				Where("session_id = ? AND slot_id = ? AND selected = ?", sessionID, slotID, true).
				Update("selected", false).Error; err != nil {
				return err
			}
		} else {
			if listIndex != nil {
				if err := tx.Model(&orm.WorkflowSlotRevision{}).
					Where("session_id = ? AND slot_id = ? AND list_index = ? AND selected = ?",
						sessionID, slotID, *listIndex, true).
					Update("selected", false).Error; err != nil {
					return err
				}
				finalListIndex = listIndex
			} else {
				var maxIdx int
				if err := tx.Model(&orm.WorkflowSlotRevision{}).
					Select("COALESCE(MAX(list_index), -1)").
					Where("session_id = ? AND slot_id = ?", sessionID, slotID).
					Scan(&maxIdx).Error; err != nil {
					return err
				}
				idx := maxIdx + 1
				finalListIndex = &idx
			}
		}
		row := &orm.WorkflowSlotRevision{
			ID:                   "psr_" + common.GenerateID(),
			SessionID:            sessionID,
			SlotID:               slotID,
			Revision:             revision,
			ListIndex:            finalListIndex,
			Selected:             true,
			ChangeSource:         changeSource,
			RestoredFromRevision: opts.restoredFromRevision,
			HumanArtifactID:      &artifactID,
			Slot:                 artifactKey,
			StepID:               stepID,
			Attempt:              attempt,
			CreatedAt:            now,
		}
		revisionID = row.ID
		if err := tx.Create(row).Error; err != nil {
			return err
		}
		if cardinality == "list" && listIndex == nil && finalListIndex != nil {
			if err := appendSlotOrderEntry(ctx, tx, sessionID, slotID, *finalListIndex); err != nil {
				return err
			}
		}
		return appendArtifactUpsertEvent(tx, session, row, 1, now)
	}); err != nil {
		return nil, err
	}

	var result orm.WorkflowSlotRevision
	err := workflowstore.WithSelectionVersion(db.WithContext(ctx)).
		Where("id = ?", revisionID).
		First(&result).Error
	return &result, err
}

// LoadSlotRevisionValue resolves the selected artifact representation used by a
// Workflow revision without duplicating storage lookup rules in HTTP handlers.
func LoadSlotRevisionValue(
	ctx context.Context,
	db *gorm.DB,
	revision orm.WorkflowSlotRevision,
) (json.RawMessage, error) {
	if revision.HumanArtifactID != nil {
		var artifact orm.WorkflowHumanArtifact
		if err := db.WithContext(ctx).Where("id = ?", *revision.HumanArtifactID).
			First(&artifact).Error; err != nil {
			return nil, err
		}
		return artifact.Value, nil
	}
	if revision.ArtifactSeq != nil {
		taskID, err := loadSlotRevisionTaskID(ctx, db, revision)
		if err != nil {
			return nil, err
		}
		var artifact orm.SubAgentArtifact
		if err := db.WithContext(ctx).Where(
			"task_id = ? AND slot = ? AND seq = ? AND hidden = ?",
			taskID, revision.Slot, *revision.ArtifactSeq, false,
		).First(&artifact).Error; err != nil {
			return nil, err
		}
		return artifact.Value, nil
	}
	if len(revision.ContentSnapshot) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return revision.ContentSnapshot, nil
}

func loadSlotRevisionTaskID(
	ctx context.Context,
	db *gorm.DB,
	revision orm.WorkflowSlotRevision,
) (string, error) {
	var step orm.WorkflowSessionStep
	if err := db.WithContext(ctx).Where(
		"session_id = ? AND step_id = ? AND attempt = ?",
		revision.SessionID, revision.StepID, revision.Attempt,
	).First(&step).Error; err != nil {
		return "", err
	}
	return step.TaskID, nil
}

// SaveHumanArtifactValue holds one Session transaction across the draft/COW
// decision. It is the shared local-save path for both generic and legacy APIs.
func SaveHumanArtifactValue(ctx context.Context, db *gorm.DB,
	sessionID, slotID, artifactKey, stepID string, attempt int, cardinality string, listIndex *int,
	contentType string, value json.RawMessage, caption *string, baseRevision *int, baseDraft *int64, draft bool,
) (*orm.WorkflowSlotRevision, int64, bool, error) {
	return saveHumanArtifactValue(ctx, db, sessionID, slotID, artifactKey, stepID, attempt, cardinality, listIndex, contentType, value, caption, baseRevision, baseDraft, draft, false, false)
}

func outlineSaveRevisionIDs(tx *gorm.DB, sessionID string, outlineScope bool, currentIDs ...string) ([]string, error) {
	ids := append([]string(nil), currentIDs...)
	if !outlineScope {
		return ids, nil
	}
	var draft orm.WorkflowSlotRevision
	err := tx.Select("producer_attempt_id", "step_id", "attempt").
		Where("session_id = ? AND slot_id = ? AND selected = ? AND validity = ?", sessionID, "draft_document", true, "effective").
		Take(&draft).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ids, nil
	}
	if err != nil {
		return nil, err
	}
	attemptID := draft.ProducerAttemptID
	if attemptID == "" {
		var attempt orm.WorkflowSessionStep
		err = tx.Select("id").Where("session_id = ? AND step_id = ? AND attempt = ?", sessionID, draft.StepID, draft.Attempt).Take(&attempt).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ids, nil
		}
		if err != nil {
			return nil, err
		}
		attemptID = attempt.ID
	}
	var bindings []orm.WorkflowAttemptInputBinding
	if err := tx.Select("material_revision_id").Where("session_id = ? AND attempt_id = ? AND material_id = ?", sessionID, attemptID, "outline_document").Find(&bindings).Error; err != nil {
		return nil, err
	}
	for _, binding := range bindings {
		if binding.MaterialRevisionID != "" {
			ids = append(ids, binding.MaterialRevisionID)
		}
	}
	return ids, nil
}

// Compare the completed edit group with its last visible version, including an
// edit followed by undo after the working draft was persisted.
func matchingWriterVersion(ctx context.Context, tx *gorm.DB, current orm.WorkflowSlotRevision, contentType string, value json.RawMessage) (*orm.WorkflowSlotRevision, error) {
	previous := current
	if current.ChangeSource == "human" {
		previous = orm.WorkflowSlotRevision{}
		result := tx.Where("session_id = ? AND slot_id = ? AND list_index IS NULL AND validity = ? AND revision < ? AND change_source <> ?", current.SessionID, current.SlotID, "effective", current.Revision, "human").Order("revision DESC").Take(&previous)
		if errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		if result.Error != nil {
			return nil, result.Error
		}
	}
	raw, err := LoadSlotRevisionValue(ctx, tx, previous)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	hint := func() (bool, error) { return true, nil }
	prior, _ := document.ReadContent(raw, "", hint)
	next, _ := document.ReadContent(value, contentType, hint)
	if prior == nil || next == nil || prior.Schema != next.Schema || !bytes.Equal(prior.Value, next.Value) {
		return nil, nil
	}
	return &previous, nil
}

func saveHumanArtifactValue(ctx context.Context, db *gorm.DB,
	sessionID, slotID, artifactKey, stepID string, attempt int, cardinality string, listIndex *int,
	contentType string, value json.RawMessage, caption *string, baseRevision *int, baseDraft *int64, draft, outlineScope, numberingOnly bool,
) (*orm.WorkflowSlotRevision, int64, bool, error) {
	frozen, directory, err := publication.SnapshotEdit(db.WithContext(ctx), sessionID, contentType, value)
	if err != nil {
		return nil, 0, false, err
	}
	value = frozen
	reusedSnapshot := false
	defer func() {
		if (err != nil || reusedSnapshot) && directory != "" {
			_ = os.RemoveAll(directory)
		}
	}()
	var revision *orm.WorkflowSlotRevision
	var version int64
	var inPlace bool
	err = common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		revision = nil
		version = 0
		inPlace = false
		reusedSnapshot = false
		if draft {
			var err error
			revision, version, inPlace, err = updateSelectedHumanArtifactValue(ctx, tx, sessionID, slotID, listIndex, contentType, value, caption, baseRevision, baseDraft, outlineScope, numberingOnly)
			if err != nil || inPlace {
				return err
			}
		}
		var err error
		opts := slotWriteOptions{outlineScope: outlineScope, numberingOnly: numberingOnly, writerCheckpoint: !draft && isWriterFinalSlot(slotID) && listIndex == nil}
		revision, err = writeSlotRevisionWithHumanArtifact(ctx, tx, sessionID, slotID, artifactKey, stepID, attempt, cardinality, listIndex, contentType, value, caption, "human", baseRevision, baseDraft, false, nil, opts)
		if err == nil {
			version = 1
			if opts.writerCheckpoint && baseRevision != nil && revision.Revision <= *baseRevision {
				reusedSnapshot = true
				version = 0
				if revision.HumanArtifactID != nil {
					err = tx.Model(&orm.WorkflowHumanArtifact{}).Where("id = ?", *revision.HumanArtifactID).Pluck("draft_version", &version).Error
				}
			}
		}
		return err
	})
	if err != nil {
		return nil, 0, false, err
	}
	return revision, version, inPlace, nil
}

func markdownUnchangedBeforeNumbering(ctx context.Context, baseArtifact, editedArtifact json.RawMessage) (bool, error) {
	base, status, err := algo.InvokeDocumentAction(ctx, algo.DocumentActionInvokeRequest{
		Reference: "builtin:document.render_document.v1", Phase: "preview", Artifact: baseArtifact,
		Arguments: map[string]any{},
	})
	if err != nil {
		return false, documentUpstreamFailure(status, err)
	}
	edited, status, err := algo.InvokeDocumentAction(ctx, algo.DocumentActionInvokeRequest{
		Reference: "builtin:document.save_document.v1", Phase: "execute", Artifact: editedArtifact,
		Arguments: map[string]any{"base_artifact": json.RawMessage(baseArtifact)},
	})
	if err != nil {
		return false, documentUpstreamFailure(status, err)
	}
	var baseline struct {
		Document json.RawMessage `json:"document"`
	}
	var normalized struct {
		Source json.RawMessage `json:"source_document"`
	}
	var before, after string
	if json.Unmarshal(base.Result, &baseline) != nil || json.Unmarshal(edited.Result, &normalized) != nil ||
		json.Unmarshal(baseline.Document, &before) != nil || json.Unmarshal(normalized.Source, &after) != nil {
		return false, documentFailure("DOCUMENT_ACTION_RESULT_INVALID", 502)
	}
	return strings.TrimRight(before, "\r\n") == strings.TrimRight(after, "\r\n"), nil
}

func SaveDocumentArtifactValue(ctx context.Context, db *gorm.DB, owner, id string, baseRevision int, baseDraft *int64, contentType string, value json.RawMessage, caption *string, draft bool, numbering ...json.RawMessage) (*orm.WorkflowSlotRevision, error) {
	numberingOnly := false
	if len(numbering) > 0 && len(numbering[0]) > 0 {
		request := documentActionRequest{baseRevision: &baseRevision, baseDraftVersion: baseDraft}
		target, err := prepareDocumentAction(ctx, owner, id, request, true)
		if err != nil {
			return nil, err
		}
		edited, problem := document.ReadContent(value, target.content.Schema, func() (bool, error) { return false, nil })
		if problem != nil || edited == nil || edited.Schema != target.content.Schema {
			return nil, documentFailure("DOCUMENT_ACTION_INVALID", 400)
		}
		editedArtifact, _ := json.Marshal(map[string]any{"data": edited.Value})
		baseArtifact, _ := json.Marshal(map[string]any{"data": target.content.Value})
		if target.session.WorkflowID == "writer-workflow" && target.revision.SlotID == "outline_document" && target.content.Representation == "markdown" {
			numberingOnly, err = markdownUnchangedBeforeNumbering(ctx, baseArtifact, editedArtifact)
			if err != nil {
				return nil, err
			}
		}
		reply, status, err := algo.InvokeDocumentAction(ctx, algo.DocumentActionInvokeRequest{Reference: "builtin:document.save_document.v1", Phase: "execute", Artifact: editedArtifact, Arguments: map[string]any{"base_artifact": json.RawMessage(baseArtifact), "numbering_update": numbering[0]}})
		if err != nil {
			return nil, documentUpstreamFailure(status, err)
		}
		var output struct {
			Source json.RawMessage `json:"source_document"`
		}
		if json.Unmarshal(reply.Result, &output) != nil || !validDocumentResult(ctx, &DocumentActionArtifact{ContentType: contentType, Value: output.Source}, target.content.Representation) {
			return nil, documentFailure("DOCUMENT_ACTION_RESULT_INVALID", 502)
		}
		value, _ = json.Marshal(map[string]any{"schema": target.content.Schema, "data": output.Source})
	}
	var result *orm.WorkflowSlotRevision
	err := common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		var current orm.WorkflowSlotRevision
		if err := tx.First(&current, "id = ?", id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return documentFailure("ARTIFACT_NOT_FOUND", 404)
			}
			return err
		}
		session, err := lockArtifactMutationSession(tx, current.SessionID)
		if err != nil {
			return err
		}
		if session.CreateUserID != owner || strings.TrimSpace(owner) == "" || session.Dismissed {
			return documentFailure("ARTIFACT_NOT_FOUND", 404)
		}
		if scope := workflowstore.ConversationScope(ctx); scope != "" && scope != session.ConversationID {
			return documentFailure("ARTIFACT_NOT_FOUND", 404)
		}
		if !workflowstore.DocumentSessionEditable(session) {
			return ErrConflict
		}
		if err := tx.First(&current, "id = ?", id).Error; err != nil {
			return err
		}
		if !current.Selected || current.Validity != "effective" {
			return ErrConflict
		}
		cardinality := "single"
		if current.ListIndex != nil {
			cardinality = "list"
		}
		outlineScope := session.WorkflowID == "writer-workflow" && current.SlotID == "outline_document" && contentType == "text/markdown"
		result, _, _, err = saveHumanArtifactValue(ctx, tx, current.SessionID, current.SlotID, current.Slot, current.StepID, current.Attempt, cardinality, current.ListIndex, contentType, value, caption, &baseRevision, baseDraft, draft, outlineScope, numberingOnly && outlineScope)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// State and its notification commit together. The stream polls this durable
// log as well as accepting in-process wakeups.
func appendSessionStateEvent(tx *gorm.DB, session orm.WorkflowSession, eventType string, payload json.RawMessage) error {
	if eventType == "workflow.patch" || eventType == "workflow.snapshot" {
		var err error
		payload, err = displaystate.Enrich(tx, session, payload)
		if err != nil {
			return err
		}
	}
	return tasktiming.PersistWorkflowEvent(tx, &orm.WorkflowEvent{SessionID: session.ID, OwnerUserID: session.CreateUserID,
		ContractVersion: "workflow.v1", EventType: eventType, EntityID: session.ID,
		StateVersion: session.StateVersion, PayloadJSON: payload, CreatedAt: time.Now().UTC()})
}

// SlotOrderChange identifies a list by stable item IDs, never visual page numbers.
type SlotOrderChange struct {
	SlotID  string `json:"slot_id"`
	Order   []int  `json:"order"`
	Version int    `json:"version"`
}

// ReorderSlots commits linked composite lists together, or rolls all of them back.
func ReorderSlots(ctx context.Context, db *gorm.DB, sessionID string, changes []SlotOrderChange) error {
	changes = append([]SlotOrderChange(nil), changes...)
	sort.Slice(changes, func(i, j int) bool { return changes[i].SlotID < changes[j].SlotID })
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for i, change := range changes {
			if change.SlotID == "" || (i > 0 && changes[i-1].SlotID == change.SlotID) {
				return ErrInvalidOrder
			}
			if err := ReorderSlot(ctx, tx, sessionID, change.SlotID, change.Order, change.Version); err != nil {
				return err
			}
		}
		return nil
	})
}
