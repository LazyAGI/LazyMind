package common

import (
	"net/http"
	"strings"
)

func init() {
	for _, group := range []struct {
		code, status int
		message      string
		sources      []string
	}{
		{2005400, http.StatusInternalServerError, "Unable to load AI reading preferences or progress", []string{"读取 AI 阅读准备设置失败", "读取准备状态失败", "读取准备设置失败", "读取每日自动额度失败"}},
		{2005401, http.StatusBadRequest, "Invalid AI reading preparation settings", []string{"准备设置格式无效", "只能提交一份准备设置", "请选择有效的准备预设", "请提供所有阅读功能的准备方式", "%s 准备方式无效"}},
		{2005402, http.StatusBadRequest, "Select a supported preparation scope", []string{"请选择本篇需要准备的功能", "准备请求格式无效", "本篇准备仅支持 PDF 解析、公式、图片和表格", "准备范围重复"}},
		{2005403, http.StatusUnprocessableEntity, "Select an available document parser in AI reading preferences", []string{"文档解析服务不可用", "文档解析服务凭据不可用", "所选文档解析服务不可用，请在 AI 阅读准备中重新选择"}},
		{2005404, http.StatusUnprocessableEntity, "Select an available study model in AI reading preferences", []string{"研读模型不可用", "所选研读模型不可用，请在 AI 阅读准备中重新选择", "所选研读模型不可用，请在 AI 阅读准备中重新选择或配置。"}},
		{2005405, http.StatusForbidden, "The reading preparation account or permission is unavailable", []string{"阅读准备账户不可用", "阅读准备权限已撤销"}},
		{2005406, http.StatusConflict, "The original document is unavailable or changed; prepare its current version", []string{"原始文档不可用", "原始 PDF 已变化，请重新准备"}},
		{2005407, http.StatusConflict, "Automatic reading preparation stopped because its policy changed", []string{"自动准备策略已变化，本篇不再符合条件", "%s自动准备已停止", "自动准备策略已停止", "自动准备策略不存在", "%s未开启自动准备；缺少结果时请开启自动或手动准备"}},
		{2005408, http.StatusTooManyRequests, "The daily automatic reading preparation limit has been reached", []string{"已达到每日自动准备文档上限", "每日自动额度已用尽", "等待 PDF 解析自动额度：%s（%w）", "%w：%s今日已用 %d/%d 篇，将于次日自动继续"}},
		{2005409, http.StatusBadRequest, "Daily automatic PDF parsing and study limits must be 1–10000 papers; automatic concurrency must be 1", []string{"无效的研读数量上限", "每日自动文档和每篇研读数量须为 1–100；自动并发目前固定为 1", "每日自动解析和精读额度须为 1–10000 篇；自动并发目前固定为 1", "无效的自动额度身份"}},
		{2005410, http.StatusBadGateway, "Reading preparation failed; existing results are preserved", []string{"结构化解析失败", "%s 准备失败", "structured task response contract mismatch", "publish shared MinerU archive failed", "MinerU result contains no structured blocks", "MinerU result contains incomplete structure", "%d 项研读未生成，原因可能是原文依据不足或模型返回格式无效。可查看原文或继续生成。", "%d 项研读因缺少可核对的原文依据未生成。请查看 PDF 原页。"}},
		{2005411, http.StatusConflict, "The PDF structure is not ready", []string{"PDF 结构尚未就绪", "等待 PDF 结构：请手动解析或开启自动解析，结构就绪后自动继续精读"}},
		{2005412, http.StatusBadRequest, "Automatic study requires automatic PDF structure parsing", []string{"自动研读需要自动准备结构化 PDF 解析，请先将解析设为自动或关闭自动研读"}},
		{2005413, http.StatusForbidden, "New generation is disabled in AI reading preferences; existing results remain available", []string{"已禁止新的%s准备；已有结果仍可查看，请在 AI 阅读准备设置中修改"}},
		{2005414, http.StatusBadRequest, "The open paper does not match this conversation", []string{"paper assistant source does not match this conversation"}},
		{2005415, http.StatusConflict, "The previous study task is unavailable. Start a new study.", []string{"原任务不可用，请重新研读"}},
		{2005416, http.StatusInternalServerError, "Unable to save the study result. Check storage and resume generation.", []string{"研读结果未能保存，请检查存储后继续生成"}},
		{2005417, http.StatusNotFound, "Paper conversation not found", []string{"paper conversation not found"}},
		{2005418, http.StatusNotFound, "Paper answer not found", []string{"paper answer not found"}},
		{2005419, http.StatusConflict, "Paper answer is not complete", []string{"paper answer is not complete"}},
		{2005420, http.StatusConflict, "Paper answer has no readable text", []string{"paper answer has no readable text"}},
		{2005421, http.StatusServiceUnavailable, "Question model unavailable", []string{"question model unavailable"}},
		{2005422, http.StatusServiceUnavailable, "Could not generate follow-up questions", []string{"could not generate follow-up questions"}},
		{2005423, http.StatusInternalServerError, "Could not save follow-up questions", []string{"could not save follow-up questions"}},
		{2005424, http.StatusConflict, "The original paper file was deleted", []string{"论文原文件已删除"}},
		{2005425, http.StatusBadGateway, "MinerU authorization failed. Check or update the MinerU API key and retry.", []string{"MinerU API authorization failed", "MinerU 鉴权失败，请检查或更新 MinerU API Key 后重试。"}},
	} {
		for _, source := range group.sources {
			if strings.Contains(source, "%") {
				registerAdditionalErrorPattern(source, group.message, group.status, group.code)
			} else {
				registerAdditionalErrorAlias(source, group.message, group.status, group.code)
			}
		}
	}
}
