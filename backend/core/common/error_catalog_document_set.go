package common

import "net/http"

func init() {
	registerAdditionalErrorAlias("所选原件与会话不一致，请重新选择并发起新问答", "Conflict", http.StatusConflict, 2000107)
	registerAdditionalErrorAlias("无权读取所选资料", "forbidden", http.StatusForbidden, ErrCodeForbidden)
	for _, source := range []string{"暂时无法核对资料库", "暂时无法核对账号权限", "暂时无法核对原件"} {
		registerAdditionalErrorAlias(source, "Upstream service error", http.StatusServiceUnavailable, 2000110)
	}
	for _, source := range []string{"请仅指定 1 至 12 份不重复的原件并输入问题", "请选择可读的 PDF（最多 100 MiB）、Markdown 或 TXT（最多 8 MiB）原件"} {
		registerAdditionalErrorAlias(source, "Invalid request", http.StatusBadRequest, 2000103)
	}
	registerAdditionalErrorPattern("session_ids must belong to user %q and must not contain plugin or document set conversations", "Invalid request", http.StatusBadRequest, 2000103)
}
