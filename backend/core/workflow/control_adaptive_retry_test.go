package workflow

import (
	"errors"
	"testing"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/controlpolicy"
	"lazymind/core/workflow/controlstore"
)

func TestControlledAdaptiveRetryAdmissionMatchesExecutionBudget(t *testing.T) {
	for _, tc := range []struct {
		name, result, stop, reserved, recovery string
		used, limit                            int
		allowed                                bool
	}{
		{"running", "running", "", "{}", "{}", 0, 2, true},
		{"partial", "partial", "planner_no_candidate", "{}", "{}", 0, 2, false},
		{"failed", "failed", "execution_budget", "{}", "{}", 2, 2, false},
		{"completed", "completed", "", "{}", "{}", 0, 2, false},
		{"stopped planning", "running", "planner_no_candidate", "{}", "{}", 0, 2, false},
		{"exhausted", "running", "", "{}", "{}", 2, 2, false},
		{"budget reserved elsewhere", "running", "", `{"b":true}`, "{}", 1, 2, false},
		{"own reservation", "running", "planner_no_candidate", `{"a":true}`, "{}", 1, 2, true},
		{"explicit recovery reservation", "running", "execution_budget", "{}", `{"a":true}`, 2, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, s, _, _ := adaptiveFixture(t)
			if err := db.AutoMigrate(&orm.WorkflowHostAction{}, &orm.WorkflowHumanArtifact{}); err != nil {
				t.Fatal(err)
			}
			s.Status, s.ControlProtocol, s.ControllerHost = "failed", controlpolicy.Protocol, "external-agent"
			s.ControlBindingJSON = `{"provider":"codex","driver_session_id":"controller"}`
			if err := db.Save(&s).Error; err != nil {
				t.Fatal(err)
			}
			if err := db.Create(&orm.WorkflowSessionStep{ID: "failed-step", TaskID: "failed-task", SessionID: s.ID,
				StepID: "a", Attempt: 1, Status: "failed", Validity: "effective"}).Error; err != nil {
				t.Fatal(err)
			}
			run, err := ensureAdaptiveRun(db, s)
			if err != nil {
				t.Fatal(err)
			}
			run.Result, run.StopReason = tc.result, tc.stop
			run.ExtraExecutions, run.ExecutionLimit = tc.used, tc.limit
			run.ReservedStepsJSON, run.UserRecoveryStepsJSON = tc.reserved, tc.recovery
			if err := db.Save(&run).Error; err != nil {
				t.Fatal(err)
			}
			state, err := controlstore.Read(db, s)
			if err != nil {
				t.Fatal(err)
			}
			if state.Admission.CanBegin != tc.allowed || (len(state.AutomaticRetrySteps) == 1) != tc.allowed {
				t.Fatalf("incorrect admission: %+v", state)
			}
			if !tc.allowed && state.Continuation != "failed" {
				t.Fatalf("ended run requested continuation: %+v", state)
			}
			// Exercise the actual dispatch reservation, then roll back its charge.
			rollback := errors.New("rollback test reservation")
			err = db.Transaction(func(tx *gorm.DB) error {
				reserveErr := reserveAdaptiveExecutions(tx, s, []string{"a"})
				if (reserveErr == nil) != tc.allowed {
					t.Errorf("admission/dispatch disagree: allowed=%v error=%v", tc.allowed, reserveErr)
				}
				return rollback
			})
			if !errors.Is(err, rollback) {
				t.Fatal(err)
			}
			// Disabling new adjustments must not erase a persisted budget.
			s.AdaptiveEnabled = false
			disabled, err := controlstore.Read(db, s)
			if err != nil || disabled.Admission.CanBegin != tc.allowed {
				t.Fatalf("toggle bypassed budget: %+v %v", disabled, err)
			}
			// Stop and edit pause still take precedence over automatic retries.
			s.Status = "stopped"
			stopped, err := controlstore.Read(db, s)
			if err != nil || stopped.Continuation != "stopped" || stopped.Admission.CanBegin {
				t.Fatalf("changed stop semantics: %+v %v", stopped, err)
			}
			s.Status, s.ControlBindingJSON = "failed", `{"edit_paused":true}`
			paused, err := controlstore.Read(db, s)
			if err != nil || paused.Continuation != "awaiting_user" || paused.Admission.CanBegin {
				t.Fatalf("changed edit pause semantics: %+v %v", paused, err)
			}
		})
	}
}
