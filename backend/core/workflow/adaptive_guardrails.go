package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/store"
	"lazymind/core/workflow/controlpolicy"
	"lazymind/core/workflow/controlstore"
	"lazymind/core/workflow/displaystate"
	"lazymind/core/workflow/graphengine"
)

var errAdaptiveBudget = errors.New("自动调整已停止：达到执行边界，已保留验收记录和最佳结果")

type adaptiveBudgetError struct{ Reason string }

func (e adaptiveBudgetError) Error() string { return errAdaptiveBudget.Error() + " (" + e.Reason + ")" }
func (e adaptiveBudgetError) Unwrap() error { return errAdaptiveBudget }
func adaptiveBudgetReason(err error) string {
	var e adaptiveBudgetError
	if errors.As(err, &e) {
		return e.Reason
	}
	return "execution_budget"
}

type adaptiveCriterion struct {
	ID          string `json:"id"`
	Requirement string `json:"requirement"`
}
type adaptiveCheck struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Evidence string `json:"evidence"`
}
type adaptiveVerdict struct {
	Verdict string          `json:"verdict"`
	Checks  []adaptiveCheck `json:"checks"`
}
type adaptiveArtifact struct {
	InputFor  []string         `json:"inputFor,omitempty"`
	Content   *adaptiveContent `json:"content,omitempty"`
	ID        string           `json:"id"`
	SlotID    string           `json:"slotId"`
	StepID    string           `json:"stepId"`
	Attempt   int              `json:"attempt"`
	ListIndex *int             `json:"listIndex,omitempty"`
	Value     json.RawMessage  `json:"value"`
}

// All admission and settlement calls hold the session row lock. The allowance
// belongs to the conversation run, not to a version or an individual retry.
func ensureAdaptiveRun(tx *gorm.DB, s orm.WorkflowSession) (orm.WorkflowAdaptiveRun, error) {
	var run orm.WorkflowAdaptiveRun
	err := tx.First(&run, "session_id=?", s.ID).Error
	if err == nil {
		return synchronizeAdaptiveIntent(tx, s, run)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return run, err
	}
	var versions []orm.WorkflowConversationVersion
	if err := tx.Where("session_id=?", s.ID).Order("ordinal").Find(&versions).Error; err != nil {
		return run, err
	}
	if len(versions) == 0 {
		return run, fmt.Errorf("adaptive baseline is missing")
	}
	var rev orm.WorkflowRevision
	if err := tx.First(&rev, "id=?", versions[0].RevisionID).Error; err != nil {
		return run, err
	}
	var graph graphengine.CompiledStateGraph
	if err := json.Unmarshal(rev.CompiledGraph, &graph); err != nil {
		return run, err
	}
	criteria := []adaptiveCriterion{{ID: "user_goal", Requirement: "满足原始用户目标与明确约束；所有要求的最终交付物齐全且可用。用户目标：" + sessionIntentText(s.IntentContext)}}
	ids := make([]string, 0, len(graph.Nodes))
	for id := range graph.Nodes {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		for i, text := range graph.Nodes[id].Acceptance {
			criteria = append(criteria, adaptiveCriterion{ID: fmt.Sprintf("%s:%d", id, i), Requirement: text})
		}
	}
	raw, err := json.Marshal(criteria)
	if err != nil {
		return run, err
	}
	now := time.Now().UTC()
	run = orm.WorkflowAdaptiveRun{SessionID: s.ID, CriteriaJSON: string(raw), AdjustmentLimit: 3, ExecutionLimit: 12, AddedNodeLimit: 3, NoImprovementLimit: 2, ReservedStepsJSON: "{}", UserRecoveryStepsJSON: "{}", Result: "running", Acceptance: "unknown", CreatedAt: now, UpdatedAt: now}
	// Existing conversation versions also consume the new allowance on upgrade.
	for _, v := range versions[1:] {
		run.Adjustments++
		var ops []adaptiveOperation
		if err := json.Unmarshal([]byte(v.ChangesJSON), &ops); err != nil {
			return run, err
		}
		for _, op := range ops {
			if op.Kind == "insert_step" {
				run.AddedNodes++
			}
		}
	}
	var attempts []struct {
		StepID string
		Count  int
	}
	if err := tx.Model(&orm.WorkflowSessionStep{}).Select("step_id, COUNT(*) AS count").Where("session_id=?", s.ID).Group("step_id").Scan(&attempts).Error; err != nil {
		return run, err
	}
	for _, a := range attempts {
		if _, original := graph.Nodes[a.StepID]; original {
			if a.Count > 1 {
				run.ExtraExecutions += a.Count - 1
			}
		} else {
			run.ExtraExecutions += a.Count
		}
	}
	if err := refreshAdaptiveEvaluationLimits(tx, s, &run); err != nil {
		return run, err
	}
	return run, tx.Create(&run).Error
}

func adaptiveSnapshot(ctx context.Context, tx *gorm.DB, s orm.WorkflowSession) (string, error) {
	tx = tx.WithContext(ctx)
	rows, err := LoadSelectedSlots(ctx, tx, s.ID)
	if err != nil {
		return "", err
	}
	// Corrected inputs are additional execution evidence, not replacements for
	// selected published outputs. Both identities remain valid for later feedback
	// and retention; hiding the source made real published IDs look nonexistent.
	inputs, err := adaptiveInputView(tx, s, append([]orm.WorkflowSlotRevision(nil), rows...))
	if err != nil {
		return "", err
	}
	selected := map[string]bool{}
	for _, row := range rows {
		selected[row.ID] = true
	}
	for _, input := range inputs {
		if !selected[input.ID] {
			rows = append(rows, input)
		}
	}
	repairs, err := adaptiveInputRevisions(tx, s)
	if err != nil {
		return "", err
	}
	artifacts := []adaptiveArtifact{}
	remaining := int64(64 << 20)
	contents := map[string]*adaptiveContent{}
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if row.Validity != "effective" {
			continue
		}
		// Partial outputs from failed producers are not a usable best result.
		if row.ProducerAttemptID != "" && row.ChangeSource != "human" {
			var producer orm.WorkflowSessionStep
			if err := tx.First(&producer, "id=?", row.ProducerAttemptID).Error; err != nil {
				return "", err
			}
			if producer.Status != "succeeded" && producer.Status != "completed" {
				continue
			}
		}
		value, err := controlstore.ResolveValue(tx, row)
		if err != nil {
			return "", err
		}
		locator := adaptiveFileLocator(value)
		content, seen := contents[locator]
		if !seen {
			content = snapshotAdaptiveContent(ctx, value, &remaining)
			contents[locator] = content
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		artifact := adaptiveArtifact{Content: content, ID: row.ID, SlotID: row.SlotID, StepID: row.StepID, Attempt: row.Attempt, ListIndex: row.ListIndex, Value: append(json.RawMessage(nil), value...)}
		for _, repair := range repairs {
			if repair.RevisionID == row.ID {
				artifact.InputFor = repair.Consumers
			}
		}
		artifacts = append(artifacts, artifact)
	}
	raw, err := json.Marshal(artifacts)
	return string(raw), err
}

func claimAdaptiveAssessment(ctx context.Context, tx *gorm.DB, s orm.WorkflowSession, taskID, stepID, snapshot string) (orm.WorkflowAdaptiveRun, orm.WorkflowAdaptiveAssessment, bool, error) {
	run, err := ensureAdaptiveRun(tx, s)
	if err != nil {
		return run, orm.WorkflowAdaptiveAssessment{}, false, err
	}
	var count int64
	if err := tx.Model(&orm.WorkflowAdaptiveAssessment{}).Where("session_id=? AND task_id=?", s.ID, taskID).Count(&count).Error; err != nil {
		return run, orm.WorkflowAdaptiveAssessment{}, false, err
	}
	if count > 0 {
		return run, orm.WorkflowAdaptiveAssessment{}, false, nil
	}
	// The session lock serializes admission, not the model call. Keep one
	// outstanding judge per session after releasing that lock.
	var pending []orm.WorkflowAdaptiveAssessment
	if err := tx.Where("session_id=? AND phase IN ?", s.ID, []string{"evaluating", "reuse_evaluating"}).Find(&pending).Error; err != nil {
		return run, orm.WorkflowAdaptiveAssessment{}, false, err
	}
	for _, assessment := range pending {
		if assessment.ClaimStateVersion == s.StateVersion && assessment.TaskID == s.AdaptiveAttemptID {
			return run, orm.WorkflowAdaptiveAssessment{}, false, errAdaptiveConflict
		}
		// A newer user transition supersedes the old claim immediately. Waiting
		// for its lease would otherwise suppress the new task's only callback.
		if err := abandonAdaptiveAssessment(tx, s, assessment); err != nil {
			return run, orm.WorkflowAdaptiveAssessment{}, false, err
		}
	}
	if run.Result != "running" {
		return run, orm.WorkflowAdaptiveAssessment{}, false, nil
	}
	if err := refreshAdaptiveEvaluationLimits(tx, s, &run); err != nil {
		return run, orm.WorkflowAdaptiveAssessment{}, false, err
	}
	complete := s.Status == SessionStatusCompleted
	var previous int64
	if !complete {
		if err := tx.Model(&orm.WorkflowAdaptiveAssessment{}).Where("session_id=? AND scope=? AND complete=? AND phase <> 'unassessed'", s.ID, stepID, false).Count(&previous).Error; err != nil {
			return run, orm.WorkflowAdaptiveAssessment{}, false, err
		}
	}
	if complete {
		// No intermediate stop reason may consume or block this reserved pool.
		if run.FinalEvaluations >= run.FinalEvaluationLimit {
			run.StopReason = "final_evaluation_budget"
			return run, orm.WorkflowAdaptiveAssessment{}, false, tx.Save(&run).Error
		}
	} else {
		// Amendment stopping and independent acceptance have separate budgets.
		// An authorized recovery still needs a fresh verdict for its new attempt.
		exhausted := previous > 0 && run.Reassessments >= run.ReassessmentLimit
		exhausted = exhausted || previous == 0 && run.StepEvaluations >= run.StepEvaluationLimit
		if exhausted {
			if run.StopReason == "" {
				run.StopReason = "evaluation_budget"
			}
			return run, orm.WorkflowAdaptiveAssessment{}, false, tx.Save(&run).Error
		}
	}
	scope := stepID
	if complete {
		scope = "__workflow__"
	}
	assessment := orm.WorkflowAdaptiveAssessment{ID: uuid.NewString(), SessionID: s.ID, TaskID: taskID, VersionID: s.AdaptiveVersionID, RevisionID: s.WorkflowRevisionID, Scope: scope, Phase: "evaluating", Verdict: "unknown", ChecksJSON: "[]", ArtifactsJSON: snapshot, Complete: complete, CreatedAt: time.Now().UTC()}
	assessment.ClaimStateVersion = s.StateVersion + 1
	assessment.BoundaryTaskID, _ = ctx.Value(adaptiveBoundaryTaskKey{}).(string)
	if assessment.BoundaryTaskID == "" {
		assessment.BoundaryTaskID = taskID
	}
	expires, ok := ctx.Deadline()
	if !ok {
		expires = time.Now().Add(adaptiveEvaluationTimeout)
	}
	expires = expires.UTC().Truncate(time.Microsecond)
	assessment.LeaseExpiresAt = &expires
	if err := tx.Create(&assessment).Error; err != nil {
		return run, assessment, false, err
	}
	if complete {
		if run.FinalEvaluations == 0 {
			// Intermediate unsuccessful trials must not consume the final
			// delivery's independent no-improvement allowance.
			run.NoImprovement = 0
		}
		run.FinalEvaluations++
	} else if previous == 0 {
		run.StepEvaluations++
	} else {
		run.Reassessments++
	}
	run.Evaluations++
	run.LastAssessmentID = assessment.ID
	if run.BestAssessmentID == "" && snapshot != "[]" {
		run.BestAssessmentID = assessment.ID
	}
	run.Result = "running"
	run.Acceptance = "unknown"
	return run, assessment, true, tx.Save(&run).Error
}

func validateAdaptiveVerdict(criteriaJSON string, p adaptiveProposal) (int, int, error) {
	var criteria []adaptiveCriterion
	if err := json.Unmarshal([]byte(criteriaJSON), &criteria); err != nil {
		return 0, 0, err
	}
	expected := map[string]bool{}
	for _, c := range criteria {
		expected[c.ID] = true
	}
	met, unmet, unknown := 0, 0, 0
	for _, check := range p.Assessment.Checks {
		if !expected[check.ID] || strings.TrimSpace(check.Evidence) == "" {
			return 0, 0, fmt.Errorf("invalid or duplicate acceptance check: %s", check.ID)
		}
		delete(expected, check.ID)
		switch check.Status {
		case "met":
			met++
		case "unmet":
			unmet++
		case "unknown":
			unknown++
		default:
			return 0, 0, fmt.Errorf("invalid check status")
		}
	}
	if len(expected) != 0 {
		return 0, 0, fmt.Errorf("optimizer omitted fixed acceptance checks")
	}
	switch p.Assessment.Verdict {
	case "passed":
		if unmet > 0 || unknown > 0 || (len(p.Operations) > 0 && (p.Feedback == nil || len(p.Feedback.Gaps) == 0)) {
			return 0, 0, fmt.Errorf("pass contradicts checks or operations")
		}
	case "needs_improvement":
		if unmet == 0 {
			return 0, 0, fmt.Errorf("improvement requires an unmet criterion")
		}
	case "unknown":
		if unknown == 0 {
			return 0, 0, fmt.Errorf("unknown requires an unknown criterion")
		}
	case "blocked":
		if unmet+unknown == 0 {
			return 0, 0, fmt.Errorf("blocked contradicts passed checks")
		}
	default:
		return 0, 0, fmt.Errorf("optimizer omitted an explicit acceptance verdict")
	}
	return met, len(criteria), nil
}

func recordAdaptiveAssessment(ctx context.Context, db *gorm.DB, s orm.WorkflowSession, a orm.WorkflowAdaptiveAssessment, p adaptiveProposal) (orm.WorkflowAdaptiveRun, error) {
	var run orm.WorkflowAdaptiveRun
	err := common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		var current orm.WorkflowSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, "id=?", s.ID).Error; err != nil {
			return err
		}
		if current.StateVersion != s.StateVersion || current.AdaptiveVersionID != s.AdaptiveVersionID || current.Dismissed || current.Status == "stopped" || current.Status == "pausing" {
			return errAdaptiveConflict
		}
		if err := tx.First(&run, "session_id=?", s.ID).Error; err != nil {
			return err
		}
		if err := verifyAdaptiveContentSnapshot(ctx, a.ArtifactsJSON); err != nil {
			return err
		}
		met, total, err := validateAdaptiveVerdict(run.CriteriaJSON, p)
		if err != nil {
			return err
		}

		a.Met, a.Total, a.Verdict, a.Summary, a.Phase = met, total, p.Assessment.Verdict, p.Summary, "completed"
		raw, err := json.Marshal(p.Assessment.Checks)
		if err != nil {
			return err
		}
		a.ChecksJSON = string(raw)
		if p.Feedback != nil {
			wait, err := captureAdaptiveEvaluationWait(ctx, tx, current, a, p, run)
			if err != nil {
				return err
			}
			p.Feedback.Wait = wait
			feedback, err := json.Marshal(p.Feedback)
			if err != nil {
				return err
			}
			a.FeedbackJSON = string(feedback)
			requirements, err := json.Marshal(p.Feedback.Requirements)
			if err != nil {
				return err
			}
			if run.RequirementsJSON == "[]" || run.RequirementsJSON == "" {
				run.RequirementsJSON = string(requirements)
			} else if run.RequirementsJSON != string(requirements) {
				return fmt.Errorf("frozen requirements cannot change")
			}
		}
		if err := tx.Save(&a).Error; err != nil {
			return err
		}
		if a.ArtifactsJSON != "[]" {
			var best orm.WorkflowAdaptiveAssessment
			replace := run.BestAssessmentID == ""
			if !replace {
				if err := tx.First(&best, "id=?", run.BestAssessmentID).Error; err != nil {
					return err
				}
				replace = adaptiveCandidateBetter(a, best)
			}
			if replace {
				run.BestAssessmentID = a.ID
			}
		}
		run.Acceptance = a.Verdict
		if !a.Complete && run.Acceptance == "passed" {
			run.Acceptance = "unknown"
		}
		run.UpdatedAt = time.Now().UTC()
		return tx.Save(&run).Error
	})
	return run, err
}
func adaptiveCandidateBetter(a, b orm.WorkflowAdaptiveAssessment) bool {
	ap, bp := a.Complete && a.Verdict == "passed", b.Complete && b.Verdict == "passed"
	if ap != bp {
		return ap
	}
	// A better intermediate step must not displace an already complete delivery.
	if a.Complete != b.Complete {
		return a.Complete
	}
	if a.Met != b.Met {
		return a.Met > b.Met
	}
	return false
}

func reserveAdaptiveAdjustment(tx *gorm.DB, s orm.WorkflowSession, p adaptiveProposal) error {
	run, err := ensureAdaptiveRun(tx, s)
	if err != nil {
		return err
	}
	added := 0
	for _, op := range p.Operations {
		if op.Kind == "insert_step" {
			added++
		}
	}
	if run.StopReason != "" {
		return adaptiveBudgetError{run.StopReason}
	}
	if err := refreshAdaptiveEvaluationLimits(tx, s, &run); err != nil {
		return err
	}
	if run.FinalEvaluations >= run.FinalEvaluationLimit {
		return adaptiveBudgetError{"final_evaluation_budget"}
	}
	if run.Adjustments >= run.AdjustmentLimit {
		return adaptiveBudgetError{"adjustment_budget"}
	}
	allowance := adaptiveAvailableRepairs(s, run)
	remaining := allowance.AdjustmentsRemaining
	if len(p.Operations) == 1 && (p.Operations[0].Kind == "repair_artifacts" || p.Operations[0].Kind == "repair_inputs") {
		remaining = allowance.RevisionOnlyAdjustmentsRemaining
	}
	if !allowance.FinalPhase && remaining == 0 {
		return errAdaptiveRepairDeferred
	}
	if run.AddedNodes+added > run.AddedNodeLimit {
		return adaptiveBudgetError{"added_node_budget"}
	}
	run.Adjustments++
	run.AddedNodes += added
	run.Acceptance = "unknown"
	run.Result = "running"
	return tx.Save(&run).Error
}

// Called after transition readiness validation, before any dispatch. Counting is
// in the same transaction as attempts/outbox, so batch failure and replay are free.
func reserveAdaptiveExecutions(tx *gorm.DB, s orm.WorkflowSession, stepIDs []string) error {
	if s.AdaptiveVersionID == "" {
		return nil
	}
	if !s.AdaptiveEnabled {
		var existing orm.WorkflowAdaptiveRun
		err := tx.First(&existing, "session_id=?", s.ID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
	}
	run, err := ensureAdaptiveRun(tx, s)
	if err != nil {
		return err
	}
	budget := controlpolicy.AdaptiveExecutionBudget{Result: run.Result, StopReason: run.StopReason,
		ExtraExecutions: run.ExtraExecutions, ExecutionLimit: run.ExecutionLimit}
	if reason := budget.BlockReason(0, 0, 0); reason != "" {
		return adaptiveBudgetError{reason}
	}
	var baseline orm.WorkflowConversationVersion
	if err := tx.Where("session_id=?", s.ID).Order("ordinal").First(&baseline).Error; err != nil {
		return err
	}
	var rev orm.WorkflowRevision
	if err := tx.First(&rev, "id=?", baseline.RevisionID).Error; err != nil {
		return err
	}
	var graph graphengine.CompiledStateGraph
	if err := json.Unmarshal(rev.CompiledGraph, &graph); err != nil {
		return err
	}
	reserved, err := adaptiveReservedSteps(run)
	if err != nil {
		return err
	}
	userSteps, err := adaptiveUserRecoverySteps(run)
	if err != nil {
		return err
	}
	extra, unreserved := 0, 0
	for _, id := range stepIDs {
		if userSteps[id] {
			delete(userSteps, id)
			delete(reserved, id)
			continue
		}
		var count int64
		if err := tx.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND step_id=?", s.ID, id).Count(&count).Error; err != nil {
			return err
		}
		_, original := graph.Nodes[id]
		if count > 0 || !original {
			extra++
			if reserved[id] {
				delete(reserved, id)
			} else {
				unreserved++
			}
		}
	}
	if reason := budget.BlockReason(extra, unreserved, len(reserved)); reason != "" {
		return adaptiveBudgetError{reason}
	}
	raw, err := json.Marshal(reserved)
	if err != nil {
		return err
	}
	run.ReservedStepsJSON = string(raw)
	run.ExtraExecutions += extra
	userRaw, err := json.Marshal(userSteps)
	if err != nil {
		return err
	}
	run.UserRecoveryStepsJSON = string(userRaw)
	return tx.Save(&run).Error
}

func adaptiveAssessmentPayload(a orm.WorkflowAdaptiveAssessment, includeArtifacts bool) (map[string]any, error) {
	raw, err := json.Marshal(a)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	var checks []adaptiveCheck
	if err := json.Unmarshal([]byte(a.ChecksJSON), &checks); err != nil {
		return nil, err
	}
	out["checks"] = checks
	var feedback adaptiveFeedback
	if err := json.Unmarshal([]byte(a.FeedbackJSON), &feedback); err != nil {
		return nil, err
	}
	out["feedback"] = feedback
	if includeArtifacts {
		var artifacts []adaptiveArtifact
		if err := json.Unmarshal([]byte(a.ArtifactsJSON), &artifacts); err != nil {
			return nil, err
		}
		out["artifacts"] = artifacts
	}
	return out, nil
}
func adaptiveRunPayload(db *gorm.DB, s orm.WorkflowSession) (map[string]any, error) {
	if s.AdaptiveVersionID == "" {
		return nil, nil
	}
	var run orm.WorkflowAdaptiveRun
	err := db.First(&run, "session_id=?", s.ID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := refreshAdaptiveEvaluationLimits(db, s, &run); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(run)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	reserved, err := adaptiveReservedSteps(run)
	if err != nil {
		return nil, err
	}
	var requirements []adaptiveRequirement
	if err := json.Unmarshal([]byte(run.RequirementsJSON), &requirements); err != nil {
		return nil, err
	}
	out["requirements"] = requirements
	out["reservedExecutions"] = len(reserved)
	out["executionStatus"] = s.Status
	stopped, err := adaptiveRunStopped(db, s)
	if err != nil {
		return nil, err
	}
	if stopped {
		out["result"] = "stopped"
	}
	for key, id := range map[string]string{"latest": run.LastAssessmentID, "best": run.BestAssessmentID} {
		if id != "" {
			var a orm.WorkflowAdaptiveAssessment
			if err := db.First(&a, "id=? AND session_id=?", id, s.ID).Error; err != nil {
				return nil, err
			}
			payload, err := adaptiveAssessmentPayload(a, false)
			if err != nil {
				return nil, err
			}
			out[key] = payload
		}
	}
	return out, nil
}

// LastStoppedAt is history, not a permanent stop flag. Use the same durable
// projection as the workflow panel so a resumed attempt supersedes an old stop.
func adaptiveRunStopped(db *gorm.DB, s orm.WorkflowSession) (bool, error) {
	if s.Dismissed || s.Status == "stopped" || s.Status == "pausing" {
		return true, nil
	}
	if s.LastStoppedAt == nil || s.Status != SessionStatusWaiting {
		return false, nil
	}
	view, err := displaystate.Read(db, s)
	return view.Status == "paused", err
}

func GetAdaptiveBest(w http.ResponseWriter, r *http.Request) {
	db := store.DB().WithContext(r.Context())
	s, err := ownedAdaptiveSession(db, r)
	if err != nil {
		adaptiveReplyError(w, err)
		return
	}
	var run orm.WorkflowAdaptiveRun
	if err := db.First(&run, "session_id=?", s.ID).Error; err != nil {
		adaptiveReplyError(w, err)
		return
	}
	var a orm.WorkflowAdaptiveAssessment
	if err := db.First(&a, "id=? AND session_id=?", run.BestAssessmentID, s.ID).Error; err != nil {
		adaptiveReplyError(w, err)
		return
	}
	out, err := adaptiveAssessmentPayload(a, true)
	if err != nil {
		adaptiveReplyError(w, err)
		return
	}
	common.ReplyOK(w, out)
}

// terminal means no further automatic execution will be scheduled. A completed
// graph is successful only with a matching, explicit final acceptance pass.
func finishAdaptiveRun(ctx context.Context, db *gorm.DB, sessionID, reason string, terminal bool) (bool, error) {
	return settleAdaptiveRun(ctx, db, sessionID, reason, terminal, false)
}
func finishAdaptiveRunIfBlocked(ctx context.Context, db *gorm.DB, sessionID, reason string) (bool, error) {
	return settleAdaptiveRun(ctx, db, sessionID, reason, true, true)
}
func settleAdaptiveRun(ctx context.Context, db *gorm.DB, sessionID, reason string, terminal, preserveContinuation bool) (bool, error) {
	settled := false
	err := common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		var err error
		settled, err = settleAdaptiveRunInTransaction(ctx, tx, sessionID, reason, terminal, preserveContinuation)
		return err
	})
	return settled, err
}

// Also used by trial rollback, so restored records and their terminal outcome
// commit together even if the host exits before processing another callback.
func settleAdaptiveRunInTransaction(ctx context.Context, tx *gorm.DB, sessionID, reason string, terminal, preserveContinuation bool) (bool, error) {
	var s orm.WorkflowSession
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&s, "id=?", sessionID).Error; err != nil {
		return false, err
	}
	if s.AdaptiveVersionID == "" {
		return false, nil
	}
	var run orm.WorkflowAdaptiveRun
	err := tx.First(&run, "session_id=?", s.ID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	stopped, err := adaptiveRunStopped(tx, s)
	if err != nil {
		return false, err
	}
	if stopped {
		return false, nil
	}
	if run.Result != "running" {
		return true, nil
	}
	if reason != "" {
		run.StopReason = reason
	}
	if preserveContinuation {
		canContinue, err := adaptiveCanContinue(ctx, tx, s, run)
		if err != nil {
			return false, err
		}
		if canContinue {
			return false, tx.Save(&run).Error
		}
	}
	if !terminal {
		return false, tx.Save(&run).Error
	}
	var live int64
	if err := tx.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND validity='effective' AND status IN ?", s.ID, []string{"pending", "queued", "claimed", "running"}).Count(&live).Error; err != nil {
		return false, err
	}
	if live > 0 {
		return false, tx.Save(&run).Error
	}
	snapshot, err := adaptiveSnapshot(ctx, tx, s)
	if err != nil {
		return false, err
	}
	var a orm.WorkflowAdaptiveAssessment
	if run.LastAssessmentID != "" {
		if err := tx.First(&a, "id=?", run.LastAssessmentID).Error; err != nil {
			return false, err
		}
	}
	accepted := a.Phase == "completed" && a.Complete && a.Verdict == "passed" && a.RevisionID == s.WorkflowRevisionID && a.ArtifactsJSON == snapshot && s.Status == SessionStatusCompleted
	if a.RevisionID != s.WorkflowRevisionID || a.ArtifactsJSON != snapshot || a.Phase != "completed" {
		run.Acceptance = "unknown"
	}
	if run.BestAssessmentID == "" && snapshot != "[]" {
		fallback := orm.WorkflowAdaptiveAssessment{ID: uuid.NewString(), SessionID: s.ID, TaskID: fmt.Sprintf("terminal:%d", s.StateVersion), VersionID: s.AdaptiveVersionID, RevisionID: s.WorkflowRevisionID, Scope: "__workflow__", Phase: "unassessed", Verdict: "unknown", Summary: "已保留现有产物，尚未通过完整验收", ChecksJSON: "[]", ArtifactsJSON: snapshot, Complete: s.Status == SessionStatusCompleted, CreatedAt: time.Now().UTC()}
		if err := tx.Create(&fallback).Error; err != nil {
			return false, err
		}
		run.BestAssessmentID = fallback.ID
	}
	run.ReservedStepsJSON = "{}"
	run.UserRecoveryStepsJSON = "{}"
	run.Result = "failed"
	if run.BestAssessmentID != "" {
		run.Result = "partial"
	}
	if accepted {
		run.Result = "completed"
		run.Acceptance = "passed"
		run.StopReason = ""
	}
	if !accepted && run.Acceptance == "passed" {
		run.Acceptance = "unknown"
	}
	run.UpdatedAt = time.Now().UTC()
	if err := tx.Save(&run).Error; err != nil {
		return false, err
	}
	outcome := "failed"
	if accepted {
		outcome = "passed"
	} else if run.Acceptance == "unknown" {
		outcome = "unknown"
	}
	if err := tx.Model(&orm.WorkflowConversationVersion{}).Where("id=? AND session_id=?", s.AdaptiveVersionID, s.ID).Update("outcome", outcome).Error; err != nil {
		return false, err
	}
	// Acceptance belongs to the adaptive run; a failed evaluator cannot undo
	// successful graph execution or relabel completed producer attempts.
	if !accepted && s.Status != SessionStatusCompleted && s.Status != "pausing" {
		if err := tx.Model(&s).Update("status", SessionStatusFailed).Error; err != nil {
			return false, err
		}
	}
	if err := tx.Model(&s).Updates(map[string]any{"state_version": gorm.Expr("state_version + 1")}).Error; err != nil {
		return false, err
	}
	s.StateVersion++
	return true, appendSessionStateEvent(tx, s, "workflow.patch", json.RawMessage(`{}`))
}

func adaptiveBoundaryShouldStop(ctx context.Context, db *gorm.DB, sessionID string, completed, failed bool) (bool, error) {
	var s orm.WorkflowSession
	if err := db.First(&s, "id=?", sessionID).Error; err != nil {
		return false, err
	}
	if s.AdaptiveVersionID == "" {
		return false, nil
	}
	var run orm.WorkflowAdaptiveRun
	err := db.First(&run, "session_id=?", s.ID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if run.Result != "running" {
		return true, nil
	}
	reason := run.StopReason
	if run.ExtraExecutions >= run.ExecutionLimit && failed && reason == "" {
		reason = "execution_budget"
	}
	if completed {
		return finishAdaptiveRun(ctx, db, s.ID, reason, true)
	}
	// A recovered independent branch can succeed while an earlier branch
	// remains failed. Settle the whole graph once no continuation is possible.
	if failed || s.Status == SessionStatusFailed {
		return finishAdaptiveRunIfBlocked(ctx, db, s.ID, reason)
	}
	return false, nil
}
