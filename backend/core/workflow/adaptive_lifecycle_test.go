package workflow

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/modelconfig"
)

func TestAdaptiveHistoricalStopDoesNotOverrideRecovery(t *testing.T) {
	for _, recovered := range []bool{false, true} {
		name := "still_stopped"
		if recovered {
			name = "recovered"
		}
		t.Run(name, func(t *testing.T) {
			db, s := adaptiveEvaluatorFixture(t)
			// PostgreSQL stores timestamps at microsecond precision. Keep the
			// fixture exactly representable in both supported databases.
			stopped := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
			if err := db.Model(&s).Updates(map[string]any{"last_stopped_at": stopped, "status": SessionStatusWaiting}).Error; err != nil {
				t.Fatal(err)
			}
			if _, err := ensureAdaptiveRun(db, s); err != nil {
				t.Fatal(err)
			}
			if recovered {
				if _, err := CreateSessionStep(t.Context(), db, s.ID, "b", "recovered-b", 1); err != nil {
					t.Fatal(err)
				}
				if err := UpdateStepStatus(t.Context(), db, "recovered-b", "succeeded"); err != nil {
					t.Fatal(err)
				}
				if err := db.Model(&s).Update("status", SessionStatusCompleted).Error; err != nil {
					t.Fatal(err)
				}
				adaptiveMaterial(t, db, s, "recovered delivery")
				if _, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "recovered-b", "b", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
					return adaptiveProposal{Summary: "recovered delivery passed", Assessment: testAdaptiveVerdict("passed", 2)}, nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			settled, err := finishAdaptiveRun(t.Context(), db, s.ID, "", true)
			if err != nil || settled != recovered {
				t.Fatalf("wrong stop/recovery settlement: settled=%v err=%v", settled, err)
			}
			if err := db.First(&s, "id=?", s.ID).Error; err != nil {
				t.Fatal(err)
			}
			payload, err := adaptiveRunPayload(db, s)
			want := "stopped"
			if recovered {
				want = "completed"
			}
			if err != nil || payload["result"] != want {
				t.Fatalf("wrong report: %+v err=%v", payload, err)
			}
			if s.LastStoppedAt == nil || !s.LastStoppedAt.Equal(stopped) {
				t.Fatalf("stop history changed: got=%v want=%v", s.LastStoppedAt, stopped)
			}
		})
	}
}

func TestAdaptiveEnableProtectsAlreadyRunningAttempts(t *testing.T) {
	db, s, _, _ := adaptiveFixture(t)
	if err := db.Model(&s).Updates(map[string]any{"adaptive_enabled": false, "adaptive_version_id": ""}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Delete(&orm.WorkflowConversationVersion{}, "session_id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"pending", "queued", "claimed", "running", "succeeded", "failed", "interrupted"} {
		if err := db.Create(&orm.WorkflowSessionStep{ID: state, TaskID: state, SessionID: s.ID, StepID: "a", Status: state, Validity: "effective"}).Error; err != nil {
			t.Fatal(err)
		}
	}
	if rec := adaptiveRequest(t, SetAdaptiveEnabled, http.MethodPut, s.ID, "", s.CreateUserID, `{"enabled":true}`); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var attempts []orm.WorkflowSessionStep
	if err := db.Where("session_id=?", s.ID).Find(&attempts).Error; err != nil {
		t.Fatal(err)
	}
	for _, attempt := range attempts {
		want := attempt.Status == "pending" || attempt.Status == "queued" || attempt.Status == "claimed" || attempt.Status == "running"
		if attempt.AdaptiveBoundaryPending != want {
			t.Fatalf("wrong boundary barrier for %s: %v", attempt.Status, attempt.AdaptiveBoundaryPending)
		}
	}
}

func TestAdaptiveFinalAssessmentFailureSettlesInEveryMode(t *testing.T) {
	for _, mode := range []string{"auto", "dynamic"} {
		t.Run(mode, func(t *testing.T) {
			db, s, _, _ := adaptiveCompletedChain(t)
			adaptiveMaterial(t, db, s, "retained delivery")
			if err := db.AutoMigrate(&orm.UserNotificationPreferences{}, &orm.TaskNotification{}); err != nil {
				t.Fatal(err)
			}
			task := orm.TaskCenterTask{ID: "tracked", UserID: s.CreateUserID, ConversationID: s.ConversationID,
				WorkflowSessionID: &s.ID, TaskType: "workflow_run", Status: "running", CreatedAt: time.Now(), UpdatedAt: time.Now()}
			if err := db.Create(&task).Error; err != nil {
				t.Fatal(err)
			}
			s.ApprovalPreferences = orm.WorkflowApprovalSnapshot{"b": false}
			if err := db.Model(&s).Update("approval_preferences", s.ApprovalPreferences).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Model(&s).Update("workflow_mode", mode).Error; err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "assessment unavailable", http.StatusServiceUnavailable)
			}))
			defer server.Close()
			t.Setenv("LAZYMIND_CHAT_SERVICE_URL", server.URL)
			modelconfig.SetConversationResolver(func(context.Context, *gorm.DB, string, string) (map[string]any, error) { return map[string]any{}, nil })
			t.Cleanup(func() { modelconfig.SetConversationResolver(nil) })
			completed := false
			acceptance := ""
			OnSubAgentDone(t.Context(), db, nil, "task-b", "succeeded", "done", func(kind string, payload map[string]any) {
				if kind == "workflow_completed" {
					completed = true
					acceptance, _ = payload["acceptance"].(string)
				}
			}, &WorkflowChatContext{SessionID: s.ID, WorkflowID: s.WorkflowID, StepID: "b", ConvID: s.ConversationID, UserID: s.CreateUserID, WorkflowMode: mode})
			run := adaptiveResult(t, db, s)
			if err := db.First(&s, "id=?", s.ID).Error; err != nil {
				t.Fatal(err)
			}
			if !completed || acceptance != "unknown" || run.Result != "partial" || run.Acceptance != "unknown" || s.Status != SessionStatusCompleted || run.BestAssessmentID == "" || s.AdaptiveError == "" {
				t.Fatalf("assessment failure was not settled: session=%s completed=%v run=%+v", s.Status, completed, run)
			}
			if err := db.First(&task, "id=?", task.ID).Error; err != nil {
				t.Fatal(err)
			}
			if task.Status != "succeeded" || task.FinishedAt == nil {
				t.Fatalf("assessment failure changed task execution result: %+v", task)
			}
			var notice orm.TaskNotification
			if err := db.First(&notice, "task_id=?", task.ID).Error; err != nil {
				t.Fatal(err)
			}
			if notice.Event != "succeeded" {
				t.Fatalf("assessment failure emitted a failed task notification: %+v", notice)
			}
		})
	}
}

func TestAdaptiveDisableDuringAssessmentFinishesBoundaryWithoutAmendment(t *testing.T) {
	for _, scenario := range []string{"continue", "amendment", "final", "provider_error"} {
		t.Run(scenario, func(t *testing.T) {
			db, s := adaptiveEvaluatorFixture(t)
			if scenario == "final" {
				if err := db.Model(&s).Update("status", SessionStatusCompleted).Error; err != nil {
					t.Fatal(err)
				}
				adaptiveMaterial(t, db, s, "final delivery")
			}
			changed, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "boundary", "a", "succeeded", "done", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
				if rec := adaptiveRequest(t, SetAdaptiveEnabled, http.MethodPut, s.ID, "", s.CreateUserID, `{"enabled":false}`); rec.Code != http.StatusOK {
					t.Fatal(rec.Body.String())
				}
				switch scenario {
				case "provider_error":
					return adaptiveProposal{}, fmt.Errorf("provider unavailable")
				case "amendment":
					return updateProposal(), nil
				case "final":
					return adaptiveProposal{Summary: "final delivery accepted", Assessment: testAdaptiveVerdict("passed", 2)}, nil
				default:
					return adaptiveProposal{Summary: "boundary assessed", Assessment: testAdaptiveVerdict("unknown", 0)}, nil
				}
			})
			if changed || errors.Is(err, errAdaptiveConflict) || (err != nil) != (scenario == "provider_error") {
				t.Fatalf("toggle discarded its in-flight boundary: changed=%v err=%v", changed, err)
			}
			if err := db.First(&s, "id=?", s.ID).Error; err != nil {
				t.Fatal(err)
			}
			if s.AdaptiveEnabled || adaptiveResult(t, db, s).Adjustments != 0 {
				t.Fatal("disabled optimizer applied an amendment")
			}
			var assessment orm.WorkflowAdaptiveAssessment
			if err := db.First(&assessment, "session_id=? AND task_id=?", s.ID, "boundary").Error; err != nil {
				t.Fatal(err)
			}
			if assessment.Phase == "evaluating" {
				t.Fatal("disabled optimizer left a permanent in-flight assessment")
			}
			if _, reused, err := adaptiveContinuationMessage(t.Context(), db, s, "boundary"); err != nil || !reused {
				t.Fatalf("toggle caused a second evaluator at the same boundary: reused=%v err=%v", reused, err)
			}
			if scenario == "final" {
				settled, err := adaptiveBoundaryShouldStop(t.Context(), db, s.ID, true, false)
				if err != nil || !settled || adaptiveResult(t, db, s).Result != "completed" {
					t.Fatalf("toggle lost final acceptance: settled=%v err=%v", settled, err)
				}
			}
		})
	}
}

func TestAdaptiveCanceledAttemptDoesNotStartAssessment(t *testing.T) {
	db, s := adaptiveEvaluatorFixture(t)
	changed, err := optimizeAdaptiveBoundary(t.Context(), db, s.ID, "canceled-task", "a", "canceled", "canceled", func(context.Context, adaptiveEvaluation) (adaptiveProposal, error) {
		t.Fatal("canceled execution started an adaptive assessment")
		return adaptiveProposal{}, nil
	})
	if err != nil || changed {
		t.Fatalf("canceled attempt changed workflow: changed=%v err=%v", changed, err)
	}
	var count int64
	if err := db.Model(&orm.WorkflowAdaptiveAssessment{}).Where("session_id=?", s.ID).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("canceled attempt recorded an assessment: count=%d err=%v", count, err)
	}
}
