package facade

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"gorm.io/gorm"
	"lazymind/core/common"
	"lazymind/core/common/askuser"
	"lazymind/core/common/orm"
	corestore "lazymind/core/store"
	"lazymind/core/subagent"
	"lazymind/core/workflow"
	workflowcore "lazymind/core/workflow"
	"lazymind/core/workflow/artifactfile"
	"lazymind/core/workflow/controlpolicy"
	"lazymind/core/workflow/controlstore"
	workflowexecutor "lazymind/core/workflow/executor"
	"lazymind/core/workflow/graphengine"
	workflowstore "lazymind/core/workflow/store"
)

const ContractVersion = "workflow.v1"

type Error struct {
	Code      string         `json:"code"`
	Message   string         `json:"message"`
	Retryable bool           `json:"retryable"`
	Details   map[string]any `json:"details,omitempty"`
}

type envelope struct {
	ContractVersion string `json:"contract_version"`
	RequestID       string `json:"request_id"`
	OK              bool   `json:"ok"`
	Data            any    `json:"result,omitempty"`
	Error           *Error `json:"error,omitempty"`
}

type Handler struct {
	Store      *workflowstore.Repository
	Hosts      *workflowexecutor.HostRegistry
	Projection http.Handler
}

func (h Handler) ListSessions(w http.ResponseWriter, r *http.Request) {
	owner, ok := identityAndVersion(w, r)
	if !ok {
		return
	}
	pageSize := 0
	if value := strings.TrimSpace(r.URL.Query().Get("page_size")); value != "" {
		var err error
		pageSize, err = strconv.Atoi(value)
		if err != nil {
			fail(w, http.StatusUnprocessableEntity, "INVALID_SESSION_QUERY", "page_size must be an integer", false)
			return
		}
	}
	page, err := h.Store.ListExternalSessions(r.Context(), owner, workflowstore.SessionListQuery{
		Status: r.URL.Query().Get("status"), PageSize: pageSize, PageToken: r.URL.Query().Get("page_token"),
	})
	if errors.Is(err, workflowstore.ErrInvalidSessionQuery) {
		fail(w, http.StatusUnprocessableEntity, "INVALID_SESSION_QUERY", "status, page_size or page_token is invalid", false)
		return
	}
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "WORKFLOW_SESSION_LIST_FAILED", err.Error(), true)
		return
	}
	writeJSON(w, http.StatusOK, envelope{Data: page})
}

func (h Handler) ListWorkflows(w http.ResponseWriter, r *http.Request) {
	owner, ok := identityAndVersion(w, r)
	if !ok {
		return
	}
	items, err := h.Store.ListWorkflowPackages(r.Context(), owner)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "WORKFLOW_CATALOG_UNAVAILABLE", err.Error(), true)
		return
	}
	writeJSON(w, http.StatusOK, envelope{Data: map[string]any{"workflows": items}})
}

func (h Handler) GetWorkflow(w http.ResponseWriter, r *http.Request) {
	owner, ok := identityAndVersion(w, r)
	if !ok {
		return
	}
	value, err := h.Store.GetWorkflowPackage(
		r.Context(), owner, mux.Vars(r)["workflow_id"], r.URL.Query().Get("revision_id"),
	)
	if errors.Is(err, workflowstore.ErrNotFound) {
		fail(w, http.StatusNotFound, "WORKFLOW_NOT_FOUND", "workflow or revision was not found", false)
		return
	}
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "WORKFLOW_READ_FAILED", err.Error(), true)
		return
	}
	writeJSON(w, http.StatusOK, envelope{Data: value})
}

// SessionAccess authorizes a run before delegating its browser reads or writes.
func (h Handler) SessionAccess(delegate http.Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		owner, ok := identityAndVersion(w, r)
		if !ok {
			return
		}
		if err := h.Store.AuthorizeSession(r.Context(), mux.Vars(r)["session_id"], owner); err != nil {
			if errors.Is(err, workflowstore.ErrNotFound) {
				fail(w, http.StatusNotFound, "WORKFLOW_SESSION_NOT_FOUND", "workflow session was not found", false)
			} else if errors.Is(err, workflowstore.ErrPermissionDenied) {
				fail(w, http.StatusForbidden, "PERMISSION_DENIED", "workflow session belongs to another owner", false)
			} else {
				fail(w, http.StatusServiceUnavailable, "WORKFLOW_PROJECTION_UNAVAILABLE", err.Error(), true)
			}
			return
		}
		delegate.ServeHTTP(w, r)
	}
}

// GetProjection adds owner and contract checks around the existing pure
// projection handler. Internal Runtime callers keep using the raw handler.
func (h Handler) GetProjection(w http.ResponseWriter, r *http.Request) {
	h.SessionAccess(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.Projection == nil {
			fail(w, http.StatusServiceUnavailable, "WORKFLOW_PROJECTION_UNAVAILABLE", "Workflow projection handler is unavailable", true)
			return
		}
		h.Projection.ServeHTTP(w, r)
	}))(w, r)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	if wrapped, ok := value.(envelope); ok {
		wrapped.ContractVersion = ContractVersion
		wrapped.RequestID = "server-generated"
		wrapped.OK = wrapped.Error == nil
		value = wrapped
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func fail(w http.ResponseWriter, status int, code, message string, retryable bool) {
	writeJSON(w, status, envelope{Error: &Error{Code: code, Message: message, Retryable: retryable}})
}

func writePreparation(w http.ResponseWriter, prepared workflowstore.Preparation) {
	var public map[string]any
	if err := json.Unmarshal(prepared.ResponseJSON, &public); err != nil {
		fail(w, http.StatusServiceUnavailable, "PREPARATION_READ_FAILED", "stored preparation plan is invalid", true)
		return
	}
	public["preparation_id"] = prepared.ID
	public["idempotency_key"] = prepared.IdempotencyKey
	public["created_at"] = prepared.CreatedAt
	public["updated_at"] = prepared.UpdatedAt
	writeJSON(w, http.StatusOK, envelope{Data: public})
}

func identityAndVersion(w http.ResponseWriter, r *http.Request) (string, bool) {
	owner := strings.TrimSpace(r.Header.Get("X-User-Id"))
	if owner == "" {
		fail(w, http.StatusBadRequest, "IDENTITY_REQUIRED", "X-User-Id is required", false)
		return "", false
	}
	version := strings.TrimSpace(r.Header.Get("Workflow-Contract-Version"))
	if version == "" {
		version = ContractVersion
	}
	if version != ContractVersion {
		fail(w, http.StatusUnprocessableEntity, "CONTRACT_VERSION_UNSUPPORTED", "supported version is workflow.v1", false)
		return "", false
	}
	return owner, true
}

type prepareRequest struct {
	AdaptiveEnabled     bool           `json:"adaptive_enabled,omitempty"`
	ClarificationValues map[string]any `json:"clarification_values,omitempty"`
	RevisionID          string         `json:"revision_id,omitempty"`
	ControlProtocol     string         `json:"control_protocol,omitempty"`
	HostBindingRequired bool           `json:"host_binding_required,omitempty"`
	HostProvider        string         `json:"host_provider,omitempty"`
	PreparationID       string         `json:"preparation_id"`
	IdempotencyKey      string         `json:"idempotency_key"`
	WorkflowID          string         `json:"workflow_id"`
	InputBindings       map[string]any `json:"input_bindings"`
	OriginHost          string         `json:"origin_host"`
	OriginRef           string         `json:"origin_ref"`
	ConversationID      string         `json:"conversation_id"`
	TriggerHistoryID    string         `json:"trigger_history_id,omitempty"`
	ControllerHost      string         `json:"controller_host"`
	RequestContext      string         `json:"request_context"`
	WorkflowMode        string         `json:"workflow_mode"`
}

type preparationGraph struct {
	Runtime graphengine.RuntimePolicy `json:"runtime"`
	Nodes   map[string]struct {
		Capabilities []string `json:"capabilities"`
		LegacyTools  []string `json:"legacy_tools"`
	} `json:"nodes"`
	MaterialProducers map[string]struct {
		Kind     string `json:"kind"`
		Optional bool   `json:"optional"`
	} `json:"material_producers"`
	MaterialCardinalities map[string]string                 `json:"material_cardinalities"`
	InputExpressions      map[string]graphengine.Expression `json:"input_expressions"`
}

func collectRequiredInputMaterials(expression graphengine.Expression, materials map[string]struct{}) {
	if expression.Material != "" {
		materials[expression.Material] = struct{}{}
	}
	for _, nested := range expression.All {
		collectRequiredInputMaterials(nested, materials)
	}
	// Alternative sources are checked by the node input expression when that node runs.
}

func missingExternalInputs(graph preparationGraph, inputBindings map[string]any) []string {
	required := map[string]struct{}{}
	if graph.InputExpressions == nil {
		// Backward compatibility for compiled graphs without expression metadata.
		for materialID, producer := range graph.MaterialProducers {
			if producer.Kind == "external" && !producer.Optional {
				required[materialID] = struct{}{}
			}
		}
	} else {
		for _, expression := range graph.InputExpressions {
			collectRequiredInputMaterials(expression, required)
		}
	}
	missing := make([]string, 0)
	for materialID := range required {
		producer, exists := graph.MaterialProducers[materialID]
		if !exists || producer.Kind != "external" || producer.Optional {
			continue
		}
		if _, exists := inputBindings[materialID]; !exists {
			missing = append(missing, materialID)
		}
	}
	sort.Strings(missing)
	return missing
}

type toolCommandRequest struct {
	ContractVersion      string `json:"contract_version"`
	CommandID            string `json:"command_id"`
	Tool                 string `json:"tool"`
	SessionID            string `json:"session_id"`
	ExpectedStateVersion *int64 `json:"expected_state_version"`
	RetryOrigin          string `json:"retry_origin"`
	Steps                []struct {
		StepID string `json:"step_id"`
	} `json:"steps"`
}

type importInputResourceRequest struct {
	ContractVersion string `json:"contract_version"`
	Name            string `json:"name"`
	MimeType        string `json:"mime_type"`
	Size            int64  `json:"size"`
	ContentHash     string `json:"content_hash"`
	ContentBase64   string `json:"content_base64"`
}

func (h Handler) ImportInputResource(w http.ResponseWriter, r *http.Request) {
	owner, ok := identityAndVersion(w, r)
	if !ok {
		return
	}
	var req importInputResourceRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20)).Decode(&req); err != nil {
		fail(w, 422, "INVALID_REQUEST", "invalid input resource", false)
		return
	}
	content, err := base64.StdEncoding.DecodeString(req.ContentBase64)
	if err != nil || req.Name == "" || req.MimeType == "" || int64(len(content)) != req.Size {
		fail(w, 422, "INVALID_INPUT_RESOURCE", "name, mime_type, size and content are required", false)
		return
	}
	sum := sha256.Sum256(content)
	hash := "sha256:" + hex.EncodeToString(sum[:])
	if hash != req.ContentHash {
		fail(w, 422, "INPUT_HASH_MISMATCH", "content_hash does not match content", false)
		return
	}
	resource, _, err := h.Store.ImportInputResource(r.Context(), owner, req.Name, req.MimeType, hash, content)
	if err != nil {
		fail(w, 503, "INPUT_IMPORT_FAILED", err.Error(), true)
		return
	}
	writeJSON(w, 200, envelope{Data: map[string]any{
		"resource_id": resource.ID, "name": resource.Name, "mime_type": resource.MimeType,
		"size": resource.Size, "content_hash": resource.ContentHash, "revision": resource.Revision,
	}})
}

func (h Handler) ReadInputResource(w http.ResponseWriter, r *http.Request) {
	owner, ok := identityAndVersion(w, r)
	if !ok {
		return
	}
	resource, err := h.Store.GetInputResource(r.Context(), owner, mux.Vars(r)["resource_id"])
	if errors.Is(err, workflowstore.ErrNotFound) {
		fail(w, http.StatusNotFound, "INPUT_RESOURCE_NOT_FOUND", "input resource was not found", false)
		return
	}
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "INPUT_RESOURCE_READ_FAILED", err.Error(), true)
		return
	}
	writeJSON(w, http.StatusOK, envelope{Data: map[string]any{
		"resource_id": resource.ID, "name": resource.Name, "mime_type": resource.MimeType,
		"size": resource.Size, "content_hash": resource.ContentHash, "revision": resource.Revision,
		"content_base64": base64.StdEncoding.EncodeToString(resource.Content),
	}})
}

func (h Handler) ListInputs(w http.ResponseWriter, r *http.Request) {
	owner, ok := identityAndVersion(w, r)
	if !ok {
		return
	}
	values, err := h.Store.ListInputBindings(r.Context(), owner, mux.Vars(r)["session_id"])
	if errors.Is(err, workflowstore.ErrNotFound) {
		fail(w, http.StatusNotFound, "WORKFLOW_SESSION_NOT_FOUND", "workflow session was not found", false)
		return
	}
	if errors.Is(err, workflowstore.ErrPermissionDenied) {
		fail(w, http.StatusForbidden, "PERMISSION_DENIED", "workflow session belongs to another owner", false)
		return
	}
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "INPUT_BINDINGS_READ_FAILED", err.Error(), true)
		return
	}
	writeJSON(w, http.StatusOK, envelope{Data: map[string]any{"inputs": values}})
}

func (h Handler) ListArtifacts(w http.ResponseWriter, r *http.Request) {
	owner, ok := identityAndVersion(w, r)
	if !ok {
		return
	}
	values, err := h.Store.ListArtifacts(r.Context(), owner, mux.Vars(r)["session_id"])
	if errors.Is(err, workflowstore.ErrNotFound) {
		fail(w, http.StatusNotFound, "WORKFLOW_SESSION_NOT_FOUND", "workflow session was not found", false)
		return
	}
	if errors.Is(err, workflowstore.ErrPermissionDenied) {
		fail(w, http.StatusForbidden, "PERMISSION_DENIED", "workflow session belongs to another owner", false)
		return
	}
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "ARTIFACT_LIST_FAILED", err.Error(), true)
		return
	}
	for index := range values {
		h.Store.DescribeArtifact(r.Context(), owner, &values[index], strings.TrimSpace(r.Header.Get("X-LazyMind-External-Ref")) == "")
		values[index].Value = artifactfile.Metadata(values[index].Value)
	}
	writeJSON(w, http.StatusOK, envelope{Data: map[string]any{"artifacts": values}})
}

func (h Handler) ReadArtifact(w http.ResponseWriter, r *http.Request) {
	owner, ok := identityAndVersion(w, r)
	if !ok {
		return
	}
	value, err := h.Store.ReadArtifact(r.Context(), owner, mux.Vars(r)["artifact_id"])
	if errors.Is(err, workflowstore.ErrNotFound) {
		fail(w, http.StatusNotFound, "ARTIFACT_NOT_FOUND", "artifact was not found", false)
		return
	}
	if errors.Is(err, workflowstore.ErrPermissionDenied) {
		fail(w, http.StatusForbidden, "PERMISSION_DENIED", "artifact belongs to another owner", false)
		return
	}
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "ARTIFACT_READ_FAILED", err.Error(), true)
		return
	}
	h.Store.DescribeArtifact(r.Context(), owner, &value, strings.TrimSpace(r.Header.Get("X-LazyMind-External-Ref")) == "")
	value.Value, err = artifactfile.Inline(value.Value)
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "ARTIFACT_READ_FAILED", err.Error(), true)
		return
	}
	writeJSON(w, http.StatusOK, envelope{Data: value})
}

func (h Handler) PatchArtifact(w http.ResponseWriter, r *http.Request) {
	owner, ok := identityAndVersion(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 20<<20)
	var body struct {
		NumberingUpdate  json.RawMessage `json:"numbering_update"`
		Mode             string          `json:"mode"`
		BaseDraftVersion *int64          `json:"base_draft_version"`
		BaseRevision     int             `json:"base_revision"`
		ContentType      string          `json:"content_type"`
		Value            json.RawMessage `json:"value"`
		Caption          *string         `json:"caption"`
		CommandID        string          `json:"command_id"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.BaseRevision < 1 || len(body.Value) == 0 {
		fail(w, http.StatusUnprocessableEntity, "INVALID_ARTIFACT_PATCH", "base_revision and value are required", false)
		return
	}
	if body.ContentType == "" {
		body.ContentType = "json"
	}
	if body.CommandID == "" {
		body.CommandID = strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	}
	if body.CommandID == "" {
		fail(w, http.StatusUnprocessableEntity, "IDEMPOTENCY_KEY_REQUIRED", "command_id is required", false)
		return
	}
	if body.Mode != "" || len(body.NumberingUpdate) > 0 {
		if body.Mode == "" {
			body.Mode = "checkpoint"
		}
		if body.Mode != "draft" && body.Mode != "checkpoint" {
			fail(w, 400, "INVALID_ARTIFACT_PATCH", "invalid save mode", false)
			return
		}
		revision, err := workflow.SaveDocumentArtifactValue(r.Context(), h.Store.Database(), owner, mux.Vars(r)["artifact_id"], body.BaseRevision, body.BaseDraftVersion, body.ContentType, body.Value, body.Caption, body.Mode == "draft", body.NumberingUpdate)
		if err != nil {
			code, status := "ARTIFACT_PATCH_FAILED", 500
			if err.Error() == "ARTIFACT_NOT_FOUND" {
				code, status = "ARTIFACT_NOT_FOUND", 404
			}
			switch {
			case errors.Is(err, workflow.ErrDraftVersionRequired):
				code, status = "DRAFT_VERSION_REQUIRED", 400
			case errors.Is(err, workflow.ErrDraftVersionConflict):
				code, status = "DRAFT_VERSION_CONFLICT", 409
			case errors.Is(err, workflow.ErrConflict):
				code, status = "ARTIFACT_REVISION_CONFLICT", 409
			case errors.Is(err, workflow.ErrArtifactInUse):
				code, status = "ARTIFACT_IN_USE", 409
			}
			fail(w, status, code, "artifact save failed", false)
			return
		}
		artifact, err := h.Store.ReadArtifact(r.Context(), owner, revision.ID)
		if err != nil {
			fail(w, 500, "ARTIFACT_PATCH_FAILED", "artifact read failed", false)
			return
		}
		artifact.SelectionVersion = revision.SelectionVersion
		writeJSON(w, 200, envelope{Data: artifact})
		return
	}
	value, err := h.Store.PatchArtifact(r.Context(), owner, mux.Vars(r)["artifact_id"],
		body.BaseRevision, body.ContentType, body.Value, body.Caption, body.CommandID, body.BaseDraftVersion)
	if errors.Is(err, workflowstore.ErrPermissionDenied) || errors.Is(err, workflowstore.ErrNotFound) {
		fail(w, 404, "ARTIFACT_NOT_FOUND", "artifact not found", false)
		return
	}
	if errors.Is(err, workflowstore.ErrDraftVersionRequired) {
		fail(w, 400, "DRAFT_VERSION_REQUIRED", "base_draft_version is required", false)
		return
	}
	if errors.Is(err, workflowstore.ErrDraftVersionConflict) {
		fail(w, 409, "DRAFT_VERSION_CONFLICT", "draft version changed", false)
		return
	}
	if errors.Is(err, workflowstore.ErrArtifactInUse) {
		fail(w, http.StatusConflict, "ARTIFACT_IN_USE", "artifact is in use by a running workflow attempt", false)
		return
	}
	if errors.Is(err, workflowstore.ErrIdempotencyConflict) {
		fail(w, http.StatusConflict, "ARTIFACT_REVISION_CONFLICT", "artifact revision is no longer selected", false)
		return
	}
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "ARTIFACT_PATCH_FAILED", "artifact patch failed", true)
		return
	}
	writeJSON(w, http.StatusOK, envelope{Data: value})
}

func (h Handler) DeleteArtifact(w http.ResponseWriter, r *http.Request) {
	owner, ok := identityAndVersion(w, r)
	if !ok {
		return
	}
	var body struct {
		BaseRevision int    `json:"base_revision"`
		CommandID    string `json:"command_id"`
	}
	if json.NewDecoder(r.Body).Decode(&body) != nil || body.BaseRevision < 1 {
		fail(w, http.StatusUnprocessableEntity, "INVALID_ARTIFACT_DELETE", "base_revision is required", false)
		return
	}
	if body.CommandID == "" {
		body.CommandID = strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	}
	if body.CommandID == "" {
		fail(w, http.StatusUnprocessableEntity, "IDEMPOTENCY_KEY_REQUIRED", "command_id is required", false)
		return
	}
	value, err := h.Store.DeleteArtifact(r.Context(), owner, mux.Vars(r)["artifact_id"],
		body.BaseRevision, body.CommandID)
	if errors.Is(err, workflowstore.ErrArtifactInUse) {
		fail(w, http.StatusConflict, "ARTIFACT_IN_USE", "artifact is in use by a running workflow attempt", false)
		return
	}
	if errors.Is(err, workflowstore.ErrIdempotencyConflict) {
		fail(w, http.StatusConflict, "ARTIFACT_REVISION_CONFLICT", "artifact revision is no longer selected", false)
		return
	}
	if errors.Is(err, workflowstore.ErrNotFound) {
		fail(w, http.StatusNotFound, "ARTIFACT_NOT_FOUND", "artifact was not found", false)
		return
	}
	if errors.Is(err, workflowstore.ErrPermissionDenied) {
		fail(w, http.StatusForbidden, "PERMISSION_DENIED", "artifact belongs to another owner", false)
		return
	}
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "ARTIFACT_DELETE_FAILED", err.Error(), true)
		return
	}
	writeJSON(w, http.StatusOK, envelope{Data: value})
}

func (h Handler) GetCommand(w http.ResponseWriter, r *http.Request) {
	owner, ok := identityAndVersion(w, r)
	if !ok {
		return
	}
	command, err := h.Store.CommandByID(r.Context(), owner, mux.Vars(r)["command_id"])
	// Tool and claim receipts require current execution authorization and can
	// only be replayed through their own endpoints.
	if errors.Is(err, workflowstore.ErrNotFound) ||
		(err == nil && command.ContractVersion != ContractVersion && command.ContractVersion != controlpolicy.Protocol) {
		fail(w, http.StatusNotFound, "COMMAND_NOT_FOUND", "workflow command was not found", false)
		return
	}
	if err != nil {
		fail(w, http.StatusServiceUnavailable, "COMMAND_READ_FAILED", err.Error(), true)
		return
	}
	writeJSON(w, http.StatusOK, envelope{Data: command})
}

func (h Handler) setStopped(w http.ResponseWriter, r *http.Request, stopped bool) {
	owner, ok := identityAndVersion(w, r)
	if !ok {
		return
	}
	commandID := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if commandID == "" {
		var body struct {
			CommandID string `json:"command_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		commandID = strings.TrimSpace(body.CommandID)
	}
	if commandID == "" {
		fail(w, http.StatusUnprocessableEntity, "IDEMPOTENCY_KEY_REQUIRED", "command_id is required", false)
		return
	}
	sessionID := mux.Vars(r)["session_id"]
	state, err := h.setSessionStopped(r.Context(), owner, sessionID, commandID, stopped)
	if errors.Is(err, workflowstore.ErrNotFound) {
		fail(w, http.StatusNotFound, "WORKFLOW_SESSION_NOT_FOUND", "workflow session was not found", false)
		return
	}
	if errors.Is(err, workflowstore.ErrPermissionDenied) {
		fail(w, http.StatusForbidden, "PERMISSION_DENIED", "workflow session belongs to another owner", false)
		return
	}
	var controlError *controlstore.Error
	if errors.As(err, &controlError) {
		status := http.StatusConflict
		fail(w, status, controlError.Code, controlError.Message, false)
		return
	}
	if err != nil {
		fail(w, http.StatusConflict, "LIFECYCLE_REJECTED", err.Error(), false)
		return
	}
	writeJSON(w, http.StatusOK, envelope{Data: state})
}

// The legacy lifecycle URL and the panel use the same control operation for
// bound runs, including recovery scheduling and review barriers.
func (h Handler) setSessionStopped(ctx context.Context, owner, sessionID, commandID string, stopped bool) (workflowstore.SessionLifecycleState, error) {
	var state workflowstore.SessionLifecycleState
	if err := h.Store.AuthorizeSession(ctx, sessionID, owner); err != nil {
		return state, err
	}
	var session orm.WorkflowSession
	if err := h.Store.Database().WithContext(ctx).First(&session, "id = ?", sessionID).Error; err != nil {
		return state, err
	}
	if !controlstore.Controlled(session) {
		return h.Store.SetSessionStopped(ctx, owner, sessionID, commandID, stopped)
	}
	// Commands accepted before this URL used the shared control service retain
	// their original receipt and request fingerprint across upgrades.
	if saved, err := h.Store.CommandByID(ctx, owner, commandID); err == nil {
		if saved.ContractVersion == ContractVersion {
			return h.Store.SetSessionStopped(ctx, owner, sessionID, commandID, stopped)
		}
	} else if !errors.Is(err, workflowstore.ErrNotFound) {
		return state, err
	}
	result, err := (workflowcore.WorkflowControlService{DB: h.Store.Database()}).ExecuteLifecycle(ctx, owner, sessionID, commandID, stopped)
	if err != nil {
		return state, err
	}
	return workflowstore.SessionLifecycleState{SessionID: sessionID, Status: result.SessionStatus,
		StateVersion: result.Control.StateVersion, CommandID: commandID,
		ExecutionID: result.Receipt.ExecutionID, ActionID: result.Receipt.ActionID, ResumeReason: result.Receipt.ResumeReason}, nil
}

func (h Handler) StopWorkflow(w http.ResponseWriter, r *http.Request)   { h.setStopped(w, r, true) }
func (h Handler) ResumeWorkflow(w http.ResponseWriter, r *http.Request) { h.setStopped(w, r, false) }

func (h Handler) BindInput(w http.ResponseWriter, r *http.Request) {
	owner, ok := identityAndVersion(w, r)
	if !ok {
		return
	}
	var req struct {
		MaterialID       string `json:"material_id"`
		ResourceType     string `json:"resource_type"`
		ResourceID       string `json:"resource_id"`
		ResourceRevision int64  `json:"resource_revision"`
		ContentHash      string `json:"content_hash"`
		CommandID        string `json:"command_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.MaterialID == "" || req.ResourceID == "" || req.CommandID == "" {
		fail(w, 422, "INVALID_INPUT_BINDING", "material_id, resource_id and command_id are required", false)
		return
	}
	binding := workflowstore.InputBinding{WorkflowSessionID: mux.Vars(r)["session_id"], MaterialID: req.MaterialID,
		ResourceType: req.ResourceType, ResourceID: req.ResourceID, ResourceRevision: req.ResourceRevision,
		ContentHash: req.ContentHash, CreatedByCommandID: req.CommandID, CreatedAt: time.Now().UTC()}
	if err := h.Store.BindInput(r.Context(), owner, binding); err != nil {
		if errors.Is(err, workflowstore.ErrNotFound) {
			fail(w, 404, "WORKFLOW_SESSION_NOT_FOUND", "workflow session was not found", false)
		} else if errors.Is(err, workflowstore.ErrPermissionDenied) {
			fail(w, 403, "PERMISSION_DENIED", "resource or session is not accessible", false)
		} else {
			fail(w, 409, "INPUT_BINDING_CONFLICT", err.Error(), false)
		}
		return
	}
	writeJSON(w, 200, envelope{Data: map[string]any{"bound": true}})
}

type validationError string

func (e validationError) Error() string { return string(e) }

func validateToolCommand(body []byte, pathSessionID string) error {
	var command toolCommandRequest
	if err := json.Unmarshal(body, &command); err != nil {
		return validationError("invalid JSON command")
	}
	if command.ContractVersion != ContractVersion {
		return validationError("contract_version must be workflow.v1")
	}
	if command.SessionID == "" || command.SessionID != pathSessionID {
		return validationError("session_id must match request path")
	}
	if command.Tool != "advance_step" && command.Tool != "advance_step_and_hand_off" {
		return validationError("unsupported workflow tool")
	}
	if command.ExpectedStateVersion == nil || *command.ExpectedStateVersion < 0 {
		return validationError("expected_state_version is required")
	}
	if len(command.Steps) == 0 {
		return validationError("at least one step is required")
	}
	for _, step := range command.Steps {
		if strings.TrimSpace(step.StepID) == "" {
			return validationError("step_id is required")
		}
	}
	return nil
}

func legacyTransitionBody(body []byte) ([]byte, error) {
	var public map[string]any
	if err := json.Unmarshal(body, &public); err != nil {
		return nil, err
	}
	steps, _ := public["steps"].([]any)
	targets := make([]any, 0, len(steps))
	for _, raw := range steps {
		step, _ := raw.(map[string]any)
		target := map[string]any{"target_step_id": step["step_id"]}
		for _, key := range []string{"task_id", "objective", "user_input", "runtime_instruction", "partial_indices"} {
			if value, ok := step[key]; ok {
				target[key] = value
			}
		}
		targets = append(targets, target)
	}
	if len(targets) > 1 {
		public["operation"] = "execute_batch"
	} else {
		public["operation"] = "advance"
	}
	public["targets"] = targets
	public["hand_off"] = public["tool"] == "advance_step_and_hand_off"
	delete(public, "steps")
	delete(public, "tool")
	delete(public, "contract_version")
	delete(public, "session_id")
	return json.Marshal(public)
}

func (h Handler) Prepare(w http.ResponseWriter, r *http.Request) {
	owner, ok := identityAndVersion(w, r)
	if !ok {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		fail(w, 400, "INVALID_REQUEST", err.Error(), false)
		return
	}
	var req prepareRequest
	if err := json.Unmarshal(body, &req); err != nil || req.WorkflowID == "" {
		fail(w, 422, "INVALID_REQUEST", "workflow_id is required", false)
		return
	}
	if req.WorkflowMode != "auto" {
		req.WorkflowMode = "dynamic"
	}
	key := strings.TrimSpace(req.IdempotencyKey)
	if key == "" {
		key = strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	}
	if existing, err := h.Store.PreparationByKey(r.Context(), owner, key); err == nil {
		if !bytes.Equal(bytes.TrimSpace(existing.RequestJSON), bytes.TrimSpace(body)) {
			fail(w, http.StatusConflict, "IDEMPOTENCY_CONFLICT", "idempotency key was used with another payload", false)
			return
		}
		writePreparation(w, existing)
		return
	} else if !errors.Is(err, workflowstore.ErrNotFound) {
		fail(w, http.StatusServiceUnavailable, "PREPARATION_STORE_FAILED", err.Error(), true)
		return
	}
	if key == "" {
		fail(w, 422, "IDEMPOTENCY_KEY_REQUIRED", "idempotency key is required", false)
		return
	}
	plan := json.RawMessage(`{"status":"ready"}`)
	if workflow, packageErr := h.Store.GetWorkflowPackage(r.Context(), owner, req.WorkflowID, req.RevisionID); packageErr == nil {
		bindings, err := h.Store.ResolveInputBindings(r.Context(), owner, req.InputBindings, "prepare")
		if err != nil {
			fail(w, http.StatusUnprocessableEntity, "INVALID_INPUT_BINDINGS", err.Error(), false)
			return
		}
		controllerHost := req.ControllerHost
		if controllerHost == "" {
			controllerHost = req.OriginHost
		}
		if controllerHost == "" {
			controllerHost = "lazymind"
		}
		var graph preparationGraph
		if err := json.Unmarshal(workflow.CompiledGraph, &graph); err != nil {
			fail(w, http.StatusUnprocessableEntity, "INVALID_WORKFLOW_GRAPH", err.Error(), false)
			return
		}
		clarification, err := graphengine.ResolveClarifications(graph.Runtime.ClarificationFields, req.ClarificationValues)
		if err != nil {
			fail(w, http.StatusUnprocessableEntity, "WORKFLOW_CLARIFICATION_INVALID", err.Error(), false)
			return
		}
		for material, raw := range req.InputBindings {
			producer, exists := graph.MaterialProducers[material]
			if len(graph.MaterialProducers) > 0 && (!exists || producer.Kind != "external") {
				fail(w, http.StatusUnprocessableEntity, "INVALID_INPUT_BINDINGS", "input must name an external material: "+material, false)
				return
			}
			if items, list := raw.([]any); list && len(items) > 1 && graph.MaterialCardinalities[material] != "list" {
				fail(w, http.StatusUnprocessableEntity, "INVALID_INPUT_BINDINGS", "multiple resources require a list material: "+material, false)
				return
			}
		}
		for _, binding := range bindings {
			contract := graph.Runtime.InputContracts[binding.MaterialID]
			schema, err := contract.ResolveSchema()
			if err != nil {
				fail(w, http.StatusUnprocessableEntity, "INVALID_WORKFLOW_GRAPH", err.Error(), false)
				return
			}
			if schema == nil {
				continue
			}
			resource, err := h.Store.GetInputResource(r.Context(), owner, binding.ResourceID)
			if err != nil {
				fail(w, http.StatusUnprocessableEntity, "INVALID_INPUT_BINDINGS", err.Error(), false)
				return
			}
			var value any
			if err := json.Unmarshal(bytes.TrimPrefix(resource.Content, []byte{0xef, 0xbb, 0xbf}), &value); err != nil {
				fail(w, http.StatusUnprocessableEntity, "WORKFLOW_INPUT_INVALID", binding.MaterialID+": "+err.Error(), false)
				return
			}
			if err := schema.Validate(value); err != nil {
				fail(w, http.StatusUnprocessableEntity, "WORKFLOW_INPUT_INVALID", binding.MaterialID+": "+err.Error(), false)
				return
			}
		}
		if h.Hosts != nil {
			capabilities, legacyTools := []string{}, []string{}
			for _, node := range graph.Nodes {
				capabilities = append(capabilities, node.Capabilities...)
				legacyTools = append(legacyTools, node.LegacyTools...)
			}
			if supported, missing := h.Hosts.Supports(controllerHost, capabilities, legacyTools); !supported {
				fail(w, http.StatusUnprocessableEntity, "HOST_CAPABILITY_MISSING",
					"selected Host cannot execute this Workflow", false)
				return
			} else if len(missing) > 0 {
				fail(w, http.StatusUnprocessableEntity, "HOST_CAPABILITY_MISSING",
					strings.Join(missing, ", "), false)
				return
			}
		}
		if missingInputs := missingExternalInputs(graph, req.InputBindings); len(missingInputs) > 0 || len(clarification.Missing) > 0 {
			for _, field := range graph.Runtime.ClarificationFields {
				attachment := field.Attachment
				if attachment == nil || attachment.MaterialID != field.ID || !slices.Contains(missingInputs, field.ID) ||
					len(clarification.Questions) >= 3 {
					continue
				}
				clarification.Questions = append(clarification.Questions, askuser.Question{
					ID: field.ID, Text: field.Question, Reason: field.Reason, Type: field.Type,
					Choices: field.Choices, ChoicePolicy: field.ChoicePolicy, AllowOther: field.AllowOther, Required: true,
					Attachment: &askuser.Attachment{WhenChoice: attachment.WhenChoice, MaterialID: attachment.MaterialID,
						Accept: attachment.Accept, MaxFiles: attachment.MaxFiles, Required: true},
				})
			}
			plan, _ = json.Marshal(map[string]any{"status": "needs_input", "workflow_ref": workflow.WorkflowRef,
				"workflow_id": workflow.WorkflowID, "workflow_revision": workflow.RevisionID,
				"revision_no": workflow.RevisionNo, "tree_hash": workflow.TreeHash,
				"missing_inputs": missingInputs, "controller_host": controllerHost,
				"missing_clarification_fields": clarification.Missing, "questions": clarification.Questions,
				"clarification_values": clarification.Values})
			goto prepared
		}
		plan, _ = json.Marshal(map[string]any{
			"status": "ready", "workflow_ref": workflow.WorkflowRef, "workflow_id": workflow.WorkflowID,
			"workflow_revision": workflow.RevisionID, "revision_no": workflow.RevisionNo,
			"tree_hash": workflow.TreeHash, "warnings": []string{}, "missing_inputs": []string{},
			"origin_host": req.OriginHost, "origin_ref": req.OriginRef,
			"clarification_values": clarification.Values,
			"controller_host":      controllerHost,
		})
	} else {
		fail(w, http.StatusNotFound, "WORKFLOW_NOT_FOUND", "workflow package was not found", false)
		return
	}
prepared:
	prepared, _, err := h.Store.Prepare(r.Context(), owner, key, req.WorkflowID, ContractVersion, body, plan)
	if err != nil {
		fail(w, 503, "PREPARATION_STORE_FAILED", err.Error(), true)
		return
	}
	writePreparation(w, prepared)
}

func (h Handler) Consume(w http.ResponseWriter, r *http.Request) {
	owner, ok := identityAndVersion(w, r)
	if !ok {
		return
	}
	id := mux.Vars(r)["preparation_id"]
	var req struct {
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
		fail(w, 422, "INVALID_REQUEST", "invalid consume request", false)
		return
	}
	if req.SessionID == "" {
		req.SessionID = common.GenerateID()
	}
	if len(req.SessionID) > 36 {
		fail(w, 422, "INVALID_REQUEST", "session_id must be at most 36 characters", false)
		return
	}
	prepared, _, err := h.Store.Consume(r.Context(), id, owner, req.SessionID)
	if errors.Is(err, workflowstore.ErrPreparationNotReady) {
		fail(w, http.StatusConflict, "PREPARATION_NOT_READY", "preparation requires additional input", false)
		return
	}
	if errors.Is(err, workflowstore.ErrNotFound) {
		fail(w, 404, "PREPARATION_NOT_FOUND", "preparation not found", false)
		return
	}
	if errors.Is(err, workflowstore.ErrPermissionDenied) {
		fail(w, 403, "PERMISSION_DENIED", "preparation belongs to another owner", false)
		return
	}
	if err != nil {
		fail(w, 503, "PREPARATION_CONSUME_FAILED", err.Error(), true)
		return
	}
	sessionID := strings.TrimSpace(prepared.SessionID)
	if sessionID == "" {
		sessionID = req.SessionID
	}
	var preparedResult map[string]any
	_ = json.Unmarshal(prepared.ResponseJSON, &preparedResult)
	if status, _ := preparedResult["status"].(string); status != "" && status != "ready" {
		fail(w, http.StatusConflict, "PREPARATION_NOT_READY", "preparation requires additional input", false)
		return
	}
	revisionID, _ := preparedResult["workflow_revision"].(string)
	if workflowPackage, packageErr := h.Store.GetWorkflowPackage(r.Context(), owner, prepared.WorkflowID, revisionID); packageErr == nil {
		var original prepareRequest
		_ = json.Unmarshal(prepared.RequestJSON, &original)
		conversationID := strings.TrimSpace(original.ConversationID)
		if conversationID != "" {
			if err := h.Store.AuthorizeConversation(r.Context(), conversationID, owner); err != nil {
				if errors.Is(err, workflowstore.ErrPermissionDenied) {
					fail(w, http.StatusForbidden, "PERMISSION_DENIED", "conversation is unavailable to this owner", false)
				} else {
					fail(w, http.StatusServiceUnavailable, "CONVERSATION_LOOKUP_FAILED", err.Error(), true)
				}
				return
			}
		} else if original.OriginHost == "lazymind" {
			conversationID = original.OriginRef
		}
		intentContext := ""
		if strings.TrimSpace(original.RequestContext) != "" {
			intentJSON, _ := json.Marshal(map[string]string{"text": original.RequestContext})
			intentContext = string(intentJSON)
		}
		if values, ok := preparedResult["clarification_values"].(map[string]any); ok && len(values) > 0 {
			canonical, _ := json.Marshal(values)
			intentJSON, _ := json.Marshal(map[string]any{
				"text":                 original.RequestContext + "\n\nConfirmed workflow parameters:\n" + string(canonical),
				"clarification_values": values,
			})
			intentContext = string(intentJSON)
		}
		bindings, bindingErr := h.Store.ResolveInputBindings(r.Context(), owner, original.InputBindings, "prepare:"+prepared.ID)
		if bindingErr != nil {
			fail(w, http.StatusUnprocessableEntity, "INVALID_INPUT_BINDINGS", bindingErr.Error(), false)
			return
		}
		if original.TriggerHistoryID != "" {
			var count int64
			err := h.Store.Database().WithContext(r.Context()).Raw(`SELECT COUNT(*) FROM (
				SELECT id FROM chat_histories WHERE id = ? AND conversation_id = ?
				UNION ALL SELECT id FROM multi_answers_chat_histories WHERE id = ? AND conversation_id = ?
			) AS trigger_history`, original.TriggerHistoryID, conversationID, original.TriggerHistoryID, conversationID).Scan(&count).Error
			if err != nil {
				fail(w, http.StatusServiceUnavailable, "HISTORY_LOOKUP_FAILED", err.Error(), true)
				return
			}
			if count == 0 {
				fail(w, http.StatusForbidden, "PERMISSION_DENIED", "trigger history does not belong to the workflow conversation", false)
				return
			}
		}
		var session orm.WorkflowSession
		createErr := common.TransactionWithSQLiteBusyRetry(r.Context(), h.Store.Database(), func(tx *gorm.DB) error {
			var created bool
			var err error
			session, created, err = workflowstore.New(tx).CreateInitializedHostSessionWithTrigger(
				r.Context(), owner, sessionID, conversationID, original.OriginHost, original.OriginRef,
				original.ControllerHost, workflowPackage, original.WorkflowMode, original.TriggerHistoryID, intentContext, bindings,
				workflowstore.ControlSettings{Protocol: original.ControlProtocol, BindingRequired: original.HostBindingRequired, Provider: original.HostProvider})
			if err != nil || !created {
				return err
			}
			return workflowcore.ConfigureAdaptiveSession(r.Context(), tx, &session, original.AdaptiveEnabled)
		})
		if createErr != nil {
			code := "SESSION_CREATE_FAILED"
			if errors.Is(createErr, workflowstore.ErrSessionConflict) {
				code = "WORKFLOW_SESSION_CONFLICT"
			}
			fail(w, http.StatusConflict, code, createErr.Error(), false)
			return
		}
		if session.ConversationID != "" && subagent.EventHooks != nil {
			if eventErr := subagent.EventHooks.CallConversationEventChecked(
				r.Context(), corestore.State(), session.ConversationID, "", "workflow_session_created", map[string]any{
					"conversation_id": session.ConversationID,
					"session_id":      session.ID,
					"workflow_id":     session.WorkflowID,
					"workflow_mode":   session.WorkflowMode,
					"status":          session.Status,
					"state_version":   session.StateVersion,
				},
			); eventErr != nil {
				fail(w, http.StatusServiceUnavailable, "WORKFLOW_SESSION_EVENT_FAILED", eventErr.Error(), true)
				return
			}
		}
		writeJSON(w, http.StatusOK, envelope{Data: map[string]any{
			"workflow_session_id":  session.ID,
			"session_id":           session.ID,
			"status":               session.Status,
			"workflow_id":          session.WorkflowID,
			"workflow_revision_id": session.WorkflowRevisionID,
			"workflow_mode":        session.WorkflowMode,
			"state_version":        session.StateVersion,
			"event_stream_url":     "/workflow-sessions/" + session.ID + "/events",
			"status_url":           "/workflow-sessions/" + session.ID + "/projection",
		}})
		return
	}
	fail(w, http.StatusNotFound, "WORKFLOW_NOT_FOUND", "prepared workflow package was not found", false)
}

func (h Handler) Command(delegate http.Handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		owner, ok := identityAndVersion(w, r)
		if !ok {
			return
		}
		sessionID := mux.Vars(r)["session_id"]
		if err := h.Store.AuthorizeSession(r.Context(), sessionID, owner); err != nil {
			if errors.Is(err, workflowstore.ErrNotFound) {
				fail(w, 404, "WORKFLOW_SESSION_NOT_FOUND", "workflow session was not found", false)
				return
			}
			fail(w, 403, "PERMISSION_DENIED", "workflow session belongs to another owner", false)
			return
		}
		commandID := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil {
			fail(w, 400, "INVALID_REQUEST", err.Error(), false)
			return
		}
		if commandID == "" {
			var payload struct {
				CommandID string `json:"command_id"`
			}
			_ = json.Unmarshal(body, &payload)
			commandID = payload.CommandID
		}
		if err := validateToolCommand(body, sessionID); err != nil {
			fail(w, http.StatusUnprocessableEntity, "INVALID_TRANSITION", err.Error(), false)
			return
		}
		if commandID == "" {
			fail(w, 422, "IDEMPOTENCY_KEY_REQUIRED", "command_id or Idempotency-Key is required", false)
			return
		}
		result, _, err := h.Store.Command(r.Context(), owner, sessionID, commandID, ContractVersion, body, func(_ *gorm.DB) (int, json.RawMessage, error) {
			legacyBody, err := legacyTransitionBody(body)
			if err != nil {
				return 0, nil, err
			}
			recorder := &capture{header: http.Header{}}
			clone := r.Clone(r.Context())
			clone.Body = io.NopCloser(bytes.NewReader(legacyBody))
			delegate.ServeHTTP(recorder, clone)
			return recorder.status, unwrapLegacyTransitionResponse(recorder.body.Bytes()), nil
		})
		var command toolCommandRequest
		_ = json.Unmarshal(body, &command)
		if errors.Is(err, workflowstore.ErrIdempotencyConflict) && command.Tool == "advance_step_and_hand_off" &&
			len(command.Steps) == 1 && command.CommandID == commandID {
			result, err = h.Store.ReplayHandOff(r.Context(), owner, sessionID, commandID, ContractVersion, body)
		}
		if errors.Is(err, workflowstore.ErrIdempotencyConflict) {
			fail(w, 409, "IDEMPOTENCY_CONFLICT", "command id was used with another payload", false)
			return
		}
		if errors.Is(err, workflowstore.ErrPermissionDenied) {
			fail(w, 403, "PERMISSION_DENIED", "command belongs to another owner", false)
			return
		}
		if err != nil {
			fail(w, 503, "COMMAND_FAILED", err.Error(), true)
			return
		}
		response := append(json.RawMessage(nil), result.ResponseJSON...)
		// Handoff changes the post-execution approval boundary, not the completion
		// of this call. Both tools wait for execution and any pending stop receipts.
		if result.HTTPStatus < 400 && (command.Tool == "advance_step" || command.Tool == "advance_step_and_hand_off") {
			var value map[string]any
			_ = json.Unmarshal(response, &value)
			taskIDs := []string{}
			if taskID, _ := value["task_id"].(string); taskID != "" {
				taskIDs = append(taskIDs, taskID)
			}
			if tasks, _ := value["tasks"].([]any); len(tasks) > 0 {
				taskIDs = taskIDs[:0]
				for _, raw := range tasks {
					if item, ok := raw.(map[string]any); ok {
						if taskID, _ := item["task_id"].(string); taskID != "" {
							taskIDs = append(taskIDs, taskID)
						}
					}
				}
			}
			statuses, waitErr := h.Store.WaitTaskStatuses(r.Context(), sessionID, taskIDs)
			if waitErr != nil {
				fail(w, http.StatusGatewayTimeout, "ATTEMPT_WAIT_FAILED", waitErr.Error(), true)
				return
			}
			value["execution_mode"] = "synchronous"
			attemptStatuses := map[string]string{}
			attemptResults := make([]workflowstore.TaskAttemptStatus, 0, len(statuses))
			for _, status := range statuses {
				attemptStatuses[status.TaskID] = status.Status
				attemptResults = append(attemptResults, status)
			}
			value["attempt_statuses"] = attemptStatuses
			value["attempt_results"] = attemptResults
			if len(statuses) == 1 {
				for _, status := range statuses {
					automaticAttempts, countErr := h.Store.AutomaticAttemptCount(r.Context(), sessionID, status.StepID)
					if countErr != nil {
						fail(w, http.StatusInternalServerError, "RETRY_BUDGET_READ_FAILED", countErr.Error(), true)
						return
					}
					value["attempt_status"] = status.Status
					value["step_id"] = status.StepID
					value["attempt"] = status.Attempt
					value["automatic_attempts"] = automaticAttempts
					automaticLimit, limitErr := h.Store.AutomaticAttemptLimit(r.Context(), sessionID, status.StepID)
					if limitErr != nil {
						fail(w, http.StatusInternalServerError, "RETRY_BUDGET_READ_FAILED", limitErr.Error(), true)
						return
					}
					value["max_automatic_attempts"] = automaticLimit
					value["automatic_retry_remaining"] = max(0, automaticLimit-int(automaticAttempts))
					value["user_retry_available"] = true
				}
			}
			if h.Projection != nil {
				recorder := &capture{header: http.Header{}}
				clone := r.Clone(r.Context())
				h.Projection.ServeHTTP(recorder, clone)
				var projectionResponse map[string]any
				if json.Unmarshal(recorder.body.Bytes(), &projectionResponse) == nil {
					if data, ok := projectionResponse["data"].(map[string]any); ok {
						value["workflow_state"] = data
						if projection, ok := data["projection"].(map[string]any); ok {
							value["projection"] = projection
							value["ready_steps"] = projection["ready"]
							value["retryable_steps"] = projection["retryable"]
							value["rewindable_steps"] = projection["rewindable"]
							value["continue_steps"] = projection["continue"]
						}
					}
				}
			}
			response, _ = json.Marshal(value)
			_ = h.Store.UpdateCommandResponse(r.Context(), owner, commandID, result.HTTPStatus, response)
		}
		writeJSON(w, result.HTTPStatus, envelope{Data: response})
	}
}

// TransitionWorkflowSession still uses Core's historical {code,message,data}
// envelope internally. The public Workflow facade must persist and inspect the
// transition payload itself; otherwise task_id is hidden under data and the
// synchronous advance path mistakenly treats the accepted task list as empty.
func unwrapLegacyTransitionResponse(body []byte) json.RawMessage {
	var wrapped struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(body, &wrapped) == nil && len(wrapped.Data) > 0 && string(wrapped.Data) != "null" {
		return append(json.RawMessage(nil), wrapped.Data...)
	}
	return append(json.RawMessage(nil), body...)
}

type capture struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func (c *capture) Header() http.Header    { return c.header }
func (c *capture) WriteHeader(status int) { c.status = status }
func (c *capture) Write(value []byte) (int, error) {
	if c.status == 0 {
		c.status = 200
	}
	return c.body.Write(value)
}
