package paperadapter

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/controlstore"
	"lazymind/core/workflow/executor"
)

// The retry transition carries the root across attempts with the same intent.
// A new generation or a different pinned input gets its own set of chapters.
func draftSectionScope(attempt executor.AttemptContext) (string, error) {
	root := attempt.PaperDraftRoot
	if root == "" {
		root = attempt.AttemptID
	}
	raw, err := json.Marshal([]any{attempt.SessionID, root, attempt.WorkflowRevision,
		attempt.Inputs, attempt.KnowledgeScope, attempt.LaunchRequest, attempt.UserRequest})
	if err != nil {
		return "", err
	}
	return controlstore.Hash(raw), nil
}

func (h *Adapter) draftSections(ctx context.Context, attempt executor.AttemptContext, lease string, args map[string]any) (any, error) {
	if attempt.Execution == nil || !executor.UsesPaperSectionCheckpoints(attempt.StepID, &attempt.Execution.StepExecution) {
		return nil, controlstore.Reject("TOOL_NOT_ALLOWED", "Section checkpoints require a pinned manuscript step")
	}
	scope, err := draftSectionScope(attempt)
	if err != nil {
		return nil, err
	}
	var result any
	err = controlstore.Transaction(ctx, h.DB, attempt.SessionID, func(tx *gorm.DB, session *orm.WorkflowSession) error {
		var current orm.WorkflowSessionStep
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, "id = ?", attempt.AttemptID).Error; err != nil {
			return err
		}
		if session.Status == "stopped" || session.Dismissed || current.Validity != "effective" ||
			(current.Status != "running" && current.Status != "claimed") || current.LeaseToken != lease ||
			current.LeaseExpiresAt == nil || !current.LeaseExpiresAt.After(time.Now()) {
			return controlstore.Reject("EXECUTION_FENCED", "Manuscript attempt is no longer active")
		}
		chapters := tx.Model(&orm.PaperDraftSection{}).Where("scope_id = ?", scope)
		if _, saving := args["markdown"]; !saving {
			var rows []orm.PaperDraftSection
			if args["include_text"] != true {
				chapters = chapters.Omit("Markdown")
			}
			if err := chapters.Order("section_id").Find(&rows).Error; err != nil {
				return err
			}
			result = rows
			return nil
		}
		index, ok := args["section_id"].(float64)
		markdown, hasText := args["markdown"].(string)
		metadata, _ := args["metadata"].(string)
		if !ok || index < 1 || index != float64(int(index)) || !hasText || strings.TrimSpace(markdown) == "" {
			return controlstore.Reject("INVALID_ARGUMENT", "Invalid manuscript section")
		}
		row := orm.PaperDraftSection{SessionID: session.ID, ScopeID: scope, SectionID: int(index), Markdown: markdown,
			SHA256: controlstore.Hash([]byte(markdown)), Metadata: metadata}
		var rows int64
		if err := chapters.Count(&rows).Error; err != nil {
			return err
		}
		if int64(row.SectionID) <= rows {
			var previous orm.PaperDraftSection
			if err := chapters.Where("section_id = ?", row.SectionID).Take(&previous).Error; err != nil {
				return err
			}
			if previous.SHA256 != row.SHA256 || previous.Metadata != metadata {
				return controlstore.Reject("SECTION_CONFLICT", "Completed manuscript section cannot be replaced")
			}
		} else {
			if int64(row.SectionID) != rows+1 {
				return controlstore.Reject("SECTION_OUT_OF_ORDER", "Save the next pending manuscript section first")
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		}
		result = map[string]any{"section_id": row.SectionID, "sha256": row.SHA256}
		return nil
	})
	return result, err
}
