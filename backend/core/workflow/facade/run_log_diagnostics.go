package facade

import (
	"context"

	"lazymind/core/common/orm"
)

// Only persisted, allowlisted run fields belong in this snapshot. A missing
// value is omitted rather than taken from the user's current configuration.
type runLogDiagnostics struct {
	WorkflowID     string `json:"workflow_id,omitempty"`
	RevisionID     string `json:"workflow_revision_id,omitempty"`
	RevisionNo     int64  `json:"workflow_revision_no,omitempty"`
	TreeHash       string `json:"workflow_tree_hash,omitempty"`
	GraphVersion   string `json:"graph_schema_version,omitempty"`
	OriginHost     string `json:"origin_host,omitempty"`
	ControllerHost string `json:"controller_host,omitempty"`
	WorkflowMode   string `json:"workflow_mode,omitempty"`
	ApprovalMode   string `json:"approval_mode,omitempty"`
}

func (h Handler) readRunLogDiagnostics(ctx context.Context, runID, owner string) *runLogDiagnostics {
	var session orm.WorkflowSession
	err := h.Store.Database().WithContext(ctx).
		Select("plugin_id", "plugin_revision_id", "plugin_revision_no", "plugin_tree_hash",
			"graph_schema_version", "origin_host", "controller_host", "workflow_mode", "approval_mode").
		Where("id = ? AND create_user_id = ?", runID, owner).Take(&session).Error
	if err != nil {
		return nil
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
	}
}

// Error details come from known machine codes. Free-form provider errors and
// tool output can contain sensitive data and must not be copied into a ZIP.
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
