package workflowtool

import (
	"context"
	"encoding/json"

	"lazymind/core/workflow/controlstore"
	"lazymind/core/workflow/executor"
)

// Only these model-free publishers may return service-owned image outputs.
// Chat checks their exact import binding against the immutable package.
func imagePublisher(name string) (step, slot string) {
	switch name {
	case "classify_image_request":
		return "classify_request", "route_plan"
	case "save_validated_meme_brief":
		return "meme_brief", "meme_brief_data"
	}
	return "", ""
}

func boundImageCount(value any) int {
	switch v := value.(type) {
	case []any:
		count := 0
		for _, item := range v {
			count += boundImageCount(item)
		}
		return count
	case map[string]any:
		if nested, ok := v["value"]; ok && nested != nil {
			return boundImageCount(nested)
		}
		for _, key := range []string{"source_id", "source_revision_id", "path", "image_url", "url"} {
			if ref, ok := v[key].(string); ok && ref != "" {
				return 1
			}
		}
	case string:
		if v != "" {
			return 1
		}
	}
	return 0
}

func imagePublisherContext(contract executor.AttemptContext, name string) (map[string]any, error) {
	step, slot := imagePublisher(name)
	if step == "" || contract.StepID != step || contract.DeclaredOutputTypes[slot] != "json" {
		return nil, controlstore.Reject("TOOL_NOT_ALLOWED", "Image publisher does not match the pinned step and output")
	}
	return map[string]any{
		"revision": contract.WorkflowRevision, "step_id": contract.StepID,
		"launch_user_input": contract.LaunchRequest, "current_user_input": contract.UserRequest,
		"source_count": boundImageCount(contract.Inputs["source_image"]),
	}, nil
}

func (s *Service) publishImageResult(ctx context.Context, contract executor.AttemptContext, name string, result Result) (Result, error) {
	_, slot := imagePublisher(name)
	if _, err := imagePublisherContext(contract, name); err != nil {
		return Result{}, err
	}
	encoded, err := json.Marshal(result.Result)
	if err != nil {
		return Result{}, err
	}
	var reply struct {
		Status  string              `json:"status"`
		Outputs []executor.Artifact `json:"publication_outputs"`
	}
	if json.Unmarshal(encoded, &reply) != nil || reply.Status != "ok" || len(reply.Outputs) != 1 {
		return Result{}, controlstore.Reject("INVALID_ARTIFACT", "Image publisher returned no validated output")
	}
	output := reply.Outputs[0]
	if output.Slot != slot || output.ContentType != "json" || output.Seq != 1 {
		return Result{}, controlstore.Reject("INVALID_ARTIFACT", "Image publisher output does not match its declared slot")
	}
	// The sink checks the handle under the session lock and deduplicates
	// (attempt, slot, seq), including replay after a publication failure.
	if err := (executor.DBArtifactSink{DB: s.DB}).Save(ctx, contract, output); err != nil {
		return Result{}, err
	}
	var public map[string]any
	if err := json.Unmarshal(encoded, &public); err != nil {
		return Result{}, err
	}
	delete(public, "publication_outputs")
	public["artifact"] = map[string]any{"saved": true, "slot": slot, "seq": 1}
	result.Result = public
	return result, nil
}
