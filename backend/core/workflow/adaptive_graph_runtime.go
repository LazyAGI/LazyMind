package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/displaystate"
	"lazymind/core/workflow/graphengine"
)

// Adaptive operations use the same graph projector, material evaluator and route
// resolver as ordinary execution; this adapter persists their execution facts.
func adaptiveRuntimeEvidence(ctx context.Context, db *gorm.DB, s orm.WorkflowSession, files map[string]string) (string, error) {
	graph, err := loadSessionGraph(ctx, db, &s)
	if err != nil {
		return "", err
	}
	snapshot, err := loadRuntimeSnapshot(ctx, db, s.ID, graph)
	if err != nil {
		return "", err
	}
	options, err := adaptiveInsertionOptions(files)
	if err != nil {
		return "", err
	}
	var run orm.WorkflowAdaptiveRun
	if err := db.WithContext(ctx).First(&run, "session_id=?", s.ID).Error; err != nil {
		return "", err
	}
	raw, err := json.Marshal(map[string]any{"projection": graphengine.Project(graph, snapshot), "materials": snapshot.Materials, "insertionOptions": options,
		"repairBudget": adaptiveAvailableRepairs(s, run)})
	return string(raw), err
}

func validateAdaptiveRuntime(ctx context.Context, tx *gorm.DB, s orm.WorkflowSession, proposal adaptiveProposal) error {
	graph, err := loadSessionGraph(ctx, tx, &s)
	if err != nil {
		return err
	}
	snapshot, err := loadRuntimeSnapshot(ctx, tx, s.ID, graph)
	if err != nil {
		return err
	}
	projection := projectSessionWithApprovalPreferences(tx, s, graph, snapshot)
	pending, err := displaystate.PendingInput(tx, s)
	if err != nil {
		return err
	}
	if pending != nil {
		return fmt.Errorf("answer the pending workflow question before another adjustment")
	}
	for _, op := range proposal.Operations {
		switch op.Kind {
		case "rerun_step":
			found := false
			for _, attempt := range snapshot.Attempts {
				if attempt.StepID == op.StepID && attempt.Validity != "stale" {
					found = true
				}
			}
			if !found {
				return fmt.Errorf("rerun requires a previously executed step: %s", op.StepID)
			}
		case "request_help":
			if s.WorkflowMode == "auto" {
				return fmt.Errorf("automatic execution cannot wait for human input")
			}
		case "skip_step":
			if len(proposal.Operations) != 1 {
				return fmt.Errorf("skip_step must be a standalone execution adjustment")
			}
			node, exists := graph.Nodes[op.StepID]
			projected := projection.Nodes[op.StepID]
			if !exists || projected.RequiresApproval {
				return fmt.Errorf("cannot skip an unknown or approval-required step")
			}
			for _, check := range graph.Runtime.PostStepChecks {
				if check.StepID == op.StepID {
					return fmt.Errorf("cannot skip a required validation step")
				}
			}
			// A step with explicitly optional outputs can be bypassed without
			// inventing materials. An output-less action is not implicitly optional.
			if len(node.Outputs) == 0 {
				return fmt.Errorf("skip requires declared optional or reusable required outputs")
			}
			for _, output := range node.RequiredOutputs {
				evaluation := graphengine.Evaluate(&graphengine.Expression{Material: output}, snapshot.Materials)
				if !evaluation.Satisfied {
					return fmt.Errorf("cannot skip %s: required output %s is missing", op.StepID, output)
				}
				for _, witness := range evaluation.Witnesses {
					var material orm.WorkflowSlotRevision
					if err := tx.First(&material, "id=? AND session_id=?", witness.RevisionID, s.ID).Error; err != nil {
						return err
					}
					if material.ChangeSource != "human" {
						var count int64
						if err := tx.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND validity='effective' AND status='succeeded' AND (id=? OR (step_id=? AND attempt=?))", s.ID, material.ProducerAttemptID, material.StepID, material.Attempt).Count(&count).Error; err != nil {
							return err
						}
						if count == 0 {
							return fmt.Errorf("cannot reuse outputs from an unsuccessful attempt")
						}
					}
				}
			}
			for _, attempt := range snapshot.Attempts {
				if attempt.StepID == op.StepID && attempt.Validity != "stale" && attempt.Status != "failed" && attempt.Status != "interrupted" && attempt.Status != "canceled" {
					return fmt.Errorf("only an unexecuted or failed step can be skipped")
				}
			}
			// A frozen incoming route is the execution frontier. Never jump ahead over dependencies.
			found := false
			for _, route := range snapshot.Routes {
				if route.Validity == "stale" {
					continue
				}
				for _, target := range route.Activated {
					if target == op.StepID {
						found = true
					}
				}
			}
			if !found {
				return fmt.Errorf("skip target is not on the current execution frontier")
			}
		}
	}
	return nil
}

// An insertion changes a control edge, not the successful predecessor's work.
// Preserve the frozen branch decision and its witnesses; never reevaluate it
// against newer materials or manufacture an execution. The old fact remains
// available to the trial checkpoint and rollback.
func rewireAdaptiveInsertions(tx *gorm.DB, s orm.WorkflowSession, proposal adaptiveProposal) error {
	for _, op := range proposal.Operations {
		if op.Kind != "insert_step" {
			continue
		}
		var routes []orm.WorkflowRouteDecision
		if err := tx.Where("session_id=? AND from_step_id=? AND validity='effective'", s.ID, op.After).Find(&routes).Error; err != nil {
			return err
		}
		for _, route := range routes {
			var activated, pruned []string
			if err := json.Unmarshal(route.ActivatedJSON, &activated); err != nil {
				return err
			}
			if err := json.Unmarshal(route.PrunedJSON, &pruned); err != nil {
				return err
			}
			changed := false
			for _, values := range [][]string{activated, pruned} {
				for i, target := range values {
					if target == op.Before {
						values[i] = op.StepID
						changed = true
					}
				}
			}
			if !changed {
				continue
			}
			if err := tx.Model(&orm.WorkflowRouteDecision{}).Where("id=?", route.ID).Update("validity", "stale").Error; err != nil {
				return err
			}
			route.ID, route.CreatedAt, route.StateVersion = uuid.NewString(), time.Now().UTC(), s.StateVersion+1
			route.ActivatedJSON, _ = json.Marshal(activated)
			route.PrunedJSON, _ = json.Marshal(pruned)
			if err := tx.Create(&route).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

// Record a new route fact rather than deleting the node or pretending it succeeded.
// The original routes remain in history and the graph stays publishable unchanged.
func applyAdaptiveSkips(ctx context.Context, tx *gorm.DB, s *orm.WorkflowSession, proposal adaptiveProposal) error {
	for _, op := range proposal.Operations {
		if op.Kind != "skip_step" {
			continue
		}
		graph, err := loadSessionGraph(ctx, tx, s)
		if err != nil {
			return err
		}
		snapshot, err := loadRuntimeSnapshot(ctx, tx, s.ID, graph)
		if err != nil {
			return err
		}
		next := graphengine.DecideRoute(graph, op.StepID, snapshot.Materials)
		var rows []orm.WorkflowRouteDecision
		if err := tx.Where("session_id=? AND validity='effective'", s.ID).Find(&rows).Error; err != nil {
			return err
		}
		for _, row := range rows {
			var active, bypass, pruned []string
			var witnesses []graphengine.Witness
			if err := json.Unmarshal(row.ActivatedJSON, &active); err != nil {
				return err
			}
			found := false
			kept := []string{}
			for _, id := range active {
				if id == op.StepID {
					found = true
				} else {
					kept = append(kept, id)
				}
			}
			if !found {
				continue
			}
			if err := json.Unmarshal(row.BypassedJSON, &bypass); err != nil {
				return err
			}
			if err := json.Unmarshal(row.PrunedJSON, &pruned); err != nil {
				return err
			}
			if err := json.Unmarshal(row.WitnessJSON, &witnesses); err != nil {
				return err
			}
			for _, output := range graph.Nodes[op.StepID].RequiredOutputs {
				witnesses = append(witnesses, graphengine.Evaluate(&graphengine.Expression{Material: output}, snapshot.Materials).Witnesses...)
			}
			if err := tx.Model(&orm.WorkflowRouteDecision{}).Where("id=?", row.ID).Update("validity", "stale").Error; err != nil {
				return err
			}
			row.ID, row.CreatedAt, row.StateVersion = uuid.NewString(), time.Now().UTC(), s.StateVersion+1
			row.ActivatedJSON, _ = json.Marshal(append(kept, next.Activated...))
			row.BypassedJSON, _ = json.Marshal(append(append(bypass, op.StepID), next.Bypassed...))
			row.PrunedJSON, _ = json.Marshal(append(pruned, next.Pruned...))
			row.WitnessJSON, _ = json.Marshal(append(witnesses, next.Witnesses...))
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		}
		if err := tx.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND step_id=? AND validity='effective'", s.ID, op.StepID).Update("validity", "stale").Error; err != nil {
			return err
		}
	}
	return nil
}
