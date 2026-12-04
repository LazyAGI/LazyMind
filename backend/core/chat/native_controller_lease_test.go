package chat

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"lazymind/core/common/orm"
	"lazymind/core/state"
	corestore "lazymind/core/store"
)

func nativeLeaseFixture(t *testing.T) (*orm.DB, state.Store, orm.WorkflowSession) {
	t.Helper()
	db := newChatExecutionTestDB(t)
	cache := newRunDecisionTestStore(t)
	corestore.Init(db.DB, nil, cache)
	t.Cleanup(func() { corestore.Init(nil, nil, nil) })
	for _, value := range []any{&orm.Conversation{ID: "lease-conversation", BaseModel: orm.BaseModel{CreateUserID: "owner"}}, &orm.ChatHistory{ID: "lease-history", ConversationID: "lease-conversation", RunID: "lease-run", RunStatus: "generating", Seq: 1}} {
		if err := db.Create(value).Error; err != nil {
			t.Fatal(err)
		}
	}
	s := orm.WorkflowSession{ID: "lease-session", ConversationID: "lease-conversation", ControllerHost: "lazymind", Status: "active", TriggerHistoryID: "lease-history", CreateUserID: "owner"}
	if err := setChatRuntimeStatus(t.Context(), cache, s.ConversationID, s.TriggerHistoryID, "generating", "", "lease-run", nil); err != nil {
		t.Fatal(err)
	}
	if err := renewNativeControllerLease(t.Context(), cache, s.ConversationID, s.TriggerHistoryID, "lease-run", true); err != nil {
		t.Fatal(err)
	}
	return db, cache, s
}
func expireNativeLease(t *testing.T, cache state.Store, s orm.WorkflowSession) {
	t.Helper()
	raw, _ := json.Marshal(time.Now().Add(-time.Second).UnixMilli())
	if err := cache.Set(t.Context(), nativeControllerLeaseKey(s.ConversationID, s.TriggerHistoryID, "lease-run"), raw, 0); err != nil {
		t.Fatal(err)
	}
}
func TestNativeControllerLiveLeaseNeverTakenOver(t *testing.T) {
	db, cache, s := nativeLeaseFixture(t)
	if err := ReconcileNativeWorkflowController(t.Context(), db.DB, cache, s); err != nil {
		t.Fatal(err)
	}
	var h orm.ChatHistory
	db.First(&h, "id=?", s.TriggerHistoryID)
	if h.RunStatus != "generating" {
		t.Fatal("live owner was revoked")
	}
	if err := setChatRuntimeStatus(t.Context(), cache, s.ConversationID, s.TriggerHistoryID, "generating", "progress", "lease-run", nil); err != nil {
		t.Fatal(err)
	}
	if err := renewNativeControllerLease(t.Context(), cache, s.ConversationID, s.TriggerHistoryID, "lease-run", false); err != nil {
		t.Fatal("progress lost lease", err)
	}
}
func TestNativeControllerExpiredLeaseFencesOldRunAndReplays(t *testing.T) {
	db, cache, s := nativeLeaseFixture(t)
	expireNativeLease(t, cache, s)
	for range 2 {
		if err := ReconcileNativeWorkflowController(t.Context(), db.DB, cache, s); err != nil {
			t.Fatal(err)
		}
	}
	var h orm.ChatHistory
	db.First(&h, "id=?", s.TriggerHistoryID)
	if h.RunStatus != "failed" {
		t.Fatalf("orphan not settled: %+v", h)
	}
	if err := renewNativeControllerLease(t.Context(), cache, s.ConversationID, s.TriggerHistoryID, "lease-run", false); err == nil {
		t.Fatal("expired owner renewed after revocation")
	}
	winner := resolveRunTerminal(t.Context(), cache, s.ConversationID, s.TriggerHistoryID, "lease-run", &RunTerminal{Status: "completed"}, "late-success")
	if winner.Code != "native_controller_lost" || winner.Status != "failed" {
		t.Fatalf("late success replaced decision: %+v", winner)
	}
	if updated, err := updateOwnedChatHistory(t.Context(), db.DB, s.TriggerHistoryID, "lease-run", map[string]any{"run_status": "generating"}); err != nil || updated {
		t.Fatalf("late progress resurrected run: %t %v", updated, err)
	}
}
func TestNativeControllerRecoveryPreservesUserCancelAndNewRun(t *testing.T) {
	for _, scenario := range []string{"cancel", "new-run", "stopped", "untracked"} {
		t.Run(scenario, func(t *testing.T) {
			db, cache, s := nativeLeaseFixture(t)
			expireNativeLease(t, cache, s)
			switch scenario {
			case "cancel":
				if _, err := claimUserCancelDecision(t.Context(), cache, s.ConversationID, s.TriggerHistoryID, "lease-run"); err != nil {
					t.Fatal(err)
				}
			case "new-run":
				if err := claimChatHistoryRun(t.Context(), db.DB, s.TriggerHistoryID, "new-run"); err != nil {
					t.Fatal(err)
				}
				if err := setChatRuntimeStatus(t.Context(), cache, s.ConversationID, s.TriggerHistoryID, "generating", "", "new-run", nil); err != nil {
					t.Fatal(err)
				}
				if err := renewNativeControllerLease(t.Context(), cache, s.ConversationID, s.TriggerHistoryID, "new-run", true); err != nil {
					t.Fatal(err)
				}
			case "stopped":
				s.Status = "stopped"
			case "untracked":
				if err := cache.Del(t.Context(), nativeControllerLeaseKey(s.ConversationID, s.TriggerHistoryID, "lease-run")); err != nil {
					t.Fatal(err)
				}
			}
			err := ReconcileNativeWorkflowController(t.Context(), db.DB, cache, s)
			if scenario == "untracked" {
				if err == nil {
					t.Fatal("missing evidence authorized takeover")
				}
			} else if err != nil {
				t.Fatal(err)
			}
			var h orm.ChatHistory
			db.First(&h, "id=?", s.TriggerHistoryID)
			want := "generating"
			if scenario == "cancel" {
				want = "cancelled"
			}
			if h.RunStatus != want {
				t.Fatalf("%s: got %s", scenario, h.RunStatus)
			}
		})
	}
}
func TestNativeControllerCannotReviveExpiredLease(t *testing.T) {
	_, cache, s := nativeLeaseFixture(t)
	expireNativeLease(t, cache, s)
	if err := renewNativeControllerLease(t.Context(), cache, s.ConversationID, s.TriggerHistoryID, "lease-run", false); err == nil {
		t.Fatal("revived expired lease")
	}
}
func TestNativeControllerLeaseStopsWithOwner(t *testing.T) {
	_, cache, s := nativeLeaseFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stop, err := startNativeControllerLease(ctx, cache, s.ConversationID, s.TriggerHistoryID, "lease-run", cancel)
	if err != nil {
		t.Fatal(err)
	}
	stop()
}

func TestNativeControllerRevocationDecisionSurvivesInterruptedPersistence(t *testing.T) {
	db, cache, s := nativeLeaseFixture(t)
	expireNativeLease(t, cache, s)
	// A previous recovery fenced the run, then exited before updating history.
	_, _, err := claimRunDecision(t.Context(), cache, s.ConversationID, s.TriggerHistoryID, "lease-run", runDecision{Kind: runDecisionTerminal, Source: "controller_recovery", Terminal: &RunTerminal{Status: "failed", Reason: "runtime_failure", Code: "native_controller_lost"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := ReconcileNativeWorkflowController(t.Context(), db.DB, cache, s); err != nil {
		t.Fatal(err)
	}
	var h orm.ChatHistory
	db.First(&h, "id=?", s.TriggerHistoryID)
	if h.RunStatus != "failed" {
		t.Fatal("durable decision was not projected to history")
	}
	st, err := getChatStatus(t.Context(), cache, s.ConversationID, s.TriggerHistoryID)
	if err != nil || st.Status != "failed" {
		t.Fatalf("state projection: %+v %v", st, err)
	}
}

func TestNativeControllerConcurrentReconciliation(t *testing.T) {
	db, cache, s := nativeLeaseFixture(t)
	expireNativeLease(t, cache, s)
	errors := make(chan error, 2)
	for range 2 {
		go func() { errors <- ReconcileNativeWorkflowController(t.Context(), db.DB, cache, s) }()
	}
	for range 2 {
		if err := <-errors; err != nil {
			t.Fatal(err)
		}
	}
	var count int64
	db.Model(&orm.ChatHistory{}).Count(&count)
	if count != 1 {
		t.Fatal("reconciliation created a duplicate Chat")
	}
	if err := renewNativeControllerLease(t.Context(), cache, s.ConversationID, s.TriggerHistoryID, "lease-run", false); err == nil {
		t.Fatal("old owner revived")
	}
}

func TestNativeControllerRecoveryAfterDisplayCacheExpires(t *testing.T) {
	db, cache, s := nativeLeaseFixture(t)
	expireNativeLease(t, cache, s)
	if err := cache.Del(t.Context(), chatStatusKey(s.ConversationID)); err != nil {
		t.Fatal(err)
	}
	if err := ReconcileNativeWorkflowController(t.Context(), db.DB, cache, s); err != nil {
		t.Fatal(err)
	}
	var h orm.ChatHistory
	db.First(&h, "id=?", s.TriggerHistoryID)
	if h.RunStatus != "failed" {
		t.Fatal("expired display cache blocked recovery")
	}
	if exists, err := cache.Exists(t.Context(), nativeControllerLeaseKey(s.ConversationID, s.TriggerHistoryID, "lease-run")); err != nil || exists {
		t.Fatalf("terminal lease not cleaned: %v %v", exists, err)
	}
}

func TestNativeControllerCleanupRequiresDurableTerminal(t *testing.T) {
	db, cache, s := nativeLeaseFixture(t)
	finishRegisteredChatRun(t.Context(), cache, s.ConversationID, s.TriggerHistoryID, "lease-run")
	key := nativeControllerLeaseKey(s.ConversationID, s.TriggerHistoryID, "lease-run")
	if exists, err := cache.Exists(t.Context(), key); err != nil || !exists {
		t.Fatal("lost recovery evidence before terminal persistence", err)
	}
	if _, err := updateOwnedChatHistory(t.Context(), db.DB, s.TriggerHistoryID, "lease-run", map[string]any{"run_status": "completed"}); err != nil {
		t.Fatal(err)
	}
	finishRegisteredChatRun(t.Context(), cache, s.ConversationID, s.TriggerHistoryID, "lease-run")
	if exists, err := cache.Exists(t.Context(), key); err != nil || exists {
		t.Fatal("retained terminal lease", err)
	}
}

func TestNativeControllerHeartbeatKeepsIdleDisplayStateAlive(t *testing.T) {
	_, cache, s := nativeLeaseFixture(t)
	status, err := getChatStatus(t.Context(), cache, s.ConversationID, s.TriggerHistoryID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	// Let the display entry approach expiry without any model/tool progress.
	if err := cache.HSet(t.Context(), chatStatusKey(s.ConversationID), map[string]any{s.TriggerHistoryID: string(raw)}, 100*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if err := renewNativeControllerLease(t.Context(), cache, s.ConversationID, s.TriggerHistoryID, "lease-run", false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if err := renewNativeControllerLease(t.Context(), cache, s.ConversationID, s.TriggerHistoryID, "lease-run", false); err != nil {
		t.Fatal("live controller was limited by idle display expiry", err)
	}
}

func TestNativeControllerRecoveryBeforeHeartbeatRegistration(t *testing.T) {
	for _, scenario := range []string{"expired", "live", "admitted", "superseded", "other history"} {
		t.Run(scenario, func(t *testing.T) {
			db, cache, s := nativeLeaseFixture(t)
			if err := cache.Del(t.Context(), nativeControllerLeaseKey(s.ConversationID, s.TriggerHistoryID, "lease-run")); err != nil {
				t.Fatal(err)
			}
			until := time.Now().Add(-time.Minute)
			if scenario == "live" {
				until = time.Now().Add(time.Minute)
			}
			history := s.TriggerHistoryID
			if scenario == "other history" {
				history = "unrelated"
			}
			raw, err := json.Marshal(map[string]any{"chat_history_id": s.TriggerHistoryID, "recovery_delivery": map[string]any{"token": "pending", "history_id": history, "state_version": s.StateVersion, "lease_expires_at": until, "admitted": scenario == "admitted"}})
			if err != nil {
				t.Fatal(err)
			}
			s.ControlBindingJSON = string(raw)
			if scenario == "superseded" {
				s.StateVersion++
			}
			err = ReconcileNativeWorkflowController(t.Context(), db.DB, cache, s)
			if (err == nil) != (scenario == "expired") {
				t.Fatalf("unexpected reconciliation: %v", err)
			}
			var h orm.ChatHistory
			if err := db.First(&h, "id=?", s.TriggerHistoryID).Error; err != nil {
				t.Fatal(err)
			}
			want := "generating"
			if scenario == "expired" {
				want = "failed"
			}
			if h.RunStatus != want {
				t.Fatalf("got %s want %s", h.RunStatus, want)
			}
		})
	}
}

func TestNativeControllerHeartbeatRecoversWithinConfirmedLease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		calls := 0
		result := make(chan error, 1)
		go func() {
			result <- maintainNativeControllerLease(ctx, "run", time.Now().Add(nativeControllerLeaseTTL), func(updateCtx context.Context) error {
				calls++
				if calls == 1 {
					<-updateCtx.Done()
					return updateCtx.Err()
				}
				return nil
			})
		}()
		time.Sleep(20 * time.Second)
		synctest.Wait()
		select {
		case err := <-result:
			t.Fatalf("temporary timeout ended a valid lease: %v", err)
		default:
		}
		// Successful heartbeats must carry execution past the original deadline.
		time.Sleep(2 * nativeControllerLeaseTTL)
		synctest.Wait()
		if calls < 3 {
			t.Fatalf("heartbeat did not recover: calls=%d", calls)
		}
		cancel()
		if err := <-result; !errors.Is(err, context.Canceled) {
			t.Fatalf("live controller terminated before cancellation: %v", err)
		}
	})
}

func TestNativeControllerHeartbeatTimeoutCannotExtendLease(t *testing.T) {
	for _, remaining := range []time.Duration{nativeControllerLeaseTTL, 18 * time.Second} {
		t.Run(remaining.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := time.Now()
				calls := 0
				err := maintainNativeControllerLease(t.Context(), "run", started.Add(remaining), func(ctx context.Context) error {
					calls++
					<-ctx.Done()
					return ctx.Err()
				})
				if err == nil || calls == 0 || time.Since(started) != remaining {
					t.Fatalf("lease deadline not enforced: elapsed=%v calls=%d err=%v", time.Since(started), calls, err)
				}
			})
		})
	}
}

func TestNativeControllerHeartbeatRejectsLostOwnershipImmediately(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		lost := errors.New("native controller no longer owns this run")
		err := maintainNativeControllerLease(t.Context(), "run", started.Add(nativeControllerLeaseTTL), func(context.Context) error { return lost })
		if !errors.Is(err, lost) || time.Since(started) != 15*time.Second {
			t.Fatalf("ownership rejection was retried: elapsed=%v err=%v", time.Since(started), err)
		}
	})
}
