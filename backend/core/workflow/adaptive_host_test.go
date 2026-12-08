package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"gorm.io/gorm"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"lazymind/core/common/orm"
	"lazymind/core/workflow/controlpolicy"
	"lazymind/core/workflow/controlstore"
)

func TestControlledAdaptiveBoundaryUsesIndependentEvaluatorOnce(t *testing.T) {
	db, s := adaptiveEvaluatorFixture(t)
	if err := db.AutoMigrate(&orm.WorkflowHostAction{}, &orm.WorkflowHumanArtifact{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&s).Updates(map[string]any{"controller_host": "external-agent", "control_protocol": controlpolicy.Protocol, "status": "active"}).Error; err != nil {
		t.Fatal(err)
	}
	row := orm.WorkflowSessionStep{ID: "external-step", SessionID: s.ID, TaskID: "external-task", StepID: "a", Attempt: 1, Status: "succeeded", Validity: "effective", AdaptiveBoundaryPending: true, ResultJSON: `{"summary":"Saved source"}`}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&orm.WorkflowSlotRevision{ID: "source-output", SessionID: s.ID, SlotID: "source", Slot: "source", StepID: "a", ProducerAttemptID: row.ID, Attempt: 1, Validity: "effective", Selected: true, ContentSnapshot: json.RawMessage(`{"text":"Grounded source"}`)}).Error; err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/api/workflow/optimize" {
			t.Errorf("unexpected evaluator route %s", r.URL.Path)
		}
		current, err := GetSession(t.Context(), db, s.ID)
		if err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		state, err := controlstore.Read(db, *current)
		if err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		if state.Admission.CanBegin || state.Continuation != "awaiting_assessment" {
			t.Errorf("downstream admitted during independent assessment: %+v", state)
		}
		_ = json.NewEncoder(w).Encode(adaptiveProposal{Summary: "independent check", Assessment: testAdaptiveVerdict("passed", 2), Feedback: &adaptiveFeedback{Requirements: []adaptiveRequirement{{ID: "r1", Kind: "constraint", Source: "a:0", Quote: "Source must be grounded.", Meaning: "Use grounded source"}}}})
	}))
	defer server.Close()
	t.Setenv("LAZYMIND_CHAT_SERVICE_URL", server.URL)
	for range 2 {
		if err := SettleControlledAdaptiveBoundary(t.Context(), db, s.ID); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("independent calls=%d", calls.Load())
	}
	if err := db.First(&row, "id=?", row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if row.AdaptiveBoundaryPending {
		t.Fatal("settled boundary blocked next step")
	}
	var assessment orm.WorkflowAdaptiveAssessment
	if err := db.Where("session_id=?", s.ID).First(&assessment).Error; err != nil {
		t.Fatal(err)
	}
	if assessment.Verdict != "passed" {
		t.Fatalf("missing independent verdict: %+v", assessment)
	}
}

func TestControlledAdaptiveStopKeepsPendingBoundary(t *testing.T) {
	db, s, _, _ := adaptiveFixture(t)
	if err := db.Model(&s).Updates(map[string]any{"controller_host": "external-agent", "control_protocol": controlpolicy.Protocol, "status": "stopped"}).Error; err != nil {
		t.Fatal(err)
	}
	row := orm.WorkflowSessionStep{ID: "stopped-step", SessionID: s.ID, StepID: "a", TaskID: "stopped-task", Status: "succeeded", Validity: "effective", AdaptiveBoundaryPending: true}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	if err := SettleControlledAdaptiveBoundary(t.Context(), db, s.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.First(&row, "id=?", row.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !row.AdaptiveBoundaryPending {
		t.Fatal("stop dropped the unassessed boundary")
	}
	var count int64
	if err := db.Model(&orm.WorkflowAdaptiveAssessment{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("stopped run assessed: %d %v", count, err)
	}
}

func TestControlledAdaptiveLateVerdictCannotResumeStoppedRun(t *testing.T) {
	db, s := adaptiveEvaluatorFixture(t)
	if err := db.AutoMigrate(&orm.WorkflowHostAction{}, &orm.WorkflowHumanArtifact{}, &orm.WorkflowCommand{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&s).Updates(map[string]any{"controller_host": "external-agent", "control_protocol": controlpolicy.Protocol, "status": "active"}).Error; err != nil {
		t.Fatal(err)
	}
	row := orm.WorkflowSessionStep{ID: "external-late-step", SessionID: s.ID, TaskID: "external-late-task", StepID: "a", Attempt: 1, Status: "failed", Validity: "effective", AdaptiveBoundaryPending: true, ResultJSON: `{"summary":"Retryable failure"}`}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The panel's real stop transaction wins while the independent model is
		// working. Its eventual proposed revision must not revive this run.
		if _, err := (WorkflowControlService{DB: db}).ExecuteLifecycle(t.Context(), s.CreateUserID, s.ID, "stop-during-judge", true); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(updateProposal())
	}))
	defer server.Close()
	t.Setenv("LAZYMIND_CHAT_SERVICE_URL", server.URL)
	// A snapshot conflict is a legitimate outcome; the observable invariant is
	// that neither the proposal nor a continuation is committed after Stop.
	_ = SettleControlledAdaptiveBoundary(t.Context(), db, s.ID)
	if err := db.First(&s, "id=?", s.ID).Error; err != nil {
		t.Fatal(err)
	}
	if s.Status != "stopped" {
		t.Fatalf("late evaluator resumed run: %s", s.Status)
	}
	var versions, actions int64
	if err := db.Model(&orm.WorkflowConversationVersion{}).Where("session_id=?", s.ID).Count(&versions).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&orm.WorkflowHostAction{}).Where("session_id=? AND kind='continue'", s.ID).Count(&actions).Error; err != nil {
		t.Fatal(err)
	}
	if versions != 1 || actions != 0 {
		t.Fatalf("late verdict applied: versions=%d continuations=%d", versions, actions)
	}
}

func TestGeneratedControlledWorkflowRetainsEditableInitialVersion(t *testing.T) {
	db, draft, _ := generatedDraftFixture(t)
	if err := db.AutoMigrate(&orm.WorkflowHostAction{}); err != nil {
		t.Fatal(err)
	}
	body := `{"expected_version":1,"request_context":"Make a reusable visual deliverable","workflow_mode":"auto","control_protocol":"workflow.control.v1","origin_ref":"codex:test","adaptive_enabled":true}`
	for range 2 {
		if rec := startGeneratedRequest(t, draft.ID, draft.CreatedBy, body); rec.Code != 200 {
			t.Fatal(rec.Code, rec.Body.String())
		}
	}
	var s orm.WorkflowSession
	if err := db.First(&s, "id=?", draft.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !controlstore.Controlled(s) || !s.AdaptiveEnabled || s.AdaptiveVersionID == "" {
		t.Fatalf("uncontrolled generated run: %+v", s)
	}
	var version orm.WorkflowConversationVersion
	if err := db.First(&version, "id=?", s.AdaptiveVersionID).Error; err != nil {
		t.Fatal(err)
	}
	editable, err := adaptiveVersionEditable(db, version)
	if err != nil || !editable || version.Ordinal != 0 {
		t.Fatalf("initial version: editable=%v error=%v", editable, err)
	}
	var count int64
	if err := db.Model(&orm.WorkflowConversationVersion{}).Where("session_id=?", s.ID).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("duplicate versions: %d %v", count, err)
	}
	if rec := startGeneratedRequest(t, draft.ID, draft.CreatedBy, generatedStartBody); rec.Code != 409 {
		t.Fatalf("native start changed host binding: %d", rec.Code)
	}
}

func TestControlledReviewRestorationRequiresExactAcceptedEvidence(t *testing.T) {
	for _, accepted := range []bool{false, true} {
		t.Run(fmt.Sprint(accepted), func(t *testing.T) {
			svc, _ := hostControlFixture(t)
			var session orm.WorkflowSession
			if err := svc.DB.First(&session, "id=?", "run").Error; err != nil {
				t.Fatal(err)
			}
			attempt := orm.WorkflowSessionStep{ID: "reviewed", TaskID: "reviewed", SessionID: session.ID, StepID: "a", Status: "succeeded", Validity: "effective"}
			if err := svc.DB.Create(&attempt).Error; err != nil {
				t.Fatal(err)
			}
			manifest, hash, err := controlstore.BuildManifest(svc.DB, session.ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			review := orm.WorkflowReviewCheckpoint{ID: "accepted-output", SessionID: session.ID, AttemptID: attempt.ID, StepID: "a", Version: 1, Status: "superseded", SlotsJSON: "[]", ManifestJSON: manifest, ManifestHash: hash}
			if accepted {
				now := time.Now().UTC()
				review.AcceptedAt = &now
				review.AcceptedBy = "owner"
			}
			if err := svc.DB.Create(&review).Error; err != nil {
				t.Fatal(err)
			}
			if err := controlstore.RefreshReviews(svc.DB, &session); err != nil {
				t.Fatal(err)
			}
			if err := svc.DB.First(&review, "id=?", review.ID).Error; err != nil {
				t.Fatal(err)
			}
			want := "pending"
			if accepted {
				want = "accepted"
			}
			if review.Status != want {
				t.Fatalf("restored review=%s want=%s", review.Status, want)
			}
			if err := svc.DB.Model(&review).Updates(map[string]any{"status": "superseded", "manifest_hash": "different-content"}).Error; err != nil {
				t.Fatal(err)
			}
			if err := controlstore.RefreshReviews(svc.DB, &session); err != nil {
				t.Fatal(err)
			}
			var changed orm.WorkflowReviewCheckpoint
			if err := svc.DB.First(&changed, "id=?", review.ID).Error; err != nil {
				t.Fatal(err)
			}
			if changed.Status != "pending" || changed.AcceptedAt != nil || changed.AcceptedBy != "" {
				t.Fatal("changed content inherited a user's old approval")
			}
		})
	}
}

func TestControlledAdaptiveHoldCannotReleaseOrReplayBoundary(t *testing.T) {
	for _, scenario := range []string{"dynamic-error", "conflict"} {
		t.Run(scenario, func(t *testing.T) {
			db, s := adaptiveEvaluatorFixture(t)
			if err := db.AutoMigrate(&orm.WorkflowHostAction{}, &orm.WorkflowHumanArtifact{}, &orm.WorkflowCommand{}); err != nil {
				t.Fatal(err)
			}
			mode := "auto"
			if scenario == "dynamic-error" {
				mode = "dynamic"
			}
			if err := db.Model(&s).Updates(map[string]any{"controller_host": "external-agent", "control_protocol": controlpolicy.Protocol, "workflow_mode": mode, "status": "active"}).Error; err != nil {
				t.Fatal(err)
			}
			row := orm.WorkflowSessionStep{ID: "held-step", TaskID: "held-task", SessionID: s.ID, StepID: "a", Attempt: 1, Status: "failed", Validity: "effective", AdaptiveBoundaryPending: true, ResultJSON: `{"summary":"failure"}`}
			if err := db.Create(&row).Error; err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if scenario == "dynamic-error" {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				if err := db.Model(&s).Update("state_version", gorm.Expr("state_version+1")).Error; err != nil {
					t.Error(err)
				}
				_ = json.NewEncoder(w).Encode(updateProposal())
			}))
			defer server.Close()
			t.Setenv("LAZYMIND_CHAT_SERVICE_URL", server.URL)
			_ = SettleControlledAdaptiveBoundary(t.Context(), db, s.ID)
			if scenario == "dynamic-error" {
				_ = SettleControlledAdaptiveBoundary(t.Context(), db, s.ID)
			}
			if err := db.First(&row, "id=?", row.ID).Error; err != nil {
				t.Fatal(err)
			}
			if !row.AdaptiveBoundaryPending {
				t.Fatal("Hold released the downstream assessment barrier")
			}
			var actions int64
			if err := db.Model(&orm.WorkflowHostAction{}).Where("session_id=? AND kind='continue'", s.ID).Count(&actions).Error; err != nil || actions != 0 {
				t.Fatalf("hold dispatched: %d %v", actions, err)
			}
			if scenario == "dynamic-error" {
				service := WorkflowControlService{DB: db}
				for i, stop := range []bool{true, false} {
					if _, err := service.ExecuteLifecycle(t.Context(), s.CreateUserID, s.ID, fmt.Sprintf("user-lifecycle-%d", i), stop); err != nil {
						t.Fatal(err)
					}
				}
				if err := SettleControlledAdaptiveBoundary(t.Context(), db, s.ID); err != nil {
					t.Fatal(err)
				}
				if err := db.First(&row, "id=?", row.ID).Error; err != nil || row.AdaptiveBoundaryPending {
					t.Fatalf("old assessment error blocked explicit resume: %+v %v", row, err)
				}
			}
		})
	}
}

func TestControlledAdaptiveFinishRejectsStateChangedAfterDecision(t *testing.T) {
	db, s, _, _ := adaptiveFixture(t)
	row := orm.WorkflowSessionStep{ID: "fenced-boundary", SessionID: s.ID, TaskID: "fenced-task", StepID: "a", Status: "succeeded", Validity: "effective", AdaptiveBoundaryPending: true}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	expectedVersion := s.StateVersion
	if err := db.Model(&s).Update("state_version", gorm.Expr("state_version+1")).Error; err != nil {
		t.Fatal(err)
	}
	if err := finishControlledAdaptiveBoundary(t.Context(), db, s.ID, row.TaskID, []string{row.ID}, expectedVersion); !errors.Is(err, errAdaptiveConflict) {
		t.Fatalf("unfenced release: %v", err)
	}
	if err := db.First(&row, "id=?", row.ID).Error; err != nil || !row.AdaptiveBoundaryPending {
		t.Fatalf("lost boundary: %v", err)
	}
}

func TestControlledAdaptiveRecoveryAdvancesPastPausedPage(t *testing.T) {
	db, s, _, _ := adaptiveFixture(t)
	if err := db.AutoMigrate(&orm.WorkflowHostAction{}, &orm.WorkflowHumanArtifact{}); err != nil {
		t.Fatal(err)
	}
	for i := range 33 {
		candidate := s
		candidate.ID = fmt.Sprintf("fair-%02d", i)
		candidate.ControllerHost = "external-agent"
		candidate.ControlProtocol = controlpolicy.Protocol
		candidate.Status = "active"
		candidate.ControlBindingJSON = `{"edit_paused":true}`
		if i == 32 {
			candidate.ControlBindingJSON = `{}`
		}
		if err := db.Create(&candidate).Error; err != nil {
			t.Fatal(err)
		}
		row := orm.WorkflowSessionStep{ID: candidate.ID + "-attempt", SessionID: candidate.ID, TaskID: candidate.ID + "-task", StepID: "a", Status: "succeeded", Validity: "effective", AdaptiveBoundaryPending: true, ResultJSON: `"invalid-result"`}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	cursor := ""
	if err := recoverControlledAdaptiveBoundaries(t.Context(), db, &cursor); err != nil {
		t.Fatal(err)
	}
	if cursor != "fair-31" {
		t.Fatalf("first page cursor %s", cursor)
	}
	// Reaching the tail's invalid saved result proves it was actually inspected;
	// the first page remains paused and cannot consume all future scan slots.
	var invalidResult *json.UnmarshalTypeError
	if err := recoverControlledAdaptiveBoundaries(t.Context(), db, &cursor); !errors.As(err, &invalidResult) {
		t.Fatalf("tail was starved: cursor=%s error=%v", cursor, err)
	}
	if cursor != "fair-32" {
		t.Fatal(cursor)
	}
	if err := recoverControlledAdaptiveBoundaries(t.Context(), db, &cursor); err != nil || cursor != "" {
		t.Fatalf("scan did not wrap: %s %v", cursor, err)
	}
}

func TestControlledAdaptiveRecoveryRetainsCoordinatorAndUserBarriers(t *testing.T) {
	for _, scenario := range []string{"dynamic-hold", "late-stop", "edit-pause", "auto-recovery"} {
		t.Run(scenario, func(t *testing.T) {
			db, s := adaptiveEvaluatorFixture(t)
			if err := db.AutoMigrate(&orm.WorkflowHostAction{}, &orm.WorkflowHumanArtifact{}); err != nil {
				t.Fatal(err)
			}
			mode := "auto"
			if scenario == "dynamic-hold" {
				mode = "dynamic"
			}
			if err := db.Model(&s).Updates(map[string]any{"controller_host": "external-agent", "control_protocol": controlpolicy.Protocol, "workflow_mode": mode, "status": "active"}).Error; err != nil {
				t.Fatal(err)
			}
			a := claimInterruptedAssessment(t, db, &s)
			row := orm.WorkflowSessionStep{ID: "recovered-boundary", SessionID: s.ID, TaskID: a.BoundaryTaskID, StepID: "a", Attempt: 1, Status: "succeeded", Validity: "effective", AdaptiveBoundaryPending: true, ResultJSON: `{"summary":"Saved result"}`}
			if err := db.Create(&row).Error; err != nil {
				t.Fatal(err)
			}
			err := recoverAdaptiveAssessments(t.Context(), db, func(ctx context.Context, current orm.WorkflowSession, assessment orm.WorkflowAdaptiveAssessment) error {
				if err := resumeAdaptiveAssessmentBoundary(ctx, db, nil, current, assessment); err != nil {
					return err
				}
				if scenario == "late-stop" {
					return db.Model(&s).Updates(map[string]any{"status": "stopped", "state_version": gorm.Expr("state_version+1")}).Error
				}
				if scenario == "edit-pause" {
					return db.Model(&s).Updates(map[string]any{"control_binding_json": `{"edit_paused":true}`, "state_version": gorm.Expr("state_version+1")}).Error
				}
				return nil
			})
			if scenario == "dynamic-hold" && err == nil || scenario != "dynamic-hold" && err != nil {
				t.Fatalf("unexpected recovery result: %v", err)
			}
			if err := db.First(&row, "id=?", row.ID).Error; err != nil {
				t.Fatal(err)
			}
			if row.AdaptiveBoundaryPending != (scenario != "auto-recovery") {
				t.Fatalf("recovery bypassed barrier or failed to settle: %+v", row)
			}
			if err := db.First(&a, "id=?", a.ID).Error; err != nil || a.Verdict != "unknown" || a.Phase != "error" {
				t.Fatalf("recovery fabricated acceptance or remained claimed: %+v %v", a, err)
			}
		})
	}
}
