package controlstore

import (
	"encoding/json"
	"errors"
	"fmt"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/controlpolicy"
)

// Preview each failed step independently; reservation and charging still happen
// atomically in the execution transaction. This read never reopens an ended run.
func filterAdaptiveRetries(tx *gorm.DB, session orm.WorkflowSession, steps []string) ([]string, error) {
	if session.AdaptiveVersionID == "" || len(steps) == 0 {
		return steps, nil
	}
	var run orm.WorkflowAdaptiveRun
	if err := tx.First(&run, "session_id=?", session.ID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return steps, nil // No persisted budget yet; execution initializes it.
		}
		return nil, err
	}
	budget := controlpolicy.AdaptiveExecutionBudget{Result: run.Result, StopReason: run.StopReason,
		ExtraExecutions: run.ExtraExecutions, ExecutionLimit: run.ExecutionLimit}
	if budget.BlockReason(0, 0, 0) != "" {
		return []string{}, nil
	}
	var reserved, recovery map[string]bool
	for _, entry := range []struct {
		raw string
		dst *map[string]bool
	}{{run.ReservedStepsJSON, &reserved}, {run.UserRecoveryStepsJSON, &recovery}} {
		if err := json.Unmarshal([]byte(entry.raw), entry.dst); err != nil {
			return nil, fmt.Errorf("invalid adaptive execution reservation: %w", err)
		}
		if *entry.dst == nil {
			return nil, fmt.Errorf("adaptive execution reservation must be an object")
		}
	}
	allowed := make([]string, 0, len(steps))
	for _, id := range steps {
		extra, unreserved, remaining := 1, 1, len(reserved)
		if recovery[id] {
			extra, unreserved = 0, 0
			if _, exists := reserved[id]; exists {
				remaining--
			}
		} else if reserved[id] {
			unreserved, remaining = 0, remaining-1
		}
		if budget.BlockReason(extra, unreserved, remaining) == "" {
			allowed = append(allowed, id)
		}
	}
	return allowed, nil
}
