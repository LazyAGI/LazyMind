package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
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

// A reuse is not a new execution or a bypass. The original successful attempt
// and outputs remain identifiable; a receipt records the new dependency basis.
type adaptiveReuseDecision struct {
	StepID string `json:"stepId"`
	Reuse  bool   `json:"reuse"`
	Reason string `json:"reason"`
}
type adaptiveReuseReceipt struct {
	VersionID string                `json:"versionId"`
	Reason    string                `json:"reason"`
	Intent    string                `json:"intent"`
	Inputs    []graphengine.Witness `json:"inputs"`
}
type adaptiveReuseCandidate struct {
	AttemptID       string                 `json:"attemptId"`
	StepID          string                 `json:"stepId"`
	FinishedAt      time.Time              `json:"finishedAt"`
	ContextVerified bool                   `json:"contextVerified"`
	InputsClosed    bool                   `json:"inputsClosed"`
	ScopeIssue      string                 `json:"scopeIssue,omitempty"`
	Inputs          []graphengine.Witness  `json:"inputs"`
	Artifacts       []adaptiveArtifact     `json:"artifacts"`
	Decision        *adaptiveReuseDecision `json:"decision,omitempty"`
}
type adaptiveReusePlan struct {
	UserState  string                   `json:"userState"`
	Orders     string                   `json:"orders"`
	Candidates []adaptiveReuseCandidate `json:"candidates"`
}
type adaptiveReuseRequest struct {
	StepID   string                   `json:"stepId"`
	Intent   string                   `json:"intent"`
	Contract graphengine.CompiledNode `json:"contract"`
	Before   []adaptiveArtifact       `json:"before"`
	After    []adaptiveArtifact       `json:"after"`
	Outputs  []adaptiveArtifact       `json:"outputs"`
}

func reuseReceipt(raw string) (*adaptiveReuseReceipt, error) {
	var result struct {
		Reuse *adaptiveReuseReceipt `json:"adaptive_reuse"`
	}
	err := json.Unmarshal([]byte(raw), &result)
	return result.Reuse, err
}

func adaptiveReuseStepIntent(tx *gorm.DB, s orm.WorkflowSession, step string) (string, error) {
	intent := sessionIntentText(s.IntentContext)
	var values []orm.WorkflowStepIntent
	if err := tx.Where("session_id=? AND step_id=?", s.ID, step).Find(&values).Error; err != nil {
		return "", err
	}
	if len(values) > 0 {
		if specific := sessionIntentText(values[0].IntentContext); specific != "" {
			intent += "\n\nStep-specific intent (overrides conflicting workflow requirements):\n" + specific
		}
	}
	return intent, nil
}

func adaptiveReuseContextVerified(tx *gorm.DB, s orm.WorkflowSession, attempt orm.WorkflowSessionStep, node graphengine.CompiledNode) (bool, error) {
	var tasks []orm.SubAgentTask
	if err := tx.Where("id=?", attempt.TaskID).Find(&tasks).Error; err != nil {
		return false, err
	}
	if len(tasks) == 0 {
		return false, nil
	}
	if len(tasks[0].Params) == 0 {
		return false, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(tasks[0].Params, &fields); err != nil {
		return false, err
	}
	if _, recorded := fields["user_input"]; !recorded {
		return false, nil
	}
	var params WorkflowStepParams
	if err := json.Unmarshal(tasks[0].Params, &params); err != nil {
		return false, err
	}
	intent, err := adaptiveReuseStepIntent(tx, s, attempt.StepID)
	if err != nil {
		return false, err
	}
	objective := workflowStepObjectiveWithRuntimeBoundaries(node.Prompt, "", intent, node.Capabilities, node.LegacyTools, node.TerminalTools)
	return params.UserInput == intent && params.RetryHint == "" && tasks[0].Objective == objective, nil
}

func replayArtifacts(ctx context.Context, db *gorm.DB, session string, witnesses []graphengine.Witness) ([]adaptiveArtifact, error) {
	artifacts := []adaptiveArtifact{}
	remaining := int64(64 << 20)
	// Read revision rows in bounded batches; retain witness order and validate
	// each association. File contents are still freshly verified on every decision.
	ids := make([]string, 0, len(witnesses))
	for _, witness := range witnesses {
		ids = append(ids, witness.RevisionID)
	}
	rowsByID := map[string]orm.WorkflowSlotRevision{}
	for offset := 0; offset < len(ids); offset += 200 {
		end := offset + 200
		if end > len(ids) {
			end = len(ids)
		}
		var rows []orm.WorkflowSlotRevision
		if err := db.WithContext(ctx).Where("id IN ? AND session_id=?", ids[offset:end], session).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			rowsByID[row.ID] = row
		}
	}
	for _, witness := range witnesses {
		row, ok := rowsByID[witness.RevisionID]
		if !ok {
			return nil, fmt.Errorf("reuse material %s revision %s in session %s: %w", witness.MaterialID, witness.RevisionID, session, gorm.ErrRecordNotFound)
		}
		if row.SlotID != witness.MaterialID {
			return nil, fmt.Errorf("reuse witness does not match material %s", witness.MaterialID)
		}
		value, err := controlstore.ResolveValue(db, row)
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, adaptiveArtifact{ID: row.ID, SlotID: row.SlotID, StepID: row.StepID,
			ListIndex: row.ListIndex, Value: value, Content: snapshotAdaptiveContent(ctx, value, &remaining)})
	}
	return artifacts, nil
}

// Capture only eligible successful steps with unchanged contracts and a complete
// recorded input basis. Missing lineage is uncertainty, never proof of reuse.
func captureAdaptiveReuse(ctx context.Context, tx *gorm.DB, s orm.WorkflowSession, files map[string]string, affected []string) (*adaptiveReusePlan, error) {
	old, err := loadSessionGraph(ctx, tx, &s)
	if err != nil {
		return nil, err
	}
	compiled := graphengine.Compile(files["workflow.yaml"], files["scenario/state.yml"], files["scenario/scenario.md"], graphengine.ProfilePublish)
	if !compiled.Valid {
		return nil, fmt.Errorf("cannot plan reuse for an invalid graph")
	}
	// Compare contracts in the same representation as the persisted graph.
	// Compilation can produce empty slices that JSON omits and reloads as nil.
	raw, err := json.Marshal(compiled.Graph)
	if err != nil {
		return nil, err
	}
	var next graphengine.CompiledStateGraph
	if err := json.Unmarshal(raw, &next); err != nil {
		return nil, err
	}
	snapshot, err := loadRuntimeSnapshot(ctx, tx, s.ID, old)
	if err != nil {
		return nil, err
	}
	user, err := adaptiveUserState(tx, s)
	if err != nil {
		return nil, err
	}
	plan := &adaptiveReusePlan{UserState: user}
	plan.Orders, err = adaptiveReuseOrders(tx, s.ID)
	if err != nil {
		return nil, err
	}
	var attempts []orm.WorkflowSessionStep
	if err := tx.Where("session_id=? AND validity='effective' AND status='succeeded'", s.ID).Order("step_id,attempt DESC").Find(&attempts).Error; err != nil {
		return nil, err
	}
	eligible := make([]orm.WorkflowSessionStep, 0, len(attempts))
	for _, attempt := range attempts {
		node, exists := next.Nodes[attempt.StepID]
		if !exists || containsString(affected, attempt.StepID) || len(node.Outputs) == 0 ||
			!reflect.DeepEqual(old.Nodes[attempt.StepID], node) || !reflect.DeepEqual(old.Runtime, next.Runtime) {
			continue
		}
		mandatory := old.Runtime.Publication != nil && old.Runtime.Publication.Step == attempt.StepID
		for _, check := range old.Runtime.PostStepChecks {
			mandatory = mandatory || check.StepID == attempt.StepID
		}
		if mandatory {
			continue
		}
		eligible = append(eligible, attempt)
	}
	traces, err := loadAdaptiveReuseTraces(tx, eligible)
	if err != nil {
		return nil, err
	}
	for _, attempt := range eligible {
		node := next.Nodes[attempt.StepID]
		var bindings []orm.WorkflowAttemptInputBinding
		if err := tx.Where("attempt_id=? AND source_type <> 'adaptive_reuse'", attempt.ID).Order("created_at,id").Find(&bindings).Error; err != nil {
			return nil, err
		}
		inputs := []graphengine.Witness{}
		for _, binding := range bindings {
			inputs = append(inputs, graphengine.Witness{MaterialID: binding.MaterialID, RevisionID: binding.MaterialRevisionID, BindAs: binding.BindAs})
		}
		closed, err := adaptiveReuseScopeClosed(traces[attempt.TaskID], inputs, node.Outputs)
		if err != nil {
			return nil, err
		}
		if !closed {
			plan.Candidates = append(plan.Candidates, adaptiveReuseCandidate{AttemptID: attempt.ID, StepID: attempt.StepID,
				ScopeIssue: "实际输入范围未获完整证明，保留正常重跑计划"})
			continue
		}
		receipt, err := reuseReceipt(attempt.ResultJSON)
		if err != nil {
			return nil, err
		}
		if receipt != nil {
			inputs = receipt.Inputs
		}
		expected := graphengine.Evaluate(node.Input, snapshot.Materials)
		expected.Witnesses = append(expected.Witnesses, graphengine.EvaluateOptional(node.OptionalInputs, snapshot.Materials).Witnesses...)
		if !expected.Satisfied || !sameReuseWitnesses(inputs, expected.Witnesses) {
			continue
		}
		var outputs []orm.WorkflowSlotRevision
		if err := tx.Where("session_id=? AND step_id=? AND attempt=? AND selected=? AND validity='effective'", s.ID, attempt.StepID, attempt.Attempt, true).Order("slot_id,list_index,id").Find(&outputs).Error; err != nil {
			return nil, err
		}
		witnesses := append([]graphengine.Witness(nil), inputs...)
		for _, output := range outputs {
			witnesses = append(witnesses, graphengine.Witness{MaterialID: output.SlotID, RevisionID: output.ID})
		}
		if len(outputs) == 0 {
			continue
		}
		complete := true
		for _, required := range node.RequiredOutputs {
			found := false
			for _, output := range outputs {
				found = found || output.SlotID == required
			}
			complete = complete && found
		}
		if !complete {
			continue
		}
		artifacts, err := replayArtifacts(ctx, tx, s.ID, witnesses)
		if err != nil {
			// External resources are not artifact revisions; their unchanged IDs
			// remain valid but are not candidates for semantic rebinding here.
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			return nil, err
		}
		inline := true
		for _, artifact := range artifacts {
			inline = inline && artifact.Content == nil
		}
		if !inline {
			plan.Candidates = append(plan.Candidates, adaptiveReuseCandidate{AttemptID: attempt.ID, StepID: attempt.StepID,
				ScopeIssue: "文件内容缺少执行时的完整读取证据，保留正常重跑计划"})
			continue
		}
		verified, err := adaptiveReuseContextVerified(tx, s, attempt, node)
		if err != nil {
			return nil, err
		}
		if receipt != nil {
			intent, err := adaptiveReuseStepIntent(tx, s, attempt.StepID)
			if err != nil {
				return nil, err
			}
			verified = receipt.Intent == intent
		}
		plan.Candidates = append(plan.Candidates, adaptiveReuseCandidate{AttemptID: attempt.ID, StepID: attempt.StepID, FinishedAt: attempt.UpdatedAt, ContextVerified: verified, InputsClosed: true, Inputs: inputs, Artifacts: artifacts})
	}
	return plan, nil
}

func sameReuseWitnesses(a, b []graphengine.Witness) bool {
	keys := func(values []graphengine.Witness) []string {
		out := make([]string, 0, len(values))
		for _, item := range values {
			out = append(out, item.MaterialID+"\x00"+item.RevisionID+"\x00"+item.BindAs)
		}
		sort.Strings(out)
		return out
	}
	return reflect.DeepEqual(keys(a), keys(b))
}

func adaptiveReuseOrders(tx *gorm.DB, session string) (string, error) {
	var orders []orm.WorkflowSlotOrder
	if err := tx.Where("session_id=?", session).Order("slot_id").Find(&orders).Error; err != nil {
		return "", err
	}
	values := map[string]json.RawMessage{}
	for _, order := range orders {
		values[order.SlotID] = order.OrderList
	}
	raw, err := json.Marshal(values)
	return string(raw), err
}

func reuseStillReady(ctx context.Context, tx *gorm.DB, s orm.WorkflowSession, step string, inputs []graphengine.Witness) (bool, error) {
	graph, err := loadSessionGraph(ctx, tx, &s)
	if err != nil {
		return false, err
	}
	snapshot, err := loadRuntimeSnapshot(ctx, tx, s.ID, graph)
	if err != nil {
		return false, err
	}
	if !containsString(graphengine.Project(graph, snapshot).Ready, step) {
		return false, nil
	}
	node := graph.Nodes[step]
	current := graphengine.Evaluate(node.Input, snapshot.Materials).Witnesses
	current = append(current, graphengine.EvaluateOptional(node.OptionalInputs, snapshot.Materials).Witnesses...)
	return sameReuseWitnesses(current, inputs), nil
}

func reuseArtifactGroups(values []adaptiveArtifact) map[string][]string {
	out := map[string][]string{}
	for _, value := range values {
		var content any
		decoder := json.NewDecoder(bytes.NewReader(value.Value))
		decoder.UseNumber()
		if !json.Valid(value.Value) || decoder.Decode(&content) != nil {
			return nil
		}
		raw, _ := json.Marshal(content)
		identity := string(raw)
		if value.Content != nil {
			if value.Content.Error != "" || value.Content.SHA256 == "" {
				return nil
			}
			// Paths and URLs may themselves be consumed by tools. Require both
			// the value and verified file content to agree for an exact reuse.
			identity += ":" + value.Content.SHA256
		}
		index := "single"
		if value.ListIndex != nil {
			index = fmt.Sprint(*value.ListIndex)
		}
		out[value.SlotID+":"+index] = append(out[value.SlotID+":"+index], identity)
	}
	for _, values := range out {
		sort.Strings(values)
	}
	return out
}

// Evaluate only currently Ready stale candidates. This prevents a completed
// downstream node from being restored across an unfinished intermediate step.
func readyAdaptiveReuse(ctx context.Context, tx *gorm.DB, s orm.WorkflowSession, plan *adaptiveReusePlan) ([]adaptiveReuseRequest, map[string][]graphengine.Witness, error) {
	graph, err := loadSessionGraph(ctx, tx, &s)
	if err != nil {
		return nil, nil, err
	}
	snapshot, err := loadRuntimeSnapshot(ctx, tx, s.ID, graph)
	if err != nil {
		return nil, nil, err
	}
	projection := graphengine.Project(graph, snapshot)
	requests := []adaptiveReuseRequest{}
	inputs := map[string][]graphengine.Witness{}
	for i := range plan.Candidates {
		candidate := &plan.Candidates[i]
		if candidate.Decision != nil || !containsString(projection.Ready, candidate.StepID) {
			continue
		}
		var attempt orm.WorkflowSessionStep
		if err := tx.First(&attempt, "id=? AND session_id=?", candidate.AttemptID, s.ID).Error; err != nil {
			return nil, nil, err
		}
		var newer int64
		if err := tx.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND step_id=? AND attempt>?", s.ID, candidate.StepID, attempt.Attempt).Count(&newer).Error; err != nil {
			return nil, nil, err
		}
		if newer > 0 || attempt.Validity != "stale" || attempt.Status != "succeeded" {
			continue
		}
		if !candidate.InputsClosed {
			reason := candidate.ScopeIssue
			if reason == "" {
				reason = "历史复用计划缺少实际输入证据，保留正常重跑计划"
			}
			candidate.Decision = &adaptiveReuseDecision{StepID: candidate.StepID, Reason: reason}
			continue
		}
		node := graph.Nodes[candidate.StepID]
		current := graphengine.Evaluate(node.Input, snapshot.Materials).Witnesses
		current = append(current, graphengine.EvaluateOptional(node.OptionalInputs, snapshot.Materials).Witnesses...)
		after, err := replayArtifacts(ctx, tx, s.ID, current)
		if err != nil {
			return nil, nil, err
		}
		inline := true
		for _, artifact := range after {
			inline = inline && artifact.Content == nil
		}
		if !inline {
			candidate.Decision = &adaptiveReuseDecision{StepID: candidate.StepID, Reason: "新输入已超出已验证的内联数据范围，保留正常重跑计划"}
			continue
		}
		before, outputs := []adaptiveArtifact{}, []adaptiveArtifact{}
		for _, artifact := range candidate.Artifacts {
			isInput := false
			for _, witness := range candidate.Inputs {
				isInput = isInput || witness.RevisionID == artifact.ID
			}
			if isInput {
				before = append(before, artifact)
			} else {
				outputs = append(outputs, artifact)
			}
		}
		usable := true
		for _, artifact := range append(append(append([]adaptiveArtifact{}, before...), after...), outputs...) {
			usable = usable && (artifact.Content == nil || artifact.Content.Error == "" && artifact.Content.SHA256 != "")
		}
		if !usable {
			candidate.Decision = &adaptiveReuseDecision{StepID: candidate.StepID, Reason: "产物内容不可完整验证，保留重跑计划"}
			continue
		}
		intent, err := adaptiveReuseStepIntent(tx, s, candidate.StepID)
		if err != nil {
			return nil, nil, err
		}
		requests = append(requests, adaptiveReuseRequest{StepID: candidate.StepID, Intent: intent, Contract: node, Before: before, After: after, Outputs: outputs})
		inputs[candidate.StepID] = current
		if len(requests) == 8 {
			break
		}
	}
	return requests, inputs, nil
}

func restoreAdaptiveReuse(ctx context.Context, tx *gorm.DB, s *orm.WorkflowSession, v orm.WorkflowConversationVersion, candidate adaptiveReuseCandidate, inputs []graphengine.Witness, reason string) error {
	// Original invocation bindings never change. Additional typed edges are
	// dependency receipts, excluded from executor input loading and history.
	for _, witness := range inputs {
		binding := orm.WorkflowAttemptInputBinding{ID: uuid.NewString(), SessionID: s.ID, AttemptID: candidate.AttemptID,
			MaterialID: witness.MaterialID, MaterialRevisionID: witness.RevisionID, BindAs: witness.BindAs,
			SourceType: "adaptive_reuse", SourceID: v.ID, CreatedAt: time.Now().UTC()}
		if err := tx.Create(&binding).Error; err != nil {
			return err
		}
	}
	var attempt orm.WorkflowSessionStep
	if err := tx.First(&attempt, "id=?", candidate.AttemptID).Error; err != nil {
		return err
	}
	var result map[string]json.RawMessage
	if err := json.Unmarshal([]byte(attempt.ResultJSON), &result); err != nil {
		return err
	}
	if result == nil {
		result = map[string]json.RawMessage{}
	}
	intent, err := adaptiveReuseStepIntent(tx, *s, candidate.StepID)
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(adaptiveReuseReceipt{VersionID: v.ID, Inputs: inputs, Reason: reason, Intent: intent})
	result["adaptive_reuse"] = raw
	raw, _ = json.Marshal(result)
	if err := tx.Model(&attempt).UpdateColumns(map[string]any{"validity": "effective", "result_json": string(raw), "updated_at": candidate.FinishedAt}).Error; err != nil {
		return err
	}
	outputIDs := []string{}
	for _, artifact := range candidate.Artifacts {
		if artifact.StepID == candidate.StepID {
			outputIDs = append(outputIDs, artifact.ID)
		}
	}
	for _, artifact := range candidate.Artifacts {
		if artifact.StepID != candidate.StepID {
			continue
		}
		var conflicting int64
		if err := tx.Model(&orm.WorkflowSlotRevision{}).Where("session_id=? AND slot_id=? AND selected=? AND validity='effective' AND id NOT IN ?", s.ID, artifact.SlotID, true, outputIDs).Count(&conflicting).Error; err != nil {
			return err
		}
		if conflicting > 0 {
			return errAdaptiveConflict
		}
		if err := tx.Model(&orm.WorkflowSlotRevision{}).Where("id=?", artifact.ID).Updates(map[string]any{"validity": "effective", "selected": true}).Error; err != nil {
			return err
		}
	}
	var run orm.WorkflowAdaptiveRun
	if err := tx.First(&run, "session_id=?", s.ID).Error; err != nil {
		return err
	}
	reserved, err := adaptiveReservedSteps(run)
	if err != nil {
		return err
	}
	delete(reserved, candidate.StepID)
	raw, _ = json.Marshal(reserved)
	if err := tx.Model(&run).Update("reserved_steps_json", string(raw)).Error; err != nil {
		return err
	}
	return freezeRouteDecision(ctx, tx, s.ID, candidate.StepID, candidate.AttemptID)
}

func persistAdaptiveReuse(tx *gorm.DB, v *orm.WorkflowConversationVersion, trial adaptiveTrial) error {
	raw, err := json.Marshal(trial)
	if err != nil {
		return err
	}
	v.TrialJSON = string(raw)
	return tx.Model(v).Update("trial_json", v.TrialJSON).Error
}

func expireAdaptiveReuse(tx *gorm.DB, s orm.WorkflowSession, assessment orm.WorkflowAdaptiveAssessment) error {
	var v orm.WorkflowConversationVersion
	if err := tx.First(&v, "id=?", assessment.VersionID).Error; err != nil {
		return err
	}
	var trial adaptiveTrial
	if err := json.Unmarshal([]byte(v.TrialJSON), &trial); err != nil {
		return err
	}
	var pending []adaptiveReuseDecision
	if err := json.Unmarshal([]byte(assessment.ChecksJSON), &pending); err != nil {
		return err
	}
	if trial.Reuse != nil {
		for i := range trial.Reuse.Candidates {
			candidate := &trial.Reuse.Candidates[i]
			for _, item := range pending {
				if candidate.StepID == item.StepID && candidate.Decision == nil {
					candidate.Decision = &adaptiveReuseDecision{StepID: item.StepID, Reason: assessment.Summary}
				}
			}
		}
		return persistAdaptiveReuse(tx, &v, trial)
	}
	return nil
}

func validateReuseDecisions(requests []adaptiveReuseRequest, decisions []adaptiveReuseDecision) error {
	if len(requests) != len(decisions) {
		return fmt.Errorf("reuse response must cover every candidate exactly once")
	}
	expected := map[string]bool{}
	for _, request := range requests {
		expected[request.StepID] = true
	}
	for _, decision := range decisions {
		if !expected[decision.StepID] || strings.TrimSpace(decision.Reason) == "" {
			return fmt.Errorf("invalid adaptive reuse decision")
		}
		delete(expected, decision.StepID)
	}
	return nil
}

// The coordinator owns all decisions. Exact input equality needs no model call;
// changed inputs are reviewed as one bounded batch by the existing evaluator.
func coordinateAdaptiveReuse(ctx context.Context, db *gorm.DB, sessionID, taskID string, evaluate func(context.Context, adaptiveEvaluation) (adaptiveProposal, error)) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, adaptiveEvaluationTimeout)
	defer cancel()
	changed := false
	for {
		var s orm.WorkflowSession
		var v orm.WorkflowConversationVersion
		var trial adaptiveTrial
		var requests []adaptiveReuseRequest
		var assessment orm.WorkflowAdaptiveAssessment
		var inputs map[string][]graphengine.Witness
		var requirements []adaptiveRequirement
		admitted := false
		restoredInTransaction := false
		err := common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
			restoredInTransaction = false
			admitted = false
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&s, "id=?", sessionID).Error; err != nil {
				return err
			}
			if !s.AdaptiveEnabled || s.AdaptiveVersionID == "" || s.Dismissed || s.Status == "stopped" || s.Status == "pausing" {
				return nil
			}
			if err := tx.First(&v, "id=?", s.AdaptiveVersionID).Error; err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(v.TrialJSON), &trial); err != nil {
				return err
			}
			if trial.Reuse == nil {
				return nil
			}
			var pending int64
			if err := tx.Model(&orm.WorkflowAdaptiveAssessment{}).Where("session_id=? AND phase IN ? AND claim_state_version=? AND task_id=?", s.ID, []string{"evaluating", "recovering", "reuse_evaluating"}, s.StateVersion, s.AdaptiveAttemptID).Count(&pending).Error; err != nil {
				return err
			}
			if pending > 0 {
				return errAdaptiveConflict
			}
			user, err := adaptiveUserState(tx, s)
			if err != nil {
				return err
			}
			if user != trial.Reuse.UserState {
				return nil
			}
			orders, err := adaptiveReuseOrders(tx, s.ID)
			if err != nil {
				return err
			}
			if orders != trial.Reuse.Orders {
				return nil
			}
			var running int64
			if err := tx.Model(&orm.WorkflowSessionStep{}).Where("session_id=? AND validity='effective' AND status IN ?", s.ID, []string{"pending", "queued", "claimed", "running"}).Count(&running).Error; err != nil || running > 0 {
				return err
			}
			for {
				requests, inputs, err = readyAdaptiveReuse(ctx, tx, s, trial.Reuse)
				if err != nil {
					return err
				}
				restored := false
				for _, request := range requests {
					ready, err := reuseStillReady(ctx, tx, s, request.StepID, inputs[request.StepID])
					if err != nil {
						return err
					}
					if !ready {
						continue
					}
					before, after := reuseArtifactGroups(request.Before), reuseArtifactGroups(request.After)
					if before == nil || after == nil || !reflect.DeepEqual(before, after) {
						continue
					}
					for i := range trial.Reuse.Candidates {
						candidate := &trial.Reuse.Candidates[i]
						if candidate.StepID != request.StepID || !candidate.ContextVerified {
							continue
						}
						raw, _ := json.Marshal(candidate.Artifacts)
						if err := verifyAdaptiveContentSnapshot(ctx, string(raw)); err != nil {
							if ctx.Err() != nil {
								return err
							}
							candidate.Decision = &adaptiveReuseDecision{StepID: candidate.StepID, Reason: "旧产物内容已变化，保留重跑计划"}
							continue
						}
						if err := restoreAdaptiveReuse(ctx, tx, &s, v, *candidate, inputs[request.StepID], "本次调整复用已有结果：步骤定义及实际输入内容未变。"); err != nil {
							return err
						}
						candidate.Decision = &adaptiveReuseDecision{StepID: candidate.StepID, Reuse: true, Reason: "步骤定义及实际输入内容未变"}
						restored, restoredInTransaction = true, true
						if err := tx.First(&s, "id=?", s.ID).Error; err != nil {
							return err
						}
					}
				}
				if !restored {
					break
				}
			}
			if err := persistAdaptiveReuse(tx, &v, trial); err != nil {
				return err
			}
			if len(requests) == 0 {
				return nil
			}
			batch := make([]string, 0, len(requests))
			for _, request := range requests {
				batch = append(batch, request.StepID)
			}
			sort.Strings(batch)
			// Restoring one batch can make another downstream batch Ready at
			// this same boundary. Deduplicate each batch, not the entire cascade.
			key := uuid.NewSHA1(uuid.NameSpaceOID, []byte("adaptive-reuse:"+v.ID+":"+taskID+":"+strings.Join(batch, ","))).String()
			var prior int64
			if err := tx.Model(&orm.WorkflowAdaptiveAssessment{}).Where("session_id=? AND task_id=?", s.ID, key).Count(&prior).Error; err != nil || prior > 0 {
				return err
			}
			run, err := ensureAdaptiveRun(tx, s)
			if err != nil {
				return err
			}
			if err := json.Unmarshal([]byte(run.RequirementsJSON), &requirements); err != nil {
				return err
			}
			if run.Result != "running" || run.Reassessments >= run.ReassessmentLimit {
				for i := range trial.Reuse.Candidates {
					candidate := &trial.Reuse.Candidates[i]
					if _, exists := inputs[candidate.StepID]; exists {
						candidate.Decision = &adaptiveReuseDecision{StepID: candidate.StepID, Reason: "复用评估未获准，保留原重跑计划"}
					}
				}
				return persistAdaptiveReuse(tx, &v, trial)
			}
			run.Reassessments++
			run.Evaluations++
			if err := tx.Save(&run).Error; err != nil {
				return err
			}
			expires := time.Now().UTC().Add(adaptiveEvaluationTimeout)
			assessment = orm.WorkflowAdaptiveAssessment{ID: uuid.NewString(), SessionID: s.ID, TaskID: key,
				VersionID: v.ID, RevisionID: s.WorkflowRevisionID, Scope: "__reuse__", Phase: "reuse_evaluating", Verdict: "unknown",
				Complete: true, ClaimStateVersion: s.StateVersion, BoundaryTaskID: taskID, LeaseExpiresAt: &expires,
				ChecksJSON: "[]", ArtifactsJSON: "[]", CreatedAt: time.Now().UTC()}
			pendingDecisions := []adaptiveReuseDecision{}
			for _, request := range requests {
				pendingDecisions = append(pendingDecisions, adaptiveReuseDecision{StepID: request.StepID})
			}
			raw, _ := json.Marshal(pendingDecisions)
			assessment.ChecksJSON = string(raw)
			if err := tx.Create(&assessment).Error; err != nil {
				return err
			}
			admitted = true
			return tx.Model(&s).Update("adaptive_attempt_id", key).Error
		})
		if err == nil {
			changed = changed || restoredInTransaction
		}
		if err != nil || !admitted {
			return changed, err
		}
		config, err := modelconfig.LoadConversationLLMConfig(ctx, db, s.CreateUserID, s.ConversationID)
		var proposal adaptiveProposal
		if err == nil {
			proposal, err = evaluate(ctx, adaptiveEvaluation{SessionID: s.ID, Intent: s.IntentContext, Requirements: requirements, WorkflowMode: s.WorkflowMode, LLMConfig: config, Reuse: requests})
		}
		if err == nil {
			err = validateReuseDecisions(requests, proposal.Reuse)
		}
		modelErr := err
		// Even a timed-out inference must release its persisted claim. Never use
		// a cancelled request to silently leave a callback barrier behind.
		commitCtx, commitCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		err = common.TransactionWithSQLiteBusyRetry(commitCtx, db, func(tx *gorm.DB) error {
			restoredInTransaction = false
			var current orm.WorkflowSession
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, "id=?", s.ID).Error; err != nil {
				return err
			}
			if !current.AdaptiveEnabled || current.StateVersion != s.StateVersion || current.AdaptiveVersionID != v.ID || current.AdaptiveAttemptID != assessment.TaskID || current.Dismissed || current.Status == "stopped" || current.Status == "pausing" {
				return abandonAdaptiveAssessment(tx, current, assessment)
			}
			var claim orm.WorkflowAdaptiveAssessment
			if err := tx.First(&claim, "id=?", assessment.ID).Error; err != nil {
				return err
			}
			if claim.Phase != "reuse_evaluating" {
				return errAdaptiveConflict
			}
			user, err := adaptiveUserState(tx, current)
			if err != nil {
				return err
			}
			if user != trial.Reuse.UserState {
				return abandonAdaptiveAssessment(tx, current, assessment)
			}
			orders, err := adaptiveReuseOrders(tx, s.ID)
			if err != nil {
				return err
			}
			if orders != trial.Reuse.Orders {
				return abandonAdaptiveAssessment(tx, current, assessment)
			}
			for _, request := range requests {
				artifacts := append(append(append([]adaptiveArtifact{}, request.Before...), request.After...), request.Outputs...)
				raw, _ := json.Marshal(artifacts)
				if verifyErr := verifyAdaptiveContentSnapshot(commitCtx, string(raw)); verifyErr != nil {
					modelErr = verifyErr
				}
			}
			decisions := map[string]adaptiveReuseDecision{}
			if modelErr == nil {
				for _, decision := range proposal.Reuse {
					decisions[decision.StepID] = decision
				}
			}
			for i := range trial.Reuse.Candidates {
				candidate := &trial.Reuse.Candidates[i]
				witnesses, exists := inputs[candidate.StepID]
				if !exists {
					continue
				}
				decision, exists := decisions[candidate.StepID]
				if modelErr != nil || !exists {
					decision = adaptiveReuseDecision{StepID: candidate.StepID, Reason: "复用依据未获确认，保留重跑计划"}
				}
				if decision.Reuse {
					ready, err := reuseStillReady(commitCtx, tx, current, candidate.StepID, witnesses)
					if err != nil {
						return err
					}
					if !ready {
						continue
					}
					raw, _ := json.Marshal(candidate.Artifacts)
					if err := verifyAdaptiveContentSnapshot(commitCtx, string(raw)); err != nil {
						return err
					}
					if err := restoreAdaptiveReuse(commitCtx, tx, &current, v, *candidate, witnesses, decision.Reason); err != nil {
						return err
					}
					if err := tx.First(&current, "id=?", current.ID).Error; err != nil {
						return err
					}
					restoredInTransaction = true
				}
				candidate.Decision = &decision
			}
			if err := persistAdaptiveReuse(tx, &v, trial); err != nil {
				return err
			}
			settled := []adaptiveReuseDecision{}
			for _, candidate := range trial.Reuse.Candidates {
				if _, requested := inputs[candidate.StepID]; requested && candidate.Decision != nil {
					settled = append(settled, *candidate.Decision)
				}
			}
			record, _ := json.Marshal(settled)
			updates := map[string]any{"phase": "reuse_completed", "lease_expires_at": nil, "checks_json": string(record)}
			if modelErr != nil {
				updates["summary"] = modelErr.Error()
			}
			return tx.Model(&assessment).Updates(updates).Error
		})
		commitCancel()
		if err == nil {
			changed = changed || restoredInTransaction
		}
		if err != nil {
			return changed, err
		}
		if modelErr != nil {
			return changed, modelErr
		}
	}
}
