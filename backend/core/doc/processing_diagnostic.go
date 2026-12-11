package doc

import (
	"errors"
	"regexp"
	"strings"

	"lazymind/core/common/orm"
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

var errMinerUAuthentication = errors.New("MinerU 鉴权失败，请检查或更新 MinerU API Key 后重试。")

const vectorWriteFailure = "[_DocumentStore] Failed to upsert segments for group "

func isMinerUAuthFailure(code, message string) bool {
	message = strings.ToLower(message)
	return strings.Contains(message, "mineru") &&
		((strings.EqualFold(code, "KeyAuthError") || strings.EqualFold(code, "AllKeysExhaustedError")) || strings.Contains(message, "401") || strings.Contains(message, "403"))
}

func isVectorWriteFailure(message string) bool {
	return strings.Contains(message, vectorWriteFailure)
}

func taskProcessingMessage(code, message string) string {
	if isMinerUAuthFailure(code, message) {
		return errMinerUAuthentication.Error()
	}
	return SafeProcessingMessage(message)
}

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
	if isVectorWriteFailure(text) {
		return "建立向量索引时写入失败。请检查向量服务后重试建立索引。"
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

func processingDiagnostic(state orm.DocumentProcessingState, task orm.Task, observedLevel, raw, code, message string) *ProcessingDiagnostic {
	d := &ProcessingDiagnostic{Stage: "processing", Code: code, TaskID: task.ID, Message: message, Recovery: "可明确要求重新解析；若仍失败，请根据任务 ID 检查文件或解析服务。"}
	failed := NormalizeTaskStateForUI(raw) == "FAILED"
	if observedLevel == ProcessingLevelParsed && failed && state.ParseStatus == "failed" {
		d.Stage = "parse"
		if code == "" {
			d.Code = state.ParseErrorCode
		}
		if message == "" {
			d.Message = state.ParseErrorMessage
		}
	} else {
		stages := []struct{ stage, status, code, message string }{{"parse", state.ParseStatus, state.ParseErrorCode, state.ParseErrorMessage}, {"chunk", state.ChunkStatus, state.ChunkErrorCode, state.ChunkErrorMessage}, {"index", state.IndexStatus, state.IndexErrorCode, state.IndexErrorMessage}}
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
	d.Message = taskProcessingMessage(d.Code, d.Message)
	if d.Stage == "index" {
		d.Recovery = "检查向量模型及向量存储后，重新建立索引。"
	} else if d.Message == errMinerUAuthentication.Error() {
		d.Recovery = errMinerUAuthentication.Error()
	}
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
	case "pending", "queued", "running", "failed":
		return status
	case "succeeded":
		return "ready"
	default:
		return "unknown"
	}
}

// DocumentBodyProcessingStatus reports the readiness of the parsed body.
func DocumentBodyProcessingStatus(observedLevel string, state orm.DocumentProcessingState) string {
	if observedLevel == ProcessingLevelStored {
		return "not_requested"
	}
	switch state.ParseStatus {
	case "succeeded":
		return "ready"
	case "pending", "running", "failed":
		return state.ParseStatus
	default:
		return "unknown"
	}
}

// ObservedDocumentProcessingStatus reports status at the submitted level when available.
func ObservedDocumentProcessingStatus(observedLevel, configuredLevel string, state orm.DocumentProcessingState) string {
	level := strings.TrimSpace(observedLevel)
	if level == "" {
		level = configuredLevel
	}
	return DocumentProcessingStatus(level, state)
}
