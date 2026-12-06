// Package chat adapts Core conversation requests to the LazyMind chat stream.
package chat

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"lazymind/core/common/askuser"

	"lazymind/core/evolution"
	"lazymind/core/localworkspace"
	"lazymind/core/modelconfig"
)

const (
	streamChatPath = "/api/chat/stream"
	steerChatPath  = "/api/chat/steer"

	defaultDialTimeout = 10 * time.Second
	// defaultTotalTimeout bounds the whole upstream stream. auto-mode SubAgents block the
	// main SSE (with heartbeats) for long periods, so this must comfortably exceed the
	// longest expected SubAgent runtime. Override via LAZYMIND_CHAT_UPSTREAM_TIMEOUT_SEC.
	defaultTotalTimeout = 2 * time.Hour
	defaultTTFB         = 3 * time.Minute
	defaultSteerTimeout = 15 * time.Second
)

func upstreamTotalTimeout() time.Duration {
	if v := strings.TrimSpace(os.Getenv("LAZYMIND_CHAT_UPSTREAM_TIMEOUT_SEC")); v != "" {
		if secs, err := strconv.Atoi(v); err == nil && secs >= 0 {
			return time.Duration(secs) * time.Second
		}
	}
	return defaultTotalTimeout
}

type ChatMessage struct {
	Role              string           `json:"role"`
	Content           string           `json:"content"`
	HistorySeq        int              `json:"history_seq,omitempty"`
	CanonicalMessages []map[string]any `json:"canonical_messages,omitempty"`
}

type DatasetFilters struct {
	Subject     []string `json:"subject,omitempty"`
	DatasetIDs  []string `json:"kb_id,omitempty"`
	DocumentIDs []string `json:"doc_id,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Creators    []string `json:"creator,omitempty"`
}

type LazyChatRequest struct {
	Message          ChatMessageOptions              `json:"message"`
	Conversation     ChatConversationOptions         `json:"conversation"`
	Retrieval        ChatRetrievalOptions            `json:"retrieval,omitempty"`
	Runtime          ChatRuntimeOptions              `json:"runtime,omitempty"`
	Personalization  ChatPersonalizationOptions      `json:"personalization,omitempty"`
	Agent            ChatAgentOptions                `json:"agent,omitempty"`
	Workflow         ChatWorkflowOptions             `json:"workflow,omitempty"`
	ModelContext     map[string]any                  `json:"model_context,omitempty"`
	LocalRuntime     bool                            `json:"local_runtime"`
	WorkspaceContext *localworkspace.ContextSnapshot `json:"workspace_context,omitempty"`
	DocumentContext  map[string]any                  `json:"document_context,omitempty"`

	ExplicitResources ExplicitResourceBindings `json:"explicit_resource_bindings,omitempty"`
}

type ExplicitResourceBindings struct {
	SkillNames       []string            `json:"skill_names,omitempty"`
	KnowledgeBaseIDs []string            `json:"knowledge_base_ids,omitempty"`
	WorkflowRefs     []string            `json:"workflow_refs,omitempty"`
	Mentions         []map[string]string `json:"mentions,omitempty"`
}

type ChatMessageOptions struct {
	Query          string              `json:"query"`
	UserQuery      string              `json:"user_query,omitempty"`
	History        []ChatMessage       `json:"history,omitempty"`
	Files          map[string][]string `json:"files,omitempty"`
	CurrentTurnSeq int                 `json:"current_turn_seq,omitempty"`
}

type ChatConversationOptions struct {
	AgentProfile   string         `json:"agent_profile,omitempty"`
	SessionID      string         `json:"session_id"`
	RunID          string         `json:"run_id"`
	HistoryID      string         `json:"history_id,omitempty"`
	ConversationID string         `json:"conversation_id,omitempty"`
	UserID         string         `json:"user_id"`
	Mode           string         `json:"mode,omitempty"`
	Surface        string         `json:"surface,omitempty"`
	IntentContext  map[string]any `json:"intent_context,omitempty"`
}

type ChatRetrievalOptions struct {
	Filters   *DatasetFilters `json:"filters,omitempty"`
	Databases []any           `json:"databases,omitempty"`
	Dataset   string          `json:"dataset,omitempty"`
}

type ChatRuntimeOptions struct {
	ModelFallbackInitialSwitch    *chatFallbackInitialSwitch       `json:"model_fallback_initial_switch,omitempty"`
	ModelFallbackCurrentID        string                           `json:"model_fallback_current_id,omitempty"`
	ModelFallbackCandidates       []modelconfig.ChatModelCandidate `json:"model_fallback_candidates,omitempty"`
	ToolPolicy                    string                           `json:"tool_policy,omitempty"`
	SourceReference               string                           `json:"source_reference,omitempty"`
	Debug                         bool                             `json:"debug,omitempty"`
	Reasoning                     bool                             `json:"reasoning"`
	ThinkingDepth                 string                           `json:"thinking_depth,omitempty"`
	Priority                      *int                             `json:"priority,omitempty"`
	Trace                         bool                             `json:"trace,omitempty"`
	EnvironmentContext            map[string]any                   `json:"environment_context,omitempty"`
	LLMConfig                     map[string]any                   `json:"llm_config,omitempty"`
	OCRConfig                     map[string]any                   `json:"ocr_config,omitempty"`
	ToolConfig                    map[string]any                   `json:"tool_config,omitempty"`
	MCPConfig                     []any                            `json:"mcp_config,omitempty"`
	MCPCapabilities               []any                            `json:"mcp_capabilities,omitempty"`
	SystemMCPConfig               []any                            `json:"system_mcp_config,omitempty"`
	ContextUsagePreview           bool                             `json:"context_usage_preview,omitempty"`
	ContextPromptExport           bool                             `json:"context_prompt_export,omitempty"`
	ContextPreviewAllowLLMRouting bool                             `json:"context_preview_allow_llm_routing,omitempty"`
	SkipSensitiveFilter           bool                             `json:"skip_sensitive_filter,omitempty"`
	MailDraftConfirmID            string                           `json:"mail_draft_confirm_id,omitempty"`
	MailDraftConfirmRevision      int                              `json:"mail_draft_confirm_revision,omitempty"`
	MailDraftPatch                map[string]any                   `json:"mail_draft_patch,omitempty"`
	MailMailboxConfirm            string                           `json:"mail_mailbox_confirm,omitempty"`
	MailMailboxConfirmDraftID     string                           `json:"mail_mailbox_confirm_draft_id,omitempty"`
	UserEnvVars                   map[string]string                `json:"user_env_vars,omitempty"`
}

type ChatPersonalizationOptions struct {
	UseMemory bool `json:"use_memory"`
}

type ChatAgentOptions struct {
	DocumentDirectoriesGeneration int64                   `json:"document_directories_generation"`
	DocumentDirectoriesEnabled    *bool                   `json:"document_directories_enabled,omitempty"`
	EnableToolRetrieval           bool                    `json:"enable_tool_retrieval"`
	DisabledTools                 []string                `json:"disabled_tools,omitempty"`
	AvailableSkills               []string                `json:"available_skills,omitempty"`
	SearchableSkills              []string                `json:"searchable_skills,omitempty"`
	ExcludedSkills                []string                `json:"excluded_skills,omitempty"`
	LoadedSkills                  []evolution.LoadedSkill `json:"loaded_skills,omitempty"`
	HasSubagents                  bool                    `json:"has_subagents"`
	EnableSubagent                *bool                   `json:"enable_subagent,omitempty"`
}

type ChatWorkflowOptions struct {
	Clarification            map[string]any   `json:"clarification,omitempty"`
	EnableWorkflow           *bool            `json:"enable_workflow,omitempty"`
	WorkflowContext          map[string]any   `json:"workflow_context,omitempty"`
	Catalog                  []map[string]any `json:"catalog,omitempty"`
	DisabledBuiltinWorkflows []string         `json:"disabled_builtin_workflows,omitempty"`
	AllowedWorkflowRefs      []string         `json:"allowed_workflow_refs,omitempty"`
	Activations              []map[string]any `json:"activations,omitempty"`
}

// LazyChatData text data text。
type LazyChatData struct {
	CanonicalMessages        []map[string]any               `json:"canonical_messages,omitempty"`
	SteeringApplied          []steeringApplied              `json:"steering_applied,omitempty"`
	ModelOutput              *ChatModelOutput               `json:"model_output,omitempty"`
	Text                     string                         `json:"text"`
	Sources                  []any                          `json:"sources"`
	Status                   string                         `json:"status"`
	ReasoningText            string                         `json:"think"`
	TaskCreated              *TaskCreatedEvent              `json:"task_created,omitempty"`
	ExportSnapshot           *ChatExportSnapshot            `json:"export_snapshot,omitempty"`
	KnowledgeOperationResult map[string]any                 `json:"knowledge_operation_result,omitempty"`
	ArtifactCreated          *ArtifactCreatedEvent          `json:"artifact_created,omitempty"`
	AskPending               *AskPendingEvent               `json:"ask_pending,omitempty"`
	ToolLimitPending         *ToolLimitPendingEvent         `json:"tool_limit_pending,omitempty"`
	IntentUpdated            *IntentUpdatedEvent            `json:"intent_updated,omitempty"`
	WorkflowPreflightUpdated *WorkflowPreflightUpdatedEvent `json:"workflow_preflight_updated,omitempty"`
	ModelContextUpdated      *ModelContextUpdatedEvent      `json:"model_context_updated,omitempty"`
	CapabilityDependency     map[string]any                 `json:"capability_dependency,omitempty"`
	ToolConfiguration        map[string]any                 `json:"tool_configuration,omitempty"`
	Heartbeat                bool                           `json:"heartbeat,omitempty"`
	ToolCallTurns            int64                          `json:"tool_call_turns"`
	RuntimeEvent             *ChatRuntimeEvent              `json:"runtime_event,omitempty"`
	PerformanceMetrics       *RunPerformanceMetrics         `json:"performance_metrics,omitempty"`
}

// TaskCreatedEvent is emitted by create_subagent (via translator) on the main SSE.
// seq_in_conversation is NOT included; Go allocates it when creating the record.
type TaskCreatedEvent struct {
	TaskID      string         `json:"task_id"`
	Title       string         `json:"title"`
	AgentType   string         `json:"agent_type"`
	Mode        string         `json:"mode"`
	Objective   string         `json:"objective"`
	Params      map[string]any `json:"params,omitempty"`
	InputSlots  []string       `json:"input_slots"`
	OutputSlots []string       `json:"output_slots"`
	Tools       []string       `json:"tools,omitempty"`
	Resume      bool           `json:"resume,omitempty"`
}

// ArtifactCreatedEvent is emitted by the main Agent's artifact tools.
// Core binds new artifacts to the request and keeps an existing artifact's history on replacement.
type ArtifactCreatedEvent struct {
	ArtifactID      string          `json:"artifact_id"`
	Filename        string          `json:"filename"`
	ContentType     string          `json:"content_type"`
	Value           json.RawMessage `json:"value"`
	Caption         *string         `json:"caption,omitempty"`
	SchemaVersion   int             `json:"schema_version,omitempty"`
	LogicalKey      string          `json:"logical_key,omitempty"`
	IdempotencyKey  string          `json:"idempotency_key,omitempty"`
	ChangeSummary   string          `json:"change_summary,omitempty"`
	ContentHash     string          `json:"content_hash,omitempty"`
	Size            int64           `json:"size,omitempty"`
	Publication     string          `json:"publication,omitempty"`
	ReplaceExisting bool            `json:"replace_existing,omitempty"`
}

// AskQuestion is a single question within an AskPendingEvent.
// type is one of "boolean", "single", "multiple", "text".
type AskQuestion = askuser.Question

// AskPendingEvent is emitted by ask_user (via _write_agent_data) on the main SSE stream.
// The frontend renders a clarification UI; the user's answers are sent as plain text
// in the next chat turn's query — no special ask_response parameter is needed.
type AskPendingEvent struct {
	OriginalRequest            string                     `json:"original_request,omitempty"`
	Workflow                   map[string]string          `json:"workflow,omitempty"`
	KnowledgeManagementPreview map[string]any             `json:"knowledge_management_preview,omitempty"`
	KnowledgeManagement        map[string]string          `json:"knowledge_management,omitempty"`
	AskID                      string                     `json:"ask_id"`
	Questions                  []AskQuestion              `json:"questions"`
	Title                      string                     `json:"title,omitempty"`
	Description                string                     `json:"description,omitempty"`
	MailDraft                  map[string]any             `json:"mail_draft,omitempty"`
	MailDrafts                 []map[string]any           `json:"mail_drafts,omitempty"`
	MailDraftOnly              *bool                      `json:"mail_draft_only,omitempty"`
	ReviewHook                 map[string]any             `json:"review_hook,omitempty"`
	UserEnvDelete              *UserEnvDeleteConfirmation `json:"user_env_delete,omitempty"`
	EnvInput                   *EnvironmentInputRequest   `json:"env_input,omitempty"`
	SkillAmbiguity             *SkillAmbiguitySelection   `json:"skill_ambiguity,omitempty"`
}

// EnvironmentInputRequest contains metadata only; values use a dedicated authenticated API.
type EnvironmentInputRequest struct {
	Name              string     `json:"name"`
	Scope             string     `json:"scope"`
	ID                string     `json:"id,omitempty"`
	ExpectedUpdatedAt *time.Time `json:"expected_updated_at,omitempty"`
	Description       *string    `json:"description,omitempty"`
	Enabled           *bool      `json:"enabled,omitempty"`
}

type UserEnvDeleteConfirmation struct {
	ID                string    `json:"id"`
	Name              string    `json:"name"`
	ExpectedUpdatedAt time.Time `json:"expected_updated_at"`
}

type SkillAmbiguitySelection struct {
	RequestedName string   `json:"requested_name"`
	Candidates    []string `json:"candidates"`
	OriginalQuery string   `json:"original_query"`
}

type ToolLimitPendingEvent struct {
	DecisionID        string  `json:"decision_id"`
	UsedRounds        int     `json:"used_rounds"`
	RoundLimit        int     `json:"round_limit"`
	ExpandedMaxRounds int     `json:"expanded_max_rounds"`
	TimeoutSeconds    float64 `json:"timeout_seconds"`
}

// IntentUpdatedEvent is emitted by intentwrite (via _write_agent_data) on the main SSE stream.
// Go writes the intent to DB and pushes an intent_updated convEvent so the frontend refreshes
// the session immediately without requiring a manual page reload.
type IntentUpdatedEvent struct {
	// Empty means the original answer; nil preserves legacy unsegmented events.
	SteeringSegmentID *string           `json:"steering_segment_id,omitempty"`
	RunID             string            `json:"run_id,omitempty"`
	SessionID         string            `json:"session_id,omitempty"`
	Scope             string            `json:"scope"`
	Operations        []IntentOperation `json:"operations,omitempty"`
	StepID            string            `json:"step_id,omitempty"`
	IntentContext     map[string]any    `json:"intent_context,omitempty"`
}

type IntentOperation struct {
	Op       string `json:"op"`
	Field    string `json:"field"`
	Value    string `json:"value"`
	Evidence string `json:"evidence"`
}

// WorkflowPreflightUpdatedEvent persists a side-effect-free trigger decision on the conversation.
type WorkflowPreflightUpdatedEvent struct {
	Clear    bool           `json:"clear"`
	Snapshot map[string]any `json:"snapshot,omitempty"`
}

// ModelContextUpdatedEvent persists dual-track compression state on the conversation.
// summary_text and covered_through_seq must be applied together (atomic ext write).
type ModelContextUpdatedEvent struct {
	SummaryText       string          `json:"summary_text"`
	CoveredThroughSeq int             `json:"covered_through_seq"`
	Version           int             `json:"version,omitempty"`
	ActiveSkills      json.RawMessage `json:"active_skills,omitempty"`
	ArtifactCoords    json.RawMessage `json:"artifact_coords,omitempty"`
	SpillPaths        json.RawMessage `json:"spill_paths,omitempty"`
	CitationMap       json.RawMessage `json:"citation_map,omitempty"`
	TaskGoal          json.RawMessage `json:"task_goal,omitempty"`
	KeyInstructions   json.RawMessage `json:"key_instructions,omitempty"`
	HardConstraints   json.RawMessage `json:"hard_constraints,omitempty"`
}

// LazyChatResponse is one line emitted by the algorithm chat stream.

type LazyChatResponse struct {
	Code int          `json:"code"`
	Msg  string       `json:"msg"`
	Data LazyChatData `json:"data"`
	Cost float64      `json:"cost"`
}

// LazyStreamData text /api/chat_stream text。
type LazyStreamData struct {
	Resp    *LazyChatResponse
	Err     error
	ErrKind lazyStreamErrorKind
}

type lazyStreamErrorKind uint8

const (
	lazyStreamErrorProtocol lazyStreamErrorKind = iota + 1
	lazyStreamErrorTransport
)

// ChatService owns the algorithm chat-stream connection.
type ChatService struct {
	baseURL       string
	streamChatURL string
	client        *http.Client
}

type LazyChatSteerRequest struct {
	AlgorithmID    string `json:"algorithm_id,omitempty"`
	ConversationID string `json:"conversation_id"`
	RunID          string `json:"run_id"`
	SteerID        string `json:"steer_id"`
	Input          string `json:"input"`
}

type LazyChatSteerResponse struct {
	Accepted bool   `json:"accepted"`
	SteerID  string `json:"steer_id,omitempty"`
	Code     string `json:"code,omitempty"`
	Message  string `json:"message,omitempty"`
}

// NewChatServiceWithEndpoint Createtext endpoint text ChatService，endpoint text http://host:port。
func NewChatServiceWithEndpoint(endpoint string) *ChatService {
	endpoint = strings.TrimRight(endpoint, "/")
	if endpoint == "" {
		panic("invalid chat endpoint")
	}
	dialTimeout := defaultDialTimeout
	totalTimeout := upstreamTotalTimeout()
	ttfb := defaultTTFB

	client := &http.Client{
		Transport: &http.Transport{
			Proxy: http.ProxyFromEnvironment,
			DialContext: (&net.Dialer{
				Timeout:   dialTimeout,
				KeepAlive: 5 * time.Minute,
			}).DialContext,
			ForceAttemptHTTP2:     false,
			MaxIdleConns:          10,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   10 * time.Second,
			ExpectContinueTimeout: 1 * time.Second,
			ResponseHeaderTimeout: ttfb,
		},
		Timeout: totalTimeout,
	}
	return &ChatService{
		baseURL:       endpoint,
		streamChatURL: endpoint + streamChatPath,
		client:        client,
	}
}

// StreamChat text /api/chat_stream，text channel；ctx Unsettext channel text。
func (c *ChatService) StreamChat(ctx context.Context, req *LazyChatRequest) (<-chan *LazyStreamData, string, error) {
	bodyBytes, err := json.Marshal(req)
	if err != nil {
		return nil, "", err
	}
	fmt.Printf(
		"[Core] [CHAT_UPSTREAM_REQUEST] [stream=true] [url=%s] [session_id=%s] [user_id=%s] [reasoning=%v] [%s]\n",
		c.streamChatURL, req.Conversation.SessionID, req.Conversation.UserID, req.Runtime.Reasoning,
		modelconfig.SummarizeLLMConfigForLog(req.Runtime.LLMConfig),
	)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.streamChatURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, "", err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if req.Conversation.AgentProfile == topicExplainerProfile {
		setChatInternalToken(httpReq)
	}

	resp, err := c.client.Do(httpReq)
	if err != nil {
		fmt.Println("[Core] [CHAT_UPSTREAM_FAILED] url=", c.streamChatURL, " err=", err)
		return nil, "", err
	}
	fmt.Println("[Core] [CHAT_UPSTREAM_RESPONSE] url=", c.streamChatURL, " status=", resp.StatusCode)
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, "", errors.New("upstream /api/chat_stream returned non-200")
	}

	return lazyStreamHandler(ctx, resp), strings.TrimSpace(resp.Header.Get("X-Algorithm-Id")), nil
}

// SteerChat delivers input to the exact algorithm instance that owns an active
// run. A successful HTTP response means the runtime owns the input, not that a
// model has already consumed it.
func (c *ChatService) SteerChat(ctx context.Context, req LazyChatSteerRequest) (*LazyChatSteerResponse, int, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, 0, err
	}
	steerCtx, cancel := context.WithTimeout(ctx, defaultSteerTimeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(steerCtx, http.MethodPost, c.baseURL+steerChatPath, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	setChatInternalToken(httpReq)
	resp, err := c.client.Do(httpReq)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	var result LazyChatSteerResponse
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil, resp.StatusCode, err
	}
	return &result, resp.StatusCode, nil
}

func setChatInternalToken(req *http.Request) {
	if token := strings.TrimSpace(os.Getenv("LAZYMIND_AUTH_SERVICE_INTERNAL_TOKEN")); token != "" {
		req.Header.Set("X-LazyMind-Internal-Token", token)
	}
}

func lazyStreamHandler(ctx context.Context, resp *http.Response) <-chan *LazyStreamData {
	scanner := bufio.NewScanner(resp.Body)
	dataChan := make(chan *LazyStreamData)
	go func() {
		defer func() {
			close(dataChan)
			_ = resp.Body.Close()
		}()
		stopClose := context.AfterFunc(ctx, func() { _ = resp.Body.Close() })
		defer stopClose()
		var chunks streamChunkDecoder
		// text
		scanner.Buffer(nil, 512*1024)
		for scanner.Scan() && ctx.Err() == nil {
			text := strings.TrimSpace(scanner.Text())
			if text == "" {
				continue
			}
			frame, chunkErr := chunks.accept([]byte(text))
			if chunkErr != nil {
				select {
				case dataChan <- &LazyStreamData{Err: chunkErr, ErrKind: lazyStreamErrorProtocol}:
				case <-ctx.Done():
				}
				return
			}
			if frame == nil {
				continue
			}
			data := &LazyStreamData{}
			var streamResp LazyChatResponse
			if err := json.Unmarshal(frame, &streamResp); err != nil {
				data.Err = fmt.Errorf("invalid algorithm stream frame: %w", err)
				data.ErrKind = lazyStreamErrorProtocol
			} else {
				data.Resp = &streamResp
			}
			select {
			case dataChan <- data:
			case <-ctx.Done():
				return
			}
		}
		if chunks.id != "" && scanner.Err() == nil && ctx.Err() == nil {
			select {
			case dataChan <- &LazyStreamData{Err: fmt.Errorf("incomplete algorithm chunked message"), ErrKind: lazyStreamErrorProtocol}:
			case <-ctx.Done():
			}
		}
		if err := scanner.Err(); err != nil && ctx.Err() == nil {
			select {
			case dataChan <- &LazyStreamData{Err: fmt.Errorf("read algorithm stream: %w", err), ErrKind: lazyStreamErrorTransport}:
			case <-ctx.Done():
			}
		}
	}()
	return dataChan
}

// UpstreamStreamChunk text ChatConversations text，text LazyChatResponse.Data。
type UpstreamStreamChunk struct {
	CanonicalMessages        []map[string]any               `json:"canonical_messages,omitempty"`
	SteeringApplied          []steeringApplied              `json:"steering_applied,omitempty"`
	ModelOutput              *ChatModelOutput               `json:"model_output,omitempty"`
	Text                     string                         `json:"text"`
	Think                    string                         `json:"think"`
	Status                   string                         `json:"status"`
	Sources                  []any                          `json:"sources"`
	ReasoningText            string                         `json:"reasoning_text"` // text think
	TaskCreated              *TaskCreatedEvent              `json:"task_created,omitempty"`
	ExportSnapshot           *ChatExportSnapshot            `json:"export_snapshot,omitempty"`
	KnowledgeOperationResult map[string]any                 `json:"knowledge_operation_result,omitempty"`
	ArtifactCreated          *ArtifactCreatedEvent          `json:"artifact_created,omitempty"`
	AskPending               *AskPendingEvent               `json:"ask_pending,omitempty"`
	ToolLimitPending         *ToolLimitPendingEvent         `json:"tool_limit_pending,omitempty"`
	IntentUpdated            *IntentUpdatedEvent            `json:"intent_updated,omitempty"`
	WorkflowPreflightUpdated *WorkflowPreflightUpdatedEvent `json:"workflow_preflight_updated,omitempty"`
	ModelContextUpdated      *ModelContextUpdatedEvent      `json:"model_context_updated,omitempty"`
	CapabilityDependency     map[string]any                 `json:"capability_dependency,omitempty"`
	ToolConfiguration        map[string]any                 `json:"tool_configuration,omitempty"`
	Heartbeat                bool                           `json:"heartbeat,omitempty"`
	ToolCallTurns            int64                          `json:"tool_call_turns"`
	ExternalEventSequence    int64                          `json:"external_event_sequence,omitempty"`
	Execution                *externalExecutionProjection   `json:"execution,omitempty"`
	RuntimeEvent             *ChatRuntimeEvent              `json:"runtime_event,omitempty"`
	PerformanceMetrics       *RunPerformanceMetrics         `json:"performance_metrics,omitempty"`
	Err                      error                          `json:"-"`
	ErrKind                  UpstreamStreamErrorKind        `json:"-"`
}

type UpstreamStreamErrorKind string

const (
	UpstreamStreamErrorTransport       UpstreamStreamErrorKind = "transport_error"
	UpstreamStreamErrorProtocol        UpstreamStreamErrorKind = "protocol_error"
	UpstreamStreamErrorMissingTerminal UpstreamStreamErrorKind = "missing_run_terminal"
)

type upstreamStreamLine struct {
	Code int                 `json:"code"`
	Msg  string              `json:"msg"`
	Data UpstreamStreamChunk `json:"data"`
}

func buildLazyChatRequest(body map[string]any) *LazyChatRequest {
	req := &LazyChatRequest{
		Runtime: ChatRuntimeOptions{
			Reasoning: true,
		},
		Personalization: ChatPersonalizationOptions{
			UseMemory: true,
		},
	}
	if q, ok := body["query"].(string); ok {
		req.Message.Query = q
	}
	if q, ok := body["user_query"].(string); ok {
		req.Message.UserQuery = q
	}
	if context, ok := body["document_context"].(map[string]any); ok {
		req.DocumentContext = context
	}
	req.Conversation.AgentProfile, _ = body["agent_profile"].(string)
	if s, ok := body["session_id"].(string); ok {
		req.Conversation.SessionID = s
	}
	if surface, ok := body["surface"].(string); ok {
		req.Conversation.Surface = strings.TrimSpace(surface)
	}
	if runID, ok := body["run_id"].(string); ok {
		req.Conversation.RunID = strings.TrimSpace(runID)
	}
	if historyID, ok := body["history_id"].(string); ok {
		req.Conversation.HistoryID = strings.TrimSpace(historyID)
	}
	req.Message.History = chatMessagesFromAny(body["history"])
	req.Message.Files = filesMapFromAny(body["files"])
	req.Retrieval.Filters = datasetFiltersFromAny(body["filters"])
	if reasoning, ok := body["reasoning"].(bool); ok {
		req.Runtime.Reasoning = reasoning
	}
	if depth, ok := body["thinking_depth"].(string); ok {
		depth = strings.ToLower(strings.TrimSpace(depth))
		if depth == "low" || depth == "medium" || depth == "high" || depth == "max" {
			req.Runtime.ThinkingDepth = depth
		}
	}
	if databases, ok := body["databases"].([]any); ok {
		req.Retrieval.Databases = databases
	}
	if dataset, ok := body["dataset"].(string); ok {
		req.Retrieval.Dataset = strings.TrimSpace(dataset)
	}
	req.LocalRuntime = localworkspace.Enabled()
	req.WorkspaceContext = localworkspace.SnapshotFromMetadata(body["workspace_context"])
	req.Agent.DisabledTools = stringSlice(body["disabled_tools"])
	req.Agent.AvailableSkills = stringSlice(body["available_skills"])
	req.Agent.SearchableSkills = stringSlice(body["searchable_skills"])
	req.Agent.ExcludedSkills = stringSlice(body["excluded_skills"])
	if loaded, ok := body["loaded_skills"].([]evolution.LoadedSkill); ok {
		req.Agent.LoadedSkills = loaded
	}
	if useMemory, ok := body["use_memory"].(bool); ok {
		req.Personalization.UseMemory = useMemory
	}
	if environmentContext, ok := body["environment_context"].(map[string]any); ok {
		req.Runtime.EnvironmentContext = environmentContext
	}
	if toolPolicy, ok := body["tool_policy"].(string); ok {
		req.Runtime.ToolPolicy = toolPolicy
	}
	if sourceReference, ok := body["source_reference"].(string); ok {
		req.Runtime.SourceReference = sourceReference
	}
	if userID, ok := body["user_id"].(string); ok {
		req.Conversation.UserID = strings.TrimSpace(userID)
	}
	if mode, ok := body["mode"].(string); ok {
		req.Conversation.Mode = strings.TrimSpace(mode)
	}
	if hasSubagents, ok := body["has_subagents"].(bool); ok {
		req.Agent.HasSubagents = hasSubagents
	}
	if convID, ok := body["conversation_id"].(string); ok {
		req.Conversation.ConversationID = strings.TrimSpace(convID)
	}
	if intentContext, ok := body["intent_context"].(map[string]any); ok {
		req.Conversation.IntentContext = intentContext
	}
	if debug, ok := body["debug"].(bool); ok {
		req.Runtime.Debug = debug
	}
	if priority, ok := body["priority"]; ok {
		req.Runtime.Priority = intPointerFromAny(priority)
	}
	if trace, ok := body["trace"].(bool); ok {
		req.Runtime.Trace = trace
	}
	if preview, ok := body["context_usage_preview"].(bool); ok {
		req.Runtime.ContextUsagePreview = preview
	}
	if export, ok := body["context_prompt_export"].(bool); ok {
		req.Runtime.ContextPromptExport = export
	}
	if allow, ok := body["context_preview_allow_llm_routing"].(bool); ok {
		req.Runtime.ContextPreviewAllowLLMRouting = allow
	}
	if skip, ok := body["skip_sensitive_filter"].(bool); ok {
		req.Runtime.SkipSensitiveFilter = skip
	}
	if draftID, ok := body["mail_draft_confirm_id"].(string); ok {
		req.Runtime.MailDraftConfirmID = strings.TrimSpace(draftID)
	}
	if revision := mailDraftConfirmRevision(body["mail_draft_confirm_revision"]); revision > 0 {
		req.Runtime.MailDraftConfirmRevision = revision
	}
	if patch, ok := body["mail_draft_patch"].(map[string]any); ok && len(patch) > 0 {
		req.Runtime.MailDraftPatch = patch
	}
	if mailbox, ok := body["mail_mailbox_confirm"].(string); ok {
		req.Runtime.MailMailboxConfirm = strings.TrimSpace(mailbox)
	}
	if draftID, ok := body["mail_mailbox_confirm_draft_id"].(string); ok {
		req.Runtime.MailMailboxConfirmDraftID = strings.TrimSpace(draftID)
	}
	if envVars, ok := body["user_env_vars"].(map[string]string); ok {
		req.Runtime.UserEnvVars = envVars
	} else if envVarsAny, ok := body["user_env_vars"].(map[string]any); ok {
		envVars := make(map[string]string, len(envVarsAny))
		for key, value := range envVarsAny {
			if name := strings.TrimSpace(key); name != "" {
				envVars[name] = fmt.Sprint(value)
			}
		}
		if len(envVars) > 0 {
			req.Runtime.UserEnvVars = envVars
		}
	}
	if fallback, ok := body[chatModelFallbackBodyKey].(*chatFallbackState); ok {
		req.Runtime.ModelFallbackInitialSwitch = fallback.initialSwitch
		req.Runtime.ModelFallbackCurrentID = fallback.currentID
		req.Runtime.ModelFallbackCandidates = fallback.candidates
	}
	if llmConfig, ok := body["llm_config"].(map[string]any); ok {
		req.Runtime.LLMConfig = llmConfig
	}
	if ocrConfig, ok := body["ocr_config"].(map[string]any); ok {
		req.Runtime.OCRConfig = ocrConfig
	}
	if toolConfig, ok := body["tool_config"].(map[string]string); ok {
		tc := make(map[string]any, len(toolConfig))
		for k, v := range toolConfig {
			if value := normalizeToolConfigValue(v); value != nil {
				tc[k] = value
			}
		}
		if len(tc) > 0 {
			req.Runtime.ToolConfig = tc
		}
	} else if toolConfigAny, ok := body["tool_config"].(map[string]any); ok {
		tc := make(map[string]any, len(toolConfigAny))
		for k, v := range toolConfigAny {
			if value := normalizeToolConfigValue(v); value != nil {
				tc[k] = value
			} else if values, ok := v.([]any); ok {
				keys := make([]string, 0, len(values))
				for _, value := range values {
					if s, ok := value.(string); ok && strings.TrimSpace(s) != "" {
						keys = append(keys, strings.TrimSpace(s))
					}
				}
				if len(keys) > 0 {
					tc[k] = keys
				}
			}
		}
		if len(tc) > 0 {
			req.Runtime.ToolConfig = tc
		}
	}
	if capabilities, ok := body["mcp_capabilities"].([]any); ok {
		req.Runtime.MCPCapabilities = capabilities
	}
	if mcpConfig, ok := body["mcp_config"].([]any); ok {
		req.Runtime.MCPConfig = mcpConfig
	} else if mcpConfigAny, ok := body["mcp_config"].([]map[string]any); ok {
		req.Runtime.MCPConfig = make([]any, 0, len(mcpConfigAny))
		for _, item := range mcpConfigAny {
			req.Runtime.MCPConfig = append(req.Runtime.MCPConfig, item)
		}
	}
	if systemMCPConfig, ok := body["system_mcp_config"].([]any); ok {
		req.Runtime.SystemMCPConfig = systemMCPConfig
	} else if systemMCPConfigAny, ok := body["system_mcp_config"].([]map[string]any); ok {
		req.Runtime.SystemMCPConfig = make([]any, 0, len(systemMCPConfigAny))
		for _, item := range systemMCPConfigAny {
			req.Runtime.SystemMCPConfig = append(req.Runtime.SystemMCPConfig, item)
		}
	}
	if workflowContext, ok := body["workflow_context"].(map[string]any); ok && len(workflowContext) > 0 {
		req.Workflow.WorkflowContext = workflowContext
	}
	if clarification, ok := body["workflow_clarification"].(map[string]any); ok {
		req.Workflow.Clarification = clarification
	}
	if catalog, ok := body["workflow_catalog"].([]map[string]any); ok {
		req.Workflow.Catalog = catalog
	}
	if ids, ok := body["disabled_builtin_workflows"].([]string); ok {
		req.Workflow.DisabledBuiltinWorkflows = ids
	}
	if refs, ok := body["allowed_workflow_refs"].([]string); ok {
		req.Workflow.AllowedWorkflowRefs = refs
	}
	if activations, ok := body["workflow_activations"].([]map[string]any); ok {
		req.Workflow.Activations = activations
	}
	if bindings, ok := body["explicit_resource_bindings"].(map[string]any); ok {
		req.ExplicitResources = ExplicitResourceBindings{
			SkillNames:       stringSlice(bindings["skill_names"]),
			KnowledgeBaseIDs: stringSlice(bindings["knowledge_base_ids"]),
			WorkflowRefs:     stringSlice(bindings["workflow_refs"]),
			Mentions:         stringMapSlice(bindings["mentions"]),
		}
	}
	if modelContext, ok := body["model_context"].(map[string]any); ok && len(modelContext) > 0 {
		req.ModelContext = modelContext
	}
	// current_turn_seq is an int in the body map. JSON numbers decode as float64.
	switch v := body["current_turn_seq"].(type) {
	case int:
		req.Message.CurrentTurnSeq = v
	case int64:
		req.Message.CurrentTurnSeq = int(v)
	case float64:
		req.Message.CurrentTurnSeq = int(v)
	}
	if v, ok := body["enable_workflow"].(bool); ok {
		req.Workflow.EnableWorkflow = &v
	}
	req.Agent.DocumentDirectoriesGeneration, _ = body["document_directories_generation"].(int64)
	if v, ok := body["document_directories_enabled"].(bool); ok {
		req.Agent.DocumentDirectoriesEnabled = &v
	}
	req.Agent.EnableToolRetrieval, _ = body["enable_tool_retrieval"].(bool)
	if v, ok := body["enable_subagent"].(bool); ok {
		req.Agent.EnableSubagent = &v
	}
	return req
}

func intPointerFromAny(v any) *int {
	switch value := v.(type) {
	case int:
		return &value
	case int64:
		converted := int(value)
		return &converted
	case float64:
		converted := int(value)
		return &converted
	default:
		return nil
	}
}

func chatMessagesFromAny(v any) []ChatMessage {
	raw, ok := v.([]map[string]string)
	if ok {
		messages := make([]ChatMessage, 0, len(raw))
		for _, h := range raw {
			messages = append(messages, ChatMessage{Role: h["role"], Content: h["content"]})
		}
		return messages
	}

	rawAny, ok := v.([]any)
	if !ok {
		// Also accept []map[string]any from buildChatRequestBody.
		if typed, ok := v.([]map[string]any); ok {
			messages := make([]ChatMessage, 0, len(typed))
			for _, m := range typed {
				messages = append(messages, chatMessageFromMap(m))
			}
			if len(messages) == 0 {
				return nil
			}
			return messages
		}
		return nil
	}
	messages := make([]ChatMessage, 0, len(rawAny))
	for _, item := range rawAny {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		messages = append(messages, chatMessageFromMap(m))
	}
	if len(messages) == 0 {
		return nil
	}
	return messages
}

func chatMessageFromMap(m map[string]any) ChatMessage {
	role, _ := m["role"].(string)
	content, _ := m["content"].(string)
	msg := ChatMessage{Role: role, Content: content}
	switch canonical := m["canonical_messages"].(type) {
	case []map[string]any:
		msg.CanonicalMessages = canonical
	case []any:
		for _, entry := range canonical {
			if message, ok := entry.(map[string]any); ok {
				msg.CanonicalMessages = append(msg.CanonicalMessages, message)
			}
		}
	}
	switch seq := m["history_seq"].(type) {
	case int:
		msg.HistorySeq = seq
	case int32:
		msg.HistorySeq = int(seq)
	case int64:
		msg.HistorySeq = int(seq)
	case float64:
		msg.HistorySeq = int(seq)
	}
	return msg
}

func datasetFiltersFromAny(v any) *DatasetFilters {
	m, _ := v.(map[string]any)
	if m == nil {
		return nil
	}
	filters := &DatasetFilters{
		Subject:     stringSlice(m["subject"]),
		DatasetIDs:  stringSlice(m["kb_id"]),
		DocumentIDs: stringSlice(m["doc_id"]),
		Tags:        stringSlice(m["tags"]),
		Creators:    stringSlice(m["creator"]),
	}
	if len(filters.Subject) == 0 && len(filters.DatasetIDs) == 0 && len(filters.DocumentIDs) == 0 && len(filters.Tags) == 0 && len(filters.Creators) == 0 {
		return nil
	}
	return filters
}

func filesMapFromAny(v any) map[string][]string {
	// Fast path: already the correct type (set by buildChatRequestBody).
	if m, ok := v.(map[string][]string); ok {
		if len(m) == 0 {
			return nil
		}
		return m
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	out := make(map[string][]string, len(m))
	for k, val := range m {
		switch xs := val.(type) {
		case []any:
			paths := make([]string, 0, len(xs))
			for _, it := range xs {
				if s, ok := it.(string); ok && strings.TrimSpace(s) != "" {
					paths = append(paths, s)
				}
			}
			if len(paths) > 0 {
				out[k] = paths
			}
		case []string:
			if len(xs) > 0 {
				out[k] = xs
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func stringSlice(v any) []string {
	if s, ok := v.(string); ok {
		s = strings.TrimSpace(s)
		if s == "" {
			return nil
		}
		return []string{s}
	}
	if raw, ok := v.([]string); ok {
		if len(raw) == 0 {
			return nil
		}
		return raw
	}
	rawAny, ok := v.([]any)
	if !ok {
		return nil
	}
	result := make([]string, 0, len(rawAny))
	for _, item := range rawAny {
		s, _ := item.(string)
		if strings.TrimSpace(s) != "" {
			result = append(result, s)
		}
	}
	if len(result) == 0 {
		return nil
	}
	return result
}

func stringMapSlice(v any) []map[string]string {
	if typed, ok := v.([]map[string]string); ok {
		return typed
	}
	raw, ok := v.([]any)
	if !ok {
		return nil
	}
	result := make([]map[string]string, 0, len(raw))
	for _, item := range raw {
		values, ok := item.(map[string]any)
		if !ok {
			continue
		}
		entry := map[string]string{}
		for _, key := range []string{"resource_type", "resource_ref", "display_name"} {
			if value, ok := values[key].(string); ok && strings.TrimSpace(value) != "" {
				entry[key] = strings.TrimSpace(value)
			}
		}
		if entry["resource_type"] != "" && entry["resource_ref"] != "" {
			result = append(result, entry)
		}
	}
	return result
}

func anySlice(v any) []any {
	if raw, ok := v.([]any); ok {
		if len(raw) == 0 {
			return nil
		}
		return raw
	}
	rawMaps, ok := v.([]map[string]any)
	if !ok || len(rawMaps) == 0 {
		return nil
	}
	out := make([]any, 0, len(rawMaps))
	for _, item := range rawMaps {
		out = append(out, item)
	}
	return out
}

func debugJSON(v any) string {
	safe := redactForLog(v)
	b, err := json.Marshal(safe)
	if err != nil {
		return fmt.Sprintf("<%T>", v)
	}
	return string(b)
}

func redactForLog(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("<%T>", v)
	}
	var decoded any
	if err := json.Unmarshal(b, &decoded); err != nil {
		return fmt.Sprintf("<%T>", v)
	}
	return redactDecodedForLog(decoded)
}

func redactDecodedForLog(v any) any {
	switch value := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(value))
		for k, item := range value {
			if strings.EqualFold(k, "tool_config") {
				out[k] = summarizeSecretMapForLog(item)
				continue
			}
			out[k] = redactDecodedForLog(item)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = redactDecodedForLog(item)
		}
		return out
	default:
		return value
	}
}

func summarizeSecretMapForLog(v any) map[string]string {
	result := map[string]string{}
	if values, ok := v.(map[string]any); ok {
		for k, item := range values {
			if secret, ok := item.(string); ok {
				result[k] = fmt.Sprintf("<redacted len=%d>", len(strings.TrimSpace(secret)))
			} else {
				result[k] = "<redacted>"
			}
		}
	}
	if len(result) == 0 {
		result["_"] = "<redacted>"
	}
	return result
}

// StreamChatUpstream text：text ChatConversations text，text ChatService.StreamChat text。
// body textRequest JSON text map text，baseURL text endpoint（text /api/...）。
func StreamChatUpstream(ctx context.Context, baseURL string, body map[string]any) (<-chan UpstreamStreamChunk, string, error) {
	service := NewChatServiceWithEndpoint(baseURL)
	req := buildLazyChatRequest(body)

	streamChan, algorithmID, err := service.StreamChat(ctx, req)
	if err != nil {
		return nil, "", err
	}

	out := make(chan UpstreamStreamChunk, 1)
	go func() {
		defer close(out)
		terminalSeen := false
		var terminalChunk *UpstreamStreamChunk
		for d := range streamChan {
			if d == nil {
				continue
			}
			if d.Err != nil {
				if terminalSeen && d.ErrKind == lazyStreamErrorTransport && terminalChunk != nil {
					terminal, _ := terminalChunk.RuntimeEvent.Terminal()
					terminal.TransportDiagnostic = &RunTransportDiagnostic{Code: upstreamStreamFailureCode(d.Err)}
					event := *terminalChunk.RuntimeEvent
					event.Data = terminalJSON(terminal)
					terminalChunk.RuntimeEvent = &event
					select {
					case out <- *terminalChunk:
					case <-ctx.Done():
					}
					return
				}
				select {
				case out <- UpstreamStreamChunk{Err: d.Err, ErrKind: upstreamStreamErrorKind(d.ErrKind)}:
				case <-ctx.Done():
				}
				return
			}
			if d.Resp == nil {
				continue
			}
			chunk := upstreamStreamChunkFromData(d.Resp.Data)
			if chunk.ModelOutput != nil && chunk.ModelOutput.RunID != "" && chunk.ModelOutput.RunID != req.Conversation.RunID {
				continue
			}
			if err := validateModelOutputChunk(chunk); err != nil {
				chunk.Err, chunk.ErrKind = err, UpstreamStreamErrorProtocol
			}
			isTerminalFrame := false
			if terminalSeen && (hasBusinessStreamPayload(chunk) || chunk.ExportSnapshot != nil || chunk.ModelOutput != nil || chunk.RuntimeEvent != nil) {
				chunk.Err = errors.New("algorithm emitted payload after run_finished")
				chunk.ErrKind = UpstreamStreamErrorProtocol
			}
			if chunk.RuntimeEvent != nil {
				if err := chunk.RuntimeEvent.Validate(req.Conversation.RunID); err != nil {
					chunk.Err = err
					chunk.ErrKind = UpstreamStreamErrorProtocol
				} else if chunk.RuntimeEvent.Type == RuntimeEventRunFinished {
					ensureRunTerminalDiagnosticID(chunk.RuntimeEvent)
					if hasBusinessStreamPayload(chunk) {
						chunk.Err = errors.New("algorithm combined run_finished with business payload")
						chunk.ErrKind = UpstreamStreamErrorProtocol
					} else if terminalSeen {
						chunk.Err = errors.New("algorithm emitted duplicate run_finished")
						chunk.ErrKind = UpstreamStreamErrorProtocol
					} else {
						terminalSeen = true
						isTerminalFrame = true
						copyOfChunk := chunk
						terminalChunk = &copyOfChunk
					}
				}
			}
			if chunk.PerformanceMetrics != nil {
				if chunk.RuntimeEvent == nil || chunk.RuntimeEvent.Type != RuntimeEventRunFinished || chunk.PerformanceMetrics.Validate() != nil {
					chunk.PerformanceMetrics = nil
				}
			}
			if d.Resp.Code != http.StatusOK {
				message := strings.TrimSpace(d.Resp.Msg)
				if message == "" {
					message = "algorithm chat stream failed"
				}
				chunk.Err = fmt.Errorf("algorithm chat stream failed: %s", message)
			}
			if chunk.Err != nil {
				select {
				case out <- UpstreamStreamChunk{Err: chunk.Err, ErrKind: chunk.ErrKind}:
				case <-ctx.Done():
				}
				return
			}
			if isTerminalFrame && chunk.Err == nil {
				continue
			}
			select {
			case out <- chunk:
			case <-ctx.Done():
				return
			}
		}
		if !terminalSeen && ctx.Err() == nil {
			select {
			case out <- UpstreamStreamChunk{
				Err:     errors.New("algorithm stream ended without run_finished"),
				ErrKind: UpstreamStreamErrorMissingTerminal,
			}:
			case <-ctx.Done():
			}
		} else if terminalChunk != nil && ctx.Err() == nil {
			select {
			case out <- *terminalChunk:
			case <-ctx.Done():
			}
		}
	}()
	return out, algorithmID, nil
}

func upstreamStreamErrorKind(kind lazyStreamErrorKind) UpstreamStreamErrorKind {
	switch kind {
	case lazyStreamErrorTransport:
		return UpstreamStreamErrorTransport
	case lazyStreamErrorProtocol:
		return UpstreamStreamErrorProtocol
	default:
		return ""
	}
}

func upstreamStreamChunkFromData(data LazyChatData) UpstreamStreamChunk {
	return UpstreamStreamChunk{
		CanonicalMessages:        data.CanonicalMessages,
		SteeringApplied:          data.SteeringApplied,
		ModelOutput:              data.ModelOutput,
		Text:                     data.Text,
		Think:                    data.ReasoningText,
		Status:                   data.Status,
		Sources:                  data.Sources,
		ReasoningText:            data.ReasoningText,
		TaskCreated:              data.TaskCreated,
		ArtifactCreated:          data.ArtifactCreated,
		KnowledgeOperationResult: data.KnowledgeOperationResult,
		ExportSnapshot:           data.ExportSnapshot,
		AskPending:               data.AskPending,
		ToolLimitPending:         data.ToolLimitPending,
		IntentUpdated:            data.IntentUpdated,
		WorkflowPreflightUpdated: data.WorkflowPreflightUpdated,
		ModelContextUpdated:      data.ModelContextUpdated,
		CapabilityDependency:     data.CapabilityDependency,
		ToolConfiguration:        data.ToolConfiguration,
		Heartbeat:                data.Heartbeat,
		ToolCallTurns:            data.ToolCallTurns,
		RuntimeEvent:             data.RuntimeEvent,
		PerformanceMetrics:       data.PerformanceMetrics,
	}
}
