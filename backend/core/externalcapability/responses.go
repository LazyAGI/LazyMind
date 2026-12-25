package externalcapability

import (
	"encoding/json"
	"strings"

	"lazymind/core/capability"
)

// Only assistant text and token counts belong in model.chat results and audits.
// A Responses output may also contain private reasoning or tool arguments.
func decodeModelResponse(raw []byte, model string) (capability.InvokeExternalModelResult, error) {
	var response struct {
		ID         string `json:"id"`
		Status     string `json:"status"`
		Incomplete struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Output []struct {
			Type    string `json:"type"`
			Role    string `json:"role"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
		Usage struct {
			Input  int64 `json:"input_tokens"`
			Output int64 `json:"output_tokens"`
			Total  int64 `json:"total_tokens"`
		} `json:"usage"`
	}
	invalid := capability.NewError(capability.Unavailable, "model.chat", "model returned no usable text response", false, nil)
	if err := json.Unmarshal(raw, &response); err != nil {
		return capability.InvokeExternalModelResult{}, invalid
	}
	finish := "stop"
	if response.Status == "incomplete" && response.Incomplete.Reason == "max_output_tokens" {
		finish = "length"
	} else if response.Status != "completed" {
		return capability.InvokeExternalModelResult{}, invalid
	}
	var text strings.Builder
	for _, item := range response.Output {
		if item.Type != "message" || item.Role != "assistant" {
			continue
		}
		for _, part := range item.Content {
			if part.Type == "output_text" {
				text.WriteString(part.Text)
			}
		}
	}
	if text.Len() == 0 {
		return capability.InvokeExternalModelResult{}, invalid
	}
	return capability.InvokeExternalModelResult{
		ID: response.ID, Model: model, Content: text.String(), FinishReason: finish,
		Usage: capability.ExternalModelUsage{PromptTokens: response.Usage.Input, CompletionTokens: response.Usage.Output, TotalTokens: response.Usage.Total},
	}, nil
}
