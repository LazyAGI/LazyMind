package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/displaystate"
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
