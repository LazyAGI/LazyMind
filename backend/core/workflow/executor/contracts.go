package executor

import (
	"context"
	"encoding/json"
	"strings"
)

// AttemptContext is the immutable Host-neutral execution snapshot used by
// trusted Executor boundaries. It never contains a model configuration, API
// credential or Host-local path. Public adapters must redact Metadata.
type AttemptContext struct {
	PriorOutputs            map[string]string   `json:"prior_outputs,omitempty"` // read-only checkpoint input alias -> original output
	Execution               *ExecutionContract  `json:"execution,omitempty"`
	KnowledgeScope          *KnowledgeScope     `json:"knowledge_scope,omitempty"`
	LaunchRequest           string              `json:"launch_request,omitempty"`
	UserRequest             string              `json:"user_request,omitempty"`
	ExecutionHandle         string              `json:"-"`
	PaperDraftRoot          string              `json:"paper_draft_root,omitempty"`
	PostStepCheckpoint      *PostStepCheckpoint `json:"post_step_checkpoint,omitempty"`
	ContractVersion         string              `json:"contract_version"`
	SessionID               string              `json:"session_id"`
	AttemptID               string              `json:"attempt_id"`
	StepID                  string              `json:"step_id"`
	AttemptNo               int                 `json:"attempt_no"`
	Operation               string              `json:"operation"`
	Objective               string              `json:"objective,omitempty"`
	ObjectiveRef            string              `json:"objective_ref,omitempty"`
	Prompt                  string              `json:"prompt,omitempty"`
	Acceptance              []string            `json:"acceptance_criteria,omitempty"`
	Instruction             string              `json:"instruction,omitempty"`
	PartialSelector         map[string][]int    `json:"partial_selector,omitempty"`
	WorkflowRevision        string              `json:"workflow_revision"`
	Inputs                  map[string]any      `json:"inputs,omitempty"`
	DeclaredInputTypes      map[string]string   `json:"declared_input_types,omitempty"`
	DeclaredInputTransports map[string]string   `json:"declared_input_transports,omitempty"`
	DeclaredOutputs         []string            `json:"declared_outputs,omitempty"`
	DeclaredOutputTypes     map[string]string   `json:"declared_output_types,omitempty"`
	RequiredOutputs         []string            `json:"required_outputs,omitempty"`
	VisibleOutputs          []string            `json:"visible_outputs,omitempty"`
	OutputCardinality       map[string]string   `json:"output_cardinality,omitempty"`
	Capabilities            []string            `json:"capabilities,omitempty"`
	LegacyTools             []string            `json:"legacy_tools,omitempty"`
	TerminalTools           []string            `json:"terminal_tools,omitempty"`
	ToolsOnly               bool                `json:"tools_only,omitempty"`
	TerminalToolsOnly       bool                `json:"terminal_tools_only,omitempty"`
	Metadata                map[string]string   `json:"metadata,omitempty"`
}

// MarshalJSON keeps shared business instructions in one place on the wire.
// Readers restore the complete objective before passing it to an executor.
func (value AttemptContext) MarshalJSON() ([]byte, error) {
	type plain AttemptContext
	if value.Execution == nil || !value.Execution.Supported() {
		return json.Marshal(plain(value))
	}
	// Remove only an exact prompt prefix, retaining runtime refinements verbatim.
	if value.Prompt != "" && value.ObjectiveRef == "" {
		if value.Objective == value.Prompt {
			value.Objective, value.ObjectiveRef = "", "#/prompt"
		} else if prefix := value.Prompt + "\n\nRuntime objective:\n"; len(value.Objective) > len(prefix) && strings.HasPrefix(value.Objective, prefix) {
			value.Objective, value.ObjectiveRef = strings.TrimPrefix(value.Objective, prefix), "#/prompt"
		}
	}
	return json.Marshal(plain(value))
}

// UnmarshalJSON restores the objective referenced by the shared wire contract.
func (value *AttemptContext) UnmarshalJSON(data []byte) error {
	type plain AttemptContext
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*value = AttemptContext(decoded)
	if value.ObjectiveRef == "#/prompt" {
		if value.Objective == "" {
			value.Objective = value.Prompt
		} else {
			value.Objective = value.Prompt + "\n\nRuntime objective:\n" + value.Objective
		}
		value.ObjectiveRef = ""
	}
	return nil
}

type Artifact struct {
	Slot        string          `json:"slot"`
	ContentType string          `json:"content_type"`
	Value       json.RawMessage `json:"value"`
	Seq         int             `json:"seq"`
}

type Control struct {
	NextStep string `json:"next_step,omitempty"`
}

// PostStepCheckpoint retains successful execution while its configuration gate is blocked.
// It is copied only by Runtime retry, never by a rewind or a fresh execution.
type PostStepCheckpoint struct {
	WorkflowRevision string `json:"workflow_revision"`
	Result
}

type Result struct {
	HostEvidence       *HostEvidence       `json:"host_evidence,omitempty"`
	Error              string              `json:"error,omitempty"`
	PostStepCheckpoint *PostStepCheckpoint `json:"post_step_checkpoint,omitempty"`
	Summary            string              `json:"summary,omitempty"`
	ExecutorRef        string              `json:"executor_ref,omitempty"`
	Artifacts          []Artifact          `json:"artifacts,omitempty"`
	Control            *Control            `json:"control,omitempty"`
	Projection         map[string]any      `json:"projection,omitempty"`
}

type ContextLoader interface {
	LoadAttemptContext(context.Context, string) (AttemptContext, error)
}

type ArtifactSink interface {
	Save(context.Context, AttemptContext, Artifact) error
}

type Completion struct {
	HostEvidence       *HostEvidence       `json:"host_evidence,omitempty"`
	HostConnectorID    string              `json:"-"`
	HostCredential     string              `json:"-"`
	PostStepCheckpoint *PostStepCheckpoint `json:"post_step_checkpoint,omitempty"`
	ExecutionHandle    string              `json:"execution_handle"`
	Outcome            string              `json:"outcome"`
	Summary            string              `json:"summary,omitempty"`
	ErrorCode          string              `json:"error_code,omitempty"`
	ExecutorRef        string              `json:"executor_ref,omitempty"`
	Control            *Control            `json:"control,omitempty"`
}
