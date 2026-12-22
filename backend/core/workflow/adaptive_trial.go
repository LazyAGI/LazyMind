package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/modelconfig"
	"lazymind/core/workflow/controlstore"
	"lazymind/core/workflow/graphengine"
)

// A trial is durable across process restarts. It never snapshots or refunds budgets.
// Restoring a checkpoint changes selected runtime records, not external tool effects.
type adaptiveAttemptCheckpoint struct {
	ID         string
	StepID     string
	Validity   string
	ResultJSON string `json:"resultJSON,omitempty"`
}
type adaptiveSlotCheckpoint struct {
	ID       string
	Validity string
	Selected bool
}
type adaptiveTrial struct {
	InputRepairs    []adaptiveInputRevision           `json:"inputRepairs,omitempty"`
	RetainedOutputs map[string]*partialOutputSnapshot `json:"retainedOutputs,omitempty"`
	Reuse           *adaptiveReusePlan                `json:"reuse,omitempty"`
	ContextKey      string                            `json:"contextKey,omitempty"`
	Experiment      *adaptiveExperiment               `json:"experiment,omitempty"`
	Execution       *adaptiveExecutionEvidence        `json:"execution,omitempty"`
	References      []adaptiveReference               `json:"references"`
	Parent          orm.WorkflowSession               `json:"parent"`
	BaselineID      string                            `json:"baselineId"`
	BestID          string                            `json:"bestId"`
	Feedback        adaptiveFeedback                  `json:"feedback"`
	Targets         []string                          `json:"targets"`
	Attempts        []adaptiveAttemptCheckpoint       `json:"attempts"`
	Slots           []adaptiveSlotCheckpoint          `json:"slots"`
	Routes          []orm.WorkflowRouteDecision       `json:"routes"`
	Orders          []orm.WorkflowSlotOrder           `json:"orders"`
	UserRecoveries  int                               `json:"userRecoveries"`
	UserState       string                            `json:"userState"`
}
type adaptiveDecision struct {
	FailureCode    string                     `json:"failureCode,omitempty"`
	Implementation *adaptiveImplementation    `json:"implementation,omitempty"`
	AssessmentID   string                     `json:"assessmentId,omitempty"`
	Execution      *adaptiveExecutionEvidence `json:"execution,omitempty"`
	Selection      string                     `json:"selection"`
	Reason         string                     `json:"reason"`
	Comparison     *adaptiveComparison        `json:"evidence,omitempty"`
	CandidateSide  string                     `json:"candidateSide,omitempty"`
}

func adaptiveUserState(tx *gorm.DB, s orm.WorkflowSession) (string, error) {
	var human []string
	// Host-executed attempts produce ordinary runtime artifacts, not user edits.
	if err := tx.Model(&orm.WorkflowSlotRevision{}).Where("session_id=? AND change_source NOT IN ? AND NOT (change_source='host' AND producer_attempt_id<>'')", s.ID, []string{"ai", "adaptive_repair", "adaptive_input", "reuse"}).Order("id").Pluck("id", &human).Error; err != nil {
		return "", err
	}
	var inputs []orm.WorkflowInputBinding
	if err := tx.Where("workflow_session_id=?", s.ID).Order("id").Find(&inputs).Error; err != nil {
		return "", err
	}
	var intents []orm.WorkflowStepIntent
	if err := tx.Where("session_id=?", s.ID).Order("id").Find(&intents).Error; err != nil {
		return "", err
	}
	var hidden []string
	// User deletion hides artifact rows; runtime invalidation only stales revisions.
	if err := tx.Table("sub_agent_artifacts AS a").Select("a.id").Joins("JOIN plugin_session_steps AS s ON s.task_id=a.task_id").Where("s.session_id=? AND a.hidden=?", s.ID, true).Order("a.id").Scan(&hidden).Error; err != nil {
		return "", err
	} // workflow-naming: persistence
	raw, err := json.Marshal([]any{s.IntentContext, human, inputs, intents, hidden})
	return fmt.Sprintf("%x", sha256.Sum256(raw)), err
}
func captureAdaptiveTrial(tx *gorm.DB, s orm.WorkflowSession, p adaptiveProposal) (adaptiveTrial, error) {
	var run orm.WorkflowAdaptiveRun
	if err := tx.First(&run, "session_id=?", s.ID).Error; err != nil {
		return adaptiveTrial{}, err
	}
	t := adaptiveTrial{Experiment: p.Experiment, Parent: s, BaselineID: run.LastAssessmentID, BestID: run.BestAssessmentID, UserRecoveries: run.UserRecoveries, Feedback: *p.Feedback}
	if t.BaselineID == "" {
		return t, fmt.Errorf("candidate requires an assessed baseline")
	}
	if err := tx.Model(&orm.WorkflowSessionStep{}).Select("id,step_id,validity,result_json").Where("session_id=? AND validity='effective'", s.ID).Find(&t.Attempts).Error; err != nil {
		return t, err
	}
	if err := tx.Model(&orm.WorkflowSlotRevision{}).Select("id,validity,selected").Where("session_id=? AND validity='effective'", s.ID).Find(&t.Slots).Error; err != nil {
		return t, err
	}
	if err := tx.Where("session_id=? AND validity='effective'", s.ID).Find(&t.Routes).Error; err != nil {
		return t, err
	}
	if err := tx.Where("session_id=?", s.ID).Find(&t.Orders).Error; err != nil {
		return t, err
	}
	var err error
	t.UserState, err = adaptiveUserState(tx, s)
	if err != nil {
		return t, err
	}
	t.References, err = adaptiveReferences(tx, s)
	if err != nil {
		return t, err
	}
	t.Execution, err = captureAdaptiveExecutionEvidence(tx, s)
	if err != nil {
		return t, err
	}
	var baseline orm.WorkflowAdaptiveAssessment
	if err = tx.First(&baseline, "id=?", t.BaselineID).Error; err != nil {
		return t, err
	}
	t.ContextKey, err = adaptiveExperimentContext(t.Feedback.Requirements, baseline.ArtifactsJSON)
	return t, err
}
func finishAdaptiveTrialCapture(tx *gorm.DB, t *adaptiveTrial, p adaptiveProposal) error {
	targets := map[string]bool{}
	for _, a := range t.Attempts {
		var current orm.WorkflowSessionStep
		if err := tx.First(&current, "id=?", a.ID).Error; err != nil {
			return err
		}
		if current.Validity != "effective" {
			targets[a.StepID] = true
		}
	}
	for _, op := range p.Operations {
		targets[op.StepID] = true
		// A new intermediate report is not the repaired deliverable. Wait for
		// the existing consumer to execute with that report before comparing.
		if op.Kind == "insert_step" && op.Before != "__end__" {
			targets[op.Before] = true
		}
	}
	for id := range targets {
		t.Targets = append(t.Targets, id)
	}
	return nil
}
func decodeAdaptiveTrial(v orm.WorkflowConversationVersion) (adaptiveTrial, error) {
	var t adaptiveTrial
	err := json.Unmarshal([]byte(v.TrialJSON), &t)
	if err == nil && (t.Parent.ID != v.SessionID || t.BaselineID == "" || t.Parent.AdaptiveVersionID == v.ID) {
		err = fmt.Errorf("invalid adaptive trial checkpoint")
	}
	return t, err
}
func adaptiveTrialReady(tx *gorm.DB, s orm.WorkflowSession, t adaptiveTrial) (bool, error) {
	var failed int64
	if err := tx.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND validity='effective' AND status='failed'", s.ID).Count(&failed).Error; err != nil {
		return false, err
	}
	if failed > 0 || s.Status == SessionStatusCompleted {
		return true, nil
	}
	graph, err := loadSessionGraph(tx.Statement.Context, tx, &s)
	if err != nil {
		return false, err
	}
	snapshot, err := loadRuntimeSnapshot(tx.Statement.Context, tx, s.ID, graph)
	if err != nil {
		return false, err
	}
	projection := graphengine.Project(graph, snapshot)
	resolved := map[string]bool{}
	for _, id := range append(projection.Pruned, projection.Bypassed...) {
		resolved[id] = true
	}
	for _, id := range t.Targets {
		if resolved[id] {
			continue
		}
		var count int64
		if err := tx.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND step_id=? AND validity='effective' AND status IN ?", s.ID, id, []string{"succeeded", "completed"}).Count(&count).Error; err != nil {
			return false, err
		}
		if count == 0 {
			return false, nil
		}
	}
	return true, nil
}

// Remove identifying attempt/revision labels. Only slot identity and output content
// are evidence for the independent judge; planner history is deliberately omitted.
func anonymousAdaptiveArtifacts(raw string) (json.RawMessage, error) {
	var artifacts []adaptiveArtifact
	if err := json.Unmarshal([]byte(raw), &artifacts); err != nil {
		return nil, err
	}
	type output struct {
		InputFor  []string         `json:"inputFor,omitempty"`
		Content   *adaptiveContent `json:"content,omitempty"`
		SlotID    string           `json:"slotId"`
		ListIndex *int             `json:"listIndex,omitempty"`
		Value     json.RawMessage  `json:"value"`
	}
	out := make([]output, 0, len(artifacts))
	for _, a := range artifacts {
		out = append(out, output{a.InputFor, a.Content, a.SlotID, a.ListIndex, a.Value})
	}
	return json.Marshal(out)
}
func adaptiveComparisonRequest(t adaptiveTrial, baseline, candidate string, execution *adaptiveExecutionEvidence) (*adaptiveComparisonInput, string, error) {
	a, err := anonymousAdaptiveArtifacts(baseline)
	if err != nil {
		return nil, "", err
	}
	b, err := anonymousAdaptiveArtifacts(candidate)
	if err != nil {
		return nil, "", err
	}
	executionA, executionB := t.Execution, execution
	side := "b"
	if uuid.New()[0]&1 == 0 {
		a, b = b, a
		executionA, executionB = executionB, executionA
		side = "a"
	}
	// Artifact IDs belong to a version; do not disclose them to the judge.
	gaps := append([]adaptiveGap(nil), t.Feedback.Gaps...)
	for i := range gaps {
		gaps[i].ArtifactIDs = nil
	}
	return &adaptiveComparisonInput{ExecutionA: executionA, ExecutionB: executionB, Requirements: t.Feedback.Requirements, Gaps: gaps, A: a, B: b}, side, nil
}
func validateAdaptiveComparison(criteria string, t adaptiveTrial, c *adaptiveComparison, side string) (bool, error) {
	if c == nil || strings.TrimSpace(c.Reason) == "" {
		return false, fmt.Errorf("comparison requires an explicit reason")
	}
	switch c.Preferred {
	case "a", "b", "tie", "uncertain":
	default:
		return false, fmt.Errorf("invalid comparison preference")
	}
	for _, v := range []adaptiveVerdict{c.A, c.B} {
		if _, _, err := validateAdaptiveVerdict(criteria, adaptiveProposal{Assessment: v}); err != nil {
			return false, err
		}
	}
	gaps := map[string]bool{}
	for _, g := range t.Feedback.Gaps {
		gaps[g.ID] = true
	}
	for _, id := range c.ImprovedGapIDs {
		if !gaps[id] {
			return false, fmt.Errorf("comparison invented an improvement target")
		}
	}
	reqs := map[string]bool{}
	for _, r := range t.Feedback.Requirements {
		reqs[r.ID] = true
	}
	var fixed []adaptiveCriterion
	if err := json.Unmarshal([]byte(criteria), &fixed); err != nil {
		return false, err
	}
	for _, criterion := range fixed {
		reqs["criterion:"+criterion.ID] = true
	}
	for _, id := range c.RegressedRequirementIDs {
		if !reqs[id] {
			return false, fmt.Errorf("comparison invented a requirement")
		}
	}
	before, after := c.A, c.B
	if side == "a" {
		before, after = after, before
	}
	states := map[string]string{}
	for _, check := range before.Checks {
		states[check.ID] = check.Status
	}
	for _, check := range after.Checks {
		if states[check.ID] == "met" && check.Status != "met" {
			return false, nil
		}
	}
	return c.Preferred == side && len(c.ImprovedGapIDs) > 0 && len(c.RegressedRequirementIDs) == 0, nil
}

func settleAdaptiveTrial(ctx context.Context, db *gorm.DB, expected orm.WorkflowSession, v orm.WorkflowConversationVersion, a orm.WorkflowAdaptiveAssessment, decision adaptiveDecision) (bool, error) {
	changed := false
	err := common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		var s orm.WorkflowSession
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&s, "id=?", expected.ID).Error; err != nil {
			return err
		}
		if s.StateVersion != expected.StateVersion || s.AdaptiveVersionID != v.ID || s.Dismissed || s.Status == "stopped" || s.Status == "pausing" {
			return errAdaptiveConflict
		}
		var current orm.WorkflowConversationVersion
		if err := tx.First(&current, "id=?", v.ID).Error; err != nil {
			return err
		}
		if current.Selection != "trial" {
			return errAdaptiveConflict
		}
		var live int64
		if err := tx.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND validity='effective' AND status IN ?", s.ID, []string{"pending", "queued", "claimed", "running"}).Count(&live).Error; err != nil {
			return err
		}
		if live > 0 {
			return errAdaptiveConflict
		}
		t, err := decodeAdaptiveTrial(current)
		if err != nil {
			return err
		}
		var run orm.WorkflowAdaptiveRun
		if err := tx.First(&run, "session_id=?", s.ID).Error; err != nil {
			return err
		}
		userState, err := adaptiveUserState(tx, s)
		if err != nil {
			return err
		}
		reordered, err := adaptiveOrderChanged(tx, s.ID, t.Orders)
		if err != nil {
			return err
		}
		contentChanged := false
		if a.ID != "" && a.Phase == "completed" {
			var baseline orm.WorkflowAdaptiveAssessment
			if err := tx.First(&baseline, "id=?", t.BaselineID).Error; err != nil {
				return err
			}
			for _, snapshot := range []string{a.ArtifactsJSON, baseline.ArtifactsJSON} {
				if err := verifyAdaptiveContentSnapshot(ctx, snapshot); err != nil {
					if !errors.Is(err, errAdaptiveContentChanged) {
						return err
					}
					contentChanged = true
				}
			}
		}
		manualChange := userState != t.UserState || run.UserRecoveries != t.UserRecoveries || reordered || contentChanged
		// A user edit takes precedence over restoring old selected materials.
		if manualChange {
			decision = adaptiveDecision{Selection: "unverified", Reason: "试运行期间需求、人工材料或文件内容已更改，保留当前操作，本次比较已失效。"}
			run.StopReason = "user_changed"
			run.Acceptance = "unknown"
			a.Phase, a.Verdict = "error", "unknown"
		}
		if a.ID != "" && a.Phase == "completed" {
			// The assessment and version selection commit atomically. A crash
			// cannot leave a completed comparison with a still-unselected trial.
			if err := tx.Save(&a).Error; err != nil {
				return err
			}
		}
		if a.ID != "" && a.Phase != "completed" {
			if err := tx.Model(&orm.WorkflowAdaptiveAssessment{}).Where("id=? AND phase='evaluating'", a.ID).Updates(map[string]any{"phase": "error", "summary": decision.Reason, "verdict": "unknown"}).Error; err != nil {
				return err
			}
		}
		raw, err := json.Marshal(decision)
		if err != nil {
			return err
		}
		outcome := "unknown"
		if a.Phase == "completed" {
			outcome = "failed"
			if a.Verdict == "passed" && a.Complete {
				outcome = "passed"
			}
		}
		if err := tx.Model(&current).Updates(map[string]any{"selection": decision.Selection, "comparison_json": string(raw), "outcome": outcome}).Error; err != nil {
			return err
		}
		if decision.Selection == "adopted" {
			run.NoImprovement = 0
			if a.ArtifactsJSON != "[]" {
				var best orm.WorkflowAdaptiveAssessment
				if run.BestAssessmentID != "" {
					if err := tx.First(&best, "id=?", run.BestAssessmentID).Error; err != nil {
						return err
					}
				}
				if best.ID == "" || adaptiveCandidateBetter(a, best) || (best.ID == t.BaselineID && (!best.Complete || a.Complete)) {
					run.BestAssessmentID = a.ID
				}
			}
			run.Acceptance = a.Verdict
			if !a.Complete && a.Verdict == "passed" {
				run.Acceptance = "unknown"
			}
		} else {
			// Unavailable evidence or an unfinished comparison cannot establish
			// non-improvement. These trials still consume their ordinary budgets.
			if decision.Selection == "rejected" && a.Phase == "completed" && decision.Comparison != nil && decision.Comparison.Preferred != "uncertain" {
				run.NoImprovement++
			}
			if !manualChange {
				if err := restoreAdaptiveCheckpoint(ctx, tx, &s, t); err != nil {
					return err
				}
				run.BestAssessmentID = t.BestID
				run.LastAssessmentID = t.BaselineID
				var baseline orm.WorkflowAdaptiveAssessment
				if err := tx.First(&baseline, "id=?", t.BaselineID).Error; err != nil {
					return err
				}
				run.Acceptance = baseline.Verdict
				if !baseline.Complete && run.Acceptance == "passed" {
					run.Acceptance = "unknown"
				}
				run.ReservedStepsJSON = "{}"
				changed = true
			}
			if run.NoImprovement >= run.NoImprovementLimit && run.StopReason == "" && adaptiveFinalRepairPhase(s, run) {
				run.StopReason = "no_improvement"
			}
		}
		if err := tx.Save(&run).Error; err != nil {
			return err
		}
		s.StateVersion++
		if err := tx.Model(&s).Updates(map[string]any{"state_version": s.StateVersion, "adaptive_error": ""}).Error; err != nil {
			return err
		}
		if err := appendSessionStateEvent(tx, s, "workflow.patch", json.RawMessage(`{}`)); err != nil {
			return err
		}
		if changed {
			// Restoring the best result is not itself a stopping condition. A
			// confirmed non-improvement below the limit may try a different plan.
			// Keep the run open atomically for the boundary's deduplicated claim.
			if versionID, err := adaptiveComparisonRefinement(tx, s.ID, a.TaskID); err != nil || versionID != "" {
				return err
			}
			_, err := settleAdaptiveRunInTransaction(ctx, tx, s.ID, "", true, true)
			return err
		}
		return nil
	})
	return changed, err
}
func restoreAdaptiveCheckpoint(ctx context.Context, tx *gorm.DB, s *orm.WorkflowSession, t adaptiveTrial) error {
	// Invalidate candidate history first; keep every immutable output for inspection.
	var effective []orm.WorkflowSessionStep
	if err := tx.Where("session_id=? AND validity='effective'", s.ID).Find(&effective).Error; err != nil {
		return err
	}
	old := map[string]bool{}
	for _, a := range t.Attempts {
		old[a.ID] = true
	}
	var candidates []orm.WorkflowSessionStep
	for _, a := range effective {
		if !old[a.ID] {
			candidates = append(candidates, a)
		}
	}
	if err := controlstore.InvalidateAttempts(tx, s, candidates); err != nil {
		return err
	}
	if err := tx.Model(&orm.WorkflowSlotRevision{}).Where("session_id=?", s.ID).Updates(map[string]any{"selected": false, "validity": "stale"}).Error; err != nil {
		return err
	}
	if err := tx.Model(&orm.WorkflowRouteDecision{}).Where("session_id=?", s.ID).Update("validity", "stale").Error; err != nil {
		return err
	}
	for _, a := range t.Attempts {
		updates := map[string]any{"validity": a.Validity}
		if a.ResultJSON != "" {
			updates["result_json"] = a.ResultJSON
		}
		if err := tx.Model(&orm.WorkflowSessionStep{}).Where("id=?", a.ID).Updates(updates).Error; err != nil {
			return err
		}
	}
	for _, slot := range t.Slots {
		if err := tx.Model(&orm.WorkflowSlotRevision{}).Where("id=?", slot.ID).Updates(map[string]any{"validity": slot.Validity, "selected": slot.Selected}).Error; err != nil {
			return err
		}
	}
	for _, r := range t.Routes {
		if err := tx.Model(&orm.WorkflowRouteDecision{}).Where("id=?", r.ID).Updates(map[string]any{"validity": r.Validity, "activated_json": r.ActivatedJSON, "pruned_json": r.PrunedJSON, "bypassed_json": r.BypassedJSON, "witness_json": r.WitnessJSON}).Error; err != nil {
			return err
		}
	}
	// Keep optimistic-lock counters monotonic when restoring list ordering.
	if err := tx.Model(&orm.WorkflowSlotOrder{}).Where("session_id=?", s.ID).Updates(map[string]any{"order_list": json.RawMessage(`[]`), "order_version": gorm.Expr("order_version + 1")}).Error; err != nil {
		return err
	}
	for _, order := range t.Orders {
		if err := tx.Model(&orm.WorkflowSlotOrder{}).Where("session_id=? AND slot_id=?", s.ID, order.SlotID).Updates(map[string]any{"order_list": order.OrderList, "updated_at": time.Now().UTC()}).Error; err != nil {
			return err
		}
	}
	p := t.Parent
	updates := map[string]any{"adaptive_version_id": p.AdaptiveVersionID, "plugin_ref": p.WorkflowRef, "plugin_revision_id": p.WorkflowRevisionID, "plugin_revision_no": p.WorkflowRevisionNo, "plugin_tree_hash": p.WorkflowTreeHash, "plugin_remote_root": p.WorkflowRemoteRoot, "graph_hash": p.GraphHash, "graph_schema_version": p.GraphSchemaVersion, "status": p.Status, "current_step_id": p.CurrentStepID} // workflow-naming: persistence
	if err := tx.Model(s).Updates(updates).Error; err != nil {
		return err
	}
	_, err := projectSession(ctx, tx, s)
	return err
}

// Comparison is a replacement for a boundary evaluation, not an unbudgeted
// extra judge call. An unresolved candidate cannot spawn another candidate.
func optimizeAdaptiveTrialBoundary(ctx context.Context, db *gorm.DB, s orm.WorkflowSession, taskID, stepID string, evaluate func(context.Context, adaptiveEvaluation) (adaptiveProposal, error)) (bool, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, adaptiveEvaluationTimeout)
	defer cancel()
	db = db.WithContext(ctx)
	if s.AdaptiveVersionID == "" {
		return false, false, nil
	}
	var v orm.WorkflowConversationVersion
	if err := db.First(&v, "id=?", s.AdaptiveVersionID).Error; err != nil {
		return true, false, err
	}
	if v.Selection != "trial" {
		return false, false, nil
	}
	t, err := decodeAdaptiveTrial(v)
	if err != nil {
		return true, false, err
	}
	var run orm.WorkflowAdaptiveRun
	var a orm.WorkflowAdaptiveAssessment
	claimed, ready, duplicate := false, false, false
	ready, duplicate, err = adaptiveTrialComparisonReady(db, s, t, taskID)
	if err != nil || !ready || duplicate {
		return true, false, err
	}
	observedVersion := s.StateVersion
	snapshot, err := adaptiveSnapshot(ctx, db, s)
	if err != nil {
		return true, false, recordAdaptiveError(db, s, err)
	}
	err = common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&s, "id=?", s.ID).Error; err != nil {
			return err
		}
		if s.AdaptiveVersionID != v.ID || s.Dismissed || s.Status == "stopped" || s.Status == "pausing" {
			return errAdaptiveConflict
		}
		if s.StateVersion != observedVersion {
			return errAdaptiveConflict
		}
		var err error
		ready, duplicate, err = adaptiveTrialComparisonReady(tx, s, t, taskID)
		if err != nil || !ready || duplicate {
			return err
		}
		run, a, claimed, err = claimAdaptiveAssessment(ctx, tx, s, taskID, stepID, snapshot)
		if err != nil || !claimed {
			return err
		}
		s.StateVersion++
		s.AdaptiveAttemptID = taskID
		if err := tx.Model(&s).Updates(map[string]any{"state_version": s.StateVersion, "adaptive_attempt_id": taskID}).Error; err != nil {
			return err
		}
		return tx.Model(&run).Update("comparisons", gorm.Expr("comparisons + 1")).Error
	})
	if err != nil || !ready {
		return true, false, err
	}
	var execution *adaptiveExecutionEvidence
	var implementation *adaptiveImplementation
	reject := func(reason string, failureCode ...string) (bool, bool, error) {
		// A cancelled assessment still needs to settle its trial. Keep cleanup
		// bounded and fenced against user edits instead of reusing an expired ctx.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), adaptiveEvaluationTimeout)
		defer cancel()
		decision := adaptiveDecision{AssessmentID: a.ID, Execution: execution, Implementation: implementation, Selection: "unverified", Reason: reason}
		if len(failureCode) > 0 {
			decision.FailureCode = failureCode[0]
		}
		changed, err := settleAdaptiveTrial(cleanup, db.WithContext(cleanup), s, v, a, decision)
		return true, changed, err
	}
	if !claimed {
		if duplicate {
			return true, false, nil
		}
		return reject("比较预算不足，未采用候选版本，已恢复原有结果。")
	}
	var baseline orm.WorkflowAdaptiveAssessment
	if err := db.First(&baseline, "id=?", t.BaselineID).Error; err != nil {
		return true, false, err
	}
	execution, err = captureAdaptiveExecutionEvidence(db.WithContext(ctx), s)
	if err != nil {
		return true, false, err
	}
	implementation, err = verifyAdaptiveImplementation(t, execution, baseline.ArtifactsJSON, a.ArtifactsJSON)
	if err != nil {
		return true, false, err
	}
	if baseline.Complete && !a.Complete {
		return reject("候选未恢复完整交付状态，未采用并保留原结果。", "incomplete_delivery")
	}
	optional, err := adaptiveOptionalIntermediates(ctx, db, s.ID, baseline.RevisionID)
	if err != nil {
		return true, false, err
	}
	if complete, err := adaptiveComparableArtifacts(baseline.ArtifactsJSON, a.ArtifactsJSON, optional); err != nil {
		return true, false, err
	} else if !complete {
		return reject("候选缺少原结果中的交付物，已恢复原结果。", "missing_artifacts")
	}
	input, side, err := adaptiveComparisonRequest(t, baseline.ArtifactsJSON, a.ArtifactsJSON, execution)
	if err != nil {
		return reject(err.Error())
	}
	config, err := modelconfig.LoadConversationLLMConfig(ctx, db, s.CreateUserID, s.ConversationID)
	if err != nil {
		return reject(err.Error())
	}
	var criteria []adaptiveCriterion
	if err := json.Unmarshal([]byte(run.CriteriaJSON), &criteria); err != nil {
		return true, false, err
	}
	proposal, err := evaluate(ctx, adaptiveEvaluation{MechanismVersion: 1, References: t.References, Criteria: criteria, SessionID: s.ID, Intent: s.IntentContext, Comparison: input, LLMConfig: config})
	if err != nil {
		if saveErr := recordAdaptiveError(db, s, err); saveErr != err {
			return true, false, saveErr
		}
		return reject("独立比较未完成，保留原结果：" + err.Error())
	}
	adopted, err := validateAdaptiveComparison(run.CriteriaJSON, t, proposal.Comparison, side)
	if err != nil {
		return reject("比较结果无效，保留原结果：" + err.Error())
	}
	c := proposal.Comparison
	reason := c.Reason
	if !adopted && c.Preferred == side {
		reason = "未证明目标差距改善且不退步，已保留原结果。"
	}
	// Regression is checked against the baseline in this same independent
	// comparison. A historical met verdict and two currently unknown verdicts
	// establish an evidence limitation, not a candidate-specific regression.
	proposal = adaptiveProposal{Summary: c.Reason, Assessment: c.B, Comparison: c}
	if side == "a" {
		proposal.Assessment = c.A
	}
	met, total, err := validateAdaptiveVerdict(run.CriteriaJSON, proposal)
	if err != nil {
		return reject(err.Error())
	}
	checks, err := json.Marshal(proposal.Assessment.Checks)
	if err != nil {
		return true, false, err
	}
	a.Met, a.Total, a.Verdict, a.Summary, a.Phase = met, total, proposal.Assessment.Verdict, proposal.Summary, "completed"
	a.ChecksJSON = string(checks)
	var failed int64
	if err := db.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND validity='effective' AND status='failed'", s.ID).Count(&failed).Error; err != nil {
		return true, false, err
	}
	if failed > 0 {
		adopted = false
		reason = "候选步骤执行失败，已保留原结果。"
	}
	if implementation != nil && implementation.Status != "verified" {
		adopted = false
		reason = "调整尚未得到实际执行证据支持，已保留原结果。"
	}
	selection := "rejected"
	if c.Preferred == "uncertain" || (implementation != nil && implementation.Status != "verified") {
		selection = "unverified"
	}
	if adopted {
		selection = "adopted"
	}
	changed, err := settleAdaptiveTrial(ctx, db, s, v, a, adaptiveDecision{Implementation: implementation, AssessmentID: a.ID, Execution: execution, Selection: selection, Reason: reason, Comparison: c, CandidateSide: side})
	return true, changed, err
}

func adaptiveComparableArtifacts(baseline, candidate string, optional ...map[string]bool) (bool, error) {
	var before, after []adaptiveArtifact
	if err := json.Unmarshal([]byte(baseline), &before); err != nil {
		return false, err
	}
	if err := json.Unmarshal([]byte(candidate), &after); err != nil {
		return false, err
	}
	key := func(a adaptiveArtifact) string {
		cardinality := "single"
		if a.ListIndex != nil {
			cardinality = "list"
		}
		return a.SlotID + ":" + cardinality
	}
	// Regeneration allocates fresh list indexes; indexes are storage identities,
	// not requirements. Preserve each slot's cardinality and item count here;
	// the independent judge checks the semantic identity/content of its items.
	available := map[string]int{}
	for _, a := range after {
		if len(a.InputFor) > 0 {
			continue // Detached reader inputs are not additional delivered outputs.
		}
		available[key(a)]++
	}
	for _, a := range before {
		if len(a.InputFor) > 0 {
			continue
		}
		if len(optional) > 0 && optional[0][a.SlotID] {
			continue
		}
		if available[key(a)] == 0 {
			return false, nil
		}
		available[key(a)]--
	}
	return true, nil
}

// Only explicitly hidden, optional, unconsumed machine intermediates may vary
// in cardinality. Visible outputs, dependencies and user edits remain protected.
// This is structural eligibility only: the independent comparison still sees
// both complete bundles and must reject loss of any user-required content.
func adaptiveOptionalIntermediates(ctx context.Context, db *gorm.DB, sessionID, revisionID string) (map[string]bool, error) {
	hidden, _, err := ordinarySlotPresentation(ctx, db, revisionID)
	if err != nil {
		return nil, err
	}
	var revision orm.WorkflowRevision
	if err := db.First(&revision, "id=?", revisionID).Error; err != nil {
		return nil, err
	}
	var graph graphengine.CompiledStateGraph
	if err := json.Unmarshal(revision.CompiledGraph, &graph); err != nil {
		return nil, err
	}
	optional := map[string]bool{}
	for _, node := range graph.Nodes {
		for _, slot := range node.Outputs {
			if hidden[slot] && !slices.Contains(node.RequiredOutputs, slot) {
				optional[slot] = true
			}
		}
	}
	for _, node := range graph.Nodes {
		for _, slot := range node.RequiredOutputs {
			delete(optional, slot)
		}
	}
	for _, node := range graph.Nodes {
		for _, slot := range append(graphengine.Materials(node.Input), graphengine.Materials(node.SkipIf)...) {
			delete(optional, slot)
		}
		for _, input := range node.OptionalInputs {
			delete(optional, input.Material)
		}
	}
	for _, edge := range graph.ControlEdges {
		for _, slot := range graphengine.Materials(edge.Condition) {
			delete(optional, slot)
		}
	}
	var edited []string
	if err := db.Model(&orm.WorkflowSlotRevision{}).Where("session_id=? AND change_source<>'ai' AND NOT (change_source='host' AND producer_attempt_id<>'')", sessionID).Distinct().Pluck("slot_id", &edited).Error; err != nil {
		return nil, err
	}
	for _, slot := range edited {
		delete(optional, slot)
	}
	return optional, nil
}

// Appending new list items is normal execution. Reordering surviving old items
// is an explicit display edit and must not be undone by a trial rollback.
func adaptiveOrderChanged(tx *gorm.DB, sessionID string, orders []orm.WorkflowSlotOrder) (bool, error) {
	for _, before := range orders {
		var after orm.WorkflowSlotOrder
		if err := tx.Where("session_id=? AND slot_id=?", sessionID, before.SlotID).First(&after).Error; err != nil {
			return false, err
		}
		var oldOrder, newOrder []int
		if err := json.Unmarshal(before.OrderList, &oldOrder); err != nil {
			return false, err
		}
		if err := json.Unmarshal(after.OrderList, &newOrder); err != nil {
			return false, err
		}
		position := map[int]int{}
		for i, id := range oldOrder {
			position[id] = i
		}
		last := -1
		for _, id := range newOrder {
			if at, existed := position[id]; existed {
				if at < last {
					return true, nil
				}
				last = at
			}
		}
	}
	return false, nil
}

// Check before reading artifacts and again under the session lock. Callbacks for
// live or already assessed attempts must not perform expensive evidence reads.
func adaptiveTrialComparisonReady(tx *gorm.DB, s orm.WorkflowSession, trial adaptiveTrial, taskID string) (ready, duplicate bool, err error) {
	var live int64
	if err = tx.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND validity='effective' AND status IN ?", s.ID, []string{"pending", "queued", "claimed", "running"}).Count(&live).Error; err != nil || live > 0 {
		return
	}
	ready, err = adaptiveTrialReady(tx, s, trial)
	if err != nil || !ready {
		return
	}
	var prior int64
	if err = tx.Model(&orm.WorkflowAdaptiveAssessment{}).Where("session_id=? AND task_id=?", s.ID, taskID).Count(&prior).Error; err != nil {
		return
	}
	duplicate = s.AdaptiveAttemptID == taskID || prior > 0
	return
}
