package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/controlstore"
)

var errAdaptiveDisabled = errors.New("automatic amendments were disabled during assessment")

func commitAdaptiveOptimization(ctx context.Context, db *gorm.DB, expected orm.WorkflowSession, parent orm.WorkflowConversationVersion, files map[string]string, affected []string, proposal adaptiveProposal) error {
	return commitAdaptiveChange(ctx, db, expected, parent, files, affected, proposal, false)
}

// Only the answer command resumes an existing adjustment. Persisted questions
// and answers are historical evidence, not a flag for subsequent optimizations.
func commitAdaptiveChange(ctx context.Context, db *gorm.DB, expected orm.WorkflowSession, parent orm.WorkflowConversationVersion, files map[string]string, affected []string, proposal adaptiveProposal, answering bool) error {
	return common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		var s orm.WorkflowSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&s, "id=?", expected.ID).Error; err != nil {
			return err
		}
		if s.StateVersion != expected.StateVersion || s.Dismissed || s.Status == "stopped" || s.Status == "pausing" || s.AdaptiveVersionID != parent.ID {
			return errAdaptiveConflict
		}
		if !s.AdaptiveEnabled && !answering {
			return errAdaptiveDisabled
		}
		var running int64
		if err := tx.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND validity='effective' AND status IN ?", s.ID, []string{"pending", "queued", "claimed", "running"}).Count(&running).Error; err != nil {
			return err
		}
		if running != 0 {
			return errAdaptiveConflict
		}
		if err := validateAdaptiveRuntime(ctx, tx, s, proposal); err != nil {
			return fmt.Errorf("validate adjustment for session %s: %w", s.ID, err)
		}
		if !answering {
			if err := reserveAdaptiveAdjustment(tx, s, proposal); err != nil {
				return err
			}
		}
		if len(proposal.Operations) == 1 && (proposal.Operations[0].Kind == "repair_artifacts" || proposal.Operations[0].Kind == "repair_inputs") {
			return commitAdaptiveArtifactRepair(ctx, tx, s, parent, proposal)
		}
		latestLabel, err := adaptiveLatestLabel(tx, s, parent.BaseResourceID)
		if err != nil {
			return err
		}
		var resource orm.WorkflowResource
		ref := "conversation:" + s.ID
		err = tx.Where("plugin_ref=?", ref).First(&resource).Error // workflow-naming: persistence
		if errors.Is(err, gorm.ErrRecordNotFound) {
			var base orm.WorkflowResource
			if err := tx.First(&base, "id=?", parent.BaseResourceID).Error; err != nil {
				return err
			}
			resource = base
			resource.ID = uuid.NewString()
			resource.WorkflowRef = ref
			resource.OwnerUserID = s.CreateUserID
			resource.OwnerScope = ownerScope(s.CreateUserID)
			resource.RelativeRoot = "conversations/" + s.ID + "/workflow"
			resource.Status = "conversation"
			resource.HeadRevisionID = ""
			resource.Version = 0
			resource.CreatedAt = time.Now().UTC()
			resource.UpdatedAt = resource.CreatedAt
			if err := tx.Create(&resource).Error; err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		// Version notes describe the committed edits; evaluation summaries belong
		// to assessment records and may describe a pre-adjustment failure.
		descriptions := make([]string, 0, len(proposal.Operations))
		for _, operation := range proposal.Operations {
			descriptions = append(descriptions, strings.TrimSpace(operation.Description))
		}
		changeSummary := strings.Join(descriptions, "；")
		rev, err := saveAdaptiveRevision(tx, &resource, files, changeSummary, s.CreateUserID)
		if err != nil {
			return fmt.Errorf("save adjustment revision for session %s: %w", s.ID, err)
		}
		var trial *adaptiveTrial
		if answering && parent.Selection == "trial" {
			checkpoint, err := decodeAdaptiveTrial(parent)
			if err != nil {
				return err
			}
			trial = &checkpoint
		} else if proposal.Feedback != nil {
			checkpoint, err := captureAdaptiveTrial(tx, s, proposal)
			if err != nil {
				return fmt.Errorf("capture adjustment baseline for session %s: %w", s.ID, err)
			}
			trial = &checkpoint
		}
		var attempts []orm.WorkflowSessionStep
		if trial != nil {
			retained, err := captureAdaptiveRetainedOutputs(ctx, tx, s, proposal, affected)
			if err != nil {
				return err
			}
			trial.RetainedOutputs = retained
		}
		reuse, err := captureAdaptiveReuse(ctx, tx, s, files, affected)
		if err != nil {
			return fmt.Errorf("capture reuse for session %s: %w", s.ID, err)
		}
		if err := tx.Where("session_id=? AND step_id IN ? AND validity='effective'", s.ID, affected).Find(&attempts).Error; err != nil {
			return err
		}
		if err := controlstore.InvalidateAttempts(tx, &s, attempts); err != nil {
			return err
		}
		if err := rewireAdaptiveInsertions(tx, s, proposal); err != nil {
			return err
		}
		if err := applyAdaptiveSkips(ctx, tx, &s, proposal); err != nil {
			return err
		}
		raw, _ := json.Marshal(adaptiveEditableFiles(files))
		changes, _ := json.Marshal(proposal.Operations)
		now := time.Now().UTC()
		var newest orm.WorkflowConversationVersion
		if err := tx.Where("session_id=?", s.ID).Order("ordinal DESC").First(&newest).Error; err != nil {
			return err
		}
		v := orm.WorkflowConversationVersion{Selection: "adopted", ID: uuid.NewString(), SessionID: s.ID, Ordinal: newest.Ordinal + 1, DisplayVersion: nextAdaptiveLabel(latestLabel), BaseResourceID: parent.BaseResourceID, RevisionID: rev.ID, FilesJSON: string(raw), Summary: changeSummary, ChangesJSON: string(changes), Outcome: "pending", EditVersion: 1, CreatedAt: now, UpdatedAt: now}
		if answering {
			// A clarification and its resumed execution belong to one adjustment.
			// Preserve the version identity and original pre-question checkpoint.
			v = parent
			v.RevisionID, v.FilesJSON = rev.ID, string(raw)
			v.Summary += "；" + changeSummary
			var previous []adaptiveOperation
			if err := json.Unmarshal([]byte(parent.ChangesJSON), &previous); err != nil {
				return err
			}
			merged, err := json.Marshal(append(previous, proposal.Operations...))
			if err != nil {
				return err
			}
			v.ChangesJSON = string(merged)
			v.EditVersion++
			v.UpdatedAt = now
		}
		if trial != nil {
			trial.Reuse = reuse
			if !answering {
				if err := finishAdaptiveTrialCapture(tx, trial, proposal); err != nil {
					return err
				}
			}
			raw, err := json.Marshal(trial)
			if err != nil {
				return err
			}
			v.TrialJSON = string(raw)
			v.Selection = "trial"
		} else if len(reuse.Candidates) > 0 {
			replay := adaptiveTrial{Parent: s, Reuse: reuse}
			raw, err := json.Marshal(replay)
			if err != nil {
				return err
			}
			v.TrialJSON = string(raw)
		}
		for _, op := range proposal.Operations {
			if op.Kind == "request_help" {
				v.Question, v.QuestionStepID = op.Question, op.StepID
			}
		}
		if parent.Question == "" && trial == nil {
			if err := tx.Model(&orm.WorkflowConversationVersion{}).Where("id=? AND session_id=?", parent.ID, s.ID).Update("outcome", "failed").Error; err != nil {
				return err
			}
		}
		if answering {
			if err := tx.Save(&v).Error; err != nil {
				return err
			}
		} else {
			if err := tx.Create(&v).Error; err != nil {
				return err
			}
		}
		updates := map[string]any{"adaptive_version_id": v.ID, "adaptive_error": "", "plugin_ref": ref, "plugin_revision_id": rev.ID, "plugin_revision_no": rev.RevisionNo, "plugin_tree_hash": rev.TreeHash, "plugin_remote_root": "remote://" + resource.RelativeRoot, "graph_hash": rev.GraphHash, "graph_schema_version": rev.GraphSchemaVersion, "status": SessionStatusActive, "state_version": s.StateVersion + 1, "updated_at": now} // workflow-naming: persistence
		if err := tx.Model(&s).Updates(updates).Error; err != nil {
			return err
		}
		projected, err := projectSession(ctx, tx, &s)
		if err != nil {
			return err
		}
		humanAnswerStep := ""
		if answering {
			humanAnswerStep = parent.QuestionStepID
		}
		for _, op := range proposal.Operations {
			if op.Kind == "request_help" {
				humanAnswerStep = op.StepID
			}
		}
		if err := reserveAdaptivePlan(ctx, tx, s, humanAnswerStep); err != nil {
			return err
		}
		// A skip may reach the graph end without launching another attempt.
		// Finalize under the same session lock so a concurrent stop cannot be overwritten.
		if projected.Projection.Completed {
			if err := tx.Model(&s).Update("status", SessionStatusCompleted).Error; err != nil {
				return err
			}
			projected, err = projectSession(ctx, tx, &s)
			if err != nil {
				return err
			}
		}
		payload, err := json.Marshal(projected)
		if err != nil {
			return err
		}
		return appendSessionStateEvent(tx, s, "workflow.snapshot", payload)
	})
}
