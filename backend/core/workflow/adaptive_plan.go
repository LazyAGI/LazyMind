package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/graphengine"
	workflowstore "lazymind/core/workflow/store"
)

func adaptiveReservedSteps(run orm.WorkflowAdaptiveRun) (map[string]bool, error) {
	var reserved map[string]bool
	if err := json.Unmarshal([]byte(run.ReservedStepsJSON), &reserved); err != nil {
		return nil, fmt.Errorf("invalid adaptive execution reservation: %w", err)
	}
	if reserved == nil {
		return nil, fmt.Errorf("adaptive execution reservation must be an object")
	}
	return reserved, nil
}

// Called after tentative graph/route/material updates, inside the same session
// transaction. Any failure rolls back the entire amendment, including its private
// revision, invalidations, version and allowance. No tasks run during preflight.
func reserveAdaptivePlan(ctx context.Context, tx *gorm.DB, s orm.WorkflowSession, humanAnswerStep string) error {
	graph, err := loadSessionGraph(ctx, tx, &s)
	if err != nil {
		return err
	}
	snapshot, err := loadRuntimeSnapshot(ctx, tx, s.ID, graph)
	if err != nil {
		return err
	}
	planned, err := adaptiveExecutablePlan(graph, snapshot)
	if err != nil {
		return err
	}
	var baseline orm.WorkflowConversationVersion
	if err := tx.Where("session_id=?", s.ID).Order("ordinal").First(&baseline).Error; err != nil {
		return err
	}
	var rev orm.WorkflowRevision
	if err := tx.First(&rev, "id=?", baseline.RevisionID).Error; err != nil {
		return err
	}
	var original graphengine.CompiledStateGraph
	if err := json.Unmarshal(rev.CompiledGraph, &original); err != nil {
		return err
	}
	reserved := map[string]bool{}
	for _, id := range planned {
		var count int64
		if err := tx.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND step_id=?", s.ID, id).Count(&count).Error; err != nil {
			return err
		}
		limit, err := workflowstore.AutomaticWorkflowStepAttemptLimit(ctx, tx, s.ID, id)
		if err != nil {
			return err
		}
		automaticCount, err := workflowstore.New(tx).AutomaticAttemptCount(ctx, s.ID, id)
		if err != nil {
			return err
		}
		if automaticCount >= int64(limit) && id != humanAnswerStep {
			return fmt.Errorf("调整未应用：步骤 %s 已达到原有执行次数上限，无法完成本轮调整", id)
		}
		if _, exists := original.Nodes[id]; count > 0 || !exists {
			reserved[id] = true
		}
	}
	var run orm.WorkflowAdaptiveRun
	if err := tx.First(&run, "session_id=?", s.ID).Error; err != nil {
		return err
	}
	if run.ExtraExecutions+len(reserved) > run.ExecutionLimit {
		return adaptiveBudgetError{"execution_budget"}
	}
	allowance := adaptiveAvailableRepairs(s, run)
	if !allowance.FinalPhase && len(reserved) > allowance.ExtraExecutionsRemaining {
		return errAdaptiveRepairDeferred
	}
	raw, err := json.Marshal(reserved)
	if err != nil {
		return err
	}
	run.ReservedStepsJSON = string(raw)
	// An accepted automatic amendment owns its own execution reservation.
	run.UserRecoveryStepsJSON = "{}"
	if err := refreshAdaptiveEvaluationLimits(tx, s, &run); err != nil {
		return err
	}
	return tx.Save(&run).Error
}

// Check dependency liveness to graph end assuming each step produces its declared
// required outputs. This validates the execution contract, not future model quality
// or external-service success. It never fabricates persisted execution facts.
func adaptiveExecutablePlan(graph *graphengine.CompiledStateGraph, snapshot graphengine.RuntimeSnapshot) ([]string, error) {
	// Work on detached slices: simulation must not alter a caller's runtime facts.
	snapshot.Attempts = append([]graphengine.AttemptFact(nil), snapshot.Attempts...)
	snapshot.Materials = append([]graphengine.MaterialValue(nil), snapshot.Materials...)
	snapshot.Routes = append([]graphengine.RouteFact(nil), snapshot.Routes...)
	planned := []string{}
	seen := map[string]bool{}
	for round := 0; round <= len(graph.Nodes); round++ {
		projection := graphengine.Project(graph, snapshot)
		if projection.Completed {
			return planned, nil
		}
		ready := append([]string(nil), projection.Ready...)
		for _, id := range projection.Retryable {
			if graphengine.Evaluate(graph.Nodes[id].Input, snapshot.Materials).Satisfied {
				ready = append(ready, id)
			}
		}
		sort.Strings(ready)
		progress := false
		for _, id := range ready {
			if seen[id] {
				continue
			}
			seen[id] = true
			planned = append(planned, id)
			progress = true
			for i := range snapshot.Attempts {
				if snapshot.Attempts[i].StepID == id {
					snapshot.Attempts[i].Validity = "stale"
				}
			}
			snapshot.Attempts = append(snapshot.Attempts, graphengine.AttemptFact{StepID: id, Status: "succeeded", Validity: "effective"})
			for _, output := range graph.Nodes[id].RequiredOutputs {
				snapshot.Materials = append(snapshot.Materials, graphengine.MaterialValue{MaterialID: output, RevisionID: "preflight:" + id, Valid: true})
			}
			// Freeze routing as execution would, so a later material cannot retroactively
			// change an earlier branch decision. LLM choices reserve every candidate.
			decision := graphengine.DecideRoute(graph, id, snapshot.Materials)
			for i := range snapshot.Routes {
				if snapshot.Routes[i].From == id {
					snapshot.Routes[i].Validity = "stale"
				}
			}
			snapshot.Routes = append(snapshot.Routes, graphengine.RouteFact{From: id, Activated: decision.Activated, Pruned: decision.Pruned, Bypassed: decision.Bypassed, Validity: "effective"})
		}
		if !progress {
			return nil, fmt.Errorf("调整未应用：候选工作流无法完成执行，阻塞步骤 %v", projection.Blocked)
		}
	}
	return nil, fmt.Errorf("调整未应用：候选工作流无法收敛到结束节点")
}

// A rejected, unplanned retry must not end a run that still has an admissible
// ordinary step or an execution promised to an already accepted amendment.
func adaptiveCanContinue(ctx context.Context, tx *gorm.DB, s orm.WorkflowSession, run orm.WorkflowAdaptiveRun) (bool, error) {
	graph, err := loadSessionGraph(ctx, tx, &s)
	if err != nil {
		return false, err
	}
	snapshot, err := loadRuntimeSnapshot(ctx, tx, s.ID, graph)
	if err != nil {
		return false, err
	}
	projected := graphengine.Project(graph, snapshot)
	reserved, err := adaptiveReservedSteps(run)
	if err != nil {
		return false, err
	}
	userSteps, err := adaptiveUserRecoverySteps(run)
	if err != nil {
		return false, err
	}
	for _, id := range projected.Retryable {
		if (reserved[id] || userSteps[id]) && graphengine.Evaluate(graph.Nodes[id].Input, snapshot.Materials).Satisfied {
			return true, nil
		}
	}
	var baseline orm.WorkflowConversationVersion
	if err := tx.Where("session_id=?", s.ID).Order("ordinal").First(&baseline).Error; err != nil {
		return false, err
	}
	var rev orm.WorkflowRevision
	if err := tx.First(&rev, "id=?", baseline.RevisionID).Error; err != nil {
		return false, err
	}
	var original graphengine.CompiledStateGraph
	if err := json.Unmarshal(rev.CompiledGraph, &original); err != nil {
		return false, err
	}
	for _, id := range projected.Ready {
		if reserved[id] || userSteps[id] {
			return true, nil
		}
		if _, exists := original.Nodes[id]; !exists {
			continue
		}
		var count int64
		if err := tx.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND step_id=?", s.ID, id).Count(&count).Error; err != nil {
			return false, err
		}
		if count == 0 {
			return true, nil
		}
	}
	return false, nil
}
