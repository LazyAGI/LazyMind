package chat

import (
	"context"
	"encoding/json"

	"gorm.io/gorm"
	"lazymind/core/common/askuser"
	"lazymind/core/common/orm"
)

// A preparation may be durable even when starting its session failed. Restore
// that exact owned launch brief on a direct continuation of the same turn;
// neither an older task nor model-authored trigger arguments are a substitute.
func workflowUnstartedContinuation(ctx context.Context, db *gorm.DB, histories []orm.ChatHistory,
	query, owner, conversationID string, explicitRefs []string,
) (map[string]any, error) {
	if !isExactWorkflowContinue(query) || len(histories) == 0 {
		return nil, nil
	}
	latest := histories[len(histories)-1]
	var preparations []orm.WorkflowPreparation
	if err := db.WithContext(ctx).Where("owner_user_id = ? AND consumed_at IS NULL AND created_at >= ?",
		owner, latest.CreateTime).Order("created_at DESC").Find(&preparations).Error; err != nil {
		return nil, err
	}
	for _, prepared := range preparations {
		var request struct {
			OriginRef  string         `json:"origin_ref"`
			OriginHost string         `json:"origin_host"`
			HistoryID  string         `json:"trigger_history_id"`
			Context    string         `json:"request_context"`
			RevisionID string         `json:"revision_id"`
			Values     map[string]any `json:"clarification_values"`
		}
		var response struct {
			Status      string `json:"status"`
			WorkflowRef string `json:"workflow_ref"`
		}
		if json.Unmarshal(prepared.RequestJSON, &request) != nil || json.Unmarshal(prepared.ResponseJSON, &response) != nil {
			continue
		}
		if request.OriginHost != "lazymind" || request.OriginRef != conversationID || request.HistoryID != latest.ID ||
			request.Context == "" || response.Status != "ready" || response.WorkflowRef == "" {
			continue
		}
		for _, ref := range explicitRefs {
			if ref != response.WorkflowRef {
				return nil, nil
			}
		}
		return map[string]any{"workflow_ref": response.WorkflowRef, "revision_id": request.RevisionID,
			"original_request": request.Context, "values": request.Values}, nil
	}
	return nil, nil
}

// Only the persisted, owned card determines the workflow identity and previous
// values. The browser submits answers, never a replacement launch context.
func workflowAskContinuation(histories []orm.ChatHistory, submission map[string]any) map[string]any {
	index := submittedAskHistoryIndex(histories, submission)
	if index < 0 {
		return nil
	}
	var ext struct {
		Pending struct {
			Workflow        map[string]string `json:"workflow"`
			OriginalRequest string            `json:"original_request"`
		} `json:"ask_pending"`
	}
	if json.Unmarshal(histories[index].Ext, &ext) != nil {
		return nil
	}
	metadata := ext.Pending.Workflow
	// Discovery may ask a generic question before selecting a workflow. Keep
	// its owned source request too; an answer is not a replacement task brief.
	if metadata["workflow_ref"] == "" {
		original := ext.Pending.OriginalRequest
		if original == "" {
			original = histories[index].Content
		}
		if original == "" {
			return nil
		}
		return map[string]any{"original_request": original}
	}
	values := map[string]any{}
	if encoded := metadata["values_json"]; encoded != "" {
		if json.Unmarshal([]byte(encoded), &values) != nil {
			return nil
		}
	}
	body, _ := json.Marshal(submission)
	var payload askAnswersStructuredPayload
	if json.Unmarshal(body, &payload) != nil {
		return nil
	}
	for _, question := range payload.Questions {
		if question.ID == "" || len(question.Answer) == 0 || string(question.Answer) == "null" {
			continue
		}
		var answer struct {
			Value any    `json:"value"`
			Other string `json:"otherText"`
		}
		if json.Unmarshal(question.Answer, &answer) != nil {
			return nil
		}
		if text, ok := answer.Value.(string); ok && text == askuser.Other {
			answer.Value = answer.Other
		}
		if list, ok := answer.Value.([]any); ok {
			for i, value := range list {
				if value == askuser.Other {
					list[i] = answer.Other
				}
			}
		}
		values[question.ID] = answer.Value
	}
	return map[string]any{"workflow_ref": metadata["workflow_ref"], "revision_id": metadata["revision_id"],
		"startup_request_id": metadata["startup_request_id"], "original_request": metadata["original_request"],
		"values": values}
}
