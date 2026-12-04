package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/displaystate"
	"lazymind/core/workflow/graphengine"
)

// A wait is a scheduling decision, not an assessment or a reusable verdict.
// Persist it with the assessment so a restart cannot lose its evidence boundary.
// Only Core fills these fields; the model supplies producer step IDs separately.
type adaptiveEvaluationWait struct {
	Steps          []string `json:"steps"`
	UserState      string   `json:"userState"`
	Orders         string   `json:"orders"`
	UserRecoveries int      `json:"userRecoveries"`
}

func captureAdaptiveEvaluationWait(ctx context.Context, tx *gorm.DB, s orm.WorkflowSession, a orm.WorkflowAdaptiveAssessment, p adaptiveProposal, run orm.WorkflowAdaptiveRun) (*adaptiveEvaluationWait, error) {
	if len(p.WaitForSteps) == 0 {
		return nil, nil
	}
	if len(p.WaitForSteps) > 8 || p.Feedback == nil || len(p.Feedback.Gaps) > 0 || len(p.Operations) > 0 ||
		p.Experiment != nil || p.Stop != nil || p.Assessment.Verdict != "unknown" || a.Complete || s.Status == SessionStatusCompleted {
		return nil, fmt.Errorf("evaluation wait requires incomplete evidence and no actionable gap or amendment")
	}
	graph, err := loadSessionGraph(ctx, tx, &s)
	if err != nil {
		return nil, err
	}
	snapshot, err := loadRuntimeSnapshot(ctx, tx, s.ID, graph)
	if err != nil {
		return nil, err
	}
	projection := graphengine.Project(graph, snapshot)
	seen := map[string]bool{}
	for _, step := range p.WaitForSteps {
		node, exists := graph.Nodes[step]
		projected := projection.Nodes[step]
		if !exists || seen[step] || len(node.Outputs) == 0 || projected.Execution != "none" ||
			containsString(projection.Pruned, step) || containsString(projection.Bypassed, step) {
			return nil, fmt.Errorf("evaluation wait requires unique unexecuted evidence producers: %s", step)
		}
		seen[step] = true
	}
	user, err := adaptiveUserState(tx, s)
	if err != nil {
		return nil, err
	}
	orders, err := adaptiveReuseOrders(tx, s.ID)
	if err != nil {
		return nil, err
	}
	return &adaptiveEvaluationWait{Steps: p.WaitForSteps, UserState: user, Orders: orders, UserRecoveries: run.UserRecoveries}, nil
}

// Called under the existing session lock before claiming an evaluation. Deferred
// boundaries consume no inference budget and never mark an unknown check as met.
// Trial comparison and selective reuse run before this gate and are unchanged.
func adaptiveEvaluationWaiting(ctx context.Context, tx *gorm.DB, s orm.WorkflowSession, stepID, status string) (bool, error) {
	if status != "succeeded" || s.Status == SessionStatusCompleted || s.WorkflowMode != "auto" || !s.AdaptiveEnabled {
		return false, nil
	}
	var runs []orm.WorkflowAdaptiveRun
	if err := tx.Where("session_id=?", s.ID).Find(&runs).Error; err != nil {
		return false, err
	}
	if len(runs) == 0 || runs[0].LastAssessmentID == "" || runs[0].Result != "running" {
		return false, nil
	}
	run := runs[0]
	var a orm.WorkflowAdaptiveAssessment
	if err := tx.First(&a, "id=?", run.LastAssessmentID).Error; err != nil {
		return false, err
	}
	if a.Phase != "completed" || a.Complete || a.Verdict != "unknown" ||
		a.VersionID != s.AdaptiveVersionID || a.RevisionID != s.WorkflowRevisionID {
		return false, nil
	}
	var feedback adaptiveFeedback
	if err := json.Unmarshal([]byte(a.FeedbackJSON), &feedback); err != nil {
		return false, err
	}
	wait := feedback.Wait
	if wait == nil || len(wait.Steps) == 0 || wait.UserRecoveries != run.UserRecoveries {
		return false, nil
	}
	user, err := adaptiveUserState(tx, s)
	if err != nil {
		return false, err
	}
	if user != wait.UserState {
		return false, nil
	}
	orders, err := adaptiveReuseOrders(tx, s.ID)
	if err != nil {
		return false, err
	}
	if orders != wait.Orders {
		return false, nil
	}
	pending, err := displaystate.PendingInput(tx, s)
	if err != nil || pending != nil {
		return false, err
	}
	graph, err := loadSessionGraph(ctx, tx, &s)
	if err != nil {
		return false, err
	}
	snapshot, err := loadRuntimeSnapshot(ctx, tx, s.ID, graph)
	if err != nil {
		return false, err
	}
	projection := projectSessionWithApprovalPreferences(tx, s, graph, snapshot)
	if projection.Completed || len(projection.Ready) == 0 {
		return false, nil
	}
	for _, attempt := range snapshot.Attempts {
		if attempt.Validity == "effective" && (attempt.Status == "failed" || attempt.Status == "interrupted" || attempt.Status == "cancelled" || attempt.Status == "canceled") {
			return false, nil
		}
	}
	// Never defer across a required quality checkpoint or publication boundary.
	protected := func(id string) bool {
		if graph.Runtime.Publication != nil && graph.Runtime.Publication.Step == id {
			return true
		}
		for _, check := range graph.Runtime.PostStepChecks {
			if check.StepID == id {
				return true
			}
		}
		if checkpoint := graph.Runtime.InputCheckpoint; checkpoint != nil &&
			(checkpoint.AfterStep == id || containsString(checkpoint.BeforeSteps, id)) {
			return true
		}
		return false
	}
	if protected(stepID) {
		return false, nil
	}
	for _, ready := range projection.Ready {
		if projection.Nodes[ready].RequiresApproval || protected(ready) {
			return false, nil
		}
	}
	for _, step := range wait.Steps {
		node, exists := projection.Nodes[step]
		if !exists || node.Execution != "none" || containsString(projection.Pruned, step) || containsString(projection.Bypassed, step) {
			return false, nil
		}
	}
	// New intermediate outputs are expected. Previously assessed evidence must
	// still be selected and unchanged; user edits and file mutation wake review.
	var artifacts []adaptiveArtifact
	if err := json.Unmarshal([]byte(a.ArtifactsJSON), &artifacts); err != nil {
		return false, err
	}
	for _, artifact := range artifacts {
		var count int64
		if err := tx.Model(&orm.WorkflowSlotRevision{}).Where("id=? AND session_id=? AND selected=? AND validity='effective'", artifact.ID, s.ID, true).Count(&count).Error; err != nil {
			return false, err
		}
		if count != 1 {
			return false, nil
		}
	}
	if err := verifyAdaptiveContentSnapshot(ctx, a.ArtifactsJSON); err != nil {
		if errors.Is(err, errAdaptiveContentChanged) {
			// The old scheduling basis expired. Assess the fresh snapshot via
			// the normal reader; unreadable new evidence still cannot pass.
			return false, nil
		}
		return false, err
	}
	return true, nil
}
