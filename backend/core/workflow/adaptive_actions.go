package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/displaystate"
	"lazymind/core/workflow/graphengine"
)

// Even an erroneous model request cannot create a human wait in automatic mode.
// Its required alternative instruction is executed with the existing permissions.
func resolveAdaptiveMode(mode string, proposal adaptiveProposal) adaptiveProposal {
	for i := range proposal.Operations {
		op := &proposal.Operations[i]
		if mode == "auto" && op.Kind == "request_help" {
			op.Kind = "update_step"
			op.Description = "自动决策：" + op.Description
			op.Instruction += "\nAutomatic execution: resolve this using available evidence and permitted tools. Do not ask the user or wait for a reply. State assumptions explicitly, never invent facts, preserve the user's requirements and acceptance criteria, and produce the best supported result."
			op.Question = ""
		}
	}
	return proposal
}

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
	raw, err := json.Marshal(map[string]any{"projection": graphengine.Project(graph, snapshot), "materials": snapshot.Materials, "insertionOptions": options})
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
				if attempt.StepID == op.StepID && attempt.Validity != "stale" && attempt.Status != "failed" && attempt.Status != "interrupted" && attempt.Status != "cancelled" {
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

// Called with the session locked. Answers become immutable execution instructions.
func answerAdaptiveInput(ctx context.Context, tx *gorm.DB, s *orm.WorkflowSession, request *displaystate.InputRequest, answer string) error {
	if s.Status == "stopped" || s.Status == "pausing" {
		return fmt.Errorf("resume the stopped workflow before answering")
	}
	var parent orm.WorkflowConversationVersion
	if err := tx.First(&parent, "id=? AND session_id=?", request.ArtifactID, s.ID).Error; err != nil {
		return err
	}
	if parent.Answer != "" || parent.Question == "" || s.AdaptiveVersionID != parent.ID {
		return errAdaptiveConflict
	}
	if err := tx.Model(&parent).Update("answer", answer).Error; err != nil {
		return err
	}
	files, err := adaptiveFiles(tx, s.WorkflowRevisionID)
	if err != nil {
		return err
	}
	var operations []adaptiveOperation
	if err := json.Unmarshal([]byte(parent.ChangesJSON), &operations); err != nil {
		return err
	}
	continuation := ""
	for _, op := range operations {
		if op.Kind == "request_help" && op.StepID == parent.QuestionStepID {
			continuation = op.Instruction
		}
	}
	if continuation == "" {
		return fmt.Errorf("adaptive question is missing its continuation instruction")
	}
	proposal := adaptiveProposal{Summary: "已保存用户补充信息，按补充信息继续执行。", Operations: []adaptiveOperation{{Kind: "update_step", StepID: parent.QuestionStepID, StepLabel: parent.QuestionStepID, Description: "根据用户答复继续执行。", Instruction: continuation + "\nUse the current user's confirmed information to complete this step; do not ask again for information already supplied.", ExecutionInstruction: "The clarification below has now been received; do not ask it again. Resume the requested work using this answer.\nUser clarification for this conversation:\nQuestion: " + parent.Question + "\nAnswer: " + strings.TrimSpace(answer)}}}
	changed, affected, err := applyAdaptivePatch(files, proposal)
	if err != nil {
		return err
	}
	// An explicit answer remains valid if the user disabled future optimization.
	parent.Answer = answer
	if err := commitAdaptiveChange(ctx, tx, *s, parent, changed, affected, proposal, true); err != nil {
		return err
	}
	return tx.First(s, "id=?", s.ID).Error
}
