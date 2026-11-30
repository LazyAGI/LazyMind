package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/modelconfig"
	"lazymind/core/workflow/controlstore"
)

type adaptiveEvaluation struct {
	MechanismVersion int                        `json:"mechanism_version,omitempty"`
	Experiments      []adaptiveExperimentMemory `json:"experiments,omitempty"`
	Execution        *adaptiveExecutionEvidence `json:"execution,omitempty"`
	References       []adaptiveReference        `json:"references,omitempty"`
	Requirements     []adaptiveRequirement      `json:"requirements,omitempty"`
	Comparison       *adaptiveComparisonInput   `json:"comparison,omitempty"`
	Criteria         []adaptiveCriterion        `json:"criteria,omitempty"`
	WorkflowMode     string                     `json:"workflow_mode"`
	Runtime          string                     `json:"runtime"`
	SessionID        string                     `json:"session_id"`
	StepID           string                     `json:"step_id"`
	Result           string                     `json:"result"`
	Intent           string                     `json:"intent"`
	WorkflowYAML     string                     `json:"workflow_yaml"`
	StateYAML        string                     `json:"state_yaml"`
	Artifacts        string                     `json:"artifacts"`
	LLMConfig        map[string]any             `json:"llm_config"`
	History          []string                   `json:"history,omitempty"`
}

var errAdaptiveDisabled = errors.New("automatic amendments were disabled during assessment")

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
		if resp.StatusCode == http.StatusUnprocessableEntity {
			var failure struct {
				Detail struct {
					Code string `json:"code"`
				} `json:"detail"`
			}
			if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&failure); err == nil {
				switch failure.Detail.Code {
				case "WORKFLOW_OPTIMIZER_INVALID_OUTPUT":
					return adaptiveProposal{}, fmt.Errorf("模型返回的调整方案格式不符合要求，本次方案未应用")
				case "WORKFLOW_OPTIMIZER_EVIDENCE_UNAVAILABLE":
					return adaptiveProposal{}, fmt.Errorf("产物内容无法完整读取或未配置可用视觉模型，本次未判定通过或采用调整")
				}
			}
		}
		return adaptiveProposal{}, fmt.Errorf("workflow optimizer returned HTTP %d", resp.StatusCode)
	}
	var out adaptiveProposal
	decoder := json.NewDecoder(io.LimitReader(resp.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&out); err != nil {
		return out, err
	}
	if request.Comparison == nil {
		if err := validateAdaptiveFeedback(request, out); err != nil {
			return out, err
		}
	} else if out.Comparison == nil {
		return out, fmt.Errorf("comparison response is missing")
	}
	return out, nil
}

// The optimizer runs at a quiescent terminal boundary, before native advancement.
// Network inference is outside the transaction; applying the result fences every
// user stop, edit and transition through StateVersion. The enable flag separately
// gates amendments without cancelling an already admitted quality assessment.
func optimizeAdaptiveBoundary(ctx context.Context, db *gorm.DB, sessionID, taskID, stepID, status, summary string, evaluate func(context.Context, adaptiveEvaluation) (adaptiveProposal, error)) (bool, error) {
	changed := false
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
// assessments, uncertain trials, intermediate steps and stale callbacks cannot.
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
	if (v.Selection != "adopted" && v.Selection != "rejected") || v.ComparisonJSON == "" {
		return "", nil
	}
	var decision adaptiveDecision
	if err := json.Unmarshal([]byte(v.ComparisonJSON), &decision); err != nil {
		return "", err
	}
	if decision.Comparison == nil || decision.AssessmentID == "" {
		return "", nil
	}
	var a orm.WorkflowAdaptiveAssessment
	if err := db.Where("id=? AND task_id=? AND version_id=? AND phase='completed' AND complete=?", decision.AssessmentID, taskID, v.ID, true).Find(&a).Error; err != nil {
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
	var s orm.WorkflowSession
	if err := db.WithContext(ctx).First(&s, "id=?", sessionID).Error; err != nil {
		return false, err
	}
	if !s.Dismissed && s.Status != "stopped" && s.Status != "pausing" && status != "interrupted" && status != "cancelled" {
		if handled, changed, err := optimizeAdaptiveTrialBoundary(ctx, db, s, taskID, stepID, evaluate); handled {
			return changed, err
		}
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
		history = append(history, v.Summary+" ("+v.Outcome+", "+v.Selection+") "+v.ChangesJSON+" "+v.ComparisonJSON)
	}
	deadline, cancel := context.WithTimeout(ctx, workflowEvaluationTimeout)
	defer cancel()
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
	proposal, err := evaluate(deadline, adaptiveEvaluation{MechanismVersion: 1, Experiments: memory, Execution: execution, References: references, Requirements: requirements, Criteria: criteria, WorkflowMode: s.WorkflowMode, Runtime: runtime, SessionID: s.ID, StepID: stepID, Result: status + ": " + summary, Intent: s.IntentContext, WorkflowYAML: files["workflow.yaml"], StateYAML: files["scenario/state.yml"], Artifacts: assessment.ArtifactsJSON, LLMConfig: config, History: history})
	if err != nil {
		return false, recordAdaptiveError(db, s, err)
	}
	if proposal.Summary == "" {
		return false, recordAdaptiveError(db, s, fmt.Errorf("optimizer returned an empty assessment"))
	}
	planningReason := ""
	if s.AdaptiveEnabled && len(proposal.Operations) == 0 && proposal.Feedback != nil && len(proposal.Feedback.Gaps) > 0 && (proposal.Assessment.Verdict == "needs_improvement" || proposal.Assessment.Verdict == "blocked") {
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

func recordAdaptiveError(db *gorm.DB, s orm.WorkflowSession, cause error) error {
	message := "自动优化未完成：" + cause.Error()
	result := db.Model(&orm.WorkflowSession{}).Where("id=? AND state_version=?", s.ID, s.StateVersion).Update("adaptive_error", message)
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
	return commitAdaptiveChange(ctx, db, expected, parent, files, affected, proposal, false)
}

// Only the answer command resumes an existing adjustment. Persisted questions
// and answers are historical evidence, not a flag for subsequent optimizations.
func commitAdaptiveChange(ctx context.Context, db *gorm.DB, expected orm.WorkflowSession, parent orm.WorkflowConversationVersion, files map[string]string, affected []string, proposal adaptiveProposal, answering bool) error {
	return common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		var s orm.WorkflowSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&s, "id=?", expected.ID).Error; err != nil {
			return err
		}
		if s.StateVersion != expected.StateVersion || s.Dismissed || s.Status == "stopped" || s.Status == "pausing" || s.AdaptiveVersionID != parent.ID {
			return errAdaptiveConflict
		}
		if !s.AdaptiveEnabled && !answering {
			return errAdaptiveDisabled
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
		if !answering {
			if err := reserveAdaptiveAdjustment(tx, s, proposal); err != nil {
				return err
			}
		}
		latestLabel, err := adaptiveLatestLabel(tx, s, parent.BaseResourceID)
		if err != nil {
			return err
		}
		var resource orm.WorkflowResource
		ref := "conversation:" + s.ID
		err = tx.Where("plugin_ref=?", ref).First(&resource).Error // workflow-naming: persistence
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
		// Version notes describe the committed edits; evaluation summaries belong
		// to assessment records and may describe a pre-adjustment failure.
		descriptions := make([]string, 0, len(proposal.Operations))
		for _, operation := range proposal.Operations {
			descriptions = append(descriptions, strings.TrimSpace(operation.Description))
		}
		changeSummary := strings.Join(descriptions, "；")
		rev, err := saveAdaptiveRevision(tx, &resource, files, changeSummary, s.CreateUserID)
		if err != nil {
			return err
		}
		var trial *adaptiveTrial
		if answering && parent.Selection == "trial" {
			checkpoint, err := decodeAdaptiveTrial(parent)
			if err != nil {
				return err
			}
			trial = &checkpoint
		} else if proposal.Feedback != nil {
			checkpoint, err := captureAdaptiveTrial(tx, s, proposal)
			if err != nil {
				return err
			}
			trial = &checkpoint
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
		var newest orm.WorkflowConversationVersion
		if err := tx.Where("session_id=?", s.ID).Order("ordinal DESC").First(&newest).Error; err != nil {
			return err
		}
		v := orm.WorkflowConversationVersion{Selection: "adopted", ID: uuid.NewString(), SessionID: s.ID, Ordinal: newest.Ordinal + 1, DisplayVersion: nextAdaptiveLabel(latestLabel), BaseResourceID: parent.BaseResourceID, RevisionID: rev.ID, FilesJSON: string(raw), Summary: changeSummary, ChangesJSON: string(changes), Outcome: "pending", EditVersion: 1, CreatedAt: now, UpdatedAt: now}
		if answering {
			// A clarification and its resumed execution belong to one adjustment.
			// Preserve the version identity and original pre-question checkpoint.
			v = parent
			v.RevisionID, v.FilesJSON = rev.ID, string(raw)
			v.Summary += "；" + changeSummary
			var previous []adaptiveOperation
			if err := json.Unmarshal([]byte(parent.ChangesJSON), &previous); err != nil {
				return err
			}
			merged, err := json.Marshal(append(previous, proposal.Operations...))
			if err != nil {
				return err
			}
			v.ChangesJSON = string(merged)
			v.EditVersion++
			v.UpdatedAt = now
		}
		if trial != nil {
			if !answering {
				if err := finishAdaptiveTrialCapture(tx, trial, proposal); err != nil {
					return err
				}
			}
			raw, err := json.Marshal(trial)
			if err != nil {
				return err
			}
			v.TrialJSON = string(raw)
			v.Selection = "trial"
		}
		for _, op := range proposal.Operations {
			if op.Kind == "request_help" {
				v.Question, v.QuestionStepID = op.Question, op.StepID
			}
		}
		if parent.Question == "" && trial == nil {
			if err := tx.Model(&orm.WorkflowConversationVersion{}).Where("id=? AND session_id=?", parent.ID, s.ID).Update("outcome", "failed").Error; err != nil {
				return err
			}
		}
		if answering {
			if err := tx.Save(&v).Error; err != nil {
				return err
			}
		} else {
			if err := tx.Create(&v).Error; err != nil {
				return err
			}
		}
		updates := map[string]any{"adaptive_version_id": v.ID, "adaptive_error": "", "plugin_ref": ref, "plugin_revision_id": rev.ID, "plugin_revision_no": rev.RevisionNo, "plugin_tree_hash": rev.TreeHash, "plugin_remote_root": "remote://" + resource.RelativeRoot, "graph_hash": rev.GraphHash, "graph_schema_version": rev.GraphSchemaVersion, "status": SessionStatusActive, "state_version": s.StateVersion + 1, "updated_at": now} // workflow-naming: persistence
		if err := tx.Model(&s).Updates(updates).Error; err != nil {
			return err
		}
		projected, err := projectSession(ctx, tx, &s)
		if err != nil {
			return err
		}
		humanAnswerStep := ""
		if answering {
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
