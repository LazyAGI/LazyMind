package workflowmcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"lazymind/agentconnector/internal/connectorconfig"
	"lazymind/agentconnector/internal/coreapi"
	"lazymind/agentconnector/internal/hostevidence"
)

const contractVersion = "workflow.v1"
const ControlProtocol = "workflow.control.v1"

var dshSessionPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)

type StartOrigin struct {
	ConversationID string
	ExternalRef    string
}

type Client struct {
	api                 *coreapi.Client
	origin              StartOrigin
	HostProvider        string
	RequireHostBinding  bool
	BindController      func(context.Context, string, string) error
	ResolveDriver       func(context.Context, *mcp.CallToolRequest, string) (string, error)
	EnsureHostReady     func(context.Context) error
	CollectHostEvidence func(context.Context, CompleteInput) (*hostevidence.Evidence, http.Header, error)
	leaseRenewal        *stepLeaseRenewal
}

type executionReadinessKey struct{}

// A check belongs to this execution request, never to a previous run or process.
// Begin may call Claim internally; propagate its successful check only through
// that call chain so no state is advanced before the first check succeeds.
func (c *Client) executionContext(ctx context.Context) (context.Context, error) {
	if c.EnsureHostReady == nil || ctx.Value(executionReadinessKey{}) == c {
		return ctx, nil
	}
	if err := c.EnsureHostReady(ctx); err != nil {
		return ctx, err
	}
	return context.WithValue(ctx, executionReadinessKey{}, c), nil
}

type Projection struct {
	AdaptiveRun      map[string]string `json:"adaptive_run,omitempty"`
	WebURL           string            `json:"web_url,omitempty"`
	AgentInstruction string            `json:"agent_instruction,omitempty"`
	Control          map[string]any    `json:"control,omitempty"`
	SessionID        string            `json:"session_id"`
	StateVersion     int64             `json:"state_version"`
	Projection       struct {
		Past       []string         `json:"past"`
		Current    []string         `json:"current"`
		Reachable  []string         `json:"reachable"`
		Ready      []string         `json:"ready"`
		Retryable  []string         `json:"retryable"`
		Rewindable []string         `json:"rewindable"`
		Blocked    []string         `json:"blocked"`
		Stale      []string         `json:"stale"`
		Pruned     []string         `json:"pruned"`
		Bypassed   []string         `json:"bypassed"`
		EndReached bool             `json:"end_reached"`
		Completed  bool             `json:"completed"`
		Nodes      map[string]any   `json:"nodes,omitempty"`
		Edges      []map[string]any `json:"edges,omitempty"`
	} `json:"projection"`
	Graph          map[string]any `json:"-"`
	AttemptHistory map[string]any `json:"attempt_history,omitempty"`
	InputWitnesses map[string]any `json:"input_witnesses,omitempty"`
}

type StartInput struct {
	AdaptiveEnabled     bool                     `json:"adaptive_enabled,omitempty" jsonschema:"Enable the existing Core dynamic optimizer, selective reruns and independent acceptance. Never submit acceptance on behalf of the evaluator."`
	WorkflowMode        string                   `json:"workflow_mode,omitempty" jsonschema:"auto or dynamic; omitted preserves the current default and saved panel approval preference"`
	WorkflowID          string                   `json:"workflow_id" jsonschema:"required,LazyMind Workflow identifier"`
	RequestContext      string                   `json:"request_context,omitempty" jsonschema:"The user's task or desired outcome"`
	RevisionID          string                   `json:"revision_id,omitempty" jsonschema:"Published Workflow revision; preserve the revision_id returned with needs_input when submitting answers"`
	ClarificationValues map[string]any           `json:"clarification_values,omitempty" jsonschema:"Confirmed startup answers keyed by the exact question IDs returned by needs_input; merge previously confirmed clarification_values with new answers. Answers in request_context alone do not satisfy required fields."`
	Inputs              map[string][]InputSource `json:"inputs,omitempty" jsonschema:"Files to import and bind before starting; use exact material_id keys from workflow.get startup_contract.input_materials, with ordered source arrays (use one item for a single material). Each source uses local_path or resource_id. Do not also name the same material in input_bindings."`
	InputBindings       map[string]any           `json:"input_bindings,omitempty" jsonschema:"Input-resource references keyed by material ID; each value is one {resource_id, revision, content_hash} object or an ordered array of these objects for a list material"`
	IdempotencyKey      string                   `json:"idempotency_key,omitempty" jsonschema:"Explicit unique retry key of 16–256 characters; preserve it for unchanged-payload retries. Use a new key when answers, revision or inputs change."`
	SessionID           string                   `json:"session_id,omitempty" jsonschema:"Optional stable session identifier"`
	DriverSessionID     string                   `json:"driver_session_id,omitempty" jsonschema:"Native conversation ID, only when requested by the host connector. Use the exact host-provided ID; never guess or use the Workflow session_id. Host metadata takes precedence."`
}

type InputResource struct {
	ResourceID    string `json:"resource_id"`
	Name          string `json:"name"`
	MIMEType      string `json:"mime_type"`
	Size          int64  `json:"size"`
	ContentHash   string `json:"content_hash"`
	Revision      int64  `json:"revision"`
	ContentBase64 string `json:"content_base64,omitempty"`
}

type InputImportResult struct {
	Resource InputResource  `json:"resource"`
	Binding  map[string]any `json:"binding"`
}

type StartResult struct {
	Status                     string           `json:"status,omitempty"`
	PreparationID              string           `json:"preparation_id"`
	SessionID                  string           `json:"session_id,omitempty"`
	IdempotencyKey             string           `json:"idempotency_key,omitempty"`
	BindingStatus              string           `json:"binding_status,omitempty"`
	WorkflowID                 string           `json:"workflow_id"`
	RevisionID                 string           `json:"revision_id,omitempty"`
	Questions                  []map[string]any `json:"questions,omitempty"`
	ClarificationValues        map[string]any   `json:"clarification_values,omitempty"`
	MissingClarificationFields []string         `json:"missing_clarification_fields,omitempty"`
	MissingInputs              []string         `json:"missing_inputs,omitempty"`
	AgentInstruction           string           `json:"agent_instruction,omitempty"`
	State                      *Projection      `json:"state,omitempty"`
}

type SessionSummary struct {
	SessionID          string `json:"session_id"`
	ConversationID     string `json:"conversation_id,omitempty"`
	WorkflowID         string `json:"workflow_id"`
	WorkflowRef        string `json:"workflow_ref,omitempty"`
	WorkflowRevisionID string `json:"workflow_revision_id,omitempty"`
	WorkflowRevisionNo int64  `json:"workflow_revision_no,omitempty"`
	Status             string `json:"status"`
	CurrentStepID      string `json:"current_step_id,omitempty"`
	StateVersion       int64  `json:"state_version"`
	CreatedAt          string `json:"created_at"`
	UpdatedAt          string `json:"updated_at"`
}

type SessionPage struct {
	Sessions      []SessionSummary `json:"sessions"`
	NextPageToken string           `json:"next_page_token,omitempty"`
}

type SessionLifecycleResult struct {
	SessionID    string `json:"session_id"`
	Status       string `json:"status"`
	StateVersion int64  `json:"state_version"`
	CommandID    string `json:"command_id"`
	ExecutionID  string `json:"execution_id,omitempty"`
	ActionID     string `json:"action_id,omitempty"`
	ResumeReason string `json:"resume_reason,omitempty"`
}

type BeginInput struct {
	ContractDirectory  string `json:"contract_directory,omitempty" jsonschema:"Existing absolute Connector-local directory. Save full pinned step contract privately and return step_contract_file plus routing/output metadata; pass the file reference to workers without reading full Skills into the controller"`
	RetryOrigin        string `json:"retry_origin,omitempty" jsonschema:"automatic by default; user only for recovery explicitly requested by the user"`
	SessionID          string `json:"session_id" jsonschema:"required,Workflow session returned by workflow.start"`
	StepID             string `json:"step_id" jsonschema:"required,One Runtime-returned ready, retryable or rewindable step"`
	CommandID          string `json:"command_id,omitempty" jsonschema:"Stable retry key; generated when omitted"`
	Objective          string `json:"objective,omitempty" jsonschema:"Optional runtime refinement which cannot replace the Workflow prompt"`
	UserInput          string `json:"user_input,omitempty" jsonschema:"The user's actual current request for this step or explicit edit. Omit for automatic continuation; never invent a new request"`
	RuntimeInstruction string `json:"runtime_instruction,omitempty" jsonschema:"Optional retry or execution note"`
}

type StepContract struct {
	Execution               map[string]any    `json:"execution,omitempty"`
	KnowledgeScope          map[string]any    `json:"knowledge_scope,omitempty"`
	LaunchRequest           string            `json:"launch_request,omitempty"`
	UserRequest             string            `json:"user_request,omitempty"`
	DeclaredInputTypes      map[string]string `json:"declared_input_types,omitempty"`
	DeclaredInputTransports map[string]string `json:"declared_input_transports,omitempty"`
	DeclaredOutputTypes     map[string]string `json:"declared_output_types,omitempty"`
	TerminalTools           []string          `json:"terminal_tools,omitempty"`
	ToolsOnly               bool              `json:"tools_only,omitempty"`
	TerminalToolsOnly       bool              `json:"terminal_tools_only,omitempty"`
	ContractVersion         string            `json:"contract_version"`
	SessionID               string            `json:"session_id"`
	AttemptID               string            `json:"attempt_id"`
	StepID                  string            `json:"step_id"`
	AttemptNo               int               `json:"attempt_no"`
	Operation               string            `json:"operation"`
	Objective               string            `json:"objective,omitempty"`
	ObjectiveRef            string            `json:"objective_ref,omitempty"`
	Prompt                  string            `json:"prompt,omitempty"`
	Acceptance              []string          `json:"acceptance_criteria,omitempty"`
	Instruction             string            `json:"instruction,omitempty"`
	PartialSelector         map[string][]int  `json:"partial_selector,omitempty"`
	WorkflowRevision        string            `json:"workflow_revision"`
	Inputs                  map[string]any    `json:"inputs,omitempty"`
	DeclaredOutputs         []string          `json:"declared_outputs,omitempty"`
	RequiredOutputs         []string          `json:"required_outputs,omitempty"`
	OutputCardinality       map[string]string `json:"output_cardinality,omitempty"`
	Capabilities            []string          `json:"capabilities,omitempty"`
	LegacyTools             []string          `json:"legacy_tools,omitempty"`
	Metadata                map[string]string `json:"metadata,omitempty"`
}

type Execution struct {
	StepContractFile    map[string]any `json:"step_contract_file,omitempty"`
	ExecutorHost        string         `json:"executor_host,omitempty"`
	AttemptStatus       string         `json:"attempt_status,omitempty"`
	ReviewAfterComplete bool           `json:"review_after_complete"`
	ExecutionHandle     string         `json:"execution_handle,omitempty"`
	ExecutionID         string         `json:"execution_id"`
	LeaseExpires        string         `json:"lease_expires_at"`
	StepContract        StepContract   `json:"step_contract"`
}

type BeginResult struct {
	Execution Execution  `json:"execution"`
	State     Projection `json:"state"`
}

type ResumeInput struct {
	ContractDirectory string `json:"contract_directory,omitempty" jsonschema:"Existing absolute Connector-local directory for full pinned step contract file transport"`
	SessionID         string `json:"session_id" jsonschema:"required,Workflow session identifier"`
	ExecutionID       string `json:"execution_id" jsonschema:"required,Execution identifier returned by workflow.step.begin"`
}

type Output struct {
	Slot        string `json:"slot" jsonschema:"required,Declared Workflow output slot"`
	ContentType string `json:"content_type,omitempty" jsonschema:"Slot type: text, json, image, file, or file_list"`
	Value       any    `json:"value,omitempty" jsonschema:"Inline result: text, JSON, file payload, or image URL string/object with url. Use local_path for local images."`
	LocalPath   string `json:"local_path,omitempty" jsonschema:"Local image or file to upload; mutually exclusive with value"`
	ValueFile   string `json:"value_file,omitempty" jsonschema:"Absolute Connector-local UTF-8 file for a text or JSON slot; reads and publishes its value without echoing full content into controller context. Mutually exclusive with value and local_path"`
	Caption     string `json:"caption,omitempty"`
	Seq         int    `json:"seq,omitempty" jsonschema:"One-based idempotency sequence for list items or repeated revisions of one slot"`
}

type CompleteInput struct {
	ExecutionHandle string `json:"execution_handle" jsonschema:"required,Opaque execution_handle returned by begin claim or resume; copy unchanged"`
	SessionID       string `json:"session_id" jsonschema:"required,Workflow session identifier"`
	ExecutionID     string `json:"execution_id" jsonschema:"required,Execution identifier returned by workflow.step.begin"`
	Outcome         string `json:"outcome" jsonschema:"required,One of succeeded failed or cancelled"`
	Summary         string `json:"summary,omitempty"`
	ErrorCode       string `json:"error_code,omitempty"`
	ExecutorRef     string `json:"executor_ref,omitempty" jsonschema:"Optional real external task conversation or trace reference; a subagent is not required and this does not imply independent validation"`
}

type CompleteResult struct {
	AssessmentError     string         `json:"assessment_error,omitempty"`
	StateError          string         `json:"state_error,omitempty"`
	EvidenceUnavailable string         `json:"evidence_unavailable,omitempty"`
	Control             map[string]any `json:"control,omitempty"`
	Receipt             map[string]any `json:"receipt,omitempty"`
	StateUnavailable    bool           `json:"state_unavailable,omitempty"`
	ExecutionID         string         `json:"execution_id"`
	AttemptStatus       string         `json:"attempt_status"`
	AlreadyTerminal     bool           `json:"already_terminal,omitempty"`
	State               Projection     `json:"state"`
}

type Artifact struct {
	ID                string `json:"artifact_id"`
	SessionID         string `json:"session_id"`
	SlotID            string `json:"slot_id"`
	Slot              string `json:"slot"`
	StepID            string `json:"step_id"`
	Attempt           int    `json:"attempt"`
	ProducerAttemptID string `json:"producer_attempt_id,omitempty"`
	Revision          int    `json:"revision"`
	ListIndex         *int   `json:"list_index,omitempty"`
	Selected          bool   `json:"selected"`
	Validity          string `json:"validity"`
	ChangeSource      string `json:"change_source"`
	ContentType       string `json:"content_type"`
	Value             any    `json:"value,omitempty"`
	Caption           string `json:"caption,omitempty"`
	Deleted           bool   `json:"deleted"`
	CreatedAt         string `json:"created_at"`
}

func NewClient(api *coreapi.Client, origin StartOrigin) (*Client, error) {
	if api == nil {
		return nil, errors.New("Workflow MCP requires a LazyMind API client")
	}
	origin.ConversationID = strings.TrimSpace(origin.ConversationID)
	origin.ExternalRef = strings.TrimSpace(origin.ExternalRef)
	if _, err := connectorconfig.Current(); err != nil {
		return nil, err
	}
	if base := connectorconfig.Value("LAZYMIND_WEB_URL"); base != "" {
		if err := connectorconfig.ValidateURL("LAZYMIND_WEB_URL", base); err != nil {
			return nil, err
		}
	}
	return &Client{api: api, origin: origin}, nil
}

func (c *Client) List(ctx context.Context) (map[string]any, error) {
	var result struct {
		Workflows []map[string]any `json:"workflows"`
	}
	if err := c.api.DoJSON(ctx, http.MethodGet, "/workflow-runtime/v1/workflows", nil, &result); err != nil {
		return nil, err
	}
	// Discovery needs routing and revision metadata, not every package's graph
	// and implementation. Get supplies startup inputs; begin supplies full pinned
	// instructions for the selected step. An allowlist also bounds future fields.
	workflows := make([]map[string]any, 0, len(result.Workflows))
	for _, pkg := range result.Workflows {
		summary := map[string]any{}
		for _, key := range []string{"resource_id", "workflow_ref", "workflow_id", "name", "description", "when_to_use", "source_type", "revision_id", "revision_no", "tree_hash", "graph_hash", "graph_schema_version", "contains_scripts"} {
			if value, exists := pkg[key]; exists {
				summary[key] = value
			}
		}
		workflows = append(workflows, summary)
	}
	return map[string]any{"workflows": workflows}, nil
}

func (c *Client) Get(ctx context.Context, workflowID, revisionID string) (map[string]any, error) {
	return c.getWorkflow(ctx, workflowID, revisionID, false)
}

func (c *Client) getWorkflow(ctx context.Context, workflowID, revisionID string, reference bool) (map[string]any, error) {
	if strings.TrimSpace(workflowID) == "" {
		return nil, errors.New("workflow_id is required")
	}
	path := "/workflow-runtime/v1/workflows/" + url.PathEscape(workflowID)
	if strings.TrimSpace(revisionID) != "" {
		path += "?revision_id=" + url.QueryEscape(revisionID)
	}
	var result map[string]any
	err := c.api.DoJSON(ctx, http.MethodGet, path, nil, &result)
	if err != nil {
		return nil, err
	}
	files := result["files"]
	keepHostGetFiles(result)
	if reference {
		decoded := map[string]string{}
		assets := []string{}
		sources, ok := files.(map[string]any)
		if !ok {
			return nil, errors.New("workflow package files missing")
		}
		for path, raw := range sources {
			encoded, ok := raw.(string)
			if !ok {
				return nil, errors.New("invalid workflow package file")
			}
			body, err := base64.StdEncoding.DecodeString(encoded)
			if err != nil {
				return nil, err
			}
			if utf8.Valid(body) {
				decoded[path] = string(body)
			} else {
				assets = append(assets, path)
			}
		}
		sort.Strings(assets)
		result["files"], result["asset_paths"] = decoded, assets
	}
	return result, nil
}

func keepHostGetFiles(pkg map[string]any) {
	if graph, ok := pkg["compiled_graph"].(map[string]any); ok {
		producers, _ := graph["material_producers"].(map[string]any)
		types, _ := graph["material_types"].(map[string]any)
		cardinalities, _ := graph["material_cardinalities"].(map[string]any)
		expressions, hasExpressions := graph["input_expressions"].(map[string]any)
		required := map[string]bool{}
		for _, expression := range expressions {
			collectStartupRequiredInputs(expression, required)
		}
		runtime, _ := graph["runtime"].(map[string]any)
		contracts, _ := runtime["input_contracts"].(map[string]any)
		ids := make([]string, 0, len(producers))
		for id, raw := range producers {
			if producer, ok := raw.(map[string]any); ok && producer["kind"] == "external" {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
		materials := make([]map[string]any, 0, len(ids))
		for _, id := range ids {
			producer := producers[id].(map[string]any)
			optional, _ := producer["optional"].(bool)
			material := map[string]any{
				"material_id": id, "type": types[id], "cardinality": cardinalities[id], "required": !optional && (!hasExpressions || required[id]),
			}
			metadata, _ := contracts[id].(map[string]any)
			for _, key := range []string{"description", "schema"} {
				if value, exists := metadata[key]; exists {
					material[key] = value
				}
			}
			materials = append(materials, material)
		}
		contract := map[string]any{"revision_id": pkg["revision_id"], "input_materials": materials}
		if runtime != nil {
			contract["clarification_fields"] = runtime["clarification_fields"]
		}
		if len(expressions) > 0 {
			contract["input_requirements"] = expressions
		}
		pkg["startup_contract"] = contract
	}
	delete(pkg, "compiled_graph")
	// Runtime implementation stays on LazyMind. The execution grant delivers
	// the pinned Skills and constraints for the current step, not every script.
	delete(pkg, "files")
}

// Match Core preparation: all operands are required, any operands are alternatives.
func collectStartupRequiredInputs(raw any, required map[string]bool) {
	expression, _ := raw.(map[string]any)
	if material, _ := expression["material"].(string); material != "" {
		required[material] = true
	}
	all, _ := expression["all"].([]any)
	for _, nested := range all {
		collectStartupRequiredInputs(nested, required)
	}
}

func (c *Client) State(ctx context.Context, sessionID string) (Projection, error) {
	if strings.TrimSpace(sessionID) == "" {
		return Projection{}, errors.New("session_id is required")
	}
	var state Projection
	err := c.api.DoJSON(ctx, http.MethodGet, "/workflow-sessions/"+url.PathEscape(sessionID)+"/projection", nil, &state)
	if err != nil {
		return Projection{}, err
	}
	state.AgentInstruction = stateInstruction(state)
	if base := strings.TrimRight(connectorconfig.Value("LAZYMIND_WEB_URL"), "/"); base != "" {
		state.WebURL = base + "/workflow-runs/" + url.PathEscape(sessionID)
	}

	return state, nil
}

func (c *Client) ListSessions(ctx context.Context, status string, pageSize int, pageToken string) (SessionPage, error) {
	if pageSize < 0 || pageSize > 100 {
		return SessionPage{}, errors.New("page_size must be between 1 and 100")
	}
	query := url.Values{}
	if strings.TrimSpace(status) != "" {
		query.Set("status", strings.TrimSpace(status))
	}
	if pageSize > 0 {
		query.Set("page_size", fmt.Sprintf("%d", pageSize))
	}
	if strings.TrimSpace(pageToken) != "" {
		query.Set("page_token", strings.TrimSpace(pageToken))
	}
	path := "/workflow-sessions"
	if encoded := query.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var page SessionPage
	err := c.api.DoJSON(ctx, http.MethodGet, path, nil, &page)
	if page.Sessions == nil {
		page.Sessions = []SessionSummary{}
	}
	return page, err
}

func (c *Client) StopSession(ctx context.Context, sessionID, commandID string) (SessionLifecycleResult, error) {
	return c.setSessionStopped(ctx, sessionID, commandID, true)
}

func (c *Client) ResumeSession(ctx context.Context, sessionID, commandID string) (SessionLifecycleResult, error) {
	return c.setSessionStopped(ctx, sessionID, commandID, false)
}

func (c *Client) setSessionStopped(ctx context.Context, sessionID, commandID string, stopped bool) (SessionLifecycleResult, error) {
	sessionID, commandID = strings.TrimSpace(sessionID), strings.TrimSpace(commandID)
	if sessionID == "" {
		return SessionLifecycleResult{}, errors.New("session_id is required")
	}
	if commandID == "" {
		var err error
		commandID, err = newID("mcp-session-")
		if err != nil {
			return SessionLifecycleResult{}, err
		}
	}
	if stopped {
		var response struct {
			Control struct {
				SessionID    string `json:"session_id"`
				StateVersion int64  `json:"state_version"`
				Continuation string `json:"continuation"`
			} `json:"control"`
		}
		err := c.api.DoJSON(ctx, http.MethodPost, "/workflow-sessions/"+url.PathEscape(sessionID)+"/executions:stop", map[string]any{"command_id": commandID}, &response)
		if err == nil {
			if response.Control.SessionID != sessionID || response.Control.Continuation != "stopped" {
				return SessionLifecycleResult{}, errors.New("workflow stop acknowledgement is unavailable")
			}
			return SessionLifecycleResult{SessionID: sessionID, Status: "stopped", StateVersion: response.Control.StateVersion, CommandID: commandID}, nil
		}
		var apiError *coreapi.Error
		if !errors.As(err, &apiError) || (apiError.StatusCode != 404 && apiError.Code != "CONTROL_PROTOCOL_REQUIRED") {
			return SessionLifecycleResult{}, err
		}
	}
	action := ":resume"
	if stopped {
		action = ":stop"
	}
	var result SessionLifecycleResult
	err := c.api.DoJSON(ctx, http.MethodPost, "/workflow-sessions/"+url.PathEscape(sessionID)+action,
		map[string]any{"command_id": commandID}, &result)
	return result, err
}

func (c *Client) ImportInput(ctx context.Context, name, mimeType, hash, contentBase64 string, size int64) (InputImportResult, error) {
	request := map[string]any{
		"contract_version": contractVersion, "name": name, "mime_type": mimeType,
		"size": size, "content_hash": hash, "content_base64": contentBase64,
	}
	var resource InputResource
	if err := c.api.DoJSON(ctx, http.MethodPost, "/workflow-input-resources", request, &resource); err != nil {
		return InputImportResult{}, err
	}
	return InputImportResult{Resource: resource, Binding: map[string]any{
		"resource_id": resource.ResourceID, "revision": resource.Revision, "content_hash": resource.ContentHash,
	}}, nil
}

func (c *Client) GetInput(ctx context.Context, resourceID string) (InputResource, error) {
	if strings.TrimSpace(resourceID) == "" {
		return InputResource{}, errors.New("resource_id is required")
	}
	var resource InputResource
	err := c.api.DoJSON(ctx, http.MethodGet, "/workflow-input-resources/"+url.PathEscape(resourceID), nil, &resource)
	return resource, err
}

func (c *Client) Start(ctx context.Context, input StartInput) (StartResult, error) {
	input.WorkflowID = strings.TrimSpace(input.WorkflowID)
	if input.WorkflowID == "" {
		return StartResult{}, errors.New("workflow_id is required")
	}
	var err error
	ctx, err = c.executionContext(ctx)
	if err != nil {
		return StartResult{}, err
	}
	if err := c.validateStartDriver(input.DriverSessionID); err != nil {
		return StartResult{}, err
	}
	if input.IdempotencyKey == "" {
		var err error
		input.IdempotencyKey, err = newID("mcp-start-")
		if err != nil {
			return StartResult{}, err
		}
	}
	if input.SessionID == "" {
		input.SessionID = sessionIDForKey(input.IdempotencyKey)
	}
	if c.RequireHostBinding {
		var capability struct {
			Protocol    string `json:"protocol"`
			SchemaReady bool   `json:"schema_ready"`
		}
		if err := c.api.DoJSON(ctx, http.MethodGet, "/workflow-control/capabilities", nil, &capability); err != nil {
			return StartResult{}, err
		}
		if capability.Protocol != ControlProtocol || !capability.SchemaReady {
			return StartResult{}, errors.New("LazyMind Core does not support controlled workflow sessions; update the server before starting")
		}
	}
	input.InputBindings, err = c.prepareStartInputs(ctx, input.Inputs, input.InputBindings)
	if err != nil {
		return StartResult{}, err
	}
	request := map[string]any{
		"control_protocol": ControlProtocol, "host_binding_required": c.RequireHostBinding, "host_provider": c.HostProvider,
		"idempotency_key": input.IdempotencyKey, "workflow_id": input.WorkflowID,
		"input_bindings": input.InputBindings, "origin_host": "external-agent", "origin_ref": "mcp",
		"controller_host": "external-agent", "request_context": input.RequestContext,
		"adaptive_enabled": input.AdaptiveEnabled, "workflow_mode": input.WorkflowMode,
	}
	if input.RevisionID != "" {
		request["revision_id"] = input.RevisionID
	}
	if len(input.ClarificationValues) > 0 {
		request["clarification_values"] = input.ClarificationValues
	}
	origin := c.startOrigin(ctx, input.DriverSessionID)
	if origin.ExternalRef != "" {
		request["origin_ref"] = origin.ExternalRef
	}
	if origin.ConversationID != "" {
		request["conversation_id"] = origin.ConversationID
	}
	var prepared struct {
		PreparationID              string           `json:"preparation_id"`
		Status                     string           `json:"status"`
		WorkflowRevision           string           `json:"workflow_revision"`
		Questions                  []map[string]any `json:"questions"`
		ClarificationValues        map[string]any   `json:"clarification_values"`
		MissingClarificationFields []string         `json:"missing_clarification_fields"`
		MissingInputs              []string         `json:"missing_inputs"`
	}
	if err := c.api.DoJSON(ctx, http.MethodPost, "/workflow-preparations", request, &prepared); err != nil {
		return StartResult{}, err
	}
	if strings.TrimSpace(prepared.PreparationID) == "" {
		return StartResult{}, errors.New("Workflow preparation did not return an identifier")
	}
	switch prepared.Status {
	case "needs_input":
		revisionID := strings.TrimSpace(prepared.WorkflowRevision)
		if revisionID == "" {
			revisionID = input.RevisionID
		}
		return StartResult{
			Status: "needs_input", PreparationID: prepared.PreparationID,
			WorkflowID: input.WorkflowID, RevisionID: revisionID,
			Questions: prepared.Questions, ClarificationValues: prepared.ClarificationValues,
			MissingClarificationFields: prepared.MissingClarificationFields, MissingInputs: prepared.MissingInputs,
			AgentInstruction: "No Workflow session has been created. Ask the returned questions using their exact field IDs. When a question has recommended_choice, present that choice first and mark it as recommended. Wait for the user's selection and submit the original choice without the recommendation suffix. Merge the returned clarification_values with the user's answers and submit them as clarification_values to workflow.start, preserving request_context and revision_id. Resolve missing_inputs with actual imported sources via inputs or input_bindings. Use a new idempotency_key when answers or inputs change; preserve the key only for unchanged-payload retries. Do not call workflow.step.begin or open a Workflow panel before a session_id is returned.",
		}, nil
	case "", "ready":
		// Older Core versions returned only preparation_id. Keep that contract
		// working; all explicit non-ready statuses must stop before consumption.
	default:
		return StartResult{}, fmt.Errorf("Workflow preparation returned unsupported status %q; no session was created", prepared.Status)
	}
	var consumed struct {
		SessionID  string `json:"session_id"`
		WorkflowID string `json:"workflow_id"`
		RevisionID string `json:"workflow_revision_id"`
	}
	if err := c.api.DoJSON(ctx, http.MethodPost, "/workflow-preparations/"+url.PathEscape(prepared.PreparationID)+":consume",
		map[string]any{"session_id": input.SessionID}, &consumed); err != nil {
		return StartResult{}, err
	}
	if strings.TrimSpace(consumed.SessionID) == "" {
		return StartResult{}, errors.New("Workflow preparation did not return a created session ID")
	}
	workflowID := strings.TrimSpace(consumed.WorkflowID)
	if workflowID == "" {
		workflowID = input.WorkflowID
	}
	result := StartResult{
		Status: "started", PreparationID: prepared.PreparationID, SessionID: consumed.SessionID, WorkflowID: workflowID,
		RevisionID: strings.TrimSpace(consumed.RevisionID),
	}
	if c.RequireHostBinding {
		result.IdempotencyKey = input.IdempotencyKey
		result.BindingStatus = "pending"
		result.AgentInstruction = "The Workflow session was created. Reuse its session_id and idempotency_key with the same workflow.start arguments if binding needs a retry."
	}
	return c.finishStart(ctx, result, input.DriverSessionID)
}

func (c *Client) finishStart(ctx context.Context, result StartResult, driverID string) (StartResult, error) {
	if c.RequireHostBinding && (c.HostProvider == "codex" || c.HostProvider == "workbuddy") {
		if err := c.BindController(ctx, result.SessionID, driverID); err != nil {
			// The successful consume receipt is the retry identity even when
			// the separate host binding request failed.
			return result, nil
		}
	}
	state, err := c.State(ctx, result.SessionID)
	if err != nil {
		if c.RequireHostBinding {
			return result, nil
		}
		return StartResult{}, err
	}
	result.State = &state
	if c.RequireHostBinding {
		binding, _ := state.Control["binding"].(map[string]any)
		if binding["bound"] == true && binding["driver_session_id"] == driverID {
			result.BindingStatus = "confirmed"
			result.AgentInstruction = ""
		}
	}
	return result, nil
}

func (c *Client) Begin(ctx context.Context, input BeginInput) (BeginResult, error) {
	var err error
	ctx, err = c.executionContext(ctx)
	if err != nil {
		return BeginResult{}, err
	}
	state, err := c.State(ctx, input.SessionID)
	if err != nil {
		return BeginResult{}, err
	}

	if input.CommandID == "" {
		input.CommandID, err = newID("mcp-step-")
		if err != nil {
			return BeginResult{}, err
		}
	}
	if state.Control != nil {
		var grant struct {
			Receipt struct {
				ExecutionID string `json:"execution_id"`
			} `json:"receipt"`
		}
		if err := c.api.DoJSON(ctx, http.MethodPost, "/workflow-sessions/"+url.PathEscape(input.SessionID)+"/executions:begin", map[string]any{
			"command_id": input.CommandID, "step_id": input.StepID, "expected_state_version": state.StateVersion,
			"objective": input.Objective, "runtime_instruction": input.RuntimeInstruction, "retry_origin": input.RetryOrigin,
			"user_input": input.UserInput,
		}, &grant); err != nil {
			return BeginResult{}, err
		}
		return c.begin(ctx, input.SessionID, grant.Receipt.ExecutionID, false, input.CommandID)
	}
	command := map[string]any{
		"contract_version": contractVersion, "command_id": input.CommandID,
		"tool": "advance_step_and_hand_off", "session_id": input.SessionID,
		"expected_state_version": state.StateVersion, "retry_origin": input.RetryOrigin,
		"steps": []map[string]any{{"step_id": input.StepID, "objective": input.Objective, "user_input": input.UserInput, "runtime_instruction": input.RuntimeInstruction}},
	}
	var advanced struct {
		TaskID string `json:"task_id"`
		Tasks  []struct {
			StepID string `json:"step_id"`
			TaskID string `json:"task_id"`
		} `json:"tasks"`
	}
	if err := c.api.DoJSON(ctx, http.MethodPost, "/workflow-sessions/"+url.PathEscape(input.SessionID)+":advance-step-and-hand-off", command, &advanced); err != nil {
		return BeginResult{}, err
	}
	executionID := advanced.TaskID
	for _, task := range advanced.Tasks {
		if task.StepID == input.StepID {
			executionID = task.TaskID
			break
		}
	}
	if executionID == "" {
		return BeginResult{}, errors.New("LazyMind accepted the step but returned no execution_id")
	}
	return c.begin(ctx, input.SessionID, executionID, false, input.CommandID)
}

// Claim acquires a previously created recovery grant without advancing the graph again.
func (c *Client) Claim(ctx context.Context, input ResumeInput) (BeginResult, error) {
	return c.begin(ctx, input.SessionID, input.ExecutionID, false, "")
}

func (c *Client) Resume(ctx context.Context, input ResumeInput) (BeginResult, error) {
	return c.begin(ctx, input.SessionID, input.ExecutionID, true, "")
}

func (c *Client) begin(ctx context.Context, sessionID, executionID string, resume bool, claimID string) (BeginResult, error) {
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(executionID) == "" {
		return BeginResult{}, errors.New("session_id and execution_id are required")
	}
	var err error
	ctx, err = c.executionContext(ctx)
	if err != nil {
		return BeginResult{}, err
	}
	action := ":begin"
	if resume {
		action = ":resume"
	}
	payload := map[string]any{}
	if claimID != "" {
		payload["claim_id"] = claimID
	}
	var execution Execution
	if err := c.api.DoJSON(ctx, http.MethodPost, "/workflow-sessions/"+url.PathEscape(sessionID)+
		"/hosted-attempts/"+url.PathEscape(executionID)+action, payload, &execution); err != nil {
		return BeginResult{}, err
	}
	state, err := c.State(ctx, sessionID)
	if err == nil {
		c.trackStepLease(sessionID, execution)
	}
	return BeginResult{Execution: execution, State: state}, err
}

func (c *Client) Complete(ctx context.Context, input CompleteInput) (CompleteResult, error) {
	if strings.TrimSpace(input.SessionID) == "" || strings.TrimSpace(input.ExecutionID) == "" {
		return CompleteResult{}, errors.New("session_id and execution_id are required")
	}
	payload := map[string]any{
		"outcome": input.Outcome, "summary": input.Summary, "error_code": input.ErrorCode,
		"executor_ref": input.ExecutorRef, "execution_handle": input.ExecutionHandle,
	}
	var result CompleteResult
	var headers http.Header
	var evidenceError string
	if c.CollectHostEvidence != nil && input.Outcome == "succeeded" {
		evidence, collectedHeaders, err := c.CollectHostEvidence(ctx, input)
		if err != nil {
			evidenceError = "Native execution evidence could not be verified; independent acceptance must keep unproven execution requirements unknown. Check the paired host and use a fresh worker with the exact step contract."
		} else {
			payload["host_evidence"], headers = evidence, collectedHeaders
		}
	}
	err := c.api.DoJSONHeaders(ctx, http.MethodPost, "/workflow-sessions/"+url.PathEscape(input.SessionID)+
		"/hosted-attempts/"+url.PathEscape(input.ExecutionID)+":complete", payload, &result, headers)
	if err != nil {
		return CompleteResult{}, err
	}
	c.stopStepLease(input.SessionID, input.ExecutionID, input.ExecutionHandle)
	result.EvidenceUnavailable = evidenceError
	result.State, err = c.State(ctx, input.SessionID)
	if err != nil && result.Receipt != nil {
		// The terminal transaction succeeded. A read outage must not turn it into a failed tool.
		result.StateUnavailable = true
		result.StateError = err.Error()
		result.Control = nil
		result.State = Projection{SessionID: input.SessionID}
		result.State.AgentInstruction = "Completion was accepted. Read workflow.state to refresh the projection before further execution."
		return result, nil
	}
	if result.State.Control != nil {
		result.Control = result.State.Control
		result.StateUnavailable, result.StateError = false, ""
	}
	return result, err
}

func (c *Client) ListArtifacts(ctx context.Context, sessionID string) ([]Artifact, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, errors.New("session_id is required")
	}
	var result struct {
		Artifacts []Artifact `json:"artifacts"`
	}
	err := c.api.DoJSON(ctx, http.MethodGet, "/workflow-sessions/"+url.PathEscape(sessionID)+"/artifacts", nil, &result)
	return result.Artifacts, err
}

func (c *Client) GetArtifact(ctx context.Context, artifactID string) (Artifact, error) {
	if strings.TrimSpace(artifactID) == "" {
		return Artifact{}, errors.New("artifact_id is required")
	}
	var result Artifact
	err := c.api.DoJSON(ctx, http.MethodGet, "/workflow-artifacts/"+url.PathEscape(artifactID), nil, &result)
	return result, err
}

func AwaitingReview(state Projection) bool {
	return state.Control != nil && state.Control["protocol"] == ControlProtocol && state.Control["continuation"] == "awaiting_user"
}

func newID(prefix string) (string, error) {
	const maxLength = 36
	if len(prefix) >= maxLength {
		return "", errors.New("generated ID prefix must be shorter than 36 characters")
	}
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("generate idempotency key: %w", err)
	}
	encoded := hex.EncodeToString(buffer)
	if remaining := maxLength - len(prefix); len(encoded) > remaining {
		encoded = encoded[:remaining]
	}
	return prefix + encoded, nil
}

func sessionIDForKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return "mcp-" + hex.EncodeToString(sum[:16])
}

type PublishInput struct {
	SessionID       string `json:"session_id" jsonschema:"required,Workflow session identifier"`
	ExecutionID     string `json:"execution_id" jsonschema:"required,Execution identifier"`
	ExecutionHandle string `json:"execution_handle" jsonschema:"required,Unchanged execution handle from begin claim or resume"`
	Output          Output `json:"output" jsonschema:"required,One artifact to publish in the step contract's required order; use a stable positive seq per slot across calls"`
}

func (c *Client) Publish(ctx context.Context, input PublishInput, artifact map[string]any) (map[string]any, error) {
	if input.SessionID == "" || input.ExecutionID == "" || input.ExecutionHandle == "" {
		return nil, errors.New("session_id execution_id and execution_handle are required")
	}
	payload := map[string]any{"execution_handle": input.ExecutionHandle, "artifact": artifact}
	var result map[string]any
	err := c.api.DoJSON(ctx, http.MethodPost, "/workflow-sessions/"+url.PathEscape(input.SessionID)+"/hosted-attempts/"+url.PathEscape(input.ExecutionID)+"/artifacts", payload, &result)
	return result, err
}

func (c *Client) validateStartDriver(driverID string) error {
	synchronousBinding := c.RequireHostBinding && (c.HostProvider == "codex" || c.HostProvider == "workbuddy")
	dshBinding := c.RequireHostBinding && c.HostProvider == "deepseek-harness"
	if dshBinding && !dshSessionPattern.MatchString(driverID) {
		return errors.New("DeepSeek Harness must provide the issuing native session ID")
	}
	if synchronousBinding {
		if !codexThreadPattern.MatchString(driverID) {
			return errors.New("Native driver session UUID is missing; use verified host identity, never the Workflow session_id")
		}
		if c.BindController == nil {
			return errors.New("Workflow host pairing is not configured")
		}
	}
	return nil
}

func (c *Client) startOrigin(ctx context.Context, driverID string) StartOrigin {
	dshBinding := c.RequireHostBinding && c.HostProvider == "deepseek-harness"
	origin := c.origin
	useNativeOrigin := dshBinding || c.HostProvider == "workbuddy" && c.RequireHostBinding
	if useNativeOrigin {
		origin.ExternalRef = c.HostProvider + ":" + driverID
		origin.ConversationID = ""
	}
	if invocation, ok := coreapi.InvocationFromContext(ctx); ok {
		if !useNativeOrigin && strings.TrimSpace(origin.ExternalRef) == "" {
			origin.ExternalRef = strings.TrimSpace(invocation.ExternalRef)
		}
		// DSH keeps its native origin and the Core conversation from the verified invocation.
		if (dshBinding || !useNativeOrigin) && strings.TrimSpace(origin.ConversationID) == "" {
			origin.ConversationID = strings.TrimSpace(invocation.ConversationID)
		}
	}
	if origin.ExternalRef == "" && c.HostProvider == "codex" && c.RequireHostBinding {
		origin.ExternalRef = "codex:" + driverID
	}
	if origin.ExternalRef == "" {
		origin.ExternalRef = "mcp"
	}
	return origin
}
