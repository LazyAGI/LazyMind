package facade

import (
	"context"
	"encoding/json"
	"maps"
	"runtime"
	"slices"
	"time"

	"lazymind/core/common/orm"
	"lazymind/core/workflow/graphengine"
)

// Run configuration comes from allowlisted persisted fields. ExportRuntime
// identifies the process that produced the snapshot.
type runLogDiagnostics struct {
	WorkflowID           string                 `json:"workflow_id,omitempty"`
	RevisionID           string                 `json:"workflow_revision_id,omitempty"`
	RevisionNo           int64                  `json:"workflow_revision_no,omitempty"`
	TreeHash             string                 `json:"workflow_tree_hash,omitempty"`
	GraphVersion         string                 `json:"graph_schema_version,omitempty"`
	OriginHost           string                 `json:"origin_host,omitempty"`
	ControllerHost       string                 `json:"controller_host,omitempty"`
	WorkflowMode         string                 `json:"workflow_mode,omitempty"`
	ApprovalMode         string                 `json:"approval_mode,omitempty"`
	GraphHash            string                 `json:"graph_hash,omitempty"`
	Adaptive             bool                   `json:"adaptive_enabled"`
	ApprovalSteps        map[string]bool        `json:"approval_steps,omitempty"`
	ExportRuntime        map[string]string      `json:"export_runtime"`
	ControlProtocol      string                 `json:"control_protocol,omitempty"`
	TriggerChatModel     *runLogModelRoute      `json:"trigger_chat_model,omitempty"`
	ExecutionPolicy      *runLogExecutionPolicy `json:"execution_policy,omitempty"`
	MissingRuntimeFields []string               `json:"missing_runtime_fields,omitempty"`
}

type runLogModelRoute struct {
	ModelID    string `json:"model_id,omitempty"`
	ProviderID string `json:"provider_id,omitempty"`
}

type runLogExecutionPolicy struct {
	ModelExecutor string              `json:"model_executor,omitempty"`
	Capabilities  map[string][]string `json:"capabilities_by_step"`
	Truncated     bool                `json:"truncated,omitempty"`
}

func (h Handler) readRunLogDiagnostics(ctx context.Context, runID, owner string, cutoff time.Time) *runLogDiagnostics {
	var session orm.WorkflowSession
	db := h.Store.Database().WithContext(ctx)
	err := db.
		Select("WorkflowID", "WorkflowRevisionID", "WorkflowRevisionNo", "WorkflowTreeHash",
			"GraphSchemaVersion", "GraphHash", "OriginHost", "ControllerHost", "WorkflowMode", "ApprovalMode",
			"AdaptiveEnabled", "ApprovalPreferences", "ControlProtocol", "ConversationID", "TriggerHistoryID").
		Where("id = ? AND create_user_id = ?", runID, owner).Take(&session).Error
	if err != nil {
		return nil
	}
	approval := make(map[string]bool)
	for step, required := range session.ApprovalPreferences {
		if step = logToken(step); step != "" {
			approval[step] = required
		}
	}
	result := &runLogDiagnostics{
		WorkflowID:      logToken(session.WorkflowID),
		RevisionID:      logToken(session.WorkflowRevisionID),
		RevisionNo:      session.WorkflowRevisionNo,
		TreeHash:        logToken(session.WorkflowTreeHash),
		GraphVersion:    logToken(session.GraphSchemaVersion),
		OriginHost:      logToken(session.OriginHost),
		ControllerHost:  logToken(session.ControllerHost),
		WorkflowMode:    logToken(session.WorkflowMode),
		ApprovalMode:    logToken(session.ApprovalMode),
		GraphHash:       logToken(session.GraphHash),
		Adaptive:        session.AdaptiveEnabled,
		ApprovalSteps:   approval,
		ExportRuntime:   map[string]string{"os": runtime.GOOS, "arch": runtime.GOARCH, "go": runtime.Version()},
		ControlProtocol: logToken(session.ControlProtocol),
	}
	if session.TriggerHistoryID != "" {
		var history orm.ChatHistory
		var ext struct {
			ModelRoute runLogModelRoute `json:"model_route"`
		}
		if db.Select("ext").Where("id = ? AND conversation_id = ? AND update_time <= ?", session.TriggerHistoryID, session.ConversationID, cutoff).
			Take(&history).Error == nil && json.Unmarshal(history.Ext, &ext) == nil {
			route := runLogModelRoute{ModelID: logToken(ext.ModelRoute.ModelID), ProviderID: logToken(ext.ModelRoute.ProviderID)}
			if route.ModelID != "" {
				result.TriggerChatModel = &route
			}
		}
	}
	if result.TriggerChatModel == nil {
		result.MissingRuntimeFields = append(result.MissingRuntimeFields, "trigger_chat_model")
	}
	if session.WorkflowRevisionID != "" {
		var revision orm.WorkflowRevision
		var graph graphengine.CompiledStateGraph
		if db.Select("compiled_graph").Where("id = ?", session.WorkflowRevisionID).Take(&revision).Error == nil &&
			json.Unmarshal(revision.CompiledGraph, &graph) == nil && graph.Nodes != nil {
			policy := &runLogExecutionPolicy{Capabilities: make(map[string][]string)}
			if graph.Runtime.Execution != nil {
				policy.ModelExecutor = logToken(graph.Runtime.Execution.ModelExecutor)
			}
			for _, step := range slices.Sorted(maps.Keys(graph.Nodes)) {
				if logToken(step) == "" {
					continue
				}
				for _, capability := range graph.Nodes[step].Capabilities {
					if capName := logToken(capability); capName != "" {
						if (len(policy.Capabilities) == 128 && len(policy.Capabilities[step]) == 0) || len(policy.Capabilities[step]) == 32 {
							policy.Truncated = true
							break
						}
						policy.Capabilities[step] = append(policy.Capabilities[step], capName)
					}
				}
			}
			result.ExecutionPolicy = policy
		}
	}
	if result.ExecutionPolicy == nil {
		result.MissingRuntimeFields = append(result.MissingRuntimeFields, "execution_policy")
	}
	// Execution-time provider configuration is not persisted by the native worker.
	if session.OriginHost != "external-agent" && session.ControllerHost != "external-agent" {
		result.MissingRuntimeFields = append(result.MissingRuntimeFields, "native_executor_model", "native_executor_version")
	}
	return result
}

// These stable summaries describe terminal codes independently of any recorded details.
func runLogErrorSummary(code string) string {
	switch code {
	case "CAPABILITY_UNAVAILABLE":
		return "The executor could not access a capability required by this step."
	case "REQUIRED_OUTPUT_MISSING":
		return "The step did not publish all required outputs."
	case "INVALID_ARTIFACT", "OUTPUT_TYPE_MISMATCH":
		return "An output artifact did not meet the step contract."
	case "EXTERNAL_SKILL_UNAVAILABLE":
		return "A skill required by the pinned workflow revision was unavailable."
	default:
		return "Workflow step failed"
	}
}
