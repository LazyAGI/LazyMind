package workflow

import (
	"encoding/json"
	"fmt"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/graphengine"
)

// Limits follow the currently viable graph plus steps that have already run.
// Frozen choices and skips exclude unexecuted branches; unresolved choices retain
// their candidates until the runtime selects one. Past usage is never refunded.
// Callers persist this value under the session lock; read APIs may compute a copy.
func refreshAdaptiveEvaluationLimits(db *gorm.DB, s orm.WorkflowSession, run *orm.WorkflowAdaptiveRun) error {
	var revision orm.WorkflowRevision
	if err := db.First(&revision, "id=?", s.WorkflowRevisionID).Error; err != nil {
		return err
	}
	var graph graphengine.CompiledStateGraph
	if err := json.Unmarshal(revision.CompiledGraph, &graph); err != nil {
		return err
	}
	var routes []orm.WorkflowRouteDecision
	if err := db.Where("session_id=? AND validity='effective'", s.ID).Order("state_version, created_at, id").Find(&routes).Error; err != nil {
		return err
	}
	exits := map[string][]string{}
	for _, edge := range graph.ControlEdges {
		exits[edge.From] = append(exits[edge.From], edge.To)
	}
	for _, route := range routes {
		var targets []string
		if err := json.Unmarshal(route.ActivatedJSON, &targets); err != nil {
			return fmt.Errorf("invalid route while budgeting: %w", err)
		}
		exits[route.FromStepID] = targets
	}
	visited, steps := map[string]bool{}, map[string]bool{}
	var visit func(string)
	visit = func(id string) {
		if visited[id] {
			return
		}
		visited[id] = true
		if _, exists := graph.Nodes[id]; exists {
			steps[id] = true
		}
		for _, next := range exits[id] {
			visit(next)
		}
	}
	visit("__start__")
	var executed []string
	if err := db.Model(&orm.WorkflowSessionStep{}).Where("session_id=?", s.ID).Distinct().Pluck("step_id", &executed).Error; err != nil {
		return err
	}
	for _, id := range executed {
		steps[id] = true
	}
	// Include assessments already charged, including imported historical boundaries.
	var assessed []string
	if err := db.Model(&orm.WorkflowAdaptiveAssessment{}).Where("session_id=? AND complete=? AND phase <> 'unassessed'", s.ID, false).Distinct().Pluck("scope", &assessed).Error; err != nil {
		return err
	}
	for _, id := range assessed {
		steps[id] = true
	}
	run.StepEvaluationLimit = max(len(steps), run.StepEvaluations)
	run.ReassessmentLimit = max(min(len(steps), 6), run.Reassessments)
	run.FinalEvaluationLimit = max(run.AdjustmentLimit+1+run.UserRecoveries, run.FinalEvaluations)
	run.EvaluationLimit = run.StepEvaluationLimit + run.ReassessmentLimit + run.FinalEvaluationLimit
	return nil
}
