package common

import "net/http"

func init() {
	for _, source := range []string{"invalid bibliography_mode", "invalid bibtex publication fields"} {
		registerAdditionalErrorAlias(source, "Invalid paper library data", http.StatusBadRequest, 2005125)
	}
	for _, source := range []string{"private paper identity changed", "copied pdf changed before bibliography extraction"} {
		registerAdditionalErrorAlias(source, "The paper library changed; refresh and retry", http.StatusConflict, 2005138)
	}
	for _, source := range []string{"账号或资料库权限已变化，请重新登录后再试", "目标论文库已不可编辑", "任务与请求账号不一致"} {
		registerAdditionalErrorAlias(source, "forbidden", http.StatusForbidden, ErrCodeForbidden)
	}
	registerAdditionalErrorAlias("pdf 未关联到指定题录，请先核对附件", "The PDF was saved but its paper association failed; retry the import", http.StatusInternalServerError, 2005115)
	registerAdditionalErrorAlias("仅保存题录的批次不执行后台补全", "There are no failed import items to retry", http.StatusConflict, 2005163)
	for _, source := range []string{"invalid paper copy directory", "paper copy directory unavailable", "replay existing pdf receipt"} {
		registerAdditionalErrorAlias(source, "Internal server error", http.StatusInternalServerError, 2000000)
	}
}
