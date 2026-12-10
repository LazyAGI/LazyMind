package doc

import (
	"lazymind/core/common/orm"
	"regexp"
	"strings"
)

type ProcessingDiagnostic struct {
	Stage    string `json:"stage"`
	Code     string `json:"code"`
	Message  string `json:"message"`
	TaskID   string `json:"task_id,omitempty"`
	Recovery string `json:"recovery"`
}

var diagnosticURL = regexp.MustCompile(`(?i)https?://[^\s<>"']+`)
var diagnosticBearer = regexp.MustCompile(`(?i)bearer\s+[^\s,;"']+`)
var diagnosticSecret = regexp.MustCompile(`(?i)(authorization|bearer|api[_-]?key|token|password|secret|signature|sig)["']?\s*[:= ]\s*["']?[^\s,;"'}]+`)

const missingProcessingFileMessage = "解析所需文件或目录不可用。请检查原文件是否仍可读取，再重试解析；若原文件缺失，请重新上传。"

func isMissingProcessingFile(message string) bool {
	lower := strings.ToLower(message)
	for _, marker := range []string{"[winerror 2]", "[winerror 3]", "[errno 2]", "no such file or directory"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// UI/MCP diagnostics must not carry upstream signed URLs, credentials or tracebacks.
func SafeProcessingMessage(raw string) string {
	text := extractParseTaskErrorMessage(raw)
	if strings.Contains(strings.ToLower(text), "no algorithm binding") {
		return "当前知识库缺少解析算法绑定，请恢复知识库配置后重试。"
	}
	if isMissingProcessingFile(text) {
		return missingProcessingFileMessage
	}
	if strings.Contains(text, "[_DocumentStore] Failed to upsert segment data for group") {
		return "解析结果写入正文存储失败。请重新解析；若仍失败，请检查正文存储的格式兼容性与服务状态。"
	}
	for _, marker := range []string{"Traceback (", "\n  File ", "\ngoroutine ", "\n\tat "} {
		if i := strings.Index(text, marker); i >= 0 {
			text = text[:i]
		}
	}
	text = diagnosticURL.ReplaceAllString(text, "[URL omitted]")
	text = diagnosticBearer.ReplaceAllString(text, "[credential omitted]")
	text = diagnosticSecret.ReplaceAllString(text, "[credential omitted]")
	text = strings.TrimSpace(text)
	if text == "" {
		return "解析服务未返回具体原因，请根据任务 ID 检查任务记录。"
	}
	runes := []rune(text)
	if len(runes) > 500 {
		text = string(runes[:500]) + "…"
	}
	return text
}

func processingDiagnostic(state orm.DocumentProcessingState, task orm.Task, raw, code, message string) *ProcessingDiagnostic {
	d := &ProcessingDiagnostic{Stage: "processing", Code: code, TaskID: task.ID, Message: message, Recovery: "可明确要求重新解析；若仍失败，请根据任务 ID 检查文件或解析服务。"}
	stages := []struct{ stage, status, code, message string }{{"parse", state.ParseStatus, state.ParseErrorCode, state.ParseErrorMessage}, {"chunk", state.ChunkStatus, state.ChunkErrorCode, state.ChunkErrorMessage}, {"index", state.IndexStatus, state.IndexErrorCode, state.IndexErrorMessage}}
	failed := NormalizeTaskStateForUI(raw) == "FAILED"
	for _, s := range stages {
		if s.status == "failed" {
			failed = true
			if s.code != "" || s.message != "" {
				d.Stage = s.stage
				d.Code = s.code
				d.Message = s.message
				break
			}
		}
	}
	if !failed {
		return nil
	}
	if d.Code == "" {
		d.Code = "PROCESSING_FAILED"
		if isMissingProcessingFile(d.Message) {
			d.Code = "FILE_NOT_FOUND"
		}
	}
	d.Message = SafeProcessingMessage(d.Message)
	return d
}

func DocumentProcessingStatus(level string, state orm.DocumentProcessingState) string {
	if level == "stored" {
		return "not_requested"
	}
	if state.ParseStatus == "failed" || (level != "parsed" && state.ChunkStatus == "failed") {
		return "failed"
	}
	status := state.IndexStatus
	switch level {
	case "parsed":
		status = state.ParseStatus
	case "chunked":
		status = state.ChunkStatus
	}
	switch status {
	case "pending", "running", "failed":
		return status
	case "succeeded":
		return "ready"
	default:
		return "unknown"
	}
}
