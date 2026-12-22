package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/executor"
	"lazymind/core/workflow/graphengine"
)

// A correction belongs to future reads, not to the historical producer. The
// source and detached corrected value are both immutable and inspectable.
type adaptiveInputRevision struct {
	SourceID   string   `json:"sourceId"`
	RevisionID string   `json:"revisionId"`
	Consumers  []string `json:"consumers"`
}

func adaptiveNodeReads(graph *graphengine.CompiledStateGraph, step, material string) bool {
	node, ok := graph.Nodes[step]
	if !ok {
		return false
	}
	if slices.Contains(graphengine.Materials(node.Input), material) {
		return true
	}
	for _, input := range node.OptionalInputs {
		if input.Material == material {
			return true
		}
	}
	return false
}

func validateAdaptiveInputRepair(graph *graphengine.CompiledStateGraph, projection graphengine.Projection, attempts []orm.WorkflowSessionStep, rows map[string]orm.WorkflowSlotRevision, op adaptiveOperation) error {
	if len(op.Consumers) == 0 || len(op.Consumers) > 32 || len(op.RetainedArtifacts) > 0 {
		return fmt.Errorf("input repair needs explicit future consumers, not historical retention")
	}
	inactive := map[string]bool{}
	for _, step := range append(projection.Pruned, projection.Bypassed...) {
		inactive[step] = true
	}
	consumers := map[string]bool{}
	for _, step := range op.Consumers {
		if consumers[step] {
			return fmt.Errorf("duplicate input repair consumer")
		}
		if inactive[step] {
			return fmt.Errorf("input repair consumer is not on the active execution path: %s", step)
		}
		consumers[step] = true
		if _, ok := graph.Nodes[step]; !ok {
			return fmt.Errorf("unknown input repair consumer")
		}
		for _, a := range attempts {
			if a.StepID == step {
				return fmt.Errorf("input repair cannot change an already executed consumer: %s", step)
			}
		}
		read := false
		for _, edit := range op.Edits {
			if row, ok := rows[edit.ArtifactID]; ok && adaptiveNodeReads(graph, step, row.SlotID) {
				read = true
			}
		}
		if !read {
			return fmt.Errorf("consumer does not read the repaired material: %s", step)
		}
	}
	for _, edit := range op.Edits {
		row, ok := rows[edit.ArtifactID]
		if !ok {
			return fmt.Errorf("input repair source is no longer current")
		}
		completed := false
		for _, attempt := range attempts {
			if attempt.ID == row.ProducerAttemptID && attempt.Status == "succeeded" {
				completed = true
			}
		}
		if !completed {
			return fmt.Errorf("input repair requires a successful source producer")
		}
		used := false
		for step := range consumers {
			used = used || adaptiveNodeReads(graph, step, row.SlotID)
		}
		if !used {
			return fmt.Errorf("input repair source is unrelated to declared consumers")
		}
		// A future reader of the same erroneous revision cannot be left behind.
		for step := range graph.Nodes {
			executed := false
			for _, a := range attempts {
				executed = executed || a.StepID == step
			}
			if !executed && !inactive[step] && adaptiveNodeReads(graph, step, row.SlotID) && !consumers[step] {
				return fmt.Errorf("input repair omitted a future reader: %s", step)
			}
		}
	}
	return nil
}

// Follow only the selected version's ancestors. Rejected trials and unrelated
// branches can never leak a correction into a later execution.
func adaptiveInputRevisions(db *gorm.DB, s orm.WorkflowSession) ([]adaptiveInputRevision, error) {
	var result []adaptiveInputRevision
	seen := map[string]bool{}
	for id := s.AdaptiveVersionID; id != ""; {
		if seen[id] {
			return nil, fmt.Errorf("cyclic adaptive version ancestry")
		}
		seen[id] = true
		var v orm.WorkflowConversationVersion
		if err := db.First(&v, "id=? AND session_id=?", id, s.ID).Error; err != nil {
			return nil, err
		}
		if v.TrialJSON == "" {
			break
		}
		var t adaptiveTrial
		if err := json.Unmarshal([]byte(v.TrialJSON), &t); err != nil {
			return nil, err
		}
		if v.Selection == "adopted" || v.Selection == "trial" {
			result = append(append([]adaptiveInputRevision{}, t.InputRepairs...), result...)
		}
		id = t.Parent.AdaptiveVersionID
	}
	return result, nil
}

func adaptiveInputView(db *gorm.DB, s orm.WorkflowSession, rows []orm.WorkflowSlotRevision) ([]orm.WorkflowSlotRevision, error) {
	repairs, err := adaptiveInputRevisions(db, s)
	if err != nil {
		return nil, err
	}
	for _, repair := range repairs {
		for i, row := range rows {
			if row.ID == repair.SourceID {
				var corrected orm.WorkflowSlotRevision
				if err := db.First(&corrected, "id=? AND session_id=? AND change_source='adaptive_input'", repair.RevisionID, s.ID).Error; err != nil {
					return nil, err
				}
				rows[i] = corrected
			}
		}
	}
	return rows, nil
}

func bindAdaptiveInputRepairs(ctx context.Context, tx *gorm.DB, step orm.WorkflowSessionStep, value *executor.AttemptContext) error {
	var s orm.WorkflowSession
	if err := tx.First(&s, "id=?", step.SessionID).Error; err != nil {
		return err
	}
	repairs, err := adaptiveInputRevisions(tx, s)
	if err != nil {
		return err
	}
	for _, repair := range repairs {
		if !slices.Contains(repair.Consumers, step.StepID) {
			continue
		}
		var row orm.WorkflowSlotRevision
		if err := tx.First(&row, "id=? AND session_id=?", repair.RevisionID, s.ID).Error; err != nil {
			return err
		}
		raw, err := LoadSlotRevisionValue(ctx, tx, row)
		if err != nil {
			return err
		}
		result := tx.Model(&orm.WorkflowAttemptInputBinding{}).Where("attempt_id=? AND material_revision_id=?", step.ID, repair.SourceID).Updates(map[string]any{"material_revision_id": row.ID, "source_type": "artifact", "source_id": row.ID, "source_revision": fmt.Sprintf("%d", row.Revision), "content_hash": fmt.Sprintf("sha256:%x", sha256.Sum256(raw))})
		if result.Error != nil {
			return result.Error
		}
		encoded, err := json.Marshal(value.Inputs)
		if err != nil {
			return err
		}
		var inputs map[string]any
		if err := json.Unmarshal(encoded, &inputs); err != nil {
			return err
		}
		replaced := false
		var replace func(any)
		replace = func(item any) {
			switch v := item.(type) {
			case []any:
				for _, child := range v {
					replace(child)
				}
			case map[string]any:
				if v["source_revision_id"] == repair.SourceID || v["source_type"] == "artifact" && v["source_id"] == repair.SourceID {
					v["source_type"], v["source_id"], v["source_revision_id"] = "artifact", row.ID, row.ID
					v["source_revision"] = fmt.Sprintf("%d", row.Revision)
					v["content_hash"] = fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
					replaced = true
				} else {
					for _, child := range v {
						replace(child)
					}
				}
			}
		}
		replace(inputs)
		if !replaced && result.RowsAffected == 0 {
			continue
		} // A newer user-selected revision supersedes the correction.
		value.Inputs = inputs
		value.Instruction += "\nUse the corrected, revision-bound input for " + row.SlotID + ". Its earlier producer output remains historical; do not reread it or rerun that producer."
	}
	return nil
}

// Durable bindings prove which revision reached an executing consumer, even if
// that execution later failed. Binding evidence is not a claim of task success.
type adaptiveInputCorrectionEvidence struct {
	SlotID      string `json:"slotId"`
	Consumer    string `json:"consumer"`
	RevisionKey string `json:"revisionKey"`
	ContentHash string `json:"contentHash"`
	Used        bool   `json:"used"`
}

func adaptiveInputCorrectionEvidenceFor(db *gorm.DB, s orm.WorkflowSession) ([]adaptiveInputCorrectionEvidence, error) {
	repairs, err := adaptiveInputRevisions(db, s)
	if err != nil {
		return nil, err
	}
	var result []adaptiveInputCorrectionEvidence
	for _, repair := range repairs {
		var row orm.WorkflowSlotRevision
		if err := db.First(&row, "id=? AND session_id=?", repair.RevisionID, s.ID).Error; err != nil {
			return nil, err
		}
		raw, err := LoadSlotRevisionValue(db.Statement.Context, db, row)
		if err != nil {
			return nil, err
		}
		hash := fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
		for _, consumer := range repair.Consumers {
			var attempts []orm.WorkflowSessionStep
			if err := db.Where("session_id=? AND step_id=? AND validity='effective' AND status IN ?", s.ID, consumer, []string{"running", "succeeded", "failed"}).Find(&attempts).Error; err != nil {
				return nil, err
			}
			used := false
			for _, attempt := range attempts {
				var count int64
				if err := db.Model(&orm.WorkflowAttemptInputBinding{}).Where("attempt_id=? AND material_revision_id=? AND content_hash=?", attempt.ID, row.ID, hash).Count(&count).Error; err != nil {
					return nil, err
				}
				used = used || count > 0
			}
			result = append(result, adaptiveInputCorrectionEvidence{SlotID: row.SlotID, Consumer: consumer, RevisionKey: adaptiveEvidenceKey(s.ID, row.ID), ContentHash: hash, Used: used})
		}
	}
	return result, nil
}
