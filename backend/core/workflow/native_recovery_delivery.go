package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/log"
	"lazymind/core/state"
	"lazymind/core/subagent"
	"lazymind/core/workflow/controlstore"
)

const nativeRecoveryDeliveryLease = 90 * time.Second

// This outbox lives in the session's existing controller binding. Registering
// delivery is not execution: it does not advance StateVersion or spend budget.
// Only admission acknowledges it and binds the replacement history atomically.
type nativeRecoveryDelivery struct {
	Token          string    `json:"token"`
	AttemptID      string    `json:"attempt_id"`
	HistoryID      string    `json:"history_id"`
	StateVersion   int64     `json:"state_version"`
	LeaseExpiresAt time.Time `json:"lease_expires_at"`
	Admitted       bool      `json:"admitted"`
}

// A failed attempt can leave independent targets ready. Only admission changes
// that execution state back to active; reservation keeps the failure visible.
func nativeRecoverySessionOpen(s orm.WorkflowSession) bool {
	return s.Status == SessionStatusActive || s.Status == SessionStatusFailed
}

func newNativeRecoveryDelivery(s orm.WorkflowSession, attempt string) nativeRecoveryDelivery {
	return nativeRecoveryDelivery{Token: uuid.NewString(), AttemptID: attempt, HistoryID: common.GeneratePrefixedID("h_", 36), StateVersion: s.StateVersion, LeaseExpiresAt: time.Now().UTC().Add(nativeRecoveryDeliveryLease)}
}
func (d nativeRecoveryDelivery) request(session string) NativeChatRecovery {
	return NativeChatRecovery{Token: d.Token, HistoryID: d.HistoryID, SessionID: session, AttemptID: d.AttemptID, ExpectedStateVersion: d.StateVersion}
}
func saveNativeRecoveryBinding(tx *gorm.DB, session string, binding nativeTurnBinding) error {
	raw, err := json.Marshal(binding)
	if err != nil {
		return err
	}
	return tx.Model(&orm.WorkflowSession{}).Where("id=?", session).Update("control_binding_json", string(raw)).Error
}
func nativeRecoveryRequestMatches(s orm.WorkflowSession, d *nativeRecoveryDelivery, r NativeChatRecovery) bool {
	return d != nil && !d.Admitted && r.Token != "" && d.Token == r.Token && d.HistoryID == r.HistoryID && d.AttemptID == r.AttemptID && d.StateVersion == r.ExpectedStateVersion && s.StateVersion == d.StateVersion && d.LeaseExpiresAt.After(time.Now())
}

// Validate before creating a Chat history; admission checks again under lock.
func ValidateNativeRecoveryRequest(ctx context.Context, db *gorm.DB, owner, conversation string, r NativeChatRecovery) error {
	var s orm.WorkflowSession
	if err := db.WithContext(ctx).Where("id=? AND conversation_id=? AND create_user_id=?", r.SessionID, conversation, owner).Take(&s).Error; err != nil {
		return err
	}
	var b nativeTurnBinding
	if err := json.Unmarshal([]byte(s.ControlBindingJSON), &b); err != nil {
		return err
	}
	if s.Dismissed || !nativeRecoverySessionOpen(s) || s.ControllerHost != "lazymind" || controlstore.Controlled(s) || !nativeRecoveryRequestMatches(s, b.RecoveryDelivery, r) {
		return controlstore.Reject("INVALID_RECOVERY", "no matching pending Chat recovery")
	}
	return nil
}

func launchNativeRecovery(cache state.Store, pctx *WorkflowChatContext, r NativeChatRecovery, onSSE func(string, map[string]any)) {
	go func() {
		finish := beginDriverActivity(cache, pctx.ConvID, pctx.SessionID)
		defer finish()
		triggerNextChatTurn(pctx.ConvID, pctx.SessionID, pctx.WorkflowID, pctx.StepID, pctx.WorkflowMode, pctx.UserID,
			"上一次主对话意外中断。读取当前工作流状态，保留已有产物和步骤执行事实；继续就绪步骤或已获准的重跑，不要重复执行已完成步骤，遵守审批和用户输入要求。",
			func() {
				finish()
				if onSSE != nil {
					onSSE("auto_chat_started", map[string]any{"session_id": pctx.SessionID, "conversation_id": pctx.ConvID})
				}
			}, "auto_continue", r)
		// The receiver owns terminal cleanup. A failed/unsent request remains in the
		// durable outbox until its lease can be reclaimed; never mark the run failed.
	}()
}

func StartNativeRecoveryDelivery(ctx context.Context, db *gorm.DB, cache state.Store, reconcile func(context.Context, orm.WorkflowSession) error) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			if err := recoverNativeRecoveryDeliveries(ctx, db, cache, reconcile); err != nil && ctx.Err() == nil {
				log.Logger.Warn().Err(err).Msg("native Chat recovery delivery failed")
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

func recoverNativeRecoveryDeliveries(ctx context.Context, db *gorm.DB, cache state.Store, reconcile func(context.Context, orm.WorkflowSession) error) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// Portable across SQLite/PostgreSQL. Page through all outstanding bindings,
	// so live owners in the first page cannot starve later expired deliveries.
	cursor := ""
	var failures []error
	for {
		var sessions []orm.WorkflowSession
		if err := db.WithContext(ctx).Where("id > ? AND controller_host=? AND control_binding_json LIKE ?", cursor, "lazymind", `%"recovery_delivery":%`).Order("id").Limit(32).Find(&sessions).Error; err != nil {
			return errors.Join(append(failures, err)...)
		}
		for _, s := range sessions {
			cursor = s.ID
			if err := retryNativeRecoveryDelivery(ctx, db, cache, s, reconcile); err != nil {
				failures = append(failures, fmt.Errorf("deliver native workflow recovery for session %s: %w", s.ID, err))
			}
		}
		if len(sessions) < 32 {
			return errors.Join(failures...)
		}
	}
}

func retryNativeRecoveryDelivery(ctx context.Context, db *gorm.DB, cache state.Store, observed orm.WorkflowSession, reconcile func(context.Context, orm.WorkflowSession) error) error {
	var binding nativeTurnBinding
	if err := json.Unmarshal([]byte(observed.ControlBindingJSON), &binding); err != nil {
		return err
	}
	pending := binding.RecoveryDelivery
	if pending == nil {
		return nil
	}
	superseded := observed.StateVersion != pending.StateVersion || observed.Dismissed || !nativeRecoverySessionOpen(observed)
	if !superseded && pending.LeaseExpiresAt.After(time.Now()) {
		return nil
	}
	// The process may have exited after history registration but before admission.
	// Reconcile that exact provisional history too; never sweep another user turn.
	if !superseded {
		var count int64
		if err := db.WithContext(ctx).Model(&orm.ChatHistory{}).Where("id=? AND conversation_id=?", pending.HistoryID, observed.ConversationID).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			candidate := observed
			provisional := binding
			provisional.HistoryID = pending.HistoryID
			raw, _ := json.Marshal(provisional)
			candidate.ControlBindingJSON = string(raw)
			if err := reconcile(ctx, candidate); err != nil {
				return err
			}
		}
	}
	var request NativeChatRecovery
	var pctx *WorkflowChatContext
	err := common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		pctx = nil
		var s orm.WorkflowSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&s, "id=?", observed.ID).Error; err != nil {
			return err
		}
		var b nativeTurnBinding
		if err := json.Unmarshal([]byte(s.ControlBindingJSON), &b); err != nil {
			return err
		}
		d := b.RecoveryDelivery
		if d == nil || d.Token != pending.Token {
			return nil
		}
		clear := func() error { b.RecoveryDelivery = nil; return saveNativeRecoveryBinding(tx, s.ID, b) }
		if s.StateVersion != d.StateVersion || s.Dismissed || !nativeRecoverySessionOpen(s) {
			return clear()
		}
		if d.LeaseExpiresAt.After(time.Now()) {
			return nil
		}
		var candidate orm.ChatHistory
		err := tx.Where("id=? AND conversation_id=?", d.HistoryID, s.ConversationID).Take(&candidate).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			if candidate.RunStatus == "generating" {
				return nil
			}
			if candidate.RunStatus == "cancelled" || candidate.RunStatus == "completed" {
				return clear()
			}
		}
		eligible, err := inlineChatNeedsRecovery(ctx, tx, s)
		if err != nil {
			return err
		}
		if !eligible {
			return clear()
		}
		var step orm.WorkflowSessionStep
		if err := tx.Where("id=? AND session_id=? AND validity='effective'", d.AttemptID, s.ID).Take(&step).Error; err != nil {
			return err
		}
		next := newNativeRecoveryDelivery(s, step.ID)
		b.RecoveryDelivery = &next
		if err := saveNativeRecoveryBinding(tx, s.ID, b); err != nil {
			return err
		}
		request = next.request(s.ID)
		pctx = loadWorkflowChatContextFromDB(ctx, tx, step.TaskID)
		if pctx == nil {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
	if err != nil {
		return err
	}
	if pctx != nil {
		launchNativeRecovery(cache, pctx, request, func(kind string, payload map[string]any) {
			if subagent.EventHooks != nil {
				subagent.EventHooks.CallConversationEvent(context.Background(), cache, pctx.ConvID, "", kind, payload)
			}
		})
	}
	return nil
}

// An expired, unacknowledged registration cannot enter model execution. Its
// delivery lease also fences a crash before the Chat heartbeat was first stored.
func NativeRecoveryRegistrationExpired(s orm.WorkflowSession, historyID string) (bool, error) {
	var b nativeTurnBinding
	if s.ControlBindingJSON == "" {
		return false, nil
	}
	if err := json.Unmarshal([]byte(s.ControlBindingJSON), &b); err != nil {
		return false, err
	}
	d := b.RecoveryDelivery
	return d != nil && !d.Admitted && d.HistoryID == historyID && d.StateVersion == s.StateVersion && !d.LeaseExpiresAt.After(time.Now()), nil
}
