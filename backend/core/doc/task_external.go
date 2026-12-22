package doc

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"lazymind/core/common"
	"lazymind/core/log"
)

type addResultItem struct {
	Rejection      string
	TaskID         string
	DocID          string
	FilePath       string
	DisplayName    string
	CoreTaskID     string
	CoreDocumentID string
	Metadata       map[string]any
}

type addFileItem struct {
	FilePath string         `json:"file_path"`
	DocID    string         `json:"doc_id,omitempty"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

type addRequest struct {
	Items           []addFileItem  `json:"items"`
	KbID            string         `json:"kb_id,omitempty"`
	SourceType      string         `json:"source_type,omitempty"`
	IdempotencyKey  string         `json:"idempotency_key,omitempty"`
	ModelConfig     map[string]any `json:"llm_config,omitempty"`
	OCRConfig       map[string]any `json:"ocr_config,omitempty"`
	ProcessingLevel string         `json:"processing_level,omitempty"`
}

type reparseRequest struct {
	DocIDs          []string       `json:"doc_ids"`
	KbID            string         `json:"kb_id,omitempty"`
	NgNames         []string       `json:"ng_names,omitempty"`
	Strategy        string         `json:"strategy,omitempty"`
	IdempotencyKey  string         `json:"idempotency_key,omitempty"`
	ModelConfig     map[string]any `json:"llm_config,omitempty"`
	OCRConfig       map[string]any `json:"ocr_config,omitempty"`
	ProcessingLevel string         `json:"processing_level,omitempty"`
}

// transferItem no longer carries source/target algo IDs after the node-group
// refactor; DocServer validates that both sides bind the same algo set.
type transferItem struct {
	DocID       string `json:"doc_id"`
	TargetDocID string `json:"target_doc_id,omitempty"`
	SourceKbID  string `json:"source_kb_id,omitempty"`
	TargetKbID  string `json:"target_kb_id,omitempty"`
	Mode        string `json:"mode,omitempty"`
}

type transferRequest struct {
	Items          []transferItem `json:"items"`
	IdempotencyKey string         `json:"idempotency_key,omitempty"`
}

func callExternalAddDocs(r *http.Request, req addRequest) ([]addResultItem, error) {
	return callExternalAddDocsContext(r.Context(), req)
}

// Model/OCR credentials can appear in both the request and a validation
// error's echoed input. Keep transport diagnostics independent of either body.
func logParseSubmissionError(handler string, count int, err error) {
	event := log.Logger.Error().Str("handler", handler).Int("doc_count", count)
	var upstream *common.HTTPError
	if errors.As(err, &upstream) {
		event.Int("http_status", upstream.StatusCode)
	}
	event.Msg("document service submission failed")
}

func callExternalAddDocsContext(ctx context.Context, req addRequest) ([]addResultItem, error) {
	url := common.JoinURL(parsingServiceEndpoint(), "/v1/docs/add")
	log.Logger.Info().
		Str("handler", "StartTask").
		Int("items_count", len(req.Items)).
		Msg("calling external add-docs request")
	var resp any
	if err := common.ApiPost(ctx, url, req, nil, &resp, 15*time.Second); err != nil {
		logParseSubmissionError("StartTask", len(req.Items), err)
		return nil, err
	}
	log.Logger.Info().
		Str("handler", "StartTask").
		Int("items_count", len(req.Items)).
		Msg("external add-docs request succeeded")
	items := parseAddResponse(resp, req)
	if len(items) != len(req.Items) {
		return nil, &DocumentServiceError{Code: DocumentServiceUnavailable, Message: missingParseReceiptMessage}
	}
	if len(items) == 1 && items[0].Rejection != "" {
		return nil, &DocumentServiceError{Code: DocumentServiceUnavailable, Message: items[0].Rejection}
	}
	return items, nil
}

func callExternalReparseDocs(r *http.Request, req reparseRequest) ([]string, error) {
	url := common.JoinURL(parsingServiceEndpoint(), "/v1/docs/reparse")
	log.Logger.Info().
		Str("handler", "StartReparseTask").
		Int("doc_count", len(req.DocIDs)).
		Msg("calling external reparse-docs request")
	var resp reparseResponse
	if err := common.ApiPost(r.Context(), url, req, nil, &resp, 15*time.Second); err != nil {
		logParseSubmissionError("StartReparseTask", len(req.DocIDs), err)
		return nil, err
	}
	taskIDs := parseReparseTaskIDs(resp)
	log.Logger.Info().
		Str("handler", "StartReparseTask").
		Int("doc_count", len(req.DocIDs)).
		Int("task_id_count", len(taskIDs)).
		Msg("external reparse-docs request succeeded")
	return taskIDs, nil
}

type reparseResponse struct {
	TaskIDs []string `json:"task_ids"`
	Data    struct {
		TaskIDs []string `json:"task_ids"`
	} `json:"data"`
}

func parseReparseTaskIDs(resp reparseResponse) []string {
	if len(resp.TaskIDs) > 0 {
		return resp.TaskIDs
	}
	return resp.Data.TaskIDs
}

func callExternalTransferDocs(r *http.Request, req transferRequest) error {
	url := common.JoinURL(parsingServiceEndpoint(), "/v1/docs/transfer")
	log.Logger.Info().
		Str("handler", "StartTask").
		Str("external_url", url).
		Int("items_count", len(req.Items)).
		Any("request_body", req).
		Msg("calling external transfer-docs request")
	for i, item := range req.Items {
		log.Logger.Info().
			Str("handler", "StartTask").
			Str("external_url", url).
			Int("item_index", i).
			Str("doc_id", item.DocID).
			Str("target_doc_id", item.TargetDocID).
			Str("source_kb_id", item.SourceKbID).
			Str("target_kb_id", item.TargetKbID).
			Str("mode", item.Mode).
			Msg("calling external transfer-docs item")
	}
	var resp map[string]any
	if err := common.ApiPost(r.Context(), url, req, nil, &resp, 15*time.Second); err != nil {
		log.Logger.Error().
			Err(err).
			Str("handler", "StartTask").
			Str("external_url", url).
			Int("items_count", len(req.Items)).
			Any("request_body", req).
			Msg("external transfer-docs request failed")
		return err
	}
	log.Logger.Info().
		Str("handler", "StartTask").
		Str("external_url", url).
		Int("items_count", len(req.Items)).
		Any("request_body", req).
		Any("response_body", resp).
		Msg("external transfer-docs request succeeded")
	return nil
}

func callExternalSuspendJob(r *http.Request, req ExternalCancelTaskRequest) error {
	url := common.JoinURL(parsingServiceEndpoint(), "/v1/tasks/cancel")
	var resp map[string]any
	return common.ApiPost(r.Context(), url, req, nil, &resp, 15*time.Second)
}

func callExternalSetNodeGroupLazyMode(ctx context.Context, groupName string, lazyMode *string) error {
	url := common.JoinURL(common.AlgoServiceEndpoint(), "/v1/ng/"+groupName+"/lazy_mode")
	if lazyMode != nil {
		url += "?lazy_mode=" + *lazyMode
	}
	return common.ApiPost(ctx, url, nil, nil, nil, 15*time.Second)
}

const missingParseReceiptMessage = "解析服务未返回对应的任务编号，请检查知识库解析配置后重试。"

func parseAddResponse(resp any, req addRequest) []addResultItem {
	items := make([]addResultItem, 0)
	byDoc := make(map[string]int, len(req.Items))
	for _, in := range req.Items {
		if in.DocID != "" {
			byDoc[in.DocID] = len(items)
		}
		items = append(items, addResultItem{
			DocID:          firstNonEmpty(in.DocID, firstString(in.Metadata, "doc_id", "document_id")),
			FilePath:       in.FilePath,
			DisplayName:    firstString(in.Metadata, "display_name", "filename", "name"),
			CoreTaskID:     firstString(in.Metadata, "core_task_id"),
			CoreDocumentID: firstString(in.Metadata, "core_document_id"),
			Metadata:       in.Metadata,
		})
	}

	root, ok := resp.(map[string]any)
	if !ok {
		return nil
	}
	parseArray := func(arr []any) []addResultItem {
		parsed := make([]addResultItem, 0, len(arr))
		for i, one := range arr {
			m, ok := one.(map[string]any)
			if !ok {
				continue
			}
			fallback := addResultItem{}
			if index, exists := byDoc[firstString(m, "doc_id", "document_id")]; exists {
				fallback = items[index]
			} else if i < len(items) {
				fallback = items[i]
			}
			meta := nestedMap(m, "metadata")
			// Never use task IDs supplied with the request as proof of acceptance.
			taskID := firstAnyStringWithMeta(m, meta, "", "task_id", "id", "service_task_id")
			if len(meta) == 0 {
				meta = fallback.Metadata
			}
			result := addResultItem{
				TaskID:         taskID,
				DocID:          firstAnyStringWithMeta(m, meta, fallback.DocID, "doc_id", "document_id"),
				FilePath:       firstAnyStringWithMeta(m, meta, fallback.FilePath, "file_path", "path"),
				DisplayName:    firstAnyStringWithMeta(m, meta, fallback.DisplayName, "display_name", "filename", "name"),
				CoreTaskID:     firstAnyStringWithMeta(m, meta, fallback.CoreTaskID, "core_task_id"),
				CoreDocumentID: firstAnyStringWithMeta(m, meta, fallback.CoreDocumentID, "core_document_id"),
				Metadata:       meta,
			}
			// DocServer can reject a single item in a successful HTTP batch.
			// Its task_id can be an older snapshot, not an acceptance receipt.
			if accepted, known := m["accepted"].(bool); known && !accepted {
				result.TaskID = ""
				result.Rejection = taskProcessingMessage(firstString(m, "error_code"), firstNonEmpty(
					firstString(m, "error_msg", "error_message", "message", "msg"), submissionReasonMissing))
			} else if strings.TrimSpace(result.TaskID) == "" {
				result.Rejection = missingParseReceiptMessage
			}
			parsed = append(parsed, result)
		}
		return parsed
	}
	for _, key := range []string{"items", "results", "data", "documents", "tasks"} {
		raw, exists := root[key]
		if !exists {
			continue
		}
		if arr, ok := raw.([]any); ok {
			if parsed := parseArray(arr); len(parsed) > 0 {
				return parsed
			}
			continue
		}
		if obj, ok := raw.(map[string]any); ok {
			for _, nestedKey := range []string{"items", "results", "documents", "tasks"} {
				nestedRaw, exists := obj[nestedKey]
				if !exists {
					continue
				}
				arr, ok := nestedRaw.([]any)
				if !ok {
					continue
				}
				if parsed := parseArray(arr); len(parsed) > 0 {
					return parsed
				}
			}
		}
	}
	return nil
}

func firstString(m map[string]any, keys ...string) string {
	for _, key := range keys {
		if v, ok := m[key]; ok {
			switch vv := v.(type) {
			case string:
				if vv != "" {
					return vv
				}
			}
		}
	}
	return ""
}

func firstAnyString(m map[string]any, fallback string, keys ...string) string {
	for _, key := range keys {
		if v, ok := m[key]; ok {
			switch vv := v.(type) {
			case string:
				if vv != "" {
					return vv
				}
			}
		}
	}
	return fallback
}

func firstAnyStringWithMeta(m map[string]any, meta map[string]any, fallback string, keys ...string) string {
	if v := firstAnyString(m, "", keys...); v != "" {
		return v
	}
	if len(meta) > 0 {
		if v := firstAnyString(meta, "", keys...); v != "" {
			return v
		}
	}
	return fallback
}

func nestedMap(m map[string]any, key string) map[string]any {
	if v, ok := m[key]; ok {
		if mm, ok := v.(map[string]any); ok {
			return mm
		}
	}
	return nil
}
