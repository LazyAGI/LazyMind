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
	// Dependent steps are invalidated too, even when the operation edits only
	// their producer. They must receive the repair purpose and publication
	// boundary instead of treating the previous workspace's completed state as
	// proof that this new attempt has already delivered its outputs.
	value.Instruction += "\n\nAdaptive trial execution requirements:\n" +
		"This step is executing again as part of the current adjustment. Use the current bound inputs; " +
		"previous outputs and existing workspace state are revision sources, not completed outputs of this attempt. " +
		"Before a local edit, inspect the actual target through an available reader and use only observed " +
		"identifiers and operations supported by the editor's contract; a requested missing section is not an existing edit target. " +
		"Preserve unaffected content, apply the repair, and publish all required outputs through the available tools " +
		"for this attempt before invoking completion checks. An editor that documents automatic publication also fulfills " +
		"that publication responsibility; do not require a separate publish tool or an output-slot argument unless its contract requires one. " +
		"Check the available tool descriptions before reporting a missing capability. Report unsupported edits rather than guessing targets.\n" +
		"Adjustment purpose (current trial only):"
	for _, op := range operations {
		value.Instruction += "\n- " + op.StepID + ": " + op.Description
	}
	// A downstream attempt may still have an adopted method from an earlier
	// repair in its objective. Its old local-edit scope must not prevent the
	// consumer from applying a different correction in this trial's inputs.
	for _, op := range operations {
		if op.StepID != step.StepID && strings.TrimSpace(op.ExecutionInstruction) != "" {
			value.Instruction += "\n\nCurrent adjustment at " + op.StepID + " (producer context, not this step's tool instructions):\n" + op.ExecutionInstruction
		}
	}
	value.Instruction += "\n\nDerive this attempt's affected content from the current bound inputs and current adjustment context. " +
		"A previous adjustment's local-edit target or preserve-other-items restriction does not exclude content changed by this adjustment. " +
		"Keep the original user requirements, permissions and acceptance criteria. Apply changed inputs to this step's own outputs; " +
		"do not repeat a producer's work or use its source aliases or tools unless they are explicitly bound or available to this step. " +
		"Preserve content unaffected by the current adjustment."
	if retained := t.RetainedOutputs[step.StepID]; retained != nil {
		value.Instruction += "\n\nCore has already carried the following unchanged outputs to this attempt. " +
			"They count toward its delivery; do not edit or republish them solely to claim ownership:"
		for _, row := range retained.Rows {
			address := row.SlotID + " (single output)"
			if row.ListIndex != nil {
				address = fmt.Sprintf("%s (list_index=%d)", row.SlotID, *row.ListIndex)
			}
			value.Instruction += "\n- " + address
		}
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
		if a.StepID == step.StepID && len(a.InputFor) == 0 {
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
