package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/executor"
)

// A replacement may need to transform its previous output. Invalidating that
// output is still correct; bind its exact checkpoint revision as a distinct,
// read-only input instead of reselecting it or falling back to stale outputs.
func bindAdaptiveTrialSources(ctx context.Context, db *gorm.DB, step orm.WorkflowSessionStep, value *executor.AttemptContext) error {
	var s orm.WorkflowSession
	if err := db.WithContext(ctx).First(&s, "id=?", step.SessionID).Error; err != nil {
		return err
	}
	if s.AdaptiveVersionID == "" {
		return nil
	}
	var v orm.WorkflowConversationVersion
	if err := db.WithContext(ctx).First(&v, "id=? AND session_id=?", s.AdaptiveVersionID, s.ID).Error; err != nil {
		return err
	}
	if v.Selection != "trial" || v.RevisionID != s.WorkflowRevisionID {
		return nil
	}
	t, err := decodeAdaptiveTrial(v)
	if err != nil {
		return err
	}
	if !containsString(t.Targets, step.StepID) {
		return nil
	}
	// Session evidence is dispatched only for this trial. It never becomes part
	// of the workflow package that an editor can publish for a different run.
	var operations []adaptiveOperation
	if err := json.Unmarshal([]byte(v.ChangesJSON), &operations); err != nil {
		return err
	}
	for _, op := range operations {
		if op.StepID == step.StepID && strings.TrimSpace(op.ExecutionInstruction) != "" {
			value.Instruction += "\n\nCurrent adjustment execution context:\n" + op.ExecutionInstruction
		}
	}
	var baseline orm.WorkflowAdaptiveAssessment
	if err := db.WithContext(ctx).First(&baseline, "id=? AND session_id=?", t.BaselineID, s.ID).Error; err != nil {
		return err
	}
	var artifacts []adaptiveArtifact
	if err := json.Unmarshal([]byte(baseline.ArtifactsJSON), &artifacts); err != nil {
		return err
	}
	own := []adaptiveArtifact{}
	for _, a := range artifacts {
		if a.StepID == step.StepID {
			own = append(own, a)
		}
	}
	raw, err := json.Marshal(own)
	if err != nil {
		return err
	}
	if err := verifyAdaptiveContentSnapshot(ctx, string(raw)); err != nil {
		return err
	}
	if value.Inputs == nil {
		value.Inputs = map[string]any{}
	}
	if value.PriorOutputs == nil {
		value.PriorOutputs = map[string]string{}
	}
	grouped := map[string][]map[string]any{}
	lists := map[string]bool{}
	for _, a := range own {
		var revision orm.WorkflowSlotRevision
		if err := db.WithContext(ctx).First(&revision, "id=? AND session_id=? AND step_id=?", a.ID, s.ID, step.StepID).Error; err != nil {
			return err
		}
		alias := "adaptive_source__" + a.SlotID
		if _, exists := value.Inputs[alias]; exists {
			return fmt.Errorf("adaptive source input collision: %s", alias)
		}
		snapshot := revision.ContentSnapshot
		if revision.HumanArtifactID != nil {
			var human orm.WorkflowHumanArtifact
			if err := db.WithContext(ctx).First(&human, "id=?", *revision.HumanArtifactID).Error; err != nil {
				return err
			}
			snapshot = human.Value
		}
		value.PriorOutputs[alias] = a.SlotID
		grouped[alias] = append(grouped[alias], map[string]any{"source_type": "artifact", "source_id": revision.ID, "source_revision_id": revision.ID, "content_hash": fmt.Sprintf("sha256:%x", sha256.Sum256(snapshot))})
		lists[alias] = a.ListIndex != nil
	}
	for alias, items := range grouped {
		if lists[alias] {
			value.Inputs[alias] = items
		} else {
			value.Inputs[alias] = items[0]
		}
	}
	return nil
}
