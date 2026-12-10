package workflow

import (
	"bytes"
	"slices"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
)

// Reuse carries immutable content, not a new execution. Preserve the original
// verification only for the exact retained outputs, separately from new receipts.
func reusedPublicationEvidence(db *gorm.DB, sessionID string, attempt orm.WorkflowSessionStep, materials []orm.WorkflowSlotRevision) ([]adaptivePublicationVerification, error) {
	byProducer := map[string][]orm.WorkflowSlotRevision{}
	frontier := []orm.WorkflowSlotRevision{}
	for _, current := range materials {
		if current.ProducerAttemptID == attempt.ID && current.ChangeSource == "reuse" {
			frontier = append(frontier, current)
		}
	}
	for len(frontier) > 0 {
		parents, err := publicationParents(db, sessionID, frontier)
		if err != nil {
			return nil, err
		}
		next := []orm.WorkflowSlotRevision{}
		for _, row := range frontier {
			if row.RestoredFromRevision == nil || *row.RestoredFromRevision >= row.Revision {
				continue
			}
			source, found := parents[publicationRevisionKey(row, *row.RestoredFromRevision)]
			if !found {
				return nil, gorm.ErrRecordNotFound
			}
			same := source.HumanArtifactID != nil && row.HumanArtifactID != nil && *source.HumanArtifactID == *row.HumanArtifactID
			if source.HumanArtifactID == nil && row.HumanArtifactID == nil {
				same = len(row.ContentSnapshot) > 0 && bytes.Equal(source.ContentSnapshot, row.ContentSnapshot)
			}
			if !same || source.StepID != attempt.StepID {
				continue
			}
			if source.ChangeSource == "reuse" {
				next = append(next, source)
			} else if (source.ChangeSource == "host" || source.ChangeSource == "ai") && source.ArtifactSeq != nil {
				byProducer[source.ProducerAttemptID] = append(byProducer[source.ProducerAttemptID], source)
			}
		}
		frontier = next
	}
	result := []adaptivePublicationVerification{}
	for producer, outputs := range byProducer {
		var source orm.WorkflowSessionStep
		if err := db.Where("id=? AND session_id=? AND step_id=?", producer, sessionID, attempt.StepID).First(&source).Error; err != nil {
			return nil, err
		}
		if source.Status != "succeeded" {
			continue
		}
		var records []orm.SubAgentStep
		if err := db.Table("sub_agent_steps AS log").Select("log.content,log.role").Joins("JOIN sub_agent_tasks AS task ON task.id=log.task_id AND task.agent_type='workflow_step'").Where("log.task_id=? AND log.role IN ?", source.TaskID, []string{"assistant", "tool"}).Order("log.seq").Scan(&records).Error; err != nil {
			return nil, err
		}
		receipts, _, err := adaptiveToolReceipts(records)
		if err != nil {
			return nil, err
		}
		for _, receipt := range receipts {
			v := receipt.Verification
			if receipt.Status != "succeeded" || v == nil || v.AttemptID != producer || v.StepID != attempt.StepID {
				continue
			}
			v.Outputs = slices.DeleteFunc(v.Outputs, func(output adaptiveVerifiedMaterial) bool {
				return !slices.ContainsFunc(outputs, func(row orm.WorkflowSlotRevision) bool {
					return row.SlotID == output.Slot && *row.ArtifactSeq == output.Seq
				})
			})
			if len(v.Outputs) == 0 {
				continue
			}
			v.AttemptID = adaptiveEvidenceKey(sessionID, v.AttemptID)
			v.Revision = adaptiveEvidenceKey(sessionID, v.Revision)
			result = append(result, *v)
		}
	}
	return result, nil
}

// Load one ancestry level in bounded batches; each output still has its own
// immutable-content and producer checks before following the next revision.
type publicationRevisionID struct {
	Slot            string
	Index, Revision int
}

func publicationRevisionKey(row orm.WorkflowSlotRevision, revision int) publicationRevisionID {
	index := -1
	if row.ListIndex != nil {
		index = *row.ListIndex
	}
	return publicationRevisionID{row.SlotID, index, revision}
}

func publicationParents(db *gorm.DB, sessionID string, rows []orm.WorkflowSlotRevision) (map[publicationRevisionID]orm.WorkflowSlotRevision, error) {
	keys := [][]any{}
	seen := map[publicationRevisionID]bool{}
	for _, row := range rows {
		if row.RestoredFromRevision == nil || *row.RestoredFromRevision >= row.Revision {
			continue
		}
		key := publicationRevisionKey(row, *row.RestoredFromRevision)
		if !seen[key] {
			keys = append(keys, []any{key.Slot, key.Index, key.Revision})
			seen[key] = true
		}
	}
	result := map[publicationRevisionID]orm.WorkflowSlotRevision{}
	for start := 0; start < len(keys); start += 100 {
		var parents []orm.WorkflowSlotRevision
		if err := db.Where("session_id = ? AND (slot_id, COALESCE(list_index,-1), revision) IN ?",
			sessionID, keys[start:min(start+100, len(keys))]).Find(&parents).Error; err != nil {
			return nil, err
		}
		for _, row := range parents {
			result[publicationRevisionKey(row, row.Revision)] = row
		}
	}
	return result, nil
}
