package workflow

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"gorm.io/gorm"
	"lazymind/core/common/orm"
	"lazymind/core/workflow/controlstore"
	"lazymind/core/workflow/executor"
	"lazymind/core/workflow/graphengine"
	"lazymind/core/workflow/publication"
)

var imageWorkflowRouteLine = regexp.MustCompile(`(?m)^[ \t]*WORKFLOW[ \t]*:[ \t]*([A-Z][A-Z0-9_]*)[ \t\r]*$`)

// ResolveImagePostprocessControl supplies the built-in image workflow's terminal
// decision for external completion. The review applies the saved decision.
func ResolveImagePostprocessControl(ctx context.Context, db *gorm.DB, session *orm.WorkflowSession, attempt executor.AttemptContext) (*executor.Control, error) {
	if session.WorkflowRef != "builtin:image-workflow" || session.WorkflowRevisionID == "" ||
		attempt.StepID != "generate_image" || attempt.Metadata["executor_host"] != graphengine.ExternalModelExecutor {
		return nil, nil
	}
	graph, err := loadSessionGraph(ctx, db, session)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(graph.Nodes[attempt.StepID].TerminalTools, "select_image_postprocess_route") {
		return nil, nil
	}

	const material = "workflow_routing"
	binding, _ := attempt.Inputs[material].(map[string]any)
	revisionID, _ := binding["source_revision_id"].(string)
	if binding["source_type"] != "artifact" || revisionID == "" {
		return nil, controlstore.Reject("INVALID_IMAGE_WORKFLOW_ROUTING", "generate_image requires a bound workflow_routing artifact")
	}
	var revision orm.WorkflowSlotRevision
	if err := db.WithContext(ctx).Take(&revision, "id = ? AND session_id = ? AND slot_id = ?", revisionID, session.ID, material).Error; err != nil {
		return nil, fmt.Errorf("load bound image workflow routing: %w", err)
	}
	if revision.HumanArtifactID != nil {
		revision.ContentSnapshot, err = controlstore.ResolveValue(db.WithContext(ctx), revision)
		if err != nil {
			return nil, fmt.Errorf("read bound image workflow routing: %w", err)
		}
		revision.HumanArtifactID = nil
	}
	if hash, _ := binding["content_hash"].(string); strings.TrimSpace(hash) != "" && strings.TrimSpace(hash) != "sha256:"+controlstore.Hash(revision.ContentSnapshot) {
		return nil, controlstore.Reject("ATTEMPT_INPUT_CHANGED", "workflow_routing changed after the Attempt was bound")
	}
	routing, err := publication.Bytes(db.WithContext(ctx), revision)
	if err != nil {
		return nil, fmt.Errorf("read bound image workflow routing: %w", err)
	}
	matches := imageWorkflowRouteLine.FindAllSubmatch(routing, 2)
	if len(matches) != 1 {
		return nil, controlstore.Reject("INVALID_IMAGE_WORKFLOW_ROUTING", "workflow_routing must contain exactly one WORKFLOW line")
	}
	// Keep this mapping aligned with select_image_postprocess_route in image_workflow_support.py.
	switch string(matches[0][1]) {
	case "CREATE_NEW", "KB_STYLE", "REFERENCE_GENERATE":
		return &executor.Control{NextStep: "__end__"}, nil
	case "FIND_AND_EDIT", "EDIT_UPLOAD", "CREATE_ANIMATED", "ANIMATE_UPLOAD",
		"CREATE_STATIC_MEME", "CREATE_ANIMATED_MEME", "CREATE_MEME_PACK":
		return &executor.Control{NextStep: "enhance_image"}, nil
	default:
		return nil, controlstore.Reject("INVALID_IMAGE_WORKFLOW_ROUTING", "workflow_routing specifies an unsupported image workflow type")
	}
}
