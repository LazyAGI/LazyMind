package workflowmcp

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type DraftCreateInput struct {
	Name            string            `json:"name" jsonschema:"required,Reusable workflow name"`
	Files           map[string]string `json:"files" jsonschema:"required,Complete reusable package source keyed by path: workflow.yaml, scenario/state.yml, scenario/scenario.md; optional driver/layout/scripts. Keep task-specific facts in request_context."`
	RequestContext  string            `json:"request_context" jsonschema:"required,Complete original user task including confirmed constraints; stored separately from reusable files"`
	IdempotencyKey  string            `json:"idempotency_key" jsonschema:"required,Stable unique creation operation key; reuse for identical retries, never create another draft after a lost response"`
	DriverSessionID string            `json:"driver_session_id,omitempty" jsonschema:"Verified native host conversation ID when required; never invent it"`
}

type DraftGetInput struct {
	DraftID string `json:"draft_id" jsonschema:"required,Previously returned draft ID"`
}

type DraftUpdateInput struct {
	DraftID         string            `json:"draft_id" jsonschema:"required,Previously returned draft ID"`
	ExpectedVersion int               `json:"expected_version" jsonschema:"required,Exact draft version last read; conflicts require rereading and reconciling"`
	Files           map[string]string `json:"files" jsonschema:"required,Related file replacements in one atomic update, followed by one diagnostic pass"`
	RequestUpdate   string            `json:"request_update,omitempty" jsonschema:"Only a new explicit user correction; appended to persisted task context"`
}

type DraftStartInput struct {
	DraftID         string                   `json:"draft_id" jsonschema:"required,Previously created draft ID"`
	ExpectedVersion int                      `json:"expected_version" jsonschema:"required,Validated draft version to freeze"`
	WorkflowMode    string                   `json:"workflow_mode,omitempty" jsonschema:"auto or dynamic; saved panel approval preferences remain authoritative"`
	AdaptiveEnabled bool                     `json:"adaptive_enabled,omitempty" jsonschema:"Enable Core dynamic adjustments; independent acceptance is retained for the generated initial version regardless"`
	Inputs          map[string][]InputSource `json:"inputs,omitempty" jsonschema:"Declared startup file inputs using absolute local_path or immutable resource_id"`
	InputBindings   map[string]any           `json:"input_bindings,omitempty" jsonschema:"Immutable input resource references keyed by declared material ID"`
	DriverSessionID string                   `json:"driver_session_id,omitempty" jsonschema:"Verified native host conversation ID when required"`
}

func (c *Client) CreateDraft(ctx context.Context, input DraftCreateInput) (map[string]any, error) {
	if strings.TrimSpace(input.IdempotencyKey) == "" || strings.TrimSpace(input.RequestContext) == "" {
		return nil, errors.New("idempotency_key and complete request_context required")
	}
	// Authoring persists no execution or panel binding. A disconnected host
	// must not block saving the draft; StartDraft performs the readiness gate
	// and can recover using the compact, durable draft/version identity.
	if err := c.validateStartDriver(input.DriverSessionID); err != nil {
		return nil, err
	}
	origin := c.startOrigin(ctx, input.DriverSessionID)
	var result map[string]any
	err := c.api.DoJSON(ctx, http.MethodPost, "/workflow-authoring/v1/drafts", map[string]any{
		"name": input.Name, "files": input.Files, "source_type": "blank", "idempotency_key": input.IdempotencyKey, "diagnose": true,
		"task_context": map[string]any{"conversation_id": origin.ConversationID, "external_ref": origin.ExternalRef, "requests": []string{input.RequestContext}},
	}, &result)
	return result, err
}

func (c *Client) GetDraft(ctx context.Context, id string) (map[string]any, error) {
	if strings.TrimSpace(id) == "" {
		return nil, errors.New("draft_id required")
	}
	var result map[string]any
	err := c.api.DoJSON(ctx, http.MethodGet, "/workflow-drafts/"+url.PathEscape(id), nil, &result)
	return result, err
}

func (c *Client) StartDraft(ctx context.Context, input DraftStartInput) (StartResult, error) {
	var err error
	ctx, err = c.executionContext(ctx)
	if err != nil {
		return StartResult{}, err
	}
	if err := c.validateStartDriver(input.DriverSessionID); err != nil {
		return StartResult{}, err
	}
	draft, err := c.GetDraft(ctx, input.DraftID)
	if err != nil {
		return StartResult{}, err
	}
	source, ok := draft["authoring_context"].(map[string]any)
	if !ok {
		return StartResult{}, errors.New("draft task context is missing")
	}
	requests, ok := source["requests"].([]any)
	if !ok || len(requests) == 0 {
		return StartResult{}, errors.New("draft original task is missing")
	}
	text := make([]string, 0, len(requests))
	for _, raw := range requests {
		value, ok := raw.(string)
		if !ok {
			return StartResult{}, errors.New("invalid draft task context")
		}
		text = append(text, value)
	}
	origin := c.startOrigin(ctx, input.DriverSessionID)
	bindings, err := c.prepareStartInputs(ctx, input.Inputs, input.InputBindings)
	if err != nil {
		return StartResult{}, err
	}
	mode := input.WorkflowMode
	if mode == "" {
		mode = "dynamic"
	}
	var started struct {
		SessionID  string `json:"session_id"`
		WorkflowID string `json:"workflow_id"`
		RevisionID string `json:"revision_id"`
	}
	err = c.api.DoJSON(ctx, http.MethodPost, "/workflow-authoring/v1/drafts/"+url.PathEscape(input.DraftID)+":start", map[string]any{
		"expected_version": input.ExpectedVersion, "conversation_id": origin.ConversationID, "origin_ref": origin.ExternalRef,
		"request_context": strings.Join(text, "\n\n"), "workflow_mode": mode, "adaptive_enabled": input.AdaptiveEnabled,
		"control_protocol": ControlProtocol, "host_binding_required": c.RequireHostBinding, "host_provider": c.HostProvider, "input_bindings": bindings,
	}, &started)
	if err != nil {
		return StartResult{}, err
	}
	if started.SessionID == "" {
		return StartResult{}, errors.New("draft start returned no session")
	}
	result := StartResult{Status: "started", SessionID: started.SessionID, WorkflowID: started.WorkflowID, RevisionID: started.RevisionID}
	if c.RequireHostBinding {
		result.BindingStatus = "pending"
		result.AgentInstruction = "Retry workflow.draft.start with the same draft_id and expected_version if host binding is pending. Do not recreate or publish the draft."
	}
	return c.finishStart(ctx, result, input.DriverSessionID)
}

func registerAuthoringTools(server *mcp.Server, c *Client) {
	mcp.AddTool(server, &mcp.Tool{Name: "workflow.draft.create", Description: "Create an unpublished reusable workflow through the shared authoring service. First discover workflow.list: reuse an exact match; inspect a similar reference with workflow.get include_files; otherwise design appropriate stages. Required files: workflow.yaml declares id/name/version/slots(id,type)/steps(id,label)/ui.tabs(id,slots); scenario/state.yml declares transitions (__start__ to stages to __end__) and steps (mode,prompt,inputs,outputs); scenario/scenario.md describes stages and completion criteria. To execute stages in the external host, declare runtime.execution: {version: '1', steps: {stage_id: {}}} in workflow.yaml, with optional existing audited tool names and skills. Prompts, inputs, outputs and acceptance stay in the same stage definitions. Use supported capabilities only. Return and inspect the single diagnostic result. Do not auto-publish. Task context is durable and separate from package files.", Annotations: annotations(false)}, func(ctx context.Context, r *mcp.CallToolRequest, in DraftCreateInput) (*mcp.CallToolResult, map[string]any, error) {
		if c.ResolveDriver != nil && c.RequireHostBinding {
			var err error
			in.DriverSessionID, err = c.ResolveDriver(ctx, r, in.DriverSessionID)
			if err != nil {
				return nil, nil, err
			}
		}
		value, err := c.CreateDraft(ctx, in)
		return nil, value, err
	})
	mcp.AddTool(server, &mcp.Tool{Name: "workflow.draft.get", Description: "Read the existing draft, current version and persisted original task before resuming or resolving a version conflict. Do not create a replacement draft on retry.", Annotations: annotations(true)}, func(ctx context.Context, _ *mcp.CallToolRequest, in DraftGetInput) (*mcp.CallToolResult, map[string]any, error) {
		value, err := c.GetDraft(ctx, in.DraftID)
		return nil, value, err
	})
	mcp.AddTool(server, &mcp.Tool{Name: "workflow.draft.update", Description: "Atomically replace related draft files with expected_version and diagnose once. Resolve conflicts by rereading, never overwrite newer edits.", Annotations: annotations(false)}, func(ctx context.Context, _ *mcp.CallToolRequest, in DraftUpdateInput) (*mcp.CallToolResult, map[string]any, error) {
		if in.DraftID == "" || in.ExpectedVersion < 1 || len(in.Files) == 0 {
			return nil, nil, errors.New("draft_id, expected_version and files required")
		}
		var result map[string]any
		err := c.api.DoJSON(ctx, http.MethodPut, "/workflow-authoring/v1/drafts/"+url.PathEscape(in.DraftID)+"/files", map[string]any{"files": in.Files, "expected_version": in.ExpectedVersion, "diagnose": true, "request_update": in.RequestUpdate}, &result)
		return nil, result, err
	})
	mcp.AddTool(server, &mcp.Tool{Name: "workflow.draft.diagnose", Description: "Read diagnostics only when a create/update response did not contain diagnostics, or diagnosis failed. Diagnostics are tied to the returned draft version.", Annotations: annotations(true)}, func(ctx context.Context, _ *mcp.CallToolRequest, in DraftGetInput) (*mcp.CallToolResult, map[string]any, error) {
		if in.DraftID == "" {
			return nil, nil, errors.New("draft_id required")
		}
		var result map[string]any
		err := c.api.DoJSON(ctx, http.MethodGet, "/workflow-authoring/v1/drafts/"+url.PathEscape(in.DraftID)+"/diagnostics", nil, &result)
		return nil, result, err
	})
	mcp.AddTool(server, &mcp.Tool{Name: "workflow.draft.start", Description: "Freeze a validated draft as an unpublished editable initial v0.1 and start it through the same controlled workflow executor. Original task is loaded from the draft. Follow the returned control admission, step worker protocol and independent Core acceptance. The panel Versions entry can edit/publish the initial version. This does not publish. Repeat with the same draft/version after a lost response.", Annotations: annotations(false)}, func(ctx context.Context, r *mcp.CallToolRequest, in DraftStartInput) (*mcp.CallToolResult, StartResult, error) {
		if c.ResolveDriver != nil && c.RequireHostBinding {
			var err error
			in.DriverSessionID, err = c.ResolveDriver(ctx, r, in.DriverSessionID)
			if err != nil {
				return nil, StartResult{}, err
			}
		}
		value, err := c.StartDraft(ctx, in)
		return nil, value, err
	})
}
