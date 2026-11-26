package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
)

func adaptiveUserRecoverySteps(run orm.WorkflowAdaptiveRun) (map[string]bool, error) {
	var steps map[string]bool
	if err := json.Unmarshal([]byte(run.UserRecoveryStepsJSON), &steps); err != nil {
		return nil, fmt.Errorf("invalid user recovery reservation: %w", err)
	}
	if steps == nil {
		return nil, fmt.Errorf("user recovery reservation must be an object")
	}
	return steps, nil
}

// Called only for an explicit user retry/rewind, after admission and invalidation,
// in the dispatch transaction. A command replay never grants another recovery.
// Each pending or invalidated step may run once as part of this recovery; a failed attempt
// consumes its grant, so autonomous retries still obey the original limits.
func beginAdaptiveUserRecovery(ctx context.Context, tx *gorm.DB, s orm.WorkflowSession) error {
	if s.AdaptiveVersionID == "" {
		return nil
	}
	if !s.AdaptiveEnabled {
		var existing orm.WorkflowAdaptiveRun
		err := tx.First(&existing, "session_id=?", s.ID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	run, err := ensureAdaptiveRun(tx, s)
	if err != nil {
		return err
	}
	graph, err := loadSessionGraph(ctx, tx, &s)
	if err != nil {
		return err
	}
	snapshot, err := loadRuntimeSnapshot(ctx, tx, s.ID, graph)
	if err != nil {
		return err
	}
	steps := map[string]bool{}
	for id := range graph.Nodes {
		steps[id] = true
	}
	for _, attempt := range snapshot.Attempts {
		if attempt.Validity == "effective" {
			delete(steps, attempt.StepID)
		}
	}
	raw, err := json.Marshal(steps)
	if err != nil {
		return err
	}
	run.UserRecoveryStepsJSON = string(raw)
	run.UserRecoveries++
	run.Result, run.Acceptance, run.LastAssessmentID = "running", "unknown", ""
	// Old automatic reservations were superseded by this explicit recovery.
	run.ReservedStepsJSON = "{}"
	if err := refreshAdaptiveEvaluationLimits(tx, s, &run); err != nil {
		return err
	}
	if err := tx.Save(&run).Error; err != nil {
		return err
	}
	return tx.Model(&orm.WorkflowConversationVersion{}).Where("session_id=? AND id=?", s.ID, s.AdaptiveVersionID).Update("outcome", "pending").Error
}

// Turning off dynamic amendments does not discard final acceptance for a run
// that already has conversation versions. A never-enabled workflow is unchanged.
func adaptiveAssessmentEnabled(s orm.WorkflowSession) bool {
	return s.AdaptiveEnabled || (s.AdaptiveVersionID != "" && s.Status == SessionStatusCompleted)
}
