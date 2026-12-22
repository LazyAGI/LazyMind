package workflow

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/executor"
	"lazymind/core/workflow/graphengine"
	"lazymind/core/workflow/publication"
)

type partialOutputSnapshot struct {
	Rows   []orm.WorkflowSlotRevision
	Orders []orm.WorkflowSlotOrder
}

// A partial replacement is explicit, revision-bound, and limited to list items.
// Capture before invalidation; never recover arbitrary stale artifacts by slot.
func inheritPartialRetryScope(tx *gorm.DB, previous orm.WorkflowSessionStep, target *transitionTarget) error {
	var outbox orm.WorkflowOutbox
	result := tx.Where("attempt_id = ?", previous.ID).Limit(1).Find(&outbox)
	if result.Error != nil {
		return result.Error
	}
	var payload executor.AttemptContext
	if result.RowsAffected > 0 {
		if err := json.Unmarshal(outbox.PayloadJSON, &payload); err != nil {
			return err
		}
	}
	if len(target.PartialIndices) > 0 && !maps.EqualFunc(target.PartialIndices, payload.PartialSelector, slices.Equal[[]int]) {
		return fmt.Errorf("retry must preserve the previous attempt's partial replacement scope")
	}
	// The immutable execution snapshot is shared by native and external hosts.
	// An omitted selector means retry that execution, never widen it to a full rerun.
	target.PartialIndices = payload.PartialSelector
	return nil
}

func capturePartialOutputs(tx *gorm.DB, sessionID string, graph *graphengine.CompiledStateGraph, target transitionTarget, operation string) (*partialOutputSnapshot, error) {
	var previous orm.WorkflowSessionStep
	if err := tx.Where("session_id = ? AND step_id = ? AND validity = ?", sessionID, target.TargetStepID, "effective").Order("attempt DESC").First(&previous).Error; err != nil {
		return nil, err
	}
	if (operation == "rewind" && previous.Status != "succeeded") ||
		(operation == "retry" && !slices.Contains([]string{"failed", "interrupted", "canceled"}, previous.Status)) {
		return nil, fmt.Errorf("partial replacement requires a completed or retryable attempt")
	}
	node := graph.Nodes[target.TargetStepID]
	for slot, indices := range target.PartialIndices {
		if !slices.Contains(node.Outputs, slot) || graph.MaterialCardinalities[slot] != "list" {
			return nil, fmt.Errorf("partial replacement requires a declared list output: %s", slot)
		}
		seen := map[int]bool{}
		for _, index := range indices {
			if index < 0 || seen[index] {
				return nil, fmt.Errorf("invalid partial list index for %s", slot)
			}
			seen[index] = true
		}
	}
	// A changed upstream input invalidates the basis for retaining any old item.
	var bindings []orm.WorkflowAttemptInputBinding
	if err := tx.Where("attempt_id = ?", previous.ID).Find(&bindings).Error; err != nil {
		return nil, err
	}
	snapshot, err := loadRuntimeSnapshot(tx.Statement.Context, tx, sessionID, graph)
	if err != nil {
		return nil, err
	}
	valid := map[string]bool{}
	for _, material := range snapshot.Materials {
		if material.Valid {
			valid[material.RevisionID] = true
		}
	}
	for _, binding := range bindings {
		if !valid[binding.MaterialRevisionID] {
			return nil, fmt.Errorf("partial replacement input changed; rerun the complete step")
		}
	}
	var rows []orm.WorkflowSlotRevision
	if err := tx.Where("session_id = ? AND step_id = ? AND selected = ? AND validity = ?", sessionID, target.TargetStepID, true, "effective").Find(&rows).Error; err != nil {
		return nil, err
	}
	found := map[string]map[int]bool{}
	kept := []orm.WorkflowSlotRevision{}
	for _, row := range rows {
		indices, specified := target.PartialIndices[row.SlotID]
		if !specified || row.ListIndex == nil {
			return nil, fmt.Errorf("partial replacement must specify every current list output: %s", row.SlotID)
		}
		if found[row.SlotID] == nil {
			found[row.SlotID] = map[int]bool{}
		}
		found[row.SlotID][*row.ListIndex] = true
		if !slices.Contains(indices, *row.ListIndex) {
			if _, err := publication.Bytes(tx, row); err != nil {
				return nil, fmt.Errorf("partial replacement source is not immutable: %w", err)
			}
			kept = append(kept, row)
		}
	}
	changed := 0
	for slot, indices := range target.PartialIndices {
		for _, index := range indices {
			// A failed partial attempt may not have published its target yet. Its
			// exact selector was recovered from the immutable outbox above.
			if !found[slot][index] && operation != "retry" {
				return nil, fmt.Errorf("partial replacement index is not current: %s[%d]", slot, index)
			}
			changed++
		}
	}
	if changed == 0 {
		return nil, fmt.Errorf("partial replacement has no target items")
	}
	var orders []orm.WorkflowSlotOrder
	if err := tx.Where("session_id = ? AND slot_id IN ?", sessionID, node.Outputs).Find(&orders).Error; err != nil {
		return nil, err
	}
	return &partialOutputSnapshot{Rows: kept, Orders: orders}, nil
}

// Adopt exact immutable content under the new producer, preserving history.
// Normal execution, review and independent acceptance still gate the new attempt.
func carryPartialOutputs(tx *gorm.DB, attempt orm.WorkflowSessionStep, snapshot *partialOutputSnapshot) error {
	if snapshot == nil {
		return nil
	}
	for _, source := range snapshot.Rows {
		row := source
		row.ID = uuid.NewString()
		row.ProducerAttemptID, row.StepID, row.Attempt = attempt.ID, attempt.StepID, attempt.Attempt
		row.ArtifactSeq = nil
		row.ChangeSource = "reuse"
		restored := source.Revision
		row.RestoredFromRevision = &restored
		row.CreatedAt = time.Now().UTC()
		row.Selected, row.Validity = true, "effective"
		revisions := tx.Model(&orm.WorkflowSlotRevision{}).Where("session_id = ? AND slot_id = ?", row.SessionID, row.SlotID)
		if row.ListIndex == nil {
			revisions = revisions.Where("list_index IS NULL")
		} else {
			revisions = revisions.Where("list_index = ?", *row.ListIndex)
		}
		if err := revisions.Select("COALESCE(MAX(revision),0)+1").Scan(&row.Revision).Error; err != nil {
			return err
		}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
	}
	for _, order := range snapshot.Orders {
		if err := tx.Model(&orm.WorkflowSlotOrder{}).Where("session_id = ? AND slot_id = ?", attempt.SessionID, order.SlotID).Update("order_list", order.OrderList).Error; err != nil {
			return err
		}
	}
	return nil
}
