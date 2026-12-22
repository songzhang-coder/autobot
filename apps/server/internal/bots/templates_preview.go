package bots

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/common/store"
)

const botTemplatePreviewNote = "试运行预览，未调用模型：以下内容由模板确定性渲染（mock），未访问网络、未写入数据库、未创建助手、未触发真实唤醒。"

// BotTemplatePreview 模板试运行预览（mock，确定性渲染）：
// 只读取内置模板数据，不调用模型、不写库、不创建 bot、不触发真实唤醒。
type BotTemplatePreview struct {
	TemplateID      string                `json:"templateId"`
	Name            string                `json:"name"`
	FirstPrompt     string                `json:"firstPrompt"`
	WakeCron        []store.WakeCronEntry `json:"wakeCron"`
	Tools           []BotTemplateTool     `json:"tools"`
	AssistantOutput string                `json:"assistantOutput"`
	Mock            bool                  `json:"mock"`
	PreviewNote     string                `json:"previewNote"`
}

// handleBotTemplatePreview GET /api/bot-templates/{id}/preview：内置模板的确定性 mock 预览。
func (m *Module) handleBotTemplatePreview(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodGet) {
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/bot-templates/"), "/")
	if !strings.HasSuffix(rest, "/preview") {
		httpx.Error(w, http.StatusNotFound, errors.New("预览接口不存在：路径应为 /api/bot-templates/{id}/preview"))
		return
	}
	id := strings.TrimSuffix(rest, "/preview")
	if id == "" || strings.Contains(id, "/") {
		httpx.Error(w, http.StatusNotFound, errors.New("预览接口不存在：路径应为 /api/bot-templates/{id}/preview"))
		return
	}
	tpl, ok := builtinBotTemplateByID(id)
	if !ok {
		httpx.Error(w, http.StatusNotFound, fmt.Errorf("未找到模板：%s（内置模板为 %s）", id, strings.Join(builtinTemplateIDs(), " / ")))
		return
	}
	httpx.Success(w, builtinBotTemplatePreview(tpl))
}

func builtinTemplateIDs() []string {
	out := make([]string, 0, len(builtinBotTemplateData))
	for _, item := range builtinBotTemplateData {
		out = append(out, item.ID)
	}
	return out
}

func builtinBotTemplateByID(id string) (BotTemplate, bool) {
	for _, item := range builtinBotTemplateData {
		if item.ID == id {
			return cloneBotTemplate(item), true
		}
	}
	return BotTemplate{}, false
}

// builtinBotTemplatePreview 依据模板数据生成确定性 mock 预览；结果与输入无关的随机/时间因素。
func builtinBotTemplatePreview(tpl BotTemplate) BotTemplatePreview {
	cronBits := make([]string, 0, len(tpl.WakeCron))
	for _, entry := range tpl.WakeCron {
		tz := strings.TrimSpace(entry.TZ)
		if tz == "" {
			tz = "Asia/Shanghai"
		}
		cronBits = append(cronBits, fmt.Sprintf("cron %s（%s）", entry.Expr, tz))
	}
	cronText := strings.Join(cronBits, "、")
	if cronText == "" {
		cronText = "无建议周期"
	}
	firstSkill := ""
	if len(tpl.PromptSkills) > 0 {
		firstSkill = strings.TrimSpace(tpl.PromptSkills[0])
	}
	var prompt strings.Builder
	fmt.Fprintf(&prompt, "你被「%s」的周期唤醒触发（%s，mock）。", tpl.Name, cronText)
	if firstSkill != "" {
		fmt.Fprintf(&prompt, "\n请先按岗位要求开始：%s", firstSkill)
	}
	if len(tpl.Tools) > 0 {
		names := make([]string, 0, len(tpl.Tools))
		for _, tool := range tpl.Tools {
			status := "默认开启"
			if !tool.DefaultEnabled {
				status = "默认关闭，需先开启"
			}
			names = append(names, fmt.Sprintf("%s（%s）", tool.Name, status))
		}
		fmt.Fprintf(&prompt, "\n可用工具前提：%s。", strings.Join(names, "、"))
	}
	return BotTemplatePreview{
		TemplateID:      tpl.ID,
		Name:            tpl.Name,
		FirstPrompt:     prompt.String(),
		WakeCron:        append([]store.WakeCronEntry(nil), tpl.WakeCron...),
		Tools:           append([]BotTemplateTool(nil), tpl.Tools...),
		AssistantOutput: tpl.PreviewSample,
		Mock:            true,
		PreviewNote:     botTemplatePreviewNote,
	}
}
