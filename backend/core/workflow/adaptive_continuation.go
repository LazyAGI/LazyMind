package workflow

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
)

// Invalidated downstream attempts in an admitted trial are planned execution,
// not an unacknowledged user edit. The checkpoint's user-state fence ensures a
// later real edit still requires explicit continuation.
func adaptiveContinuationAuthorized(tx *gorm.DB, s orm.WorkflowSession, targets []string) (bool, error) {
	if len(targets) == 0 {
		return false, nil
	}
	reserved, err := adaptiveContinuationTargets(tx, s)
	if err != nil {
		return false, err
	}
	for _, target := range targets {
		if !reserved[target] {
			return false, nil
		}
	}
	return true, nil
}

func adaptiveContinuationTargets(tx *gorm.DB, s orm.WorkflowSession) (map[string]bool, error) {
	if s.AdaptiveVersionID == "" {
		return nil, nil
	}
	var version orm.WorkflowConversationVersion
	if err := tx.First(&version, "id=? AND session_id=?", s.AdaptiveVersionID, s.ID).Error; err != nil {
		return nil, err
	}
	if version.Selection != "trial" {
		return nil, nil
	}
	var run orm.WorkflowAdaptiveRun
	if err := tx.First(&run, "session_id=?", s.ID).Error; err != nil {
		return nil, err
	}
	reserved, err := adaptiveReservedSteps(run)
	if err != nil || run.Result != "running" || len(reserved) == 0 {
		return nil, err
	}
	trial, err := decodeAdaptiveTrial(version)
	if err != nil {
		return nil, err
	}
	state, err := adaptiveUserState(tx, s)
	if err != nil || state != trial.UserState || run.UserRecoveries != trial.UserRecoveries {
		return nil, err
	}
	return reserved, nil
}

// Adaptive mode owns quality assessment, including its budget and errors. The
// continuation controller consumes that recorded decision rather than running a
// second evaluator. Read only this callback's assessment, never an earlier task's.
func adaptiveContinuationMessage(ctx context.Context, db *gorm.DB, s orm.WorkflowSession, taskID string) (string, bool, error) {
	if s.AdaptiveVersionID == "" {
		return "", false, nil
	}
	var assessment orm.WorkflowAdaptiveAssessment
	err := db.WithContext(ctx).Where("session_id=? AND task_id=?", s.ID, taskID).First(&assessment).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", true, err
	}
	// A toggle can disable future evaluation while this boundary is in flight.
	// Reuse its admitted assessment; unassessed disabled boundaries use the driver.
	if errors.Is(err, gorm.ErrRecordNotFound) && !s.AdaptiveEnabled {
		return "", false, nil
	}
	var run orm.WorkflowAdaptiveRun
	if err := db.WithContext(ctx).First(&run, "session_id=?", s.ID).Error; err != nil {
		return "", true, err
	}
	guidance := "读取最新工作流状态，继续就绪步骤或已获准的重跑；不要重复质量评估，不要把中间步骤评估当成最终验收。"
	if !s.AdaptiveEnabled {
		guidance += " 动态优化已关闭；不要追加工作流调整，按现有流程继续。"
	}
	if run.StopReason != "" {
		guidance += " 自动优化已停止（" + run.StopReason + "）；不要追加调整或未获准的重跑，保留结果并继续其余可执行步骤。"
	}
	if s.AdaptiveAttemptID == taskID && s.AdaptiveError != "" {
		return s.AdaptiveError + "\n" + guidance, true, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "本次边界未发起质量评估。\n" + guidance, true, nil
	}
	if s.AdaptiveAttemptID != taskID {
		return "", true, errAdaptiveConflict
	}
	if assessment.RevisionID != s.WorkflowRevisionID {
		// The assessment justified an amendment. Its verdict belongs to the old
		// revision; the current revision must execute and receive its own verdict.
		return "本轮工作流版本已变更（试运行或恢复）；读取当前版本与版本比较记录后继续。\n" + guidance, true, nil
	}
	if assessment.Phase != "completed" {
		return "本轮质量评估未完成，不据此推断内容失败。\n" + guidance, true, nil
	}
	return fmt.Sprintf("本轮质量评估：%s；达标 %d/%d 项。%s\n%s", assessment.Verdict, assessment.Met, assessment.Total, assessment.Summary, guidance), true, nil
}
