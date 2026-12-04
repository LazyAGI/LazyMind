package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/log"
	"lazymind/core/state"
	"lazymind/core/store"
	"lazymind/core/workflow"
	"lazymind/core/workflow/displaystate"
)

const nativeControllerLeaseTTL = 90 * time.Second

func nativeControllerLeaseKey(conversation, history, run string) string {
	return fmt.Sprintf("rag/chat/controller-lease:%s:%s:%s", conversation, history, run)
}

func readNativeControllerLease(ctx context.Context, cache state.Store, conversation, history, run string) (int64, error) {
	raw, err := cache.Get(ctx, nativeControllerLeaseKey(conversation, history, run))
	if err != nil {
		return 0, err
	}
	var until int64
	if err := json.Unmarshal(raw, &until); err != nil {
		return 0, err
	}
	if until <= 0 {
		return 0, fmt.Errorf("invalid native controller lease")
	}
	return until, nil
}

// Retain expired evidence across outages, independently of the display cache.
// Only a durable terminal or a different durable owner permits its removal.
func cleanupNativeControllerLease(ctx context.Context, cache state.Store, conversation, history, run string) error {
	db := store.DB()
	if db == nil || cache == nil {
		return nil
	}
	exists, err := cache.Exists(ctx, nativeControllerLeaseKey(conversation, history, run))
	if err != nil || !exists {
		return err
	}
	var h orm.ChatHistory
	if err := db.WithContext(ctx).Select("run_id", "run_status").Where("id=? AND conversation_id=?", history, conversation).Take(&h).Error; err != nil {
		return err
	}
	if h.RunID == run && !terminalHistoryStatus(h.RunStatus) {
		return nil
	}
	return cache.Del(ctx, nativeControllerLeaseKey(conversation, history, run))
}

// The lease belongs to a specific Chat run, not to model progress. A long tool
// call still has a live controller. Renewal and revocation share the run lock.
func renewNativeControllerLease(ctx context.Context, cache state.Store, conversation, history, run string, initial bool) error {
	return withChatRunUpdate(ctx, conversation, func() error {
		current, err := getChatStatus(ctx, cache, conversation, history)
		if err != nil {
			return err
		}
		if current.RunID != run || current.Status != "generating" || current.RunTerminal != nil {
			return fmt.Errorf("native controller no longer owns this run")
		}
		decided, err := cache.Exists(ctx, runDecisionKey(conversation, history, run))
		if err != nil {
			return err
		}
		if decided {
			return fmt.Errorf("native controller run has ended")
		}
		now := time.Now()
		if !initial {
			until, err := readNativeControllerLease(ctx, cache, conversation, history, run)
			if err != nil {
				return err
			}
			if until <= now.UnixMilli() {
				return fmt.Errorf("native controller lease expired")
			}
		}
		raw, err := json.Marshal(now.Add(nativeControllerLeaseTTL).UnixMilli())
		if err != nil {
			return err
		}
		if err := cache.Set(ctx, nativeControllerLeaseKey(conversation, history, run), raw, 0); err != nil {
			return err
		}
		// Keep the live owner's display state alive even during a long model/tool
		// call with no progress. Expired recovery evidence lives separately.
		status, err := json.Marshal(current)
		if err != nil {
			return err
		}
		return cache.HSet(ctx, chatStatusKey(conversation), map[string]any{history: string(status)}, chatCacheExpireTime)
	})
}

// A timed-out renewal is not proof of lost ownership while the last confirmed
// lease is still valid. Retry on the heartbeat cadence, bounded by that lease;
// expired leases and explicit ownership rejection still stop the controller.
func maintainNativeControllerLease(ctx context.Context, run string, validUntil time.Time, renew func(context.Context) error) error {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	expiry := time.NewTimer(time.Until(validUntil))
	defer expiry.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-expiry.C:
			return fmt.Errorf("native controller lease expired")
		case <-ticker.C:
			started := time.Now()
			deadline := started.Add(terminalWriteTimeout)
			if validUntil.Before(deadline) {
				deadline = validUntil
			}
			updateCtx, cancel := context.WithDeadline(ctx, deadline)
			err := renew(updateCtx)
			cancel()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				if errors.Is(err, context.DeadlineExceeded) && time.Now().Before(validUntil) {
					log.Logger.Warn().Err(err).Str("run_id", run).Time("lease_valid_until", validUntil).
						Msg("native controller renewal timed out within valid lease")
					continue
				}
				return err
			}
			// Renewal writes its deadline after entering the run lock. Using the
			// call's start is conservative and never extends an unconfirmed lease.
			validUntil = started.Add(nativeControllerLeaseTTL)
			expiry.Reset(time.Until(validUntil))
		}
	}
}

func startNativeControllerLease(ctx context.Context, cache state.Store, conversation, history, run string, cancelRun context.CancelFunc) (func(), error) {
	started := time.Now()
	if err := renewNativeControllerLease(ctx, cache, conversation, history, run, true); err != nil {
		return nil, err
	}
	leaseCtx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := maintainNativeControllerLease(leaseCtx, run, started.Add(nativeControllerLeaseTTL), func(updateCtx context.Context) error {
			return renewNativeControllerLease(updateCtx, cache, conversation, history, run, false)
		})
		if leaseCtx.Err() != nil {
			return
		}
		log.Logger.Error().Err(err).Str("run_id", run).Msg("native controller lease lost")
		terminalCtx, finish := terminalWriteContext(ctx)
		resolveRunTerminal(terminalCtx, cache, conversation, history, run, &RunTerminal{Status: "failed", Reason: "runtime_failure", Code: "native_controller_lease_lost"}, "controller_lease")
		finish()
		cancelRun()
	}()
	return func() { stop(); <-done }, nil
}

// ReconcileNativeWorkflowController is called only for the fenced, interrupted
// assessment's selected native session. It never sweeps unrelated Chat runs or
// infers death from an old message timestamp. Legacy/unavailable lease evidence
// cannot authorize takeover. The run decision fences late terminal writers.
func ReconcileNativeWorkflowController(ctx context.Context, db *gorm.DB, cache state.Store, session orm.WorkflowSession) error {
	if session.ControllerHost != "lazymind" || session.Dismissed || session.Status == "stopped" || session.Status == "pausing" {
		return nil
	}
	historyID, err := displaystate.ChatHistoryID(session)
	if err != nil || historyID == "" {
		return err
	}
	var history orm.ChatHistory
	if err := db.WithContext(ctx).Where("id=? AND conversation_id=?", historyID, session.ConversationID).First(&history).Error; err != nil {
		return err
	}
	if history.RunStatus != "generating" {
		return nil
	}
	if cache == nil {
		return fmt.Errorf("native controller lease store unavailable")
	}
	var terminal *RunTerminal
	err = withChatRunUpdate(ctx, session.ConversationID, func() error {
		current, err := getChatStatus(ctx, cache, session.ConversationID, historyID)
		if err != nil && !state.IsMissing(err) {
			return err
		}
		if err == nil && current.RunID != history.RunID {
			return fmt.Errorf("native controller run changed during recovery")
		}
		// A previous recovery may have committed the state decision before its DB
		// write failed. Replay that exact decision instead of requiring a new lease.
		raw, err := cache.Get(ctx, runDecisionKey(session.ConversationID, historyID, history.RunID))
		if err == nil {
			var decision runDecision
			if err := json.Unmarshal(raw, &decision); err != nil {
				return err
			}
			if decision.Kind == runDecisionUserCancel {
				terminal = &RunTerminal{Status: "cancelled", Reason: "user_cancelled"}
				return nil
			}
			terminal = decision.Terminal
			return nil
		}
		if !state.IsMissing(err) {
			return err
		}
		until, err := readNativeControllerLease(ctx, cache, session.ConversationID, historyID, history.RunID)
		if state.IsMissing(err) {
			// Recovery has a durable pre-admission lease. Its expiry is proof
			// of lost ownership even if the process died before heartbeat setup.
			expired, registrationErr := workflow.NativeRecoveryRegistrationExpired(session, historyID)
			if registrationErr != nil {
				return registrationErr
			}
			if expired {
				err = nil
			}
		}
		if err != nil {
			return fmt.Errorf("native controller lease evidence: %w", err)
		}
		if until > time.Now().UnixMilli() {
			return nil
		}
		decision, _, err := claimRunDecisionLocked(ctx, cache, session.ConversationID, historyID, history.RunID, runDecision{Kind: runDecisionTerminal, Source: "controller_recovery", Terminal: &RunTerminal{Status: "failed", Reason: "runtime_failure", Code: "native_controller_lost", PartialOutput: history.Result != ""}})
		if err != nil {
			return err
		}
		terminal = decision.Terminal
		return nil
	})
	if err != nil || terminal == nil {
		return err
	}
	if _, err := updateOwnedChatHistory(ctx, db, history.ID, history.RunID, map[string]any{"run_status": terminal.Status, "run_terminal": terminalJSON(terminal), "update_time": time.Now().UTC()}); err != nil {
		return err
	}
	if err := setChatRuntimeStatus(ctx, cache, session.ConversationID, history.ID, terminal.Status, history.Result, history.RunID, terminal); err != nil {
		return err
	}
	return cleanupNativeControllerLease(ctx, cache, session.ConversationID, history.ID, history.RunID)
}
