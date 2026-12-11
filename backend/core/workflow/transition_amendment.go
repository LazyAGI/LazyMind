package workflow

import (
	"encoding/json"
	"strings"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
)

// Called only inside admission's transaction. Rejected commands roll this back.
// Use verbatim Host-bound user content; never infer requirements from diagnostics.
func persistTransitionAmendment(tx *gorm.DB, session *orm.WorkflowSession, input string) error {
	input = strings.TrimSpace(input)
	switch strings.ToLower(strings.TrimRight(input, "。.!！")) {
	case "继续", "continue", "resume", "暂停", "pause", "停止", "stop":
		return nil
	}
	if isBareRetryInput(input) || input == sessionIntentText(session.IntentContext) {
		return nil
	}
	var doc map[string]any
	if strings.TrimSpace(session.IntentContext) != "" {
		if err := json.Unmarshal([]byte(session.IntentContext), &doc); err != nil {
			return err
		}
	}
	if doc == nil {
		doc = map[string]any{}
	}
	version, _ := doc["version"].(float64)
	if text, ok := doc["text"].(string); ok && version != 2 && strings.TrimSpace(text) != "" {
		if input == strings.TrimSpace(text) {
			return nil
		}
		doc["constraints"] = []any{text}
		delete(doc, "text")
	}
	corrections, _ := doc["corrections"].([]any)
	// Repeated delivery of the same amendment is idempotent. Older identical
	// amendments can legitimately be reinstated after an intervening correction.
	if len(corrections) > 0 && corrections[len(corrections)-1] == input {
		return nil
	}
	doc["corrections"] = append(corrections, input)
	doc["version"] = 2
	revision, _ := doc["revision"].(float64)
	doc["revision"] = revision + 1
	raw, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if err := tx.Model(session).Update("intent_context", string(raw)).Error; err != nil {
		return err
	}
	session.IntentContext = string(raw)
	return nil
}

// Extracted requirements and best scores belong to an intent version. Preserve
// package criteria and all execution budgets when the user revises that intent.
func synchronizeAdaptiveIntent(tx *gorm.DB, session orm.WorkflowSession, run orm.WorkflowAdaptiveRun) (orm.WorkflowAdaptiveRun, error) {
	var criteria []adaptiveCriterion
	if err := json.Unmarshal([]byte(run.CriteriaJSON), &criteria); err != nil {
		return run, err
	}
	goal := "满足原始用户目标与明确约束；所有要求的最终交付物齐全且可用。用户目标：" + sessionIntentText(session.IntentContext)
	changed := false
	for i := range criteria {
		if criteria[i].ID == "user_goal" && criteria[i].Requirement != goal {
			criteria[i].Requirement = goal
			changed = true
		}
	}
	if !changed {
		return run, nil
	}
	raw, err := json.Marshal(criteria)
	if err != nil {
		return run, err
	}
	previousCriteria := run.CriteriaJSON
	run.CriteriaJSON, run.RequirementsJSON = string(raw), "[]"
	run.BestAssessmentID, run.LastAssessmentID, run.Acceptance = "", "", "unknown"
	result := tx.Model(&orm.WorkflowAdaptiveRun{}).Where("session_id = ? AND criteria_json = ? AND EXISTS (SELECT 1 FROM plugin_sessions WHERE id = ? AND intent_context = ?)", session.ID, previousCriteria, session.ID, session.IntentContext).Updates(map[string]any{
		"criteria_json": run.CriteriaJSON, "requirements_json": "[]", "best_assessment_id": "", "last_assessment_id": "", "acceptance": "unknown",
	})
	if result.Error != nil {
		return run, result.Error
	}
	if result.RowsAffected != 1 {
		return run, errAdaptiveConflict
	}
	return run, nil
}
