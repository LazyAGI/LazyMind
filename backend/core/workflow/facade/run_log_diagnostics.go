package facade

import (
	"context"
	"runtime"

	"lazymind/core/common/orm"
)

// Run configuration comes from allowlisted persisted fields. ExportRuntime
// identifies the process that produced the snapshot.
type runLogDiagnostics struct {
	WorkflowID     string            `json:"workflow_id,omitempty"`
	RevisionID     string            `json:"workflow_revision_id,omitempty"`
	RevisionNo     int64             `json:"workflow_revision_no,omitempty"`
	TreeHash       string            `json:"workflow_tree_hash,omitempty"`
	GraphVersion   string            `json:"graph_schema_version,omitempty"`
	OriginHost     string            `json:"origin_host,omitempty"`
	ControllerHost string            `json:"controller_host,omitempty"`
	WorkflowMode   string            `json:"workflow_mode,omitempty"`
	ApprovalMode   string            `json:"approval_mode,omitempty"`
	GraphHash      string            `json:"graph_hash,omitempty"`
	Adaptive       bool              `json:"adaptive_enabled"`
	ApprovalSteps  map[string]bool   `json:"approval_steps,omitempty"`
	ExportRuntime  map[string]string `json:"export_runtime"`
}

func (h Handler) readRunLogDiagnostics(ctx context.Context, runID, owner string) *runLogDiagnostics {
	var session orm.WorkflowSession
	err := h.Store.Database().WithContext(ctx).
		Select("WorkflowID", "WorkflowRevisionID", "WorkflowRevisionNo", "WorkflowTreeHash",
			"GraphSchemaVersion", "GraphHash", "OriginHost", "ControllerHost", "WorkflowMode", "ApprovalMode",
			"AdaptiveEnabled", "ApprovalPreferences").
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
	return &runLogDiagnostics{
		WorkflowID:     logToken(session.WorkflowID),
		RevisionID:     logToken(session.WorkflowRevisionID),
		RevisionNo:     session.WorkflowRevisionNo,
		TreeHash:       logToken(session.WorkflowTreeHash),
		GraphVersion:   logToken(session.GraphSchemaVersion),
		OriginHost:     logToken(session.OriginHost),
		ControllerHost: logToken(session.ControllerHost),
		WorkflowMode:   logToken(session.WorkflowMode),
		ApprovalMode:   logToken(session.ApprovalMode),
		GraphHash:      logToken(session.GraphHash),
		Adaptive:       session.AdaptiveEnabled,
		ApprovalSteps:  approval,
		ExportRuntime:  map[string]string{"os": runtime.GOOS, "arch": runtime.GOARCH, "go": runtime.Version()},
	}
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
