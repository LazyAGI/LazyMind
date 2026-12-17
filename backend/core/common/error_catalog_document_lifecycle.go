package common

import "net/http"

func init() {
	for _, source := range []string{
		"incomplete or oversized part", "复制任务内容不完整", "没有可复制的文件",
	} {
		registerAdditionalErrorAlias(source, "Invalid request", http.StatusBadRequest, 2000103)
	}
	for _, source := range []string{
		"无法验证复制权限", "复制账户已失效或租户已变化",
	} {
		registerAdditionalErrorAlias(source, "forbidden", http.StatusForbidden, 2000102)
	}
	for _, source := range []string{
		"upload directory unavailable", "upload session closed", "upload binding changed",
		"upload receipt binding changed", "upload task already has a different receipt",
		"reusable file changed", "reusable zip changed",
		"删除清理任务失效，已保留原件", "历史复制任务结果未知，请核对目标后重新创建任务",
		"原件绑定已变化，已停止清理", "复制任务与目标文档不匹配", "复制任务回执重复",
		"复制任务已不存在", "复制任务已变化", "复制任务已失效",
		"复制来源或目标已变化，请重新复制", "复制源文档不可用", "复制目标文件夹不可用",
		"所选文件尚未解析，无法复制", "等待复制完成", "等待索引删除完成",
	} {
		registerAdditionalErrorAlias(source, "Conflict", http.StatusConflict, 2000107)
	}
	for _, source := range []string{
		"复制回执不匹配或文件未被接收", "复制服务未确认全部文件", "复制服务未能完成任务",
		"复制服务未能确认全部文件", "目标文件复制失败", "等待复制回执超时，请核对后重新复制",
		"索引服务未确认删除全部文档，已保留原件",
	} {
		registerAdditionalErrorAlias(source, "Upstream service error", http.StatusBadGateway, 2000110)
	}
	for _, source := range []string{
		"cannot create upload part", "upload transaction failed", "cannot verify uploaded file",
		"unexpected upload directory", "upload path could not be verified", "无法核对原件引用，已保留原件",
	} {
		registerAdditionalErrorAlias(source, "Internal server error", http.StatusInternalServerError, 2000000)
	}
	registerAdditionalErrorPattern("cycle in document subtree at %q", "Internal server error", http.StatusInternalServerError, 2000000)
}
