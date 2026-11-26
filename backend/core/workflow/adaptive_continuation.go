package workflow

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
)

// Adaptive mode owns quality assessment, including its budget and errors. The
// continuation controller consumes that recorded decision rather than running a
// second evaluator. Read only this callback's assessment, never an earlier task's.
func adaptiveContinuationMessage(ctx context.Context, db *gorm.DB, s orm.WorkflowSession, taskID string) (string, bool, error) {
	if !s.AdaptiveEnabled || s.AdaptiveVersionID == "" {
		return "", false, nil
	}
	var run orm.WorkflowAdaptiveRun
	if err := db.WithContext(ctx).First(&run, "session_id=?", s.ID).Error; err != nil {
		return "", true, err
	}
	guidance := "读取最新工作流状态，继续就绪步骤或已获准的重跑；不要重复质量评估，不要把中间步骤评估当成最终验收。"
	if run.StopReason != "" {
		guidance += " 自动优化已停止（" + run.StopReason + "）；不要追加调整或未获准的重跑，保留结果并继续其余可执行步骤。"
	}
	if s.AdaptiveAttemptID == taskID && s.AdaptiveError != "" {
		return s.AdaptiveError + "\n" + guidance, true, nil
	}
	var assessment orm.WorkflowAdaptiveAssessment
	err := db.WithContext(ctx).Where("session_id=? AND task_id=?", s.ID, taskID).First(&assessment).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "本次边界未发起质量评估。\n" + guidance, true, nil
	}
	if err != nil {
		return "", true, err
	}
	if s.AdaptiveAttemptID != taskID {
		return "", true, errAdaptiveConflict
	}
	if assessment.RevisionID != s.WorkflowRevisionID {
		// The assessment justified an amendment. Its verdict belongs to the old
		// revision; the current revision must execute and receive its own verdict.
		return "本轮已应用工作流调整；当前版本尚需执行与验收。\n" + guidance, true, nil
	}
	if assessment.Phase != "completed" {
		return "本轮质量评估未完成，不据此推断内容失败。\n" + guidance, true, nil
	}
	return fmt.Sprintf("本轮质量评估：%s；达标 %d/%d 项。%s\n%s", assessment.Verdict, assessment.Met, assessment.Total, assessment.Summary, guidance), true, nil
}
