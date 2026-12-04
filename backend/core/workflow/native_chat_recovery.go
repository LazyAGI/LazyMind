package workflow

import (
	"context"
	"encoding/json"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/state"
	"lazymind/core/subagent"
	"lazymind/core/workflow/controlstore"
	"lazymind/core/workflow/displaystate"
)

// NativeChatRecovery fences automatic takeover against a newer dispatch or stop.
type NativeChatRecovery struct {
	Token                string `json:"token"`
	HistoryID            string `json:"history_id"`
	SessionID            string `json:"session_id"`
	AttemptID            string `json:"attempt_id"`
	ExpectedStateVersion int64  `json:"expected_state_version"`
}

func inlineChatNeedsRecovery(ctx context.Context, db *gorm.DB, session orm.WorkflowSession) (bool, error) {
	if session.ControllerHost != "lazymind" || session.Dismissed || !nativeRecoverySessionOpen(session) {
		return false, nil
	}
	view, err := displaystate.Read(db.WithContext(ctx), session)
	if err != nil {
		return false, err
	}
	if view.Status != "failed" || (view.Reason != "controller_failed" && view.Reason != "failed" && view.Reason != "execution_failed") {
		return false, nil
	}
	historyID, err := displaystate.ChatHistoryID(session)
	if err != nil {
		return false, err
	}
	var owner orm.ChatHistory
	if err := db.WithContext(ctx).Select("run_status").Where("id=? AND conversation_id=?", historyID, session.ConversationID).Take(&owner).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return false, nil
		}
		return false, err
	}
	if owner.RunStatus != "failed" {
		return false, nil
	}
	if view.Reason != "controller_failed" {
		if session.WorkflowMode != "auto" {
			return false, nil
		}
		projected, err := projectSession(ctx, db, &session)
		if err != nil {
			return false, err
		}
		ready := false
		for _, target := range projected.Projection.Ready {
			if !projected.Projection.Nodes[target].RequiresApproval {
				ready = true
				break
			}
		}
		if !ready {
			return false, nil
		}
	}

	var active int64
	if err := db.WithContext(ctx).Model(&orm.ChatHistory{}).Where("conversation_id = ? AND run_status = ?", session.ConversationID, "generating").Count(&active).Error; err != nil {
		return false, err
	}
	return active == 0, nil
}

// Both terminal events register through this point. A terminal attempt has at
// most one outstanding recovery delivery, regardless of callback ordering.
func startNativeChatRecovery(ctx context.Context, db *gorm.DB, cache state.Store, sessionID string, onSSE func(string, map[string]any)) (bool, error) {
	var recovery NativeChatRecovery
	var pctx *WorkflowChatContext
	err := common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		recovery, pctx = NativeChatRecovery{}, nil
		var session orm.WorkflowSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&session, "id = ?", sessionID).Error; err != nil {
			return err
		}
		eligible, err := inlineChatNeedsRecovery(ctx, tx, session)
		if err != nil || !eligible {
			return err
		}
		var step orm.WorkflowSessionStep
		err = tx.Where("session_id = ? AND validity = ?", sessionID, "effective").Order("created_at DESC, attempt DESC, id DESC").First(&step).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if step.Status != "succeeded" && step.Status != "failed" {
			return nil
		}
		var binding nativeTurnBinding
		if session.ControlBindingJSON != "" {
			if err := json.Unmarshal([]byte(session.ControlBindingJSON), &binding); err != nil {
				return err
			}
		}
		if (binding.RecoveryDelivery != nil && binding.RecoveryDelivery.StateVersion == session.StateVersion) || binding.RecoveredAttemptID == step.ID {
			return nil
		}
		var task orm.SubAgentTask
		if err := tx.First(&task, "id = ? AND conversation_id = ?", step.TaskID, session.ConversationID).Error; err != nil {
			return err
		}
		var params WorkflowStepParams
		if err := json.Unmarshal(task.Params, &params); err != nil {
			return err
		}
		if task.AgentType != "workflow_step" || params.HandOff == nil || *params.HandOff || params.HostedTaskID != "" {
			return nil
		}
		pctx = &WorkflowChatContext{SessionID: sessionID, ConvID: session.ConversationID, WorkflowID: session.WorkflowID, StepID: step.StepID, WorkflowMode: session.WorkflowMode, UserID: session.CreateUserID}
		delivery := newNativeRecoveryDelivery(session, step.ID)
		binding.RecoveryDelivery = &delivery
		if err := saveNativeRecoveryBinding(tx, session.ID, binding); err != nil {
			return err
		}
		recovery = delivery.request(session.ID)

		return nil
	})
	if err != nil || pctx == nil {
		return false, err
	}
	launchNativeRecovery(cache, pctx, recovery, onSSE)
	return true, nil
}

// AdmitNativeChatRecovery runs after Chat admission. Binding the actual new
// history makes live projections and pause ownership follow the replacement.
func AdmitNativeChatRecovery(ctx context.Context, db *gorm.DB, owner, convID, historyID string, recovery NativeChatRecovery) (int64, error) {
	var version int64
	err := common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		var session orm.WorkflowSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND conversation_id = ? AND create_user_id = ?", recovery.SessionID, convID, owner).First(&session).Error; err != nil {
			return err
		}
		if session.Dismissed || session.ControllerHost != "lazymind" || controlstore.Controlled(session) || !nativeRecoverySessionOpen(session) || session.StateVersion != recovery.ExpectedStateVersion {
			return controlstore.Reject("STATE_VERSION_CONFLICT", "workflow changed before Chat recovery")
		}
		var binding nativeTurnBinding
		if session.ControlBindingJSON != "" {
			if err := json.Unmarshal([]byte(session.ControlBindingJSON), &binding); err != nil {
				return err
			}
		}
		delivery := binding.RecoveryDelivery
		if !nativeRecoveryRequestMatches(session, delivery, recovery) || historyID != recovery.HistoryID {
			return controlstore.Reject("INVALID_RECOVERY", "no matching pending Chat recovery")
		}
		bound, err := displaystate.ChatHistoryID(session)
		if err != nil {
			return err
		}
		var previous orm.ChatHistory
		if err := tx.Where("id=? AND conversation_id=?", bound, convID).Take(&previous).Error; err != nil {
			return err
		}
		if previous.RunStatus != "failed" {
			return controlstore.Reject("INVALID_RECOVERY", "previous controller is not failed")
		}

		var active int64
		if err := tx.Model(&orm.ChatHistory{}).Where("conversation_id = ? AND run_status = ? AND id <> ?", convID, "generating", historyID).Count(&active).Error; err != nil {
			return err
		}
		if active != 0 {
			return controlstore.Reject("INVALID_RECOVERY", "another Chat already owns continuation")
		}
		if err := tx.Model(&orm.ChatHistory{}).Where("id = ? AND conversation_id = ? AND run_status = ?", historyID, convID, "generating").Count(&active).Error; err != nil {
			return err
		}
		if active != 1 {
			return controlstore.Reject("INVALID_RECOVERY", "replacement Chat has not been admitted")
		}
		binding.HistoryID, binding.RecoveredAttemptID = historyID, recovery.AttemptID
		binding.RecoveryDelivery.Admitted = true
		binding.RecoveryDelivery.StateVersion = session.StateVersion + 1
		encoded, err := json.Marshal(binding)
		if err != nil {
			return err
		}
		session.StateVersion++
		session.Status = SessionStatusActive
		session.ControlBindingJSON = string(encoded)
		if err := tx.Model(&session).Updates(map[string]any{"control_binding_json": session.ControlBindingJSON, "state_version": session.StateVersion, "status": session.Status}).Error; err != nil {
			return err
		}
		version = session.StateVersion
		return appendSessionStateEvent(tx, session, "workflow.patch", json.RawMessage(`{"status":"active"}`))
	})
	return version, err
}

// A child can finish just before its Chat failure is committed. Checking from
// the Chat terminal path closes that ordering gap without polling or retries.
func RecoverNativeChatAfterFailure(ctx context.Context, db *gorm.DB, cache state.Store, convID, historyID string) error {
	var sessions []orm.WorkflowSession
	if err := db.WithContext(ctx).Where("conversation_id = ? AND controller_host = ? AND status IN ? AND dismissed = false", convID, "lazymind", []string{SessionStatusActive, SessionStatusFailed}).Find(&sessions).Error; err != nil {
		return err
	}
	for _, session := range sessions {
		bound, err := displaystate.ChatHistoryID(session)
		if err != nil {
			return err
		}
		if bound != historyID {
			continue
		}
		onSSE := func(kind string, payload map[string]any) {
			if subagent.EventHooks != nil {
				subagent.EventHooks.CallConversationEvent(context.Background(), cache, convID, "", kind, payload)
			}
		}
		if _, err := startNativeChatRecovery(ctx, db, cache, session.ID, onSSE); err != nil {
			return err
		}
	}
	return nil
}
