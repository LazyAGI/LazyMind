package workflow

import (
	"context"
	"fmt"
	"strings"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/publication"
)

// Explicit revision retention is not reuse of an invalidated whole execution.
// Only the listed, immutable outputs are inherited by the new producer attempt;
// omitted outputs still have to be edited and published normally.
func captureAdaptiveRetainedOutputs(ctx context.Context, tx *gorm.DB, s orm.WorkflowSession, p adaptiveProposal, affected []string) (map[string]*partialOutputSnapshot, error) {
	result := map[string]*partialOutputSnapshot{}
	changed := map[string]bool{}
	for _, step := range affected {
		changed[step] = true
	}
	for _, op := range p.Operations {
		if len(op.RetainedArtifacts) == 0 {
			continue
		}
		if op.Kind != "update_step" || len(op.RetainedArtifacts) > 128 {
			return nil, fmt.Errorf("retention requires a bounded local step update")
		}
		var old orm.WorkflowSessionStep
		if err := tx.Where("session_id=? AND step_id=? AND validity='effective' AND status='succeeded'", s.ID, op.StepID).First(&old).Error; err != nil {
			return nil, fmt.Errorf("retain outputs: session %s step %s successful producer: %w", s.ID, op.StepID, err)
		}
		var bindings []orm.WorkflowAttemptInputBinding
		if err := tx.Where("attempt_id=?", old.ID).Find(&bindings).Error; err != nil {
			return nil, err
		}
		for _, binding := range bindings {
			var input orm.WorkflowSlotRevision
			if err := tx.Where("id=?", binding.MaterialRevisionID).Find(&input).Error; err != nil {
				return nil, err
			}
			if input.ID != "" && (changed[input.StepID] || input.Validity != "effective" || !input.Selected && input.ChangeSource != "adaptive_input") {
				return nil, fmt.Errorf("cannot retain outputs whose input basis changed")
			}
		}
		saved := &partialOutputSnapshot{}
		seen := map[string]bool{}
		for _, item := range op.RetainedArtifacts {
			if seen[item.ArtifactID] || strings.TrimSpace(item.Reason) == "" || len(item.Reason) > 2000 {
				return nil, fmt.Errorf("invalid retained output decision")
			}
			seen[item.ArtifactID] = true
			var row orm.WorkflowSlotRevision
			if err := tx.Where("id=? AND session_id=?", item.ArtifactID, s.ID).First(&row).Error; err != nil {
				return nil, fmt.Errorf("retain outputs: step %s artifact %s in session %s: %w", op.StepID, item.ArtifactID, s.ID, err)
			}
			if row.StepID != op.StepID || !row.Selected || row.Validity != "effective" {
				return nil, fmt.Errorf("retain outputs: step %s artifact %s is not its current published output (producer=%s selected=%t validity=%s source=%s)", op.StepID, item.ArtifactID, row.StepID, row.Selected, row.Validity, row.ChangeSource)
			}
			if _, err := publication.Bytes(tx, row); err != nil {
				return nil, fmt.Errorf("retain outputs: step %s slot %s artifact %s immutable content: %w", op.StepID, row.SlotID, row.ID, err)
			}
			saved.Rows = append(saved.Rows, row)
		}
		var total int64
		if err := tx.Model(&orm.WorkflowSlotRevision{}).Where("session_id=? AND step_id=? AND selected=? AND validity='effective'", s.ID, op.StepID, true).Count(&total).Error; err != nil {
			return nil, err
		}
		if int64(len(saved.Rows)) >= total {
			return nil, fmt.Errorf("local update must replace at least one output")
		}
		if err := tx.Where("session_id=?", s.ID).Find(&saved.Orders).Error; err != nil {
			return nil, err
		}
		slots := map[string]bool{}
		for _, row := range saved.Rows {
			slots[row.SlotID] = true
		}
		orders := saved.Orders[:0]
		for _, order := range saved.Orders {
			if slots[order.SlotID] {
				orders = append(orders, order)
			}
		}
		saved.Orders = orders
		result[op.StepID] = saved
	}
	return result, nil
}

func carryAdaptiveRetainedOutputs(tx *gorm.DB, step orm.WorkflowSessionStep) error {
	var s orm.WorkflowSession
	if err := tx.First(&s, "id=?", step.SessionID).Error; err != nil {
		return err
	}
	if s.AdaptiveVersionID == "" {
		return nil
	}
	var v orm.WorkflowConversationVersion
	if err := tx.First(&v, "id=?", s.AdaptiveVersionID).Error; err != nil {
		return err
	}
	if v.Selection != "trial" {
		return nil
	}
	t, err := decodeAdaptiveTrial(v)
	if err != nil {
		return err
	}
	snapshot := t.RetainedOutputs[step.StepID]
	if snapshot == nil {
		return nil
	}
	return carryPartialOutputs(tx, step, snapshot)
}
