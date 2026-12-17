package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"lazymind/core/common"
	"lazymind/core/common/orm"
	"lazymind/core/exporter"
	"lazymind/core/modelconfig"
	"lazymind/core/store"
	"lazymind/core/subagent"
	"lazymind/core/workflow/attempt"
	"lazymind/core/workflow/controlstore"
	"lazymind/core/workflow/displaystate"
	"lazymind/core/workflow/executor"
	"lazymind/core/workflow/graphengine"
	workflowstore "lazymind/core/workflow/store"
)

type transitionCommandRequest struct {
	ClarificationValues  map[string]any      `json:"clarification_values,omitempty"`
	HostedTaskID         string              `json:"-"`
	CommandID            string              `json:"command_id"`
	Operation            string              `json:"operation"`
	RetryOrigin          string              `json:"retry_origin"`
	ResumeForRerun       bool                `json:"resume_for_rerun,omitempty"`
	TargetStepID         string              `json:"target_step_id"`
	ExpectedStateVersion int64               `json:"expected_state_version"`
	GraphHash            string              `json:"graph_hash"`
	TaskID               string              `json:"task_id"`
	Objective            string              `json:"objective"`
	UserInput            string              `json:"user_input"`
	RuntimeInstruction   string              `json:"runtime_instruction"`
	PartialIndices       map[string][]int    `json:"partial_indices"`
	HandOff              bool                `json:"hand_off"`
	WorkflowMode         string              `json:"workflow_mode"`
	ChatSessionID        string              `json:"chat_session_id"`
	TraceID              string              `json:"trace_id"`
	ParentSpanID         string              `json:"parent_span_id"`
	HistoryFilesPerTurn  map[string][]string `json:"history_files_per_turn"`
	Filters              map[string]any      `json:"filters"`
	LLMConfig            map[string]any      `json:"llm_config"`
	ToolConfig           map[string]any      `json:"tool_config"`
	ParentAgenticConfig  map[string]any      `json:"parent_agentic_config"`
	WorkflowID           string              `json:"workflow_id"`
	WorkflowRef          string              `json:"workflow_ref"`
	WorkflowRevisionID   string              `json:"workflow_revision_id"`
	WorkflowRevisionNo   int64               `json:"workflow_revision_no"`
	WorkflowTreeHash     string              `json:"workflow_tree_hash"`
	WorkflowRemoteRoot   string              `json:"workflow_remote_root"`
	ConversationID       string              `json:"conversation_id"`
	TriggerHistoryID     string              `json:"trigger_history_id"`
	UserID               string              `json:"user_id"`
	PreflightID          string              `json:"preflight_id"`
	ExternalMaterials    map[string]any      `json:"external_materials"`
	Targets              []transitionTarget  `json:"targets,omitempty"`
}

type transitionTarget struct {
	TargetStepID       string           `json:"target_step_id"`
	TaskID             string           `json:"task_id"`
	Objective          string           `json:"objective"`
	UserInput          string           `json:"user_input"`
	RuntimeInstruction string           `json:"runtime_instruction"`
	PartialIndices     map[string][]int `json:"partial_indices"`
}

// workflow_attempt_input_bindings.id is varchar(36). Keep the semantic prefix,
// but unlike the historical "paib_" prefix, fit the 32-character generated ID.
func newAttemptInputBindingID() string {
	return "pib_" + common.GenerateID()
}

type transitionTaskResponse struct {
	StepID    string `json:"step_id"`
	TaskID    string `json:"task_id"`
	StepState string `json:"step_state"`
}

func normalizedTransitionTargets(req *transitionCommandRequest) ([]transitionTarget, error) {
	targets := append([]transitionTarget(nil), req.Targets...)
	if len(targets) == 0 && req.TargetStepID != "" {
		targets = []transitionTarget{{
			TargetStepID: req.TargetStepID, TaskID: req.TaskID, Objective: req.Objective,
			UserInput: req.UserInput, RuntimeInstruction: req.RuntimeInstruction,
			PartialIndices: req.PartialIndices,
		}}
	}
	if len(targets) == 0 {
		return nil, errors.New("at least one transition target is required")
	}
	seenSteps := make(map[string]bool, len(targets))
	seenTasks := make(map[string]bool, len(targets))
	for i := range targets {
		targets[i].TargetStepID = strings.TrimSpace(targets[i].TargetStepID)
		if targets[i].TargetStepID == "" {
			return nil, errors.New("target_step_id is required for every target")
		}
		if seenSteps[targets[i].TargetStepID] {
			return nil, fmt.Errorf("duplicate target step %q", targets[i].TargetStepID)
		}
		seenSteps[targets[i].TargetStepID] = true
		if targets[i].TaskID == "" {
			targets[i].TaskID = uuid.NewString()
		}
		if seenTasks[targets[i].TaskID] {
			return nil, fmt.Errorf("duplicate task id %q", targets[i].TaskID)
		}
		seenTasks[targets[i].TaskID] = true
	}
	return targets, nil
}

func declaredCompletedContinueStep(graph *graphengine.CompiledStateGraph, target string) bool {
	for _, stepID := range graph.Runtime.CompletedContinueSteps {
		if stepID == target {
			return true
		}
	}
	return false
}

func containsProjectionStep(steps []string, target string) bool {
	for _, stepID := range steps {
		if stepID == target {
			return true
		}
	}
	return false
}

// selectLLMChoiceRoutes freezes an N-select-1 route only when ChatAgent starts
// one of its Reachable candidates. The update shares the transition transaction,
// so a batch either selects every compatible route and starts every task or does
// nothing. Multiple targets from the same choice are rejected.
func selectLLMChoiceRoutes(ctx context.Context, tx *gorm.DB, sessionID string, graph *graphengine.CompiledStateGraph, targets []transitionTarget) error {
	targetSet := make(map[string]bool, len(targets))
	for _, target := range targets {
		targetSet[target.TargetStepID] = true
	}
	var decisions []orm.WorkflowRouteDecision
	if err := tx.WithContext(ctx).Where("session_id = ? AND validity = ?", sessionID, "effective").Find(&decisions).Error; err != nil {
		return err
	}
	// Preparation-created sessions have no start attempt to freeze their entry choice.
	hasStart := false
	for _, decision := range decisions {
		hasStart = hasStart || decision.FromStepID == "__start__"
	}
	if !hasStart && graph.StartRoute == "choice" {
		snapshot, err := loadRuntimeSnapshot(ctx, tx, sessionID, graph)
		if err != nil {
			return err
		}
		var session orm.WorkflowSession
		if err := tx.Select("state_version").First(&session, "id = ?", sessionID).Error; err != nil {
			return err
		}
		start := graphengine.DecideRoute(graph, "__start__", snapshot.Materials)
		if err := persistRouteDecision(ctx, tx, sessionID, "__start__", "", start.Activated, start.Pruned,
			start.Bypassed, start.Witnesses, session.StateVersion); err != nil {
			return err
		}
		if err := tx.Where("session_id = ? AND validity = ?", sessionID, "effective").Find(&decisions).Error; err != nil {
			return err
		}
	}
	for _, decision := range decisions {
		route := graph.StartRoute
		if node, ok := graph.Nodes[decision.FromStepID]; ok {
			route = node.Route
		}
		if route != "choice" {
			continue
		}
		hasLLMHint := false
		for _, edge := range graph.ControlEdges {
			if edge.From == decision.FromStepID && (edge.When != "" || edge.Legacy != "") {
				hasLLMHint = true
				break
			}
		}
		if !hasLLMHint {
			continue
		}
		var active, pruned []string
		if err := json.Unmarshal(decision.ActivatedJSON, &active); err != nil {
			return err
		}
		_ = json.Unmarshal(decision.PrunedJSON, &pruned)
		selected := ""
		for _, candidate := range active {
			if !targetSet[candidate] {
				continue
			}
			if selected != "" && selected != candidate {
				return fmt.Errorf("steps %s and %s belong to the same N-select-1 route from %s", selected, candidate, decision.FromStepID)
			}
			selected = candidate
		}
		if selected == "" {
			continue
		}
		for _, candidate := range active {
			if candidate == selected {
				continue
			}
			found := false
			for _, existing := range pruned {
				if existing == candidate {
					found = true
					break
				}
			}
			if !found {
				pruned = append(pruned, candidate)
			}
		}
		activeJSON, _ := json.Marshal([]string{selected})
		prunedJSON, _ := json.Marshal(pruned)
		if err := tx.Model(&orm.WorkflowRouteDecision{}).Where("id = ?", decision.ID).Updates(map[string]any{
			"activated_json": activeJSON,
			"pruned_json":    prunedJSON,
		}).Error; err != nil {
			return err
		}
	}
	return nil
}

func commandTargetID(req transitionCommandRequest) string {
	if len(req.Targets) > 1 {
		return "__batch__"
	}
	if len(req.Targets) == 1 {
		return req.Targets[0].TargetStepID
	}
	return req.TargetStepID
}

// PlanWorkflowSessionStart returns the same authoritative projection used by
// StartWorkflowSession without creating a session or attempt. Python uses this
// to present only genuinely Ready entry steps to the model.
func PlanWorkflowSessionStart(w http.ResponseWriter, r *http.Request) {
	var req transitionCommandRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		common.ReplyErr(w, "invalid start plan", http.StatusBadRequest)
		return
	}
	if req.WorkflowID == "" {
		common.ReplyErr(w, "workflow_id is required", http.StatusUnprocessableEntity)
		return
	}
	probe := &orm.WorkflowSession{WorkflowID: req.WorkflowID, WorkflowRevisionID: req.WorkflowRevisionID}
	graph, err := loadSessionGraph(r.Context(), store.DB(), probe)
	if err != nil {
		common.ReplyErr(w, err.Error(), http.StatusUnprocessableEntity)
		return
	}
	materials := externalMaterialFacts(graph, req.ExternalMaterials)
	common.ReplyOK(w, map[string]any{
		"graph_hash":     graph.GraphHash,
		"schema_version": graph.SchemaVersion,
		"projection":     projectWithApprovalPreferences(store.DB().WithContext(r.Context()), req.UserID, req.WorkflowID, graph, graphengine.RuntimeSnapshot{Materials: materials}),
	})
}

func externalMaterialFacts(graph *graphengine.CompiledStateGraph, supplied map[string]any) []graphengine.MaterialValue {
	materials := make([]graphengine.MaterialValue, 0)
	for materialID, producer := range graph.MaterialProducers {
		if _, ok := supplied[materialID]; producer.Kind == "external" && ok {
			materials = append(materials, graphengine.MaterialValue{MaterialID: materialID, RevisionID: "external:" + materialID, Valid: true})
		}
	}
	return materials
}

// StartWorkflowSession validates the first target with the same graph projector,
// then creates the session and task synchronously.
func StartWorkflowSession(w http.ResponseWriter, r *http.Request) {
	var req transitionCommandRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		common.ReplyErr(w, "invalid start command", http.StatusBadRequest)
		return
	}
	if req.CommandID == "" {
		req.CommandID = uuid.NewString()
	}
	req.WorkflowMode = normalizeSessionWorkflowMode(req.WorkflowMode)
	req.Operation = "start"
	if existing, ok := loadExistingTransition(store.DB(), req.CommandID); ok {
		status := http.StatusOK
		if !existing.Accepted {
			status = http.StatusConflict
		}
		writeTransitionResponse(w, *existing, status)
		return
	}
	if req.WorkflowID == "" || req.TargetStepID == "" || req.ConversationID == "" {
		response := transitionCommandResponse{Accepted: false, CommandID: req.CommandID, Error: &transitionError{Code: "INVALID_TARGET", Message: "workflow_id, conversation_id, and target_step_id are required"}}
		_ = persistTransitionCommand(store.DB(), req, response, "rejected")
		writeTransitionResponse(w, response, http.StatusUnprocessableEntity)
		return
	}
	reserved, reserveErr := reserveTransitionCommand(store.DB(), req)
	if reserveErr != nil {
		common.ReplyErr(w, "reserve transition command failed", http.StatusServiceUnavailable)
		return
	}
	if !reserved {
		if existing, ok := loadExistingTransition(store.DB(), req.CommandID); ok {
			writeTransitionResponse(w, *existing, http.StatusConflict)
			return
		}
	}
	probe := &orm.WorkflowSession{WorkflowID: req.WorkflowID, WorkflowRevisionID: req.WorkflowRevisionID}
	graph, err := loadSessionGraph(r.Context(), store.DB(), probe)
	if err != nil {
		response := transitionCommandResponse{Accepted: false, CommandID: req.CommandID, Error: &transitionError{Code: "GRAPH_REVISION_MISMATCH", Message: err.Error()}}
		_ = persistTransitionCommand(store.DB(), req, response, "rejected")
		writeTransitionResponse(w, response, http.StatusUnprocessableEntity)
		return
	}
	clarification, clarificationErr := graphengine.ResolveClarifications(graph.Runtime.ClarificationFields, req.ClarificationValues)
	if clarificationErr != nil || len(clarification.Missing) > 0 {
		message := "Workflow requires clarification before starting"
		if clarificationErr != nil {
			message = clarificationErr.Error()
		}
		response := transitionCommandResponse{Accepted: false, CommandID: req.CommandID,
			Error: &transitionError{Code: "WORKFLOW_CLARIFICATION_REQUIRED", Message: message,
				Details: map[string]any{"missing_clarification_fields": clarification.Missing, "questions": clarification.Questions}}}
		_ = persistTransitionCommand(store.DB(), req, response, "rejected")
		writeTransitionResponse(w, response, http.StatusConflict)
		return
	}
	if len(clarification.Values) > 0 {
		if req.ExternalMaterials == nil {
			req.ExternalMaterials = map[string]any{}
		}
		for id, value := range clarification.Values {
			if graph.MaterialProducers[id].Kind == "external" &&
				(graph.MaterialTypes[id] == "text" || graph.MaterialTypes[id] == "json") {
				req.ExternalMaterials[id] = value
			}
		}
		canonical, _ := json.Marshal(clarification.Values)
		req.UserInput += "\n\nConfirmed workflow parameters:\n" + string(canonical)
	}
	externalMaterials := externalMaterialFacts(graph, req.ExternalMaterials)
	projection := projectWithApprovalPreferences(store.DB().WithContext(r.Context()), req.UserID, req.WorkflowID, graph, graphengine.RuntimeSnapshot{Materials: externalMaterials})
	node, exists := projection.Nodes[req.TargetStepID]
	if !exists || node.Reachability != "reachable" || node.Readiness != "ready" {
		code := "STEP_NOT_REACHABLE"
		message := "first step is not reachable from __start__"
		details := map[string]any{"ready": projection.Ready, "blocked": projection.Blocked}
		if exists && node.Reachability == "reachable" {
			code = "STEP_NOT_READY"
			message = "first step input expression is not satisfied"
			details["missing_groups"] = node.Evaluation.MissingGroups
		}
		response := transitionCommandResponse{Accepted: false, CommandID: req.CommandID, Projection: projection, Error: &transitionError{Code: code, Message: message, Details: details}}
		_ = persistTransitionCommand(store.DB(), req, response, "rejected")
		writeTransitionResponse(w, response, http.StatusConflict)
		return
	}
	if req.TaskID == "" {
		req.TaskID = uuid.NewString()
	}
	handOff := req.HandOff
	nodeDef := graph.Nodes[req.TargetStepID]
	params := WorkflowStepParams{WorkflowID: req.WorkflowID, WorkflowRef: req.WorkflowRef, RevisionID: req.WorkflowRevisionID, RevisionNo: req.WorkflowRevisionNo, TreeHash: req.WorkflowTreeHash, RemoteRoot: req.WorkflowRemoteRoot, StepID: req.TargetStepID, UserInput: req.UserInput, LaunchUserInput: req.UserInput, CurrentUserInput: req.UserInput, IsColdStart: true, HandOff: &handOff, PreflightID: req.PreflightID, ChatSessionID: req.ChatSessionID, TraceID: req.TraceID, ParentSpanID: req.ParentSpanID, WorkflowMode: req.WorkflowMode, UserID: req.UserID, HistoryFilesPerTurn: req.HistoryFilesPerTurn, Filters: req.Filters, ParentAgenticConfig: req.ParentAgenticConfig, RequiredOutputs: nodeDef.RequiredOutputs, Capabilities: nodeDef.Capabilities, LegacyTools: nodeDef.LegacyTools, TerminalTools: nodeDef.TerminalTools, ToolsOnly: nodeDef.ToolsOnly, TerminalToolsOnly: nodeDef.TerminalToolsOnly, StreamHeartbeat: nodeDef.StreamHeartbeat, Runtime: graph.Runtime}
	inputKeys := graphengine.Materials(nodeDef.Input)
	for _, optional := range nodeDef.OptionalInputs {
		inputKeys = append(inputKeys, optional.Material)
	}
	var sessionID, taskID string
	var response transitionCommandResponse
	launchErr := common.TransactionWithSQLiteBusyRetry(r.Context(), store.DB(), func(tx *gorm.DB) error {
		var err error
		stepObjective := workflowStepObjectiveWithRuntimeBoundaries(nodeDef.Prompt, req.Objective, req.UserInput, nodeDef.Capabilities, nodeDef.LegacyTools, nodeDef.TerminalTools)
		toolConfig, toolErr := workflowNodeToolConfig(r.Context(), tx, req.UserID, req.ToolConfig, nodeDef.Capabilities, nodeDef.LegacyTools)
		if toolErr != nil {
			return toolErr
		}
		sessionID, taskID, _, err = launchWorkflowAttempt(r.Context(), tx, store.State(), req.ConversationID, req.TriggerHistoryID, req.UserID, req.TaskID, req.WorkflowID+":"+req.TargetStepID, stepObjective, params, inputKeys, nodeDef.Outputs, req.LLMConfig, toolConfig, false, false)
		if err != nil {
			return err
		}
		if err := tx.Model(&orm.WorkflowSession{}).Where("id = ?", sessionID).Updates(map[string]any{"state_version": 1, "graph_hash": graph.GraphHash, "graph_schema_version": graph.SchemaVersion}).Error; err != nil {
			return err
		}
		now := time.Now().UTC()
		revisionIDs := map[string]string{}
		for _, material := range externalMaterials {
			revisionID := "psr_" + common.GenerateID()
			revisionIDs[material.MaterialID] = revisionID
			content, _ := json.Marshal(map[string]any{"value": req.ExternalMaterials[material.MaterialID], "source": "external"})
			if err := tx.Create(&orm.WorkflowSlotRevision{ID: revisionID, SessionID: sessionID, SlotID: material.MaterialID, Revision: 1, Selected: true, ContentSnapshot: content, ChangeSource: "human", Slot: material.MaterialID, StepID: "__start__", Attempt: 0, Validity: "effective", CreatedAt: now}).Error; err != nil {
				return err
			}
		}
		materialFacts := make([]graphengine.MaterialValue, 0, len(revisionIDs))
		for materialID, revisionID := range revisionIDs {
			materialFacts = append(materialFacts, graphengine.MaterialValue{MaterialID: materialID, RevisionID: revisionID, Valid: true})
		}
		startDecision := graphengine.DecideRoute(graph, "__start__", materialFacts)
		startDecision = graphengine.SelectRouteTarget(graph, "__start__", req.TargetStepID, startDecision)
		if err := persistRouteDecision(r.Context(), tx, sessionID, "__start__", "", startDecision.Activated, startDecision.Pruned, startDecision.Bypassed, startDecision.Witnesses, 1); err != nil {
			return err
		}
		var attempt orm.WorkflowSessionStep
		if err := tx.Where("task_id = ?", taskID).First(&attempt).Error; err != nil {
			return err
		}
		witnesses := mergeAttemptWitnesses(
			node.Evaluation.Witnesses,
			graphengine.EvaluateOptional(nodeDef.OptionalInputs, materialFacts).Witnesses,
		)
		for _, witness := range witnesses {
			revisionID := revisionIDs[witness.MaterialID]
			if revisionID == "" {
				continue
			}
			if err := tx.Create(&orm.WorkflowAttemptInputBinding{ID: newAttemptInputBindingID(), SessionID: sessionID, AttemptID: attempt.ID, MaterialID: witness.MaterialID, MaterialRevisionID: revisionID, BindAs: witness.BindAs, CreatedAt: now}).Error; err != nil {
				return err
			}
		}
		var session orm.WorkflowSession
		if err := tx.Where("id = ?", sessionID).First(&session).Error; err != nil {
			return err
		}
		projected, err := projectSession(r.Context(), tx, &session)
		if err != nil {
			return err
		}
		response = transitionCommandResponse{Accepted: true, CommandID: req.CommandID, SessionID: sessionID, TaskID: taskID, StateVersion: 1, StepState: "pending", Projection: projected.Projection}
		return persistTransitionCommand(tx, req, response, "accepted")
	})
	if launchErr != nil {
		response = transitionCommandResponse{Accepted: false, CommandID: req.CommandID, Error: &transitionError{Code: "TRANSITION_LAUNCH_FAILED", Message: launchErr.Error(), Retryable: true}}
		_ = persistTransitionCommand(store.DB(), req, response, "rejected")
		writeTransitionResponse(w, response, http.StatusServiceUnavailable)
		return
	}
	if pkg, err := workflowstore.New(store.DB()).GetWorkflowPackage(r.Context(), req.UserID, firstNonEmpty(req.WorkflowRef, req.WorkflowID), req.WorkflowRevisionID); err == nil {
		exporter.PrewarmWorkflow(pkg.Files["workflow.yaml"])
	}
	emitTaskCreatedConvEvent(r.Context(), taskID, sessionID, req.ConversationID)
	writeTransitionResponse(w, response, http.StatusOK)
}

type transitionError struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Retryable bool           `json:"retryable"`
	Details   map[string]any `json:"details,omitempty"`
}

type transitionCommandResponse struct {
	Accepted       bool                           `json:"accepted"`
	CommandID      string                         `json:"command_id"`
	SessionID      string                         `json:"session_id,omitempty"`
	TaskID         string                         `json:"task_id,omitempty"`
	StateVersion   int64                          `json:"state_version"`
	StepState      string                         `json:"step_state,omitempty"`
	Tasks          []transitionTaskResponse       `json:"tasks,omitempty"`
	Error          *transitionError               `json:"error,omitempty"`
	Projection     graphengine.Projection         `json:"projection"`
	AttemptHistory map[string][]attemptHistoryDTO `json:"attempt_history,omitempty"`
	Display        *displaystate.View             `json:"display,omitempty"`
}

type transitionRejection struct {
	status   int
	response transitionCommandResponse
}

func (e *transitionRejection) Error() string { return e.response.Error.Message }

func writeTransitionResponse(w http.ResponseWriter, response transitionCommandResponse, status int) {
	if status >= 400 {
		common.ReplyErrWithData(w, response.Error.Message, response, status)
		return
	}
	common.ReplyOK(w, response)
}

func rejectTransition(commandID string, session *orm.WorkflowSession, projection graphengine.Projection, status int, code, message string, retryable bool, details map[string]any) *transitionRejection {
	return &transitionRejection{status: status, response: transitionCommandResponse{Accepted: false, CommandID: commandID, SessionID: session.ID, StateVersion: session.StateVersion, Projection: projection, Error: &transitionError{Code: code, Message: message, Retryable: retryable, Details: details}}}
}

func persistTransitionCommand(db *gorm.DB, req transitionCommandRequest, response transitionCommandResponse, status string) error {
	body, _ := json.Marshal(response)
	now := time.Now().UTC()
	row := orm.WorkflowTransitionCommand{CommandID: req.CommandID, SessionID: response.SessionID, Operation: req.Operation, RetryOrigin: req.RetryOrigin, TargetStepID: commandTargetID(req), Status: status, TaskID: response.TaskID, ExpectedStateVersion: req.ExpectedStateVersion, ResultingStateVersion: response.StateVersion, ResponseJSON: body, CreatedAt: now, UpdatedAt: now}
	return db.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "command_id"}}, DoUpdates: clause.AssignmentColumns([]string{"session_id", "operation", "retry_origin", "status", "task_id", "resulting_state_version", "response_json", "updated_at"})}).Create(&row).Error
}

func reserveTransitionCommand(db *gorm.DB, req transitionCommandRequest) (bool, error) {
	pending := transitionCommandResponse{Accepted: false, CommandID: req.CommandID, Error: &transitionError{Code: "TRANSITION_RESULT_UNKNOWN", Message: "transition command is still being processed", Retryable: true}}
	body, _ := json.Marshal(pending)
	now := time.Now().UTC()
	row := orm.WorkflowTransitionCommand{CommandID: req.CommandID, Operation: req.Operation, RetryOrigin: req.RetryOrigin, TargetStepID: commandTargetID(req), Status: "processing", ExpectedStateVersion: req.ExpectedStateVersion, ResponseJSON: body, CreatedAt: now, UpdatedAt: now}
	result := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
	return result.RowsAffected == 1, result.Error
}

func loadExistingTransition(db *gorm.DB, commandID string) (*transitionCommandResponse, bool) {
	var row orm.WorkflowTransitionCommand
	if err := db.Where("command_id = ?", commandID).First(&row).Error; err != nil {
		return nil, false
	}
	var response transitionCommandResponse
	if json.Unmarshal(row.ResponseJSON, &response) != nil {
		return nil, false
	}
	return &response, true
}

// TransitionWorkflowSession is the synchronous, idempotent Python -> Go admission
// boundary. A rejected command is returned immediately and never starts a task.
func TransitionWorkflowSession(w http.ResponseWriter, r *http.Request) {
	var req transitionCommandRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		common.ReplyErr(w, "invalid transition command", http.StatusBadRequest)
		return
	}
	response, status := transitionWorkflowSession(r.Context(), store.DB(), common.PathVar(r, "session_id"), req)
	writeTransitionResponse(w, response, status)
}

// transitionWorkflowSession is shared by HTTP admission and hosted tasks.
func transitionWorkflowSession(ctx context.Context, db *gorm.DB, sessionID string, req transitionCommandRequest) (transitionCommandResponse, int) {
	if req.CommandID == "" {
		req.CommandID = uuid.NewString()
	}
	if existing, ok := loadExistingTransition(db, req.CommandID); ok {
		status := http.StatusOK
		if !existing.Accepted {
			status = http.StatusConflict
		}
		return *existing, status
	}
	targets, targetErr := normalizedTransitionTargets(&req)
	if targetErr != nil {
		return transitionCommandResponse{CommandID: req.CommandID, Error: &transitionError{Code: "INVALID_TRANSITION", Message: targetErr.Error()}}, http.StatusUnprocessableEntity
	}
	req.Targets = targets
	req.TargetStepID = targets[0].TargetStepID
	req.TaskID = targets[0].TaskID
	if req.Operation == "" || (req.Operation == "execute" && len(targets) > 1) {
		if len(targets) > 1 {
			req.Operation = "execute_batch"
		} else {
			req.Operation = "execute"
		}
	}
	if req.Operation != "advance" && req.Operation != "execute" && req.Operation != "execute_batch" && req.Operation != "retry" && req.Operation != "rewind" {
		return transitionCommandResponse{CommandID: req.CommandID, Error: &transitionError{Code: "INVALID_TRANSITION", Message: "operation must be advance, execute, execute_batch, retry, or rewind"}}, http.StatusUnprocessableEntity
	}
	if req.RetryOrigin != "user" {
		req.RetryOrigin = "automatic"
	}
	if (req.Operation == "advance" || req.Operation == "retry" || req.Operation == "rewind") && len(targets) != 1 {
		return transitionCommandResponse{CommandID: req.CommandID, Error: &transitionError{Code: "INVALID_TRANSITION", Message: "advance, retry, and rewind require exactly one target"}}, http.StatusUnprocessableEntity
	}
	reserved, reserveErr := reserveTransitionCommand(db, req)
	if reserveErr != nil {
		return transitionCommandResponse{CommandID: req.CommandID, Error: &transitionError{Code: "TRANSITION_RESERVE_FAILED", Message: "reserve transition command failed"}}, http.StatusServiceUnavailable
	}
	if !reserved {
		if existing, ok := loadExistingTransition(db, req.CommandID); ok {
			return *existing, http.StatusConflict
		}
	}
	var session orm.WorkflowSession
	taskIDs := make([]string, 0, len(targets))
	var response transitionCommandResponse
	var rejection *transitionRejection
	err := common.TransactionWithSQLiteBusyRetry(ctx, db, func(tx *gorm.DB) error {
		var err error
		response, session, taskIDs, err = applyWorkflowTransition(ctx, tx, sessionID, req)
		return err
	})
	if errors.Is(err, errAdaptiveBudget) {
		if _, finishErr := finishAdaptiveRunIfBlocked(ctx, db, sessionID, adaptiveBudgetReason(err)); finishErr != nil {
			return transitionCommandResponse{CommandID: req.CommandID, Error: &transitionError{Code: "ADAPTIVE_SETTLEMENT_FAILED", Message: finishErr.Error()}}, http.StatusServiceUnavailable
		}
		response = transitionCommandResponse{Accepted: false, CommandID: req.CommandID, SessionID: sessionID, Error: &transitionError{Code: "ADAPTIVE_BUDGET_EXHAUSTED", Message: err.Error(), Retryable: false}}
		if persistErr := persistTransitionCommand(db, req, response, "rejected"); persistErr != nil {
			return transitionCommandResponse{CommandID: req.CommandID, Error: &transitionError{Code: "TRANSITION_PERSIST_FAILED", Message: persistErr.Error()}}, http.StatusServiceUnavailable
		}
		return response, http.StatusConflict
	}
	if err != nil {
		if errors.As(err, &rejection) {
			_ = persistTransitionCommand(db, req, rejection.response, "rejected")
			return rejection.response, rejection.status
		}
		response = transitionCommandResponse{Accepted: false, CommandID: req.CommandID, SessionID: session.ID, StateVersion: session.StateVersion, Error: &transitionError{Code: "TRANSITION_LAUNCH_FAILED", Message: err.Error(), Retryable: true}}
		_ = persistTransitionCommand(db, req, response, "rejected")
		return response, http.StatusServiceUnavailable
	}
	for _, taskID := range taskIDs {
		if session.ControllerHost == "external-agent" {
			NotifyWorkflowRuntimeUpdated(ctx, db, session.ID, taskID, "queued")
			continue
		}
		emitTaskCreatedConvEvent(ctx, taskID, session.ID, session.ConversationID)
	}
	return response, http.StatusOK
}

// applyWorkflowTransition is shared by legacy HTTP transitions and typed user recovery.
// The caller owns the transaction and any authorization beyond workflow admission.
func applyWorkflowTransition(ctx context.Context, tx *gorm.DB, sessionID string, req transitionCommandRequest) (transitionCommandResponse, orm.WorkflowSession, []string, error) {
	var session orm.WorkflowSession
	var graph *graphengine.CompiledStateGraph
	var reservedVersion int64
	var response transitionCommandResponse
	targets, err := normalizedTransitionTargets(&req)
	if err != nil {
		return response, session, nil, err
	}
	req.Targets = targets
	req.TargetStepID, req.TaskID = targets[0].TargetStepID, targets[0].TaskID
	taskIDs := make([]string, 0, len(targets))
	err = func() error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND dismissed = false", sessionID).First(&session).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return &transitionRejection{status: http.StatusNotFound, response: transitionCommandResponse{Accepted: false, CommandID: req.CommandID, Error: &transitionError{Code: "SESSION_NOT_FOUND", Message: "plugin session not found"}}}
			}
			return err
		}
		// The execution mode is a session creation decision. Never allow a later
		// chat request or transition command to change it.
		req.WorkflowMode = normalizeSessionWorkflowMode(session.WorkflowMode)
		// Resolve the target before shared admission so every controller uses
		// the same execution, retry and rewind rules and per-step retry budget.
		if req.Operation == "advance" {
			resolved, resolveErr := resolveAdvanceOperation(ctx, tx, session.ID, targets[0].TargetStepID)
			if resolveErr != nil {
				return resolveErr
			}
			req.Operation = resolved
		}

		graphErr := error(nil)
		graph, graphErr = loadSessionGraph(ctx, tx, &session)
		if graphErr != nil {
			var changed *workflowDefinitionChangedError
			if errors.As(graphErr, &changed) {
				fmt.Printf("[plugin.transition] rejected code=%s command=%s session=%s target=%s expected_hash=%s actual_hash=%s\n",
					workflowDefinitionChangedCode, req.CommandID, session.ID, req.TargetStepID, changed.expected, changed.actual)
				return rejectTransition(req.CommandID, &session, graphengine.Projection{}, http.StatusConflict,
					workflowDefinitionChangedCode, changed.Error(), false,
					map[string]any{"expected": changed.expected, "actual": changed.actual})
			}
			return graphErr
		}
		var stepIntents []orm.WorkflowStepIntent
		if err := tx.Where("session_id = ?", session.ID).Find(&stepIntents).Error; err != nil {
			return err
		}
		intentByStep := make(map[string]string, len(stepIntents))
		modeByStep := make(map[string]string, len(stepIntents))
		for _, intent := range stepIntents {
			intentByStep[intent.StepID] = sessionIntentText(intent.IntentContext)
			modeByStep[intent.StepID] = sessionExecutionMode(intent.IntentContext)
		}
		launchInputs := make(map[string]string, len(targets))
		currentInputs := make(map[string]string, len(targets))
		for i := range targets {
			intent := sessionIntentText(session.IntentContext)
			// Lifecycle instructions are execution context, not a new content request.
			if mode := sessionExecutionMode(session.IntentContext); mode != "" {
				targets[i].RuntimeInstruction += "\nWorkflow execution mode: " + mode
			}
			if mode := modeByStep[targets[i].TargetStepID]; mode != "" {
				targets[i].RuntimeInstruction += "\nStep execution mode: " + mode
			}
			if stepIntent := intentByStep[targets[i].TargetStepID]; stepIntent != "" {
				intent += "\n\nStep-specific intent (overrides conflicting workflow requirements):\n" + stepIntent
			}
			launchInputs[targets[i].TaskID] = strings.TrimSpace(intent)
			currentInputs[targets[i].TaskID] = targets[i].UserInput
			if strings.TrimSpace(targets[i].UserInput) == "" {
				targets[i].UserInput = launchInputs[targets[i].TaskID]
			}
		}
		snapshot, snapshotErr := loadRuntimeSnapshot(ctx, tx, session.ID, graph)
		if snapshotErr != nil {
			return snapshotErr
		}
		projection := projectSessionWithApprovalPreferences(tx.WithContext(ctx), session, graph, snapshot)
		if req.ResumeForRerun {
			if err := resumeForRerun(ctx, tx, &session, req); err != nil {
				var rejected *controlstore.Error
				if errors.As(err, &rejected) {
					return rejectTransition(req.CommandID, &session, projection, http.StatusConflict, rejected.Code, rejected.Message, false, nil)
				}
				return err
			}
		}
		recovery := runAdvanceRecovery{replacesInput: replacesInputCheckpoint(graph, req)}
		for _, target := range targets {
			recovery.targets = append(recovery.targets, target.TargetStepID)
		}
		if !req.ResumeForRerun && req.Operation == "rewind" && req.RetryOrigin == "user" && len(targets) == 1 {
			recovery.replacesReviewStep = req.TargetStepID
		}
		if err := guardRunAdvance(tx, session, recovery); err != nil {
			var rejected *controlstore.Error
			if errors.As(err, &rejected) {
				return rejectTransition(req.CommandID, &session, projection, http.StatusConflict, rejected.Code, rejected.Message, false, nil)
			}
			return err
		}
		if req.ExpectedStateVersion != session.StateVersion {
			return rejectTransition(req.CommandID, &session, projection, http.StatusConflict, "STATE_VERSION_CONFLICT", "plugin session state changed; use the returned projection", true, map[string]any{"expected": req.ExpectedStateVersion, "actual": session.StateVersion})
		}
		if req.GraphHash != "" && graph.GraphHash != "" && req.GraphHash != graph.GraphHash {
			fmt.Printf("[plugin.transition] rejected code=GRAPH_REVISION_MISMATCH command=%s session=%s target=%s operation=%s expected_hash=%s actual_hash=%s state_version=%d\n",
				req.CommandID, session.ID, req.TargetStepID, req.Operation, req.GraphHash, graph.GraphHash, session.StateVersion)
			return rejectTransition(req.CommandID, &session, projection, http.StatusConflict, "GRAPH_REVISION_MISMATCH", "session graph revision does not match the command", false, map[string]any{"expected": req.GraphHash, "actual": graph.GraphHash})
		}
		if req.Operation == "retry" && req.RetryOrigin == "automatic" {
			before := targets[0].UserInput
			if err := inheritAutomaticRetryIntent(ctx, tx, session.ID, &targets[0]); err != nil {
				return err
			}
			if targets[0].UserInput != before {
				currentInputs[targets[0].TaskID] = targets[0].UserInput
			}
		}
		var previousPaperDraft *executor.AttemptContext
		var postStepCheckpoint *executor.PostStepCheckpoint
		retryExistingOutputs := false
		if req.Operation == "retry" || req.Operation == "rewind" {
			var latest orm.WorkflowSessionStep
			if err := tx.Where("session_id = ? AND step_id = ? AND validity = ?", session.ID,
				targets[0].TargetStepID, "effective").Order("attempt DESC").First(&latest).Error; err != nil {
				return err
			}
			if req.Operation == "retry" {
				if err := inheritPartialRetryScope(tx, latest, &targets[0]); err != nil {
					return rejectTransition(req.CommandID, &session, projection, http.StatusConflict,
						"INVALID_PARTIAL_REPLACEMENT", err.Error(), false, nil)
				}
			}
			// Bare retries and automatic retries with inherited input repeat this
			// failed attempt's request, not the launch or an older successful input.
			if req.Operation == "retry" && session.ControllerHost != "external-agent" &&
				(req.RetryOrigin == "automatic" || isBareRetryInput(currentInputs[targets[0].TaskID])) {
				var previous orm.SubAgentTask
				err := tx.Select("params").Where("id = ?", latest.TaskID).First(&previous).Error
				if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
				var input struct {
					CurrentUserInput string `json:"current_user_input"`
					LaunchUserInput  string `json:"launch_user_input"`
				}
				if err == nil && json.Unmarshal(previous.Params, &input) == nil && !isBareRetryInput(input.CurrentUserInput) &&
					(isBareRetryInput(currentInputs[targets[0].TaskID]) || currentInputs[targets[0].TaskID] == input.CurrentUserInput) {
					targets[0].UserInput = input.CurrentUserInput
					retryExistingOutputs = latest.Status == StepStatusFailed
					if intent := launchInputs[targets[0].TaskID]; intent != "" && intent != input.LaunchUserInput {
						// A bare retry preserves local edits, but cannot promote an older
						// attempt's requirements above intent saved since that attempt.
						targets[0].UserInput += "\n\nUpdated workflow intent (overrides conflicting previous attempt requirements; preserve other refinements):\n" + intent
						retryExistingOutputs = false
					}
					currentInputs[targets[0].TaskID] = targets[0].UserInput
				}
			}
			if req.Operation == "retry" && executor.UsesPaperSectionCheckpoints(latest.StepID, graph.Nodes[latest.StepID].Execution) {
				var previous orm.WorkflowOutbox
				result := tx.Where("attempt_id = ?", latest.ID).Limit(1).Find(&previous)
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected > 0 {
					var payload executor.AttemptContext
					if err := json.Unmarshal(previous.PayloadJSON, &payload); err != nil {
						return err
					}
					payload.AttemptID = latest.ID
					previousPaperDraft = &payload
				}
			}
			var failedResult struct {
				Summary    string                       `json:"summary"`
				Error      string                       `json:"error"`
				Checkpoint *executor.PostStepCheckpoint `json:"post_step_checkpoint"`
			}
			if req.Operation == "retry" && latest.Status == StepStatusFailed && json.Unmarshal([]byte(latest.ResultJSON), &failedResult) == nil &&
				strings.Contains(failedResult.Error+failedResult.Summary, "MEDIA_CAPABILITY_DEPENDENCY_MISSING") &&
				failedResult.Checkpoint != nil && failedResult.Checkpoint.WorkflowRevision == session.WorkflowRevisionID {
				// A saved result can bypass execution only for the same durable intent.
				// A changed session/step intent requires fresh outputs, even if the
				// previous failure happened after generation at a configuration gate.
				var previous orm.WorkflowOutbox
				result := tx.Where("attempt_id = ?", latest.ID).Limit(1).Find(&previous)
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected > 0 {
					var payload executor.AttemptContext
					if err := json.Unmarshal(previous.PayloadJSON, &payload); err != nil {
						return err
					}
					input := strings.TrimSpace(currentInputs[targets[0].TaskID])
					if payload.LaunchRequest == launchInputs[targets[0].TaskID] &&
						(isBareRetryInput(input) || input == strings.TrimSpace(payload.UserRequest)) {
						postStepCheckpoint = failedResult.Checkpoint
					}
				}
			}
			automaticAttempts, countErr := workflowstore.New(tx).AutomaticAttemptCount(ctx, session.ID, latest.StepID)
			if countErr != nil {
				return countErr
			}
			automaticLimit, limitErr := workflowstore.AutomaticWorkflowStepAttemptLimit(ctx, tx, session.ID, latest.StepID)
			if limitErr != nil {
				return limitErr
			}
			if req.RetryOrigin != "user" && automaticLimit == 0 {
				return rejectTransition(req.CommandID, &session, projection, http.StatusConflict,
					"WORKFLOW_RETRY_REQUIRES_USER", "The last tool request cannot succeed unchanged. Fix the reported parameters or configuration, then retry explicitly.", false,
					map[string]any{"step_id": latest.StepID, "user_retry_available": true})
			}
			if req.RetryOrigin != "user" && (req.Operation == "retry" || automaticLimit < workflowstore.MaxAutomaticWorkflowStepAttempts) && automaticAttempts >= int64(automaticLimit) {
				return rejectTransition(req.CommandID, &session, projection, http.StatusConflict,
					"WORKFLOW_AUTOMATIC_RETRY_LIMIT_EXCEEDED", "AI automatic retry limit was reached; the user may still retry explicitly", false,
					map[string]any{"step_id": latest.StepID, "automatic_attempts": automaticAttempts,
						"max_automatic_attempts": automaticLimit,
						"user_retry_available":   true})
			}
		}
		if req.Operation == "retry" || req.Operation == "rewind" ||
			(req.Operation == "execute" && projection.Nodes[targets[0].TargetStepID].Validity == "stale") {
			applyRecoveryIntent(launchInputs[targets[0].TaskID], &targets[0])
		}
		completedContinue := session.Status == SessionStatusCompleted && len(targets) == 1 &&
			req.Operation == "execute" && declaredCompletedContinueStep(graph, targets[0].TargetStepID) &&
			containsProjectionStep(projection.Continue, targets[0].TargetStepID)
		if session.Status == SessionStatusCompleted && req.Operation != "retry" && req.Operation != "rewind" && !completedContinue {
			return rejectTransition(req.CommandID, &session, projection, http.StatusConflict, "SESSION_TERMINAL", "plugin session is already completed", false, nil)
		}
		for _, target := range targets {
			if len(target.PartialIndices) > 0 && ((req.Operation != "rewind" && req.Operation != "retry") || len(targets) != 1) {
				return rejectTransition(req.CommandID, &session, projection, http.StatusConflict,
					"INVALID_PARTIAL_REPLACEMENT", "partial replacement requires one rewind or retry target", false, nil)
			}
		}
		// Keep the launch/current input distinction intact. Only explicit user
		// recovery can amend the durable contract; automatic repair diagnostics and
		// forward control messages never become acceptance requirements.
		if req.RetryOrigin == "user" && (req.Operation == "retry" || req.Operation == "rewind") {
			if err := persistTransitionAmendment(tx, &session, currentInputs[targets[0].TaskID]); err != nil {
				return err
			}
		}
		var preservedOutputs *partialOutputSnapshot
		if len(targets[0].PartialIndices) > 0 {
			var err error
			preservedOutputs, err = capturePartialOutputs(tx, session.ID, graph, targets[0], req.Operation)
			if err != nil {
				return rejectTransition(req.CommandID, &session, projection, http.StatusConflict,
					"INVALID_PARTIAL_REPLACEMENT", err.Error(), false, nil)
			}
		}
		if req.Operation == "retry" || req.Operation == "rewind" {
			if req.Operation == "rewind" {
				if err := snapshotRecoveryInputs(ctx, tx, &session, graph, req.CommandID, targets[0].TargetStepID); err != nil {
					return err
				}
			}
			if invalidErr := invalidateForOperation(ctx, tx, &session, graph, req.CommandID, req.Operation, targets[0].TargetStepID); invalidErr != nil {
				return invalidErr
			}
			if controlstore.Controlled(session) {
				if err := tx.Model(&orm.WorkflowReviewCheckpoint{}).Where("session_id = ? AND status = ? AND attempt_id IN (?)", session.ID, "pending",
					tx.Model(&orm.WorkflowSessionStep{}).Select("id").Where("session_id = ? AND validity <> ?", session.ID, "effective")).
					Updates(map[string]any{"status": "superseded", "decision_command_id": req.CommandID, "updated_at": time.Now().UTC()}).Error; err != nil {
					return err
				}
			}
			var reloadErr error
			snapshot, reloadErr = loadRuntimeSnapshot(ctx, tx, session.ID, graph)
			if reloadErr != nil {
				return reloadErr
			}
			projection = projectSessionWithApprovalPreferences(tx.WithContext(ctx), session, graph, snapshot)
		}
		evaluations := make(map[string]graphengine.Evaluation, len(targets))
		invalidTargets := make([]map[string]any, 0)
		for _, target := range targets {
			nodeDef, exists := graph.Nodes[target.TargetStepID]
			if !exists {
				invalidTargets = append(invalidTargets, map[string]any{"step_id": target.TargetStepID, "code": "INVALID_TARGET"})
				continue
			}
			node := projection.Nodes[target.TargetStepID]
			if node.Reachability != "reachable" && !(completedContinue && declaredCompletedContinueStep(graph, target.TargetStepID)) {
				invalidTargets = append(invalidTargets, map[string]any{"step_id": target.TargetStepID, "code": "STEP_NOT_REACHABLE"})
				continue
			}
			if node.Readiness != "ready" && !completedContinue {
				invalidTargets = append(invalidTargets, map[string]any{"step_id": target.TargetStepID, "code": "STEP_NOT_READY", "missing_groups": node.Evaluation.MissingGroups})
				continue
			}
			evaluation := node.Evaluation
			if completedContinue {
				evaluation = graphengine.Evaluate(nodeDef.Input, snapshot.Materials)
				if !evaluation.Satisfied {
					invalidTargets = append(invalidTargets, map[string]any{"step_id": target.TargetStepID, "code": "STEP_NOT_READY", "missing_groups": evaluation.MissingGroups})
					continue
				}
			}
			evaluation.Witnesses = mergeAttemptWitnesses(
				evaluation.Witnesses,
				graphengine.EvaluateOptional(nodeDef.OptionalInputs, snapshot.Materials).Witnesses,
			)
			evaluations[target.TargetStepID] = evaluation
		}
		if len(invalidTargets) > 0 {
			if len(targets) == 1 {
				invalid := invalidTargets[0]
				code := invalid["code"].(string)
				message := "target step is not currently reachable"
				details := map[string]any{"ready": projection.Ready, "blocked": projection.Blocked}
				status := http.StatusConflict
				if code == "INVALID_TARGET" {
					message = "target step is not defined in the session graph"
					status = http.StatusUnprocessableEntity
				} else if code == "STEP_NOT_READY" {
					message = "target step input expression is not satisfied"
					details["missing_groups"] = invalid["missing_groups"]
				}
				return rejectTransition(req.CommandID, &session, projection, status, code, message, false, details)
			}
			return rejectTransition(req.CommandID, &session, projection, http.StatusConflict,
				"BATCH_TRANSITION_REJECTED", "one or more batch targets are not currently Ready; no target was started", false,
				map[string]any{"targets": invalidTargets, "ready": projection.Ready, "blocked": projection.Blocked})
		}
		adaptiveTargets := make([]string, 0, len(targets))
		for _, target := range targets {
			adaptiveTargets = append(adaptiveTargets, target.TargetStepID)
		}
		// A rejected adaptive trial can restore a checkpoint whose next step is
		// Ready (not Retryable). Explicit recovery must reserve that unfinished
		// work too, after the same admission/readiness checks and before charging
		// execution. Active runs and automatic commands gain no extra allowance.
		if req.RetryOrigin == "user" && (req.Operation == "retry" || req.Operation == "rewind" ||
			(session.Status == SessionStatusFailed && req.Operation == "execute")) {
			if err := beginAdaptiveUserRecovery(ctx, tx, session); err != nil {
				return err
			}
		}
		if err := reserveAdaptiveExecutions(tx, session, adaptiveTargets); err != nil {
			return err
		}
		if choiceErr := selectLLMChoiceRoutes(ctx, tx, session.ID, graph, targets); choiceErr != nil {
			return rejectTransition(req.CommandID, &session, projection, http.StatusConflict,
				"BATCH_CHOICE_CONFLICT", choiceErr.Error(), false, map[string]any{"ready": projection.Ready})
		}
		update := tx.Model(&orm.WorkflowSession{}).Where("id = ? AND state_version = ?", session.ID, session.StateVersion).Updates(map[string]any{"state_version": gorm.Expr("state_version + 1"), "updated_at": time.Now().UTC()})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return rejectTransition(req.CommandID, &session, projection, http.StatusConflict, "STATE_VERSION_CONFLICT", "plugin session state changed during transition", true, nil)
		}
		reservedVersion = session.StateVersion + 1
		now := time.Now().UTC()
		responseTasks := make([]transitionTaskResponse, 0, len(targets))
		for _, target := range targets {
			handOff := req.HandOff
			nodeDef := graph.Nodes[target.TargetStepID]
			taskID := target.TaskID
			// Tool-dependent steps run inside LazyMind; the session controller stays unchanged.
			executorHost := session.ControllerHost
			if controlstore.Controlled(session) {
				binding, err := controlstore.DecodeBinding(session)
				if err != nil {
					return err
				}
				executorHost = executorHostForStep(session.ControllerHost, binding.Provider, nodeDef, graph.Runtime)
			}
			if executorHost == "external-agent" {
				if err := queueHostAttempt(ctx, tx, session, target, launchInputs[target.TaskID], nodeDef, now); err != nil {
					return err
				}
				if err := acceptRunControl(ctx, tx, &session, "continue", nil, nil); err != nil {
					return err
				}
				// Hosted retries bypass the native launcher's TaskCenter reset.
				// Reopen only this owner's completed run; removed or canceled tasks stay closed.
				if req.Operation == "retry" || req.Operation == "rewind" {
					if err := tx.Model(&orm.TaskCenterTask{}).
						Where("user_id = ? AND plugin_session_id = ? AND archived_at IS NULL AND status IN ?", session.CreateUserID, session.ID, []string{"failed", "succeeded"}). // workflow-naming: persistence
						Updates(map[string]any{"status": "running", "finished_at": nil, "updated_at": now}).Error; err != nil {
						return err
					}
				}
			} else {
				inputKeys := graphengine.Materials(nodeDef.Input)
				for _, optional := range nodeDef.OptionalInputs {
					inputKeys = append(inputKeys, optional.Material)
				}
				params := WorkflowStepParams{WorkflowID: session.WorkflowID, WorkflowRef: session.WorkflowRef, RevisionID: session.WorkflowRevisionID, RevisionNo: session.WorkflowRevisionNo, TreeHash: session.WorkflowTreeHash, RemoteRoot: session.WorkflowRemoteRoot, StepID: target.TargetStepID, SessionID: session.ID, UserInput: target.UserInput, LaunchUserInput: launchInputs[target.TaskID], CurrentUserInput: currentInputs[target.TaskID], HandOff: &handOff, ChatSessionID: req.ChatSessionID, TraceID: req.TraceID, ParentSpanID: req.ParentSpanID, WorkflowMode: req.WorkflowMode, RetryHint: target.RuntimeInstruction, PartialIndices: target.PartialIndices, HistoryFilesPerTurn: req.HistoryFilesPerTurn, Filters: req.Filters, ParentAgenticConfig: req.ParentAgenticConfig, UserID: session.CreateUserID, RequiredOutputs: nodeDef.RequiredOutputs, Capabilities: nodeDef.Capabilities, LegacyTools: nodeDef.LegacyTools, TerminalTools: nodeDef.TerminalTools, ToolsOnly: nodeDef.ToolsOnly, TerminalToolsOnly: nodeDef.TerminalToolsOnly, StreamHeartbeat: nodeDef.StreamHeartbeat, Runtime: graph.Runtime}
				params.HostedTaskID = req.HostedTaskID
				params.RetryExistingOutputs = retryExistingOutputs
				params.RebuildStaleOutputs = req.Operation == "execute" && projection.Nodes[target.TargetStepID].Validity == "stale"
				params.RetryHint = workflowStepRuntimeInstruction(target.Objective, target.RuntimeInstruction)
				var launchErr error
				stepObjective := workflowStepObjectiveWithRuntimeBoundaries(nodeDef.Prompt, target.Objective, target.UserInput, nodeDef.Capabilities, nodeDef.LegacyTools, nodeDef.TerminalTools)
				toolConfig, toolErr := workflowNodeToolConfig(ctx, tx, session.CreateUserID, req.ToolConfig, nodeDef.Capabilities, nodeDef.LegacyTools)
				if toolErr != nil {
					return toolErr
				}
				// Admit the controlled continuation before the native launcher reconciles
				// status: a retry has invalidated the failed attempt, but its replacement
				// does not exist yet. Activation and launch share this transaction.
				if controlstore.Controlled(session) {
					if err := acceptRunControl(ctx, tx, &session, "continue", nil, nil); err != nil {
						return err
					}
				}
				_, taskID, _, launchErr = launchWorkflowAttempt(ctx, tx, store.State(), session.ConversationID, session.TriggerHistoryID, session.CreateUserID, target.TaskID, session.WorkflowID+":"+target.TargetStepID, stepObjective, params, inputKeys, nodeDef.Outputs, req.LLMConfig, toolConfig, false, false)
				if launchErr != nil {
					return launchErr
				}
			}
			var attempt orm.WorkflowSessionStep
			if err := tx.Where("task_id = ?", taskID).First(&attempt).Error; err != nil {
				return err
			}
			if err := carryPartialOutputs(tx, attempt, preservedOutputs); err != nil {
				return err
			}
			if session.AdaptiveVersionID != "" && adaptiveHostSupported(session) {
				if err := tx.Model(&attempt).Update("adaptive_boundary_pending", true).Error; err != nil {
					return err
				}
			}
			if postStepCheckpoint != nil || previousPaperDraft != nil {
				var outbox orm.WorkflowOutbox
				if err := tx.Where("attempt_id = ?", attempt.ID).First(&outbox).Error; err != nil {
					return err
				}
				var payload executor.AttemptContext
				if err := json.Unmarshal(outbox.PayloadJSON, &payload); err != nil {
					return err
				}
				payload.PostStepCheckpoint = postStepCheckpoint
				if previousPaperDraft != nil {
					request := strings.TrimSpace(currentInputs[target.TaskID])
					if isBareRetryInput(request) {
						request = previousPaperDraft.UserRequest
					}
					payload.UserRequest = request
					if request == previousPaperDraft.UserRequest && payload.LaunchRequest == previousPaperDraft.LaunchRequest {
						payload.PaperDraftRoot = previousPaperDraft.PaperDraftRoot
						if payload.PaperDraftRoot == "" {
							payload.PaperDraftRoot = previousPaperDraft.AttemptID
						}
					}
				}
				encoded, err := json.Marshal(payload)
				if err != nil {
					return err
				}
				if err := tx.Model(&outbox).Update("payload_json", encoded).Error; err != nil {
					return err
				}
			}
			if err := tx.Model(&attempt).Update("executor_host", executorHost).Error; err != nil {
				return err
			}

			if executorHost == "external-agent" {
				if err := tx.Model(&attempt).Update("review_required", projection.Nodes[target.TargetStepID].RequiresApproval).Error; err != nil {
					return err
				}
			}
			for _, witness := range evaluations[target.TargetStepID].Witnesses {
				binding := attemptInputBindingFromWitness(tx, session.ID, attempt.ID, witness, now)
				if err := tx.Create(&binding).Error; err != nil {
					return err
				}
			}
			// Launch creates the outbox before graph witnesses are persisted.
			// Apply revisions only now, before the authoritative input snapshot
			// is frozen or any executor can claim this transaction's attempt.
			if session.AdaptiveVersionID != "" {
				var outbox orm.WorkflowOutbox
				if err := tx.Where("attempt_id=?", attempt.ID).First(&outbox).Error; err != nil {
					return err
				}
				var payload executor.AttemptContext
				if err := json.Unmarshal(outbox.PayloadJSON, &payload); err != nil {
					return err
				}
				if err := bindAdaptiveInputRepairs(ctx, tx, attempt, &payload); err != nil {
					return err
				}
				encoded, err := json.Marshal(payload)
				if err != nil {
					return err
				}
				if err := tx.Model(&outbox).Update("payload_json", encoded).Error; err != nil {
					return err
				}
			}
			if controlstore.Controlled(session) {
				if err := executor.FreezeControlledInputs(ctx, tx, attempt.ID); err != nil {
					return err
				}
			}
			taskIDs = append(taskIDs, taskID)
			responseTasks = append(responseTasks, transitionTaskResponse{StepID: target.TargetStepID, TaskID: taskID, StepState: "pending"})
		}
		session.StateVersion = reservedVersion
		projected, err := projectSession(ctx, tx, &session)
		if err != nil {
			return err
		}
		response = transitionCommandResponse{Accepted: true, CommandID: req.CommandID, SessionID: session.ID, TaskID: taskIDs[0], StateVersion: reservedVersion, StepState: "pending", Tasks: responseTasks, Projection: projected.Projection, AttemptHistory: projected.AttemptHistory, Display: &projected.Display}
		return persistTransitionCommand(tx, req, response, "accepted")
	}()
	return response, session, taskIDs, err
}

func sessionExecutionMode(value string) string {
	var intent struct {
		ExecutionMode string `json:"execution_mode"`
	}
	if json.Unmarshal([]byte(value), &intent) != nil {
		return ""
	}
	return strings.TrimSpace(intent.ExecutionMode)
}

func sessionIntentText(value string) string {
	var intent struct {
		Version          int      `json:"version"`
		Text             string   `json:"text"`
		Goal             string   `json:"goal"`
		Deliverable      string   `json:"deliverable"`
		Constraints      []string `json:"constraints"`
		Corrections      []string `json:"corrections"`
		EmphasizedPoints []string `json:"emphasized_points"`
	}
	if json.Unmarshal([]byte(value), &intent) != nil {
		return ""
	}
	if text := strings.TrimSpace(intent.Text); intent.Version != 2 && text != "" {
		return text
	}
	// Upgrading legacy text to a structured intent must preserve request identity.
	// A pause/resume only changes execution_mode, never the writing brief.
	if intent.Goal == "" && intent.Deliverable == "" && len(intent.Constraints) == 1 && len(intent.Corrections) == 0 && len(intent.EmphasizedPoints) == 0 {
		return strings.TrimSpace(intent.Constraints[0])
	}
	// intentwrite replaces the legacy text with a v2 document. Render active
	// fields only: superseded is an audit trail, not an execution requirement.
	var sections []string
	for _, field := range []struct {
		label string
		items []string
	}{
		{"Goal", []string{intent.Goal}},
		{"Deliverable", []string{intent.Deliverable}},
		{"Constraints", intent.Constraints},
		{"Corrections", intent.Corrections},
		{"Emphasized points", intent.EmphasizedPoints},
	} {
		var items []string
		for _, item := range field.items {
			if text := strings.TrimSpace(item); text != "" {
				items = append(items, text)
			}
		}
		if len(items) > 0 {
			sections = append(sections, field.label+":\n"+strings.Join(items, "\n"))
		}
	}
	if len(intent.Corrections) > 0 {
		sections = append(sections, "Apply corrections in order: later corrections override conflicting earlier requirements; preserve all unaffected requirements.")
	}
	return strings.Join(sections, "\n\n")
}

// inheritAutomaticRetryIntent retains the failed native attempt's user amendment.
// A model/provider failure notification is diagnostic context, not a replacement
// for the request the failed attempt was executing. User-initiated retries and
// rewinds keep their new input; hosted attempts without native params are unchanged.
func inheritAutomaticRetryIntent(ctx context.Context, tx *gorm.DB, sessionID string, target *transitionTarget) error {
	var previous orm.WorkflowSessionStep
	if err := tx.WithContext(ctx).Where("session_id = ? AND step_id = ? AND validity = ?", sessionID,
		target.TargetStepID, "effective").Order("attempt DESC").First(&previous).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	if previous.ExecutorHost == "external-agent" {
		return nil
	}
	var task orm.SubAgentTask
	if err := tx.WithContext(ctx).Select("params").Where("id = ? AND conversation_id = (SELECT conversation_id FROM plugin_sessions WHERE id = ?)",
		previous.TaskID, sessionID).First(&task).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	if len(task.Params) == 0 {
		return nil
	}
	var params struct {
		CurrentUserInput string `json:"current_user_input"`
		RetryHint        string `json:"retry_hint"`
	}
	if err := json.Unmarshal(task.Params, &params); err != nil {
		return fmt.Errorf("read automatic retry intent: %w", err)
	}
	if strings.TrimSpace(params.CurrentUserInput) == "" {
		return nil
	}
	parts := []string{params.RetryHint, target.RuntimeInstruction}
	if diagnostic := strings.TrimSpace(target.UserInput); diagnostic != "" && diagnostic != params.CurrentUserInput {
		parts = append(parts, "Automatic retry diagnostic (not a new user request): "+diagnostic)
	}
	target.RuntimeInstruction = strings.TrimSpace(strings.Join(parts, "\n\n"))
	target.UserInput = params.CurrentUserInput
	return nil
}

// applyRecoveryIntent keeps the workflow launch request authoritative when a
// user retries, rewinds, or re-executes a stale step. The recovery command is useful execution
// context, but it must not replace {{user_input}} and silently change the task.
func applyRecoveryIntent(original string, target *transitionTarget) {
	if target == nil {
		return
	}
	recovery := strings.TrimSpace(target.UserInput)
	if original == "" {
		return
	}
	target.UserInput = original
	if recovery == "" || recovery == original {
		return
	}
	instruction := "Recovery request for this rerun only: " + recovery
	if existing := strings.TrimSpace(target.RuntimeInstruction); existing != "" {
		target.RuntimeInstruction = existing + "\n\n" + instruction
	} else {
		target.RuntimeInstruction = instruction
	}
}

func isBareRetryInput(input string) bool {
	switch strings.ToLower(strings.TrimSpace(strings.TrimRight(strings.TrimSpace(input), "。.!！"))) {
	case "", "重试", "重新执行", "retry", "re-run", "rerun", "try again":
		return true
	default:
		return false
	}
}

func queueHostAttempt(ctx context.Context, tx *gorm.DB, session orm.WorkflowSession, target transitionTarget, launchInput string,
	node graphengine.CompiledNode, now time.Time) error {
	node = node.ForExecutor("external-agent")
	objective := workflowStepObjectiveWithRuntimeBoundaries(node.Prompt, target.Objective, target.UserInput, node.Capabilities, node.LegacyTools, node.TerminalTools)
	if node.Execution.Supported() {
		objective = workflowStepObjective(node.Prompt, target.Objective, target.UserInput)
	}
	refOrID := session.WorkflowRef
	if refOrID == "" {
		refOrID = session.WorkflowID
	}
	outputTypes := declaredWorkflowOutputTypes(ctx, tx, session.CreateUserID, refOrID, session.WorkflowRevisionID, node.Outputs)
	var count int64
	if err := tx.Model(&orm.WorkflowSessionStep{}).Where("session_id = ? AND step_id = ?", session.ID, target.TargetStepID).Count(&count).Error; err != nil {
		return err
	}
	value := executor.AttemptContext{ContractVersion: attempt.ContractVersion, SessionID: session.ID,
		AttemptID: target.TaskID, StepID: target.TargetStepID, AttemptNo: int(count) + 1, Operation: "execute",
		LaunchRequest: launchInput, UserRequest: target.UserInput,
		Objective: objective, Prompt: node.Prompt, Acceptance: node.Acceptance,
		Instruction: workflowStepRuntimeInstruction(target.Objective, target.RuntimeInstruction), PartialSelector: target.PartialIndices,
		WorkflowRevision: session.WorkflowRevisionID, DeclaredOutputs: node.Outputs, DeclaredOutputTypes: outputTypes, RequiredOutputs: node.RequiredOutputs,
		Capabilities: node.Capabilities, LegacyTools: node.LegacyTools, TerminalTools: node.TerminalTools,
		ToolsOnly: node.ToolsOnly, TerminalToolsOnly: node.TerminalToolsOnly}
	if node.Execution != nil {
		value.Execution = &executor.ExecutionContract{StepExecution: *node.Execution}
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return err
	}
	row := orm.WorkflowSessionStep{ID: target.TaskID, SessionID: session.ID, StepID: target.TargetStepID,
		Attempt: value.AttemptNo, TaskID: target.TaskID, Status: "queued", Validity: "effective",
		ProgressJSON: `{}`, ResultJSON: `{}`, CreatedAt: now, UpdatedAt: now}
	if err := tx.Create(&row).Error; err != nil {
		return err
	}
	return tx.Create(&orm.WorkflowOutbox{ID: uuid.NewString(), AttemptID: row.ID, SessionID: session.ID,
		PayloadJSON: payload, Status: "pending", CreatedAt: now, UpdatedAt: now}).Error
}

func workflowNodeToolConfig(ctx context.Context, db *gorm.DB, userID string, base map[string]any, capabilities, legacyTools []string) (map[string]any, error) {
	extra, err := modelconfig.LoadToolConfigForCapabilities(ctx, db, userID, workflowConfigCapabilityNames(capabilities, legacyTools))
	if err != nil {
		return nil, err
	}
	if len(base) == 0 {
		return extra, nil
	}
	merged := map[string]any{}
	for key, value := range base {
		// Cloud credentials are resolved for this execution, never inherited from
		// a saved request after the account is disabled, expired or removed.
		if modelconfig.IsCloudToolProvider(key) {
			continue
		}
		merged[key] = value
	}
	for key, value := range extra {
		merged[key] = value
	}
	return merged, nil
}

func workflowConfigCapabilityNames(capabilities, legacyTools []string) []string {
	return uniqueSortedStrings(append(append([]string{}, capabilities...), legacyTools...))
}

// Keep caller-supplied refinements separate from the expanded step objective.
// Step execution consumes this existing instruction channel within the pinned
// step contract; a launch with no refinement must not reinsert the global goal.
func workflowStepRuntimeInstruction(objective, instruction string) string {
	if strings.TrimSpace(objective) == "" {
		return instruction
	}
	refinement := "Current step objective refinement (within the pinned step/output/tool boundaries):\n" + strings.TrimSpace(objective)
	if strings.TrimSpace(instruction) != "" {
		refinement += "\n\n" + instruction
	}
	return refinement
}

// workflowStepObjective makes the immutable workflow step prompt authoritative.
// A caller-supplied objective may refine it, but cannot accidentally erase it.
func workflowStepObjective(prompt, objective, userInput string) string {
	prompt = strings.ReplaceAll(strings.TrimSpace(prompt), "{{user_input}}", strings.TrimSpace(userInput))
	objective = strings.TrimSpace(objective)
	if prompt == "" {
		return objective
	}
	if objective == "" || objective == prompt {
		return prompt
	}
	return prompt + "\n\nRuntime objective:\n" + objective
}

func workflowStepObjectiveWithRuntimeBoundaries(prompt, objective, userInput string, capabilities, legacyTools, terminalTools []string) string {
	base := workflowStepObjective(prompt, objective, userInput)
	kinds := workflowExecutionBoundaryKinds("", prompt+"\n"+objective, capabilities, legacyTools, terminalTools)
	if len(kinds) == 0 || strings.Contains(base, workflowExecutionBoundaryMarker) {
		return base
	}
	return appendWorkflowExecutionBoundaryPrompt(base, kinds)
}

func attemptInputBindingFromWitness(tx *gorm.DB, sessionID, attemptID string,
	witness graphengine.Witness, createdAt time.Time) orm.WorkflowAttemptInputBinding {
	value := orm.WorkflowAttemptInputBinding{ID: newAttemptInputBindingID(), SessionID: sessionID,
		AttemptID: attemptID, MaterialID: witness.MaterialID, MaterialRevisionID: witness.RevisionID,
		BindAs: witness.BindAs, CreatedAt: createdAt, SourceType: "artifact"}
	var input orm.WorkflowInputBinding
	if err := tx.Where("id = ? AND workflow_session_id = ? AND validity = 'effective'",
		witness.RevisionID, sessionID).First(&input).Error; err == nil {
		value.SourceType = "input_resource"
		value.SourceID = input.ResourceID
		value.SourceRevision = fmt.Sprintf("%d", input.ResourceRevision)
		value.ContentHash = input.ContentHash
		return value
	}
	var revision orm.WorkflowSlotRevision
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("id", "revision", "human_artifact_id", "content_snapshot").
		Where("id = ? AND session_id = ?", witness.RevisionID, sessionID).
		First(&revision).Error; err != nil {
		return value
	}
	value.SourceRevision = fmt.Sprintf("%d", revision.Revision)
	if revision.HumanArtifactID == nil || *revision.HumanArtifactID == "" {
		if len(revision.ContentSnapshot) > 0 {
			value.ContentHash = fmt.Sprintf("sha256:%x", sha256.Sum256(revision.ContentSnapshot))
		}
		return value
	}
	var artifact orm.WorkflowHumanArtifact
	if err := tx.Select("value").
		Where("id = ? AND session_id = ?", *revision.HumanArtifactID, sessionID).
		First(&artifact).Error; err == nil {
		value.ContentHash = fmt.Sprintf("sha256:%x", sha256.Sum256(artifact.Value))
	}
	return value
}

// mergeAttemptWitnesses preserves distinct revisions and aliases while ensuring
// one Attempt never persists the same frozen input binding twice. A material may
// legitimately be both a readiness alternative and an optional input.
func mergeAttemptWitnesses(groups ...[]graphengine.Witness) []graphengine.Witness {
	type witnessKey struct {
		materialID string
		revisionID string
		bindAs     string
	}
	seen := map[witnessKey]struct{}{}
	merged := make([]graphengine.Witness, 0)
	for _, group := range groups {
		for _, witness := range group {
			key := witnessKey{materialID: witness.MaterialID, revisionID: witness.RevisionID, bindAs: witness.BindAs}
			if _, exists := seen[key]; exists {
				continue
			}
			seen[key] = struct{}{}
			merged = append(merged, witness)
		}
	}
	return merged
}

// resolveAdvanceOperation keeps lifecycle vocabulary out of the model-facing
// tool. Selecting a target is sufficient; the authoritative effective attempt
// determines whether this is a forward execution, retry, or rewind.
func resolveAdvanceOperation(ctx context.Context, tx *gorm.DB, sessionID, target string) (string, error) {
	var attempt orm.WorkflowSessionStep
	err := tx.WithContext(ctx).Where("session_id = ? AND step_id = ? AND validity = ?", sessionID, target, "effective").Order("attempt DESC").First(&attempt).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "execute", nil
	}
	if err != nil {
		return "", err
	}
	switch attempt.Status {
	case "succeeded":
		return "rewind", nil
	case "failed", "interrupted", "canceled":
		return "retry", nil
	default:
		return "execute", nil
	}
}

func invalidateNativeForOperation(ctx context.Context, tx *gorm.DB, session *orm.WorkflowSession, graph *graphengine.CompiledStateGraph, commandID, operation, target string) error {
	var attempt orm.WorkflowSessionStep
	q := tx.Where("session_id = ? AND step_id = ? AND validity = ?", session.ID, target, "effective").Order("attempt DESC").First(&attempt)
	if q.Error != nil {
		code := "INVALID_REWIND"
		if operation == "retry" {
			code = "INVALID_RETRY"
		}
		return rejectTransition(commandID, session, graphengine.Projection{}, http.StatusConflict, code, "target has no effective attempt to invalidate", false, nil)
	}
	if operation == "retry" && attempt.Status != "failed" && attempt.Status != "interrupted" && attempt.Status != "canceled" {
		return rejectTransition(commandID, session, graphengine.Projection{}, http.StatusConflict, "INVALID_RETRY", "only failed, interrupted, or canceled attempts can be retried", false, nil)
	}
	if operation == "rewind" && attempt.Status != "succeeded" {
		return rejectTransition(commandID, session, graphengine.Projection{}, http.StatusConflict, "INVALID_REWIND", "only succeeded attempts can be rewound", false, nil)
	}
	// Native executions use the same lease fencing as hosted executions. Merely
	// marking their dependency closure stale leaves workers running: heartbeat
	// and publication must also lose their authority when an upstream step rewinds.
	return controlstore.InvalidateAttempts(tx, session, []orm.WorkflowSessionStep{attempt})
}

func invalidateForOperation(ctx context.Context, tx *gorm.DB, session *orm.WorkflowSession, graph *graphengine.CompiledStateGraph, commandID, operation, target string) error {
	if !controlstore.Controlled(*session) {
		return invalidateNativeForOperation(ctx, tx, session, graph, commandID, operation, target)
	}
	var attempt orm.WorkflowSessionStep
	q := tx.Where("session_id = ? AND step_id = ? AND validity = ?", session.ID, target, "effective").Order("attempt DESC").First(&attempt)
	if q.Error != nil {
		code := "INVALID_REWIND"
		if operation == "retry" {
			code = "INVALID_RETRY"
		}
		return rejectTransition(commandID, session, graphengine.Projection{}, http.StatusConflict, code, "target has no effective attempt to invalidate", false, nil)
	}
	if operation == "retry" && attempt.Status != "failed" && attempt.Status != "interrupted" && attempt.Status != "canceled" {
		return rejectTransition(commandID, session, graphengine.Projection{}, http.StatusConflict, "INVALID_RETRY", "only failed, interrupted, or canceled attempts can be retried", false, nil)
	}
	if operation == "rewind" && attempt.Status != "succeeded" {
		return rejectTransition(commandID, session, graphengine.Projection{}, http.StatusConflict, "INVALID_REWIND", "only succeeded attempts can be rewound", false, nil)
	}
	return controlstore.InvalidateAttempts(tx, session, []orm.WorkflowSessionStep{attempt})
}

func GetTransitionCommand(w http.ResponseWriter, r *http.Request) {
	if response, ok := loadExistingTransition(store.DB(), common.PathVar(r, "command_id")); ok {
		writeTransitionResponse(w, *response, http.StatusOK)
		return
	}
	common.ReplyErr(w, "transition command not found", http.StatusNotFound)
}

// emitTaskCreatedConvEvent announces a native LazyMind SubAgent task. Hosted
// Workflow attempts are announced through workflow_runtime_updated instead.
func emitTaskCreatedConvEvent(ctx context.Context, taskID, sessionID, conversationID string) {
	if subagent.EventHooks == nil || conversationID == "" || taskID == "" {
		return
	}
	task, err := subagent.GetTask(ctx, store.DB(), taskID)
	if err != nil || task == nil {
		fmt.Printf("[plugin] emitTaskCreatedConvEvent: task lookup failed taskID=%s err=%v\n", taskID, err)
		return
	}
	subagent.EventHooks.CallConversationEvent(ctx, store.State(), conversationID, "", "task_created", map[string]any{
		"task_id":             task.ID,
		"title":               task.Title,
		"query":               subagent.TaskDisplayQuery(task),
		"agent_type":          task.AgentType,
		"mode":                task.Mode,
		"status":              task.Status,
		"seq_in_conversation": task.SeqInConversation,
		"workflow_session_id": sessionID,
	})
}

func enqueueExclusiveRouteAttempts(tx *gorm.DB, sessionID string, decision orm.WorkflowRouteDecision, queue *[]orm.WorkflowSessionStep) error {
	var targets []string
	_ = json.Unmarshal(decision.ActivatedJSON, &targets)
	for _, target := range targets {
		if target == "__end__" {
			continue
		}
		var other []orm.WorkflowRouteDecision
		if err := tx.Where("session_id = ? AND validity = ? AND id != ?", sessionID, "effective", decision.ID).Find(&other).Error; err != nil {
			return err
		}
		stillActivated := false
		for _, candidate := range other {
			var activated []string
			_ = json.Unmarshal(candidate.ActivatedJSON, &activated)
			for _, value := range activated {
				if value == target {
					stillActivated = true
					break
				}
			}
			if stillActivated {
				break
			}
		}
		if stillActivated {
			continue
		}
		var attempt orm.WorkflowSessionStep
		query := tx.Where("session_id = ? AND step_id = ? AND validity = ?", sessionID, target, "effective").Order("attempt DESC").First(&attempt)
		if query.Error == nil {
			*queue = append(*queue, attempt)
		} else if !errors.Is(query.Error, gorm.ErrRecordNotFound) {
			return query.Error
		}
	}
	return nil
}
