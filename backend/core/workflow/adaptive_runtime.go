package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/modelconfig"
)

// The optimizer runs at a quiescent terminal boundary, before native advancement.
// Network inference is outside the transaction; applying the result fences every
// user stop, edit and transition through StateVersion. The enable flag separately
// gates amendments without cancelling an already admitted quality assessment.
type adaptiveBoundaryTaskKey struct{}

func optimizeAdaptiveBoundary(ctx context.Context, db *gorm.DB, sessionID, taskID, stepID, status, summary string, evaluate func(context.Context, adaptiveEvaluation) (adaptiveProposal, error)) (bool, error) {
	ctx = context.WithValue(ctx, adaptiveBoundaryTaskKey{}, taskID)
	changed, err := coordinateAdaptiveReuse(ctx, db, sessionID, taskID, evaluate)
	if err != nil {
		return changed, err
	}
	for {
		applied, err := optimizeAdaptiveOnce(ctx, db, sessionID, taskID, stepID, status, summary, evaluate)
		changed = changed || applied
		if err != nil {
			return changed, err
		}
		versionID, err := adaptiveComparisonRefinement(db.WithContext(ctx), sessionID, taskID)
		if err != nil {
			return changed, err
		}
		if versionID != "" {
			// Adoption or rollback selects a result, not necessarily an accepted
			// result. Plan from that selected evidence while budgets permit.
			// A version-bound claim also deduplicates reruns with unchanged graphs.
			taskID, stepID, status, summary = uuid.NewSHA1(uuid.NameSpaceOID, []byte("adaptive-refine:"+sessionID+":"+versionID)).String(), "__workflow__", "succeeded", "本轮比较已完成，当前保留产物仍未通过最终验收。请针对剩余有证据的差距判断是否继续调整，不要重复已验证无效的方案。"
			continue
		}
		if !applied {
			return changed, nil
		}
		reused, err := coordinateAdaptiveReuse(ctx, db, sessionID, taskID, evaluate)
		changed = changed || reused
		if err != nil {
			return changed, err
		}
		var current orm.WorkflowSession
		if err := db.First(&current, "id=?", sessionID).Error; err != nil {
			return changed, err
		}
		var newest orm.WorkflowConversationVersion
		if err := db.Where("session_id=?", current.ID).Order("ordinal DESC").First(&newest).Error; err != nil {
			return changed, err
		}
		if newest.ID != current.AdaptiveVersionID && (newest.Selection == "rejected" || newest.Selection == "unverified") {
			return changed, nil
		}
		if newest.Selection == "trial" && isAdaptiveArtifactRepair(newest) {
			// Revision edits produce no new step callback. Compare before any
			// ordinary consumer can see the tentative bundle, including forward
			// input corrections. Ordinary downstream work is not a repair trial.
			taskID = uuid.NewSHA1(uuid.NameSpaceOID, []byte("adaptive-repair:"+newest.ID)).String()
			continue
		}
		if current.Status != SessionStatusCompleted {
			return changed, nil
		}
		// A skip can finish the new revision without another task callback.
		// Assess that exact revision before settlement; each amendment is bounded
		// by both the adjustment limit and the independent final-assessment pool.
		taskID, stepID, status, summary = uuid.NewSHA1(uuid.NameSpaceOID, []byte("adaptive-final:"+current.ID+":"+current.WorkflowRevisionID)).String(), "__workflow__", "succeeded", "工作流调整后已到达终点，请进行完整最终验收。"
	}
}

// Only the completed comparison at this callback can reopen planning. Ordinary
// assessments, uncertain comparisons, intermediate steps and stale callbacks cannot.
// Deterministic delivery failures may also refine the plan after rollback: their
// cause is known, unlike an unavailable evaluator or uncertain quality judgment.
func adaptiveComparisonRefinement(db *gorm.DB, sessionID, taskID string) (string, error) {
	var s orm.WorkflowSession
	if err := db.First(&s, "id=?", sessionID).Error; err != nil {
		return "", err
	}
	if !s.AdaptiveEnabled || s.Dismissed || s.Status != SessionStatusCompleted || s.AdaptiveVersionID == "" {
		return "", nil
	}
	var run orm.WorkflowAdaptiveRun
	if err := db.Where("session_id=?", s.ID).Find(&run).Error; err != nil {
		return "", err
	}
	if run.Result != "running" || run.Acceptance != "needs_improvement" || run.StopReason != "" {
		return "", nil
	}
	var v orm.WorkflowConversationVersion
	if err := db.Where("session_id=?", s.ID).Order("ordinal DESC").First(&v).Error; err != nil {
		return "", err
	}
	if (v.Selection != "adopted" && v.Selection != "rejected" && v.Selection != "unverified") || v.ComparisonJSON == "" {
		return "", nil
	}
	var decision adaptiveDecision
	if err := json.Unmarshal([]byte(v.ComparisonJSON), &decision); err != nil {
		return "", err
	}
	deliveryFailure := v.Selection == "unverified" && (decision.FailureCode == "incomplete_delivery" || decision.FailureCode == "missing_artifacts")
	if (!deliveryFailure && decision.Comparison == nil) || decision.AssessmentID == "" {
		return "", nil
	}
	var a orm.WorkflowAdaptiveAssessment
	query := db.Where("id=? AND task_id=? AND version_id=?", decision.AssessmentID, taskID, v.ID)
	if deliveryFailure {
		query = query.Where("phase='error'")
	} else {
		query = query.Where("phase='completed' AND complete=?", true)
	}
	if err := query.Find(&a).Error; err != nil {
		return "", err
	}
	if a.ID == "" {
		return "", nil
	}
	if v.Selection == "adopted" && (run.LastAssessmentID != a.ID || s.AdaptiveVersionID != v.ID) {
		return "", nil
	}
	return v.ID, nil
}

func optimizeAdaptiveOnce(ctx context.Context, db *gorm.DB, sessionID, taskID, stepID, status, summary string, evaluate func(context.Context, adaptiveEvaluation) (adaptiveProposal, error)) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, adaptiveEvaluationTimeout)
	defer cancel()
	db = db.WithContext(ctx)
	var s orm.WorkflowSession
	if err := db.WithContext(ctx).First(&s, "id=?", sessionID).Error; err != nil {
		return false, err
	}
	if !s.Dismissed && s.Status != "stopped" && s.Status != "pausing" && status != "interrupted" && status != "canceled" {
		if handled, changed, err := optimizeAdaptiveTrialBoundary(ctx, db, s, taskID, stepID, evaluate); handled {
			return changed, err
		}
	}
	if !adaptiveAssessmentEnabled(s) || s.Dismissed || s.Status == "stopped" || s.Status == "pausing" || status == "interrupted" || status == "canceled" {
		return false, nil
	}
	if !adaptiveHostSupported(s) {
		return false, fmt.Errorf("automatic optimization requires the current workflow control protocol")
	}
	var current orm.WorkflowConversationVersion
	var files map[string]string
	claimed := false
	var run orm.WorkflowAdaptiveRun
	var assessment orm.WorkflowAdaptiveAssessment
	observedVersion := s.StateVersion
	snapshot, err := adaptiveSnapshot(ctx, db, s)
	if err != nil {
		return false, recordAdaptiveError(db, s, err)
	}
	err = common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		claimed = false
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&s, "id=?", sessionID).Error; err != nil {
			return err
		}
		if !adaptiveAssessmentEnabled(s) || s.AdaptiveAttemptID == taskID || s.Dismissed || s.Status == "stopped" || s.Status == "pausing" {
			return nil
		}
		if s.StateVersion != observedVersion {
			return errAdaptiveConflict
		}
		if !s.AdaptiveEnabled {
			var existing int64
			if err := tx.Model(&orm.WorkflowAdaptiveRun{}).Where("session_id=?", s.ID).Count(&existing).Error; err != nil {
				return err
			}
			if existing == 0 {
				return nil
			}
		}
		var running int64
		if err := tx.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND validity='effective' AND status IN ?", sessionID, []string{"pending", "queued", "claimed", "running"}).Count(&running).Error; err != nil {
			return err
		}
		if running > 0 {
			return nil
		}
		if err := tx.First(&current, "id=? AND session_id=?", s.AdaptiveVersionID, s.ID).Error; err != nil {
			return err
		}
		if waiting, err := adaptiveEvaluationWaiting(ctx, tx, s, stepID, status); err != nil || waiting {
			return err
		}
		var claimErr error
		run, assessment, claimed, claimErr = claimAdaptiveAssessment(ctx, tx, s, taskID, stepID, snapshot)
		if claimErr != nil || !claimed {
			return claimErr
		}
		outcome := "pending"
		if status == "failed" {
			outcome = "failed"
		}
		if err := tx.Model(&current).Update("outcome", outcome).Error; err != nil {
			return err
		}
		var err error
		files, err = adaptiveFiles(tx, s.WorkflowRevisionID)
		if err != nil {
			return err
		}
		s.StateVersion++
		s.AdaptiveAttemptID = taskID
		if err := tx.Model(&s).Updates(map[string]any{"adaptive_attempt_id": taskID, "adaptive_error": "", "state_version": s.StateVersion}).Error; err != nil {
			return err
		}
		claimed = true
		return nil
	})
	if err != nil || !claimed {
		return false, err
	}
	config, err := modelconfig.LoadConversationLLMConfig(ctx, db, s.CreateUserID, s.ConversationID)
	if err != nil {
		return false, recordAdaptiveError(db, s, err)
	}
	var versions []orm.WorkflowConversationVersion
	if err := db.Where("session_id=?", s.ID).Order("ordinal").Find(&versions).Error; err != nil {
		return false, recordAdaptiveError(db, s, err)
	}
	history := []string{}

	for _, v := range versions {
		history = append(history, v.Summary+" ("+v.Outcome+", "+v.Selection+") "+v.ChangesJSON+" "+v.ComparisonJSON)
	}
	runtime, err := adaptiveRuntimeEvidence(ctx, db, s, files)
	if err != nil {
		return false, recordAdaptiveError(db, s, err)
	}
	var criteria []adaptiveCriterion
	if err := json.Unmarshal([]byte(run.CriteriaJSON), &criteria); err != nil {
		return false, recordAdaptiveError(db, s, err)
	}
	var requirements []adaptiveRequirement
	if err := json.Unmarshal([]byte(run.RequirementsJSON), &requirements); err != nil {
		return false, recordAdaptiveError(db, s, err)
	}
	references, err := adaptiveReferences(db, s)
	if err != nil {
		return false, recordAdaptiveError(db, s, err)
	}
	execution, err := captureAdaptiveExecutionEvidence(db.WithContext(ctx), s)
	if err != nil {
		return false, recordAdaptiveError(db, s, err)
	}
	memory, err := adaptiveExperiments(versions)
	if err != nil {
		return false, recordAdaptiveError(db, s, err)
	}
	assessmentOnly := run.StopReason != ""
	proposal, err := evaluate(ctx, adaptiveEvaluation{AssessmentOnly: assessmentOnly, EvaluationWaitSupported: !assessmentOnly, MechanismVersion: 1, Experiments: memory, Execution: execution, References: references, Requirements: requirements, Criteria: criteria, WorkflowMode: s.WorkflowMode, Runtime: runtime, SessionID: s.ID, StepID: stepID, Result: status + ": " + summary, Intent: s.IntentContext, WorkflowYAML: files["workflow.yaml"], StateYAML: files["scenario/state.yml"], Artifacts: assessment.ArtifactsJSON, LLMConfig: config, History: history})
	if err != nil {
		return false, recordAdaptiveError(db, s, err)
	}
	if proposal.Summary == "" {
		return false, recordAdaptiveError(db, s, fmt.Errorf("optimizer returned an empty assessment"))
	}
	if assessmentOnly && (len(proposal.Operations) != 0 || proposal.Experiment != nil || proposal.Stop != nil || (proposal.Feedback != nil && proposal.Feedback.Wait != nil)) {
		return false, recordAdaptiveError(db, s, fmt.Errorf("assessment-only response cannot plan or defer execution"))
	}
	planningReason := ""
	if s.AdaptiveEnabled && !assessmentOnly && len(proposal.Operations) == 0 && proposal.Feedback != nil && len(proposal.Feedback.Gaps) > 0 && (proposal.Assessment.Verdict == "needs_improvement" || proposal.Assessment.Verdict == "blocked") {
		contextKey, contextErr := adaptiveExperimentContext(proposal.Feedback.Requirements, assessment.ArtifactsJSON)
		if contextErr != nil {
			return false, recordAdaptiveError(db, s, contextErr)
		}
		planningReason = adaptiveNoCandidateReason(proposal, memory, execution, contextKey)
		proposal.Feedback.Planning = &adaptivePlanningRecord{Reason: planningReason, Evidence: proposal.Stop}
	}
	run, err = recordAdaptiveAssessment(ctx, db, s, assessment, proposal)
	if err != nil {
		return false, recordAdaptiveError(db, s, err)
	}
	outcome := "pending"
	if proposal.Assessment.Verdict == "needs_improvement" || proposal.Assessment.Verdict == "blocked" {
		outcome = "failed"
	}
	if s.Status == SessionStatusCompleted && proposal.Assessment.Verdict == "passed" {
		outcome = "passed"
	}
	if len(proposal.Operations) == 0 || !s.AdaptiveEnabled {
		// A missing candidate at an intermediate boundary is local to that evidence.
		// Later normal steps may supply new capabilities/inputs. Freeze optimization
		// only at a terminal boundary; always retain the scoped planning record.
		terminalReason := planningReason
		if s.Status != SessionStatusCompleted && status != "failed" {
			terminalReason = ""
		}
		return false, finishAdaptiveAssessment(ctx, db, s, current.ID, outcome, "", terminalReason)
	}
	if run.StopReason != "" {
		return false, finishAdaptiveAssessment(ctx, db, s, current.ID, "failed", "")
	}
	if repeated, err := repeatsRejectedAdaptivePlan(versions, proposal); err != nil {
		return false, recordAdaptiveError(db, s, err)
	} else if repeated {
		return false, finishAdaptiveAssessment(ctx, db, s, current.ID, outcome, "本次方案与已验证无改善的方案相同，已保留原结果。")
	}
	proposal = resolveAdaptiveMode(s.WorkflowMode, proposal)
	changed, affected, err := applyAdaptivePatch(files, proposal)
	if err != nil {
		return false, recordAdaptiveError(db, s, err)
	}
	err = commitAdaptiveOptimization(ctx, db, s, current, changed, affected, proposal)
	if errors.Is(err, errAdaptiveRepairDeferred) {
		return false, finishAdaptiveAssessment(ctx, db, s, current.ID, outcome, err.Error())
	}
	if errors.Is(err, errAdaptiveDisabled) {
		return false, finishAdaptiveAssessment(ctx, db, s, current.ID, outcome, "")
	}
	if errors.Is(err, errAdaptiveConflict) {
		return false, err
	}
	if errors.Is(err, errAdaptiveBudget) {
		if _, finishErr := finishAdaptiveRun(ctx, db, s.ID, adaptiveBudgetReason(err), false); finishErr != nil {
			return false, finishErr
		}
		return false, finishAdaptiveAssessment(ctx, db, s, current.ID, "failed", "")
	}
	if err != nil {
		return false, recordAdaptiveError(db, s, err)
	}
	NotifyWorkflowRuntimeUpdated(ctx, db, s.ID, taskID, "optimized")
	return true, nil
}
func finishAdaptiveAssessment(ctx context.Context, db *gorm.DB, expected orm.WorkflowSession, versionID, outcome, message string, stopReason ...string) error {
	return common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		var s orm.WorkflowSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&s, "id=?", expected.ID).Error; err != nil {
			return err
		}
		if s.StateVersion != expected.StateVersion || s.AdaptiveVersionID != expected.AdaptiveVersionID || s.Dismissed {
			return errAdaptiveConflict
		}
		if err := tx.Model(&orm.WorkflowConversationVersion{}).Where("session_id=? AND id=?", s.ID, versionID).Update("outcome", outcome).Error; err != nil {
			return err
		}
		if len(stopReason) > 0 && stopReason[0] != "" {
			if err := tx.Model(&orm.WorkflowAdaptiveRun{}).Where("session_id=? AND stop_reason=''", s.ID).Update("stop_reason", stopReason[0]).Error; err != nil {
				return err
			}
		}
		if err := tx.Model(&s).Update("adaptive_error", message).Error; err != nil {
			return err
		}
		return appendSessionStateEvent(tx, s, "workflow.patch", json.RawMessage(`{}`))
	})
}

// Error persistence has its own bounded cleanup context: an expired model or
// preparation deadline must not prevent recording an unknown assessment.
func recordAdaptiveError(db *gorm.DB, s orm.WorkflowSession, cause error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(db.Statement.Context), adaptiveEvaluationTimeout)
	defer cancel()
	message := "自动优化未完成：" + cause.Error()
	err := common.TransactionWithSQLiteBusyRetry(ctx, db.WithContext(ctx), func(tx *gorm.DB) error {
		var current orm.WorkflowSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, "id=?", s.ID).Error; err != nil {
			return err
		}
		if current.StateVersion != s.StateVersion {
			return errAdaptiveConflict
		}
		if err := tx.Model(&current).Update("adaptive_error", message).Error; err != nil {
			return err
		}
		if s.AdaptiveVersionID != "" {
			return tx.Model(&orm.WorkflowAdaptiveAssessment{}).Where("session_id=? AND task_id=? AND phase='evaluating'", s.ID, s.AdaptiveAttemptID).Updates(map[string]any{"phase": "error", "verdict": "unknown", "summary": message}).Error
		}
		return nil
	})
	if err != nil {
		return err
	}
	return cause
}
