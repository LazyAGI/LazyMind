package doc

import (
	"context"
	"errors"
	"net/http"
	"time"

	"lazymind/core/common"
	"lazymind/core/log"
)

type addResultItem struct {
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

func callExternalAddDocsContext(ctx context.Context, req addRequest) ([]addResultItem, error) {
	url := common.JoinURL(parsingServiceEndpoint(), "/v1/docs/add")
	log.Logger.Info().
		Str("handler", "StartTask").
		Str("external_url", url).
		Int("items_count", len(req.Items)).
		Any("request_body", req).
		Msg("calling external add-docs request")
	for i, item := range req.Items {
		log.Logger.Info().
			Str("handler", "StartTask").
			Str("external_url", url).
			Int("item_index", i).
			Str("doc_id", item.DocID).
			Str("file_path", item.FilePath).
			Any("metadata", item.Metadata).
			Msg("calling external add-docs item")
	}
	var resp any
	if err := common.ApiPost(ctx, url, req, nil, &resp, 15*time.Second); err != nil {
		log.Logger.Error().
			Err(err).
			Str("handler", "StartTask").
			Str("external_url", url).
			Int("items_count", len(req.Items)).
			Any("request_body", req).
			Msg("external add-docs request failed")
		return nil, err
	}
	log.Logger.Info().
		Str("handler", "StartTask").
		Str("external_url", url).
		Int("items_count", len(req.Items)).
		Any("request_body", req).
		Any("response_body", resp).
		Msg("external add-docs request succeeded")
	return parseAddResponse(resp, req), nil
}

func callExternalReparseDocs(r *http.Request, req reparseRequest) ([]string, error) {
	url := common.JoinURL(parsingServiceEndpoint(), "/v1/docs/reparse")
	log.Logger.Info().
		Str("handler", "StartReparseTask").
		Str("external_url", url).
		Int("doc_count", len(req.DocIDs)).
		Strs("doc_ids", req.DocIDs).
		Str("kb_id", req.KbID).
		Strs("ng_names", req.NgNames).
		Msg("calling external reparse-docs request")
	var resp reparseResponse
	if err := common.ApiPost(r.Context(), url, req, nil, &resp, 15*time.Second); err != nil {
		log.Logger.Error().
			Err(err).
			Str("handler", "StartReparseTask").
			Str("external_url", url).
			Int("doc_count", len(req.DocIDs)).
			Strs("ng_names", req.NgNames).
			Msg("external reparse-docs request failed")
		return nil, err
	}
	taskIDs := parseReparseTaskIDs(resp)
	log.Logger.Info().
		Str("handler", "StartReparseTask").
		Str("external_url", url).
		Int("doc_count", len(req.DocIDs)).
		Strs("ng_names", req.NgNames).
		Int("task_id_count", len(taskIDs)).
		Strs("lazyllm_task_ids", taskIDs).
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

// The Worker may reject individual operations inside a successful HTTP
// response. Match immutable target identities, never filenames or list order.
type copyReceipt struct {
	transferItem
	TaskID   string `json:"task_id"`
	Status   string `json:"status"`
	Accepted bool   `json:"accepted"`
}

func callExternalTransferDocs(ctx context.Context, req transferRequest) ([]copyReceipt, error) {
	var resp struct {
		Code int `json:"code"`
		Data struct {
			Items []copyReceipt `json:"items"`
		} `json:"data"`
	}
	url := common.JoinURL(parsingServiceEndpoint(), "/v1/docs/transfer")
	if err := common.ApiPost(ctx, url, req, nil, &resp, 15*time.Second); err != nil {
		return nil, err
	}
	if resp.Code != 200 || len(resp.Data.Items) != len(req.Items) || len(req.Items) == 0 {
		return nil, errors.New("复制服务未确认全部文件")
	}
	expected := make(map[string]transferItem, len(req.Items))
	for _, item := range req.Items {
		expected[item.TargetDocID] = item
	}
	seenTasks := map[string]bool{}
	for _, reply := range resp.Data.Items {
		item, found := expected[reply.TargetDocID]
		if !found || item != reply.transferItem || !reply.Accepted || seenTasks[reply.TaskID] || reply.TaskID == "" || reply.Status == "" {
			return nil, errors.New("复制回执不匹配或文件未被接收")
		}
		seenTasks[reply.TaskID] = true
		delete(expected, reply.TargetDocID)
	}
	return resp.Data.Items, nil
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

func parseAddResponse(resp any, req addRequest) []addResultItem {
	items := make([]addResultItem, 0)
	for _, in := range req.Items {
		items = append(items, addResultItem{
			TaskID:         firstString(in.Metadata, "task_id", "external_task_id"),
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
		return items
	}
	parseArray := func(arr []any) []addResultItem {
		parsed := make([]addResultItem, 0, len(arr))
		for i, one := range arr {
			m, ok := one.(map[string]any)
			if !ok {
				continue
			}
			fallback := addResultItem{}
			if i < len(items) {
				fallback = items[i]
			}
			meta := nestedMap(m, "metadata")
			if len(meta) == 0 {
				meta = fallback.Metadata
			}
			parsed = append(parsed, addResultItem{
				TaskID:         firstAnyStringWithMeta(m, meta, fallback.TaskID, "task_id", "id", "service_task_id"),
				DocID:          firstAnyStringWithMeta(m, meta, fallback.DocID, "doc_id", "document_id"),
				FilePath:       firstAnyStringWithMeta(m, meta, fallback.FilePath, "file_path", "path"),
				DisplayName:    firstAnyStringWithMeta(m, meta, fallback.DisplayName, "display_name", "filename", "name"),
				CoreTaskID:     firstAnyStringWithMeta(m, meta, fallback.CoreTaskID, "core_task_id"),
				CoreDocumentID: firstAnyStringWithMeta(m, meta, fallback.CoreDocumentID, "core_document_id"),
				Metadata:       meta,
			})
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
	return items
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
