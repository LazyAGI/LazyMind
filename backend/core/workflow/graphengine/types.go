// Package graphengine is the authoritative compiler and pure runtime projector
// for plugin workflow graphs. It intentionally has no database dependencies.
package graphengine

import (
	"encoding/json"

	"lazymind/core/common/askuser"
)

const SchemaVersion = "3"

type Profile string

const (
	ProfileEditor          Profile = "editor"
	ProfileGenerationPhase Profile = "generation_phase"
	ProfilePublish         Profile = "publish"
	ProfileRuntimeLoad     Profile = "runtime_load"
)

type Diagnostic struct {
	Code       string         `json:"code"`
	Severity   string         `json:"severity"`
	Path       string         `json:"path,omitempty"`
	NodeID     string         `json:"node_id,omitempty"`
	EdgeID     string         `json:"edge_id,omitempty"`
	MaterialID string         `json:"material_id,omitempty"`
	Message    string         `json:"message"`
	Details    map[string]any `json:"details,omitempty"`
	Fixable    bool           `json:"fixable"`
}

type Expression struct {
	Material string       `json:"material,omitempty" yaml:"material,omitempty"`
	All      []Expression `json:"all,omitempty" yaml:"all,omitempty"`
	Any      []Expression `json:"any,omitempty" yaml:"any,omitempty"`
	BindAs   string       `json:"bind_as,omitempty" yaml:"bind_as,omitempty"`
}

type MaterialRef struct {
	Material string `json:"material"`
	BindAs   string `json:"bind_as,omitempty"`
}

type ProducerRef struct {
	Kind     string `json:"kind"` // external | step
	StepID   string `json:"step_id,omitempty"`
	Optional bool   `json:"optional,omitempty"`
}

type CompiledNode struct {
	Execution         *StepExecution    `json:"execution,omitempty"`
	ID                string            `json:"id"`
	Label             string            `json:"label,omitempty"`
	Route             string            `json:"route"`
	Input             *Expression       `json:"input_expression,omitempty"`
	OptionalInputs    []MaterialRef     `json:"optional_inputs,omitempty"`
	InputTransports   map[string]string `json:"input_transports,omitempty"`
	Outputs           []string          `json:"outputs,omitempty"`
	RequiredOutputs   []string          `json:"required_outputs,omitempty"`
	SkipIf            *Expression       `json:"skip_if,omitempty"`
	Prompt            string            `json:"prompt,omitempty"`
	Acceptance        []string          `json:"acceptance_criteria,omitempty"`
	Capabilities      []string          `json:"capabilities,omitempty"`
	LegacyTools       []string          `json:"legacy_tools,omitempty"`
	TerminalTools     []string          `json:"terminal_tools,omitempty"`
	ToolsOnly         bool              `json:"tools_only,omitempty"`
	TerminalToolsOnly bool              `json:"terminal_tools_only,omitempty"`
	StreamHeartbeat   bool              `json:"stream_heartbeat,omitempty"`
	Mode              string            `json:"mode,omitempty"`
}

type CompiledEdge struct {
	ID   string `json:"id"`
	From string `json:"from"`
	To   string `json:"to"`
	When string `json:"when,omitempty"`
	// Original tool-selected destinations retained when work is inserted on an edge.
	TargetAliases []string `json:"target_aliases,omitempty"`
	// Condition and Legacy are retained so schema-v3 sessions remain readable.
	Condition *Expression `json:"condition,omitempty"`
	Legacy    string      `json:"legacy_condition,omitempty"`
}

type CompiledBypass struct {
	NodeID string   `json:"node_id"`
	From   []string `json:"from"`
	To     []string `json:"to"`
}

// ClarificationField describes one semantic input that the Chat host should
// collect before it initializes a Workflow session. It is deliberately part of
// the package contract: hosts must not branch on a particular workflow id.
type ClarificationField struct {
	ID            string                   `json:"id" yaml:"id"`
	Label         string                   `json:"label,omitempty" yaml:"label,omitempty"`
	Question      string                   `json:"question" yaml:"question"`
	AskWhen       string                   `json:"ask_when,omitempty" yaml:"ask_when,omitempty"`
	Type          string                   `json:"type,omitempty" yaml:"type,omitempty"`
	Choices       []string                 `json:"choices,omitempty" yaml:"choices,omitempty"`
	Recommended   string                   `json:"recommended_choice,omitempty" yaml:"recommended_choice,omitempty"`
	ChoicePolicy  string                   `json:"choice_policy,omitempty" yaml:"choice_policy,omitempty"`
	Attachment    *ClarificationAttachment `json:"attachment,omitempty" yaml:"attachment,omitempty"`
	Reason        string                   `json:"reason,omitempty" yaml:"reason,omitempty"`
	Required      bool                     `json:"required,omitempty" yaml:"required,omitempty"`
	Resolution    string                   `json:"resolution,omitempty" yaml:"resolution,omitempty"`
	Default       any                      `json:"default,omitempty" yaml:"default,omitempty"`
	AllowOther    *bool                    `json:"allow_other,omitempty" yaml:"allow_other,omitempty"`
	BooleanLabels *askuser.BooleanLabels   `json:"boolean_labels,omitempty" yaml:"boolean_labels,omitempty"`
	Validation    *askuser.Validation      `json:"validation,omitempty" yaml:"validation,omitempty"`
	AppliesWhen   *ClarificationCondition  `json:"applies_when,omitempty" yaml:"applies_when,omitempty"`
	ValueAliases  map[string]string        `json:"value_aliases,omitempty" yaml:"value_aliases,omitempty"`
	Patterns      []string                 `json:"patterns,omitempty" yaml:"patterns,omitempty"`
}

// Conditions refer to normalized semantic fields, not model-written prose.
type ClarificationCondition struct {
	Field     string `json:"field" yaml:"field"`
	Equals    any    `json:"equals,omitempty" yaml:"equals,omitempty"`
	NotEquals any    `json:"not_equals,omitempty" yaml:"not_equals,omitempty"`
}

// ClarificationAttachment reuses the Chat host's normal attachment transport
// for a choice-dependent upload. It deliberately does not introduce a fifth
// question type or a workflow-specific upload API.
type ClarificationAttachment struct {
	WhenChoice string   `json:"when_choice" yaml:"when_choice"`
	MaterialID string   `json:"material_id" yaml:"material_id"`
	Accept     []string `json:"accept,omitempty" yaml:"accept,omitempty"`
	MaxFiles   int      `json:"max_files,omitempty" yaml:"max_files,omitempty"`
	Required   bool     `json:"required,omitempty" yaml:"required,omitempty"`
}

// PostStepCheck is a deterministic package-owned function that a Host must run
// after the named step has produced its artifacts, but before the Attempt may
// be committed as successful. Arguments map function parameter names to
// artifacts produced by that step. InputArguments names inputs bound to the
// same attempt. A check runs without starting another model/SubAgent turn.
type PostStepCheck struct {
	StepID    string            `json:"step_id" yaml:"step_id"`
	Tool      string            `json:"tool" yaml:"tool"`
	Arguments map[string]string `json:"arguments,omitempty" yaml:"arguments,omitempty"`
	// InputArguments are read from the attempt's bound inputs.
	InputArguments map[string]string `json:"input_arguments,omitempty" yaml:"input_arguments,omitempty"`
	// ArtifactsArgument receives only this attempt's published artifacts, including list entries.
	ArtifactsArgument string `json:"artifacts_argument,omitempty" yaml:"artifacts_argument,omitempty"`
}

// AttachmentClarification permits one supplemental startup card after reading
// the selected attachment, in addition to the basic requirements card.
type AttachmentClarification struct {
	FilenameSuffixes []string `json:"filename_suffixes" yaml:"filename_suffixes"`
	QuestionIDPrefix string   `json:"question_id_prefix" yaml:"question_id_prefix"`
	InspectionTools  []string `json:"inspection_tools" yaml:"inspection_tools"`
	Instructions     string   `json:"instructions" yaml:"instructions"`
}

// InputCheckpoint declares a durable post-step question artifact consumed by Chat.
type InputCheckpoint struct {
	AfterStep   string   `json:"after_step" yaml:"after_step"`
	Slot        string   `json:"slot" yaml:"slot"`
	BeforeSteps []string `json:"before_steps" yaml:"before_steps"`
	Title       string   `json:"title,omitempty" yaml:"title,omitempty"`
}

// CompletedAction binds a package-declared artifact editor after generation.
// Session bindings are supplied by the host, never by model arguments.
type CompletedAction struct {
	Name          string         `json:"name" yaml:"name"`
	RequiresSlot  string         `json:"requires_slot" yaml:"requires_slot"`
	Description   string         `json:"description" yaml:"description"`
	AgentType     string         `json:"agent_type" yaml:"agent_type"`
	Title         string         `json:"title" yaml:"title"`
	Routing       string         `json:"routing" yaml:"routing"`
	SessionParams []string       `json:"session_params,omitempty" yaml:"session_params,omitempty"`
	Params        map[string]any `json:"params,omitempty" yaml:"params,omitempty"`
	Tools         []string       `json:"tools" yaml:"tools"`
	OutputSlots   []string       `json:"output_slots" yaml:"output_slots"`
}

// RuntimePolicy contains host-neutral execution behavior declared by a
// Workflow package. Hosts consume this policy instead of branching on a
// particular workflow id.
type RuntimePolicy struct {
	Execution        *ExecutionPolicy  `json:"execution,omitempty" yaml:"execution,omitempty"`
	CompletedActions []CompletedAction `json:"completed_actions,omitempty" yaml:"completed_actions,omitempty"`
	// These contracts are pinned to the package revision, never inferred from its ID.
	TriggerInputs             *[]string                 `json:"trigger_inputs,omitempty" yaml:"trigger_inputs,omitempty"`
	InputContracts            map[string]InputContract  `json:"input_contracts,omitempty" yaml:"input_contracts,omitempty"`
	ExecutionLimits           map[string]ExecutionLimit `json:"execution_limits,omitempty" yaml:"execution_limits,omitempty"`
	TransactionalOutputs      bool                      `json:"transactional_outputs,omitempty" yaml:"transactional_outputs,omitempty"`
	Publication               *PublicationPolicy        `json:"publication,omitempty" yaml:"publication,omitempty"`
	PublishedInputAliases     map[string]string         `json:"published_input_aliases,omitempty" yaml:"published_input_aliases,omitempty"`
	HostExtensions            []string                  `json:"host_extensions,omitempty" yaml:"host_extensions,omitempty"`
	PublisherOwnedSlots       []string                  `json:"publisher_owned_slots,omitempty" yaml:"publisher_owned_slots,omitempty"`
	ExclusiveToolCapabilities []string                  `json:"exclusive_tool_capabilities,omitempty" yaml:"exclusive_tool_capabilities,omitempty"`
	CollectsKnowledge         bool                      `json:"collects_knowledge,omitempty" yaml:"collects_knowledge,omitempty"`
	CompletedEditStep         string                    `json:"completed_edit_step,omitempty" yaml:"completed_edit_step,omitempty"`
	CompletedEditRouting      string                    `json:"completed_edit_routing,omitempty" yaml:"completed_edit_routing,omitempty"`
	CompletedContinueSteps    []string                  `json:"completed_continue_steps,omitempty" yaml:"completed_continue_steps,omitempty"`
	ClarificationFields       []ClarificationField      `json:"clarification_fields,omitempty" yaml:"clarification_fields,omitempty"`
	AttachmentClarification   *AttachmentClarification  `json:"attachment_clarification,omitempty" yaml:"attachment_clarification,omitempty"`
	InputCheckpoint           *InputCheckpoint          `json:"input_checkpoint,omitempty" yaml:"input_checkpoint,omitempty"`
	PostStepChecks            []PostStepCheck           `json:"post_step_checks,omitempty" yaml:"post_step_checks,omitempty"`
	// RecoveryInputs maps a rerun step's external inputs to feedback output slots.
	// Core snapshots selected feedback before rewind invalidates its producer.
	RecoveryInputs map[string]map[string]string `json:"recovery_inputs,omitempty" yaml:"recovery_inputs,omitempty"`
}

func (p RuntimePolicy) IsZero() bool {
	if p.Execution != nil {
		return false
	}
	return len(p.CompletedActions) == 0 && p.TriggerInputs == nil && len(p.InputContracts) == 0 && len(p.ExecutionLimits) == 0 && !p.TransactionalOutputs && p.Publication == nil && len(p.PublishedInputAliases) == 0 && len(p.HostExtensions) == 0 && len(p.PublisherOwnedSlots) == 0 && len(p.ExclusiveToolCapabilities) == 0 && !p.CollectsKnowledge &&
		p.CompletedEditStep == "" && p.CompletedEditRouting == "" && len(p.CompletedContinueSteps) == 0 && len(p.ClarificationFields) == 0 &&
		p.AttachmentClarification == nil && p.InputCheckpoint == nil && len(p.PostStepChecks) == 0 && len(p.RecoveryInputs) == 0
}

type ExecutionLimit struct {
	Rounds    int            `json:"rounds" yaml:"rounds"`
	Timeout   int            `json:"timeout" yaml:"timeout"`
	ToolCalls map[string]int `json:"tool_calls,omitempty" yaml:"tool_calls,omitempty"`
}

type PublicationPolicy struct {
	Step          string   `json:"step" yaml:"step"`
	RequiredSlots []string `json:"required_slots" yaml:"required_slots"`
}

type CompiledStateGraph struct {
	SchemaVersion         string                   `json:"schema_version"`
	GraphHash             string                   `json:"graph_hash"`
	StartRoute            string                   `json:"start_route"`
	Runtime               RuntimePolicy            `json:"runtime,omitempty"`
	Nodes                 map[string]CompiledNode  `json:"nodes"`
	ControlEdges          []CompiledEdge           `json:"control_edges"`
	MaterialProducers     map[string]ProducerRef   `json:"material_producers"`
	MaterialTypes         map[string]string        `json:"material_types,omitempty"`
	MaterialCardinalities map[string]string        `json:"material_cardinalities,omitempty"`
	InputExpressions      map[string]Expression    `json:"input_expressions"`
	OptionalInputs        map[string][]MaterialRef `json:"optional_inputs"`
	SkipExpansions        []CompiledBypass         `json:"skip_expansions,omitempty"`
	StaticOrder           []string                 `json:"static_order"`
}

type CompileResult struct {
	Valid         bool                `json:"valid"`
	Profile       Profile             `json:"profile"`
	SchemaVersion string              `json:"schema_version"`
	GraphHash     string              `json:"graph_hash,omitempty"`
	Diagnostics   []Diagnostic        `json:"diagnostics"`
	Graph         *CompiledStateGraph `json:"compiled_graph,omitempty"`
}

type MaterialValue struct {
	MaterialID string `json:"material_id"`
	RevisionID string `json:"revision_id"`
	Valid      bool   `json:"valid"`
}

type Witness struct {
	MaterialID string `json:"material_id"`
	RevisionID string `json:"revision_id"`
	BindAs     string `json:"bind_as,omitempty"`
}

type Evaluation struct {
	Satisfied     bool       `json:"satisfied"`
	Witnesses     []Witness  `json:"witnesses,omitempty"`
	MissingGroups [][]string `json:"missing_groups,omitempty"`
}

type AttemptFact struct {
	StepID   string `json:"step_id"`
	Status   string `json:"status"`
	Validity string `json:"validity"`
}

type RouteFact struct {
	From      string   `json:"from"`
	Activated []string `json:"activated"`
	Pruned    []string `json:"pruned,omitempty"`
	Bypassed  []string `json:"bypassed,omitempty"`
	Validity  string   `json:"validity"`
}

type RuntimeSnapshot struct {
	Attempts  []AttemptFact   `json:"attempts"`
	Materials []MaterialValue `json:"materials"`
	Routes    []RouteFact     `json:"routes"`
}

type NodeProjection struct {
	ID               string     `json:"id"`
	Mode             string     `json:"mode,omitempty"`
	RequiresApproval bool       `json:"requires_approval"`
	Execution        string     `json:"execution"`
	Validity         string     `json:"validity"`
	Reachability     string     `json:"reachability"`
	Readiness        string     `json:"readiness"`
	Branch           string     `json:"branch"`
	Evaluation       Evaluation `json:"evaluation"`
}

type Projection struct {
	Past       []string                  `json:"past"`
	Current    []string                  `json:"current"`
	Reachable  []string                  `json:"reachable"`
	Ready      []string                  `json:"ready"`
	Retryable  []string                  `json:"retryable"`
	Rewindable []string                  `json:"rewindable"`
	Continue   []string                  `json:"continue"`
	Blocked    []string                  `json:"blocked"`
	Stale      []string                  `json:"stale"`
	Pruned     []string                  `json:"pruned"`
	Bypassed   []string                  `json:"bypassed"`
	Nodes      map[string]NodeProjection `json:"nodes"`
	Edges      []ProjectedEdge           `json:"edges"`
	EndReached bool                      `json:"end_reached"`
	Completed  bool                      `json:"completed"`

	DecidedRoutes []string `json:"decided_routes"`
}

type ProjectedEdge struct {
	From  string `json:"from"`
	To    string `json:"to"`
	State string `json:"state"` // inactive | active | pruned | bypassed | stale
	When  string `json:"when,omitempty"`
}

type RouteDecision struct {
	Activated []string  `json:"activated"`
	Pruned    []string  `json:"pruned,omitempty"`
	Bypassed  []string  `json:"bypassed,omitempty"`
	Witnesses []Witness `json:"witnesses,omitempty"`
}

func (g *CompiledStateGraph) JSON() []byte {
	b, _ := json.Marshal(g)
	return b
}
