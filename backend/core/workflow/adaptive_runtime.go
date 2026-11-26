package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/modelconfig"
	"lazymind/core/workflow/controlstore"
	workflowstore "lazymind/core/workflow/store"
)

type adaptiveEvaluation struct {
	Criteria     []adaptiveCriterion `json:"criteria"`
	WorkflowMode string              `json:"workflow_mode"`
	Runtime      string              `json:"runtime"`
	SessionID    string              `json:"session_id"`
	StepID       string              `json:"step_id"`
	Result       string              `json:"result"`
	Intent       string              `json:"intent"`
	WorkflowYAML string              `json:"workflow_yaml"`
	StateYAML    string              `json:"state_yaml"`
	Artifacts    string              `json:"artifacts"`
	LLMConfig    map[string]any      `json:"llm_config"`
	History      []string            `json:"history"`
}

func evaluateAdaptive(ctx context.Context, request adaptiveEvaluation) (adaptiveProposal, error) {
	body, err := json.Marshal(request)
	if err != nil {
		return adaptiveProposal{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, common.ChatServiceEndpoint()+"/api/workflow/optimize", bytes.NewReader(body))
	if err != nil {
		return adaptiveProposal{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return adaptiveProposal{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return adaptiveProposal{}, fmt.Errorf("workflow optimizer returned HTTP %d", resp.StatusCode)
	}
	var out adaptiveProposal
	decoder := json.NewDecoder(io.LimitReader(resp.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&out); err != nil {
		return out, err
	}
	return out, nil
}

// The optimizer runs at a quiescent terminal boundary, before native advancement.
// Network inference is outside the transaction; applying the result fences every
// user stop, edit, toggle and transition through StateVersion.
func optimizeAdaptiveBoundary(ctx context.Context, db *gorm.DB, sessionID, taskID, stepID, status, summary string, evaluate func(context.Context, adaptiveEvaluation) (adaptiveProposal, error)) (bool, error) {
	changed := false
	for {
		applied, err := optimizeAdaptiveOnce(ctx, db, sessionID, taskID, stepID, status, summary, evaluate)
		changed = changed || applied
		if err != nil || !applied {
			return changed, err
		}
		var current orm.WorkflowSession
		if err := db.First(&current, "id=?", sessionID).Error; err != nil {
			return changed, err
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

func optimizeAdaptiveOnce(ctx context.Context, db *gorm.DB, sessionID, taskID, stepID, status, summary string, evaluate func(context.Context, adaptiveEvaluation) (adaptiveProposal, error)) (bool, error) {
	var s orm.WorkflowSession
	if err := db.WithContext(ctx).First(&s, "id=?", sessionID).Error; err != nil {
		return false, err
	}
	if !adaptiveAssessmentEnabled(s) || s.Dismissed || s.Status == "stopped" || s.Status == "pausing" || status == "interrupted" || status == "cancelled" {
		return false, nil
	}
	if controlstore.Controlled(s) {
		return false, fmt.Errorf("automatic optimization requires native conversation execution")
	}
	var current orm.WorkflowConversationVersion
	var files map[string]string
	claimed := false
	var run orm.WorkflowAdaptiveRun
	var assessment orm.WorkflowAdaptiveAssessment
	err := common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		claimed = false
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&s, "id=?", sessionID).Error; err != nil {
			return err
		}
		if !adaptiveAssessmentEnabled(s) || s.AdaptiveAttemptID == taskID || s.Dismissed || s.Status == "stopped" || s.Status == "pausing" {
			return nil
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
		var claimErr error
		run, assessment, claimed, claimErr = claimAdaptiveAssessment(ctx, tx, s, taskID, stepID)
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
		history = append(history, v.Summary+" ("+v.Outcome+")")
	}
	deadline, cancel := context.WithTimeout(ctx, workflowEvaluationTimeout)
	defer cancel()
	runtime, err := adaptiveRuntimeEvidence(ctx, db, s)
	if err != nil {
		return false, recordAdaptiveError(db, s, err)
	}
	var criteria []adaptiveCriterion
	if err := json.Unmarshal([]byte(run.CriteriaJSON), &criteria); err != nil {
		return false, recordAdaptiveError(db, s, err)
	}
	proposal, err := evaluate(deadline, adaptiveEvaluation{Criteria: criteria, WorkflowMode: s.WorkflowMode, Runtime: runtime, SessionID: s.ID, StepID: stepID, Result: status + ": " + summary, Intent: s.IntentContext, WorkflowYAML: files["workflow.yaml"], StateYAML: files["scenario/state.yml"], Artifacts: assessment.ArtifactsJSON, LLMConfig: config, History: history})
	if err != nil {
		return false, recordAdaptiveError(db, s, err)
	}
	if proposal.Summary == "" {
		return false, recordAdaptiveError(db, s, fmt.Errorf("optimizer returned an empty assessment"))
	}
	run, err = recordAdaptiveAssessment(ctx, db, s, assessment, proposal)
	if err != nil {
		return false, recordAdaptiveError(db, s, err)
	}
	if len(proposal.Operations) == 0 || !s.AdaptiveEnabled {
		outcome := "pending"
		if proposal.Assessment.Verdict == "needs_improvement" || proposal.Assessment.Verdict == "blocked" {
			outcome = "failed"
		}
		if s.Status == SessionStatusCompleted && proposal.Assessment.Verdict == "passed" {
			outcome = "passed"
		}
		return false, finishAdaptiveAssessment(ctx, db, s, current.ID, outcome, "")
	}
	if run.StopReason != "" {
		return false, finishAdaptiveAssessment(ctx, db, s, current.ID, "failed", "")
	}
	proposal = resolveAdaptiveMode(s.WorkflowMode, proposal)
	changed, affected, err := applyAdaptivePatch(files, proposal)
	if err != nil {
		return false, recordAdaptiveError(db, s, err)
	}
	err = commitAdaptiveOptimization(ctx, db, s, current, changed, affected, proposal)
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
func finishAdaptiveAssessment(ctx context.Context, db *gorm.DB, expected orm.WorkflowSession, versionID, outcome, message string) error {
	return common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		var s orm.WorkflowSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&s, "id=?", expected.ID).Error; err != nil {
			return err
		}
		if s.StateVersion != expected.StateVersion || !adaptiveAssessmentEnabled(s) || s.Dismissed {
			return errAdaptiveConflict
		}
		if err := tx.Model(&orm.WorkflowConversationVersion{}).Where("session_id=? AND id=?", s.ID, versionID).Update("outcome", outcome).Error; err != nil {
			return err
		}
		if err := tx.Model(&s).Update("adaptive_error", message).Error; err != nil {
			return err
		}
		return appendSessionStateEvent(tx, s, "workflow.patch", json.RawMessage(`{}`))
	})
}

func recordAdaptiveError(db *gorm.DB, s orm.WorkflowSession, cause error) error {
	message := "自动优化未完成：" + cause.Error()
	result := db.Model(&orm.WorkflowSession{}).Where("id=? AND state_version=? AND adaptive_enabled=?", s.ID, s.StateVersion, s.AdaptiveEnabled).Update("adaptive_error", message)
	if result.Error != nil {
		return fmt.Errorf("%w; save optimization error: %v", cause, result.Error)
	}
	if result.RowsAffected == 0 {
		return errAdaptiveConflict
	}
	if s.AdaptiveVersionID != "" {
		if err := db.Model(&orm.WorkflowAdaptiveAssessment{}).Where("session_id=? AND task_id=? AND phase='evaluating'", s.ID, s.AdaptiveAttemptID).Updates(map[string]any{"phase": "error", "verdict": "unknown", "summary": message}).Error; err != nil {
			return fmt.Errorf("%w; save assessment: %v", cause, err)
		}
	}
	return cause
}
func commitAdaptiveOptimization(ctx context.Context, db *gorm.DB, expected orm.WorkflowSession, parent orm.WorkflowConversationVersion, files map[string]string, affected []string, proposal adaptiveProposal) error {
	return common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		var s orm.WorkflowSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&s, "id=?", expected.ID).Error; err != nil {
			return err
		}
		if (!s.AdaptiveEnabled && !(parent.Question != "" && parent.Answer != "")) || s.StateVersion != expected.StateVersion || s.Dismissed || s.Status == "stopped" || s.Status == "pausing" || s.AdaptiveVersionID != parent.ID {
			return errAdaptiveConflict
		}
		var running int64
		if err := tx.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND validity='effective' AND status IN ?", s.ID, []string{"pending", "queued", "claimed", "running"}).Count(&running).Error; err != nil {
			return err
		}
		if running != 0 {
			return errAdaptiveConflict
		}
		if err := validateAdaptiveRuntime(ctx, tx, s, proposal); err != nil {
			return err
		}
		for _, stepID := range affected {
			count, err := workflowstore.New(tx).AutomaticAttemptCount(ctx, s.ID, stepID)
			if err != nil {
				return err
			}
			limit, err := workflowstore.AutomaticWorkflowStepAttemptLimit(ctx, tx, s.ID, stepID)
			if err != nil {
				return err
			}
			if count >= int64(limit) && !(parent.Question != "" && parent.Answer != "") && !(len(proposal.Operations) == 1 && proposal.Operations[0].Kind == "request_help") {
				return fmt.Errorf("步骤 %s 已达到自动执行次数上限，请手动重试", stepID)
			}
		}
		if !(parent.Question != "" && parent.Answer != "") {
			if err := reserveAdaptiveAdjustment(tx, s, proposal); err != nil {
				return err
			}
		}
		var resource orm.WorkflowResource
		ref := "conversation:" + s.ID
		err := tx.Where("plugin_ref=?", ref).First(&resource).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			var base orm.WorkflowResource
			if err := tx.First(&base, "id=?", parent.BaseResourceID).Error; err != nil {
				return err
			}
			resource = base
			resource.ID = uuid.NewString()
			resource.WorkflowRef = ref
			resource.OwnerUserID = s.CreateUserID
			resource.OwnerScope = ownerScope(s.CreateUserID)
			resource.RelativeRoot = "conversations/" + s.ID + "/workflow"
			resource.Status = "conversation"
			resource.HeadRevisionID = ""
			resource.Version = 0
			resource.CreatedAt = time.Now().UTC()
			resource.UpdatedAt = resource.CreatedAt
			if err := tx.Create(&resource).Error; err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		rev, err := saveAdaptiveRevision(tx, &resource, files, proposal.Summary, s.CreateUserID)
		if err != nil {
			return err
		}
		var attempts []orm.WorkflowSessionStep
		if err := tx.Where("session_id=? AND step_id IN ? AND validity='effective'", s.ID, affected).Find(&attempts).Error; err != nil {
			return err
		}
		if err := controlstore.InvalidateAttempts(tx, &s, attempts); err != nil {
			return err
		}
		if err := applyAdaptiveSkips(ctx, tx, &s, proposal); err != nil {
			return err
		}
		raw, _ := json.Marshal(adaptiveEditableFiles(files))
		changes, _ := json.Marshal(proposal.Operations)
		now := time.Now().UTC()
		v := orm.WorkflowConversationVersion{ID: uuid.NewString(), SessionID: s.ID, Ordinal: parent.Ordinal + 1, DisplayVersion: nextAdaptiveLabel(parent.DisplayVersion), BaseResourceID: parent.BaseResourceID, RevisionID: rev.ID, FilesJSON: string(raw), Summary: proposal.Summary, ChangesJSON: string(changes), Outcome: "pending", EditVersion: 1, CreatedAt: now, UpdatedAt: now}
		for _, op := range proposal.Operations {
			if op.Kind == "request_help" {
				v.Question, v.QuestionStepID = op.Question, op.StepID
			}
		}
		if parent.Question == "" {
			if err := tx.Model(&orm.WorkflowConversationVersion{}).Where("id=? AND session_id=?", parent.ID, s.ID).Update("outcome", "failed").Error; err != nil {
				return err
			}
		}
		if err := tx.Create(&v).Error; err != nil {
			return err
		}
		updates := map[string]any{"adaptive_version_id": v.ID, "adaptive_error": "", "plugin_ref": ref, "plugin_revision_id": rev.ID, "plugin_revision_no": rev.RevisionNo, "plugin_tree_hash": rev.TreeHash, "plugin_remote_root": "remote://" + resource.RelativeRoot, "graph_hash": rev.GraphHash, "graph_schema_version": rev.GraphSchemaVersion, "status": SessionStatusActive, "state_version": s.StateVersion + 1, "updated_at": now}
		if err := tx.Model(&s).Updates(updates).Error; err != nil {
			return err
		}
		projected, err := projectSession(ctx, tx, &s)
		if err != nil {
			return err
		}
		humanAnswerStep := ""
		if parent.Question != "" && parent.Answer != "" {
			humanAnswerStep = parent.QuestionStepID
		}
		for _, op := range proposal.Operations {
			if op.Kind == "request_help" {
				humanAnswerStep = op.StepID
			}
		}
		if err := reserveAdaptivePlan(ctx, tx, s, humanAnswerStep); err != nil {
			return err
		}
		// A skip may reach the graph end without launching another attempt.
		// Finalize under the same session lock so a concurrent stop cannot be overwritten.
		if projected.Projection.Completed {
			if err := tx.Model(&s).Update("status", SessionStatusCompleted).Error; err != nil {
				return err
			}
			projected, err = projectSession(ctx, tx, &s)
			if err != nil {
				return err
			}
		}
		payload, err := json.Marshal(projected)
		if err != nil {
			return err
		}
		return appendSessionStateEvent(tx, s, "workflow.snapshot", payload)
	})
}
