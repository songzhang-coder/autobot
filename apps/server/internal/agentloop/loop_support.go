package agentloop

import "strings"

// 本文件放 agentloop 的纯文本 / 用量辅助函数（P58-B，拆分自 loop.go）。
// 不访问 Session 状态，便于单测；主循环仍留在 loop.go。

func envelopeWithoutImages(m Message) map[string]any {
	env := m.envelopeMap()
	msg, _ := env["message"].(map[string]any)
	if msg == nil {
		return env
	}
	raw, _ := msg["content"].([]any)
	if len(raw) == 0 {
		return env
	}
	content := make([]any, 0, len(raw))
	for _, item := range raw {
		row, ok := item.(map[string]any)
		if !ok {
			content = append(content, item)
			continue
		}
		if typ, _ := row["type"].(string); typ == "text" {
			cp := map[string]any{}
			for k, v := range row {
				if k == "images" {
					continue
				}
				cp[k] = v
			}
			content = append(content, cp)
			continue
		}
		content = append(content, row)
	}
	msg["content"] = content
	env["message"] = msg
	return env
}

func failedReasonText(reason, resultText string) string {
	if text := strings.TrimSpace(resultText); text != "" {
		return text
	}
	switch strings.TrimSpace(reason) {
	// 原因码不能直接给用户看；文案与 apps/web sessionErrorText 保持一致，前端按文本去重。
	case "model_error":
		return "模型调用失败，请检查模型服务商配置与网络连通性后重试"
	case "empty_output":
		return "模型没有返回内容，请重试或换一个模型"
	case "prompt_too_long":
		return "上下文过长，请压缩会话或缩短输入后再试"
	case "rate_limited":
		return "模型请求过于频繁，请稍后再试"
	case "max_turns":
		return "已达最大工具轮次，未给出最终结论"
	default:
		if strings.TrimSpace(reason) == "" {
			return "任务失败"
		}
		return reason
	}
}

// normalizeStopReason 统一 stopReason 的大小写与空白，供 isMaxTokensStop 等判定复用。
func normalizeStopReason(stop string) string {
	return strings.ToLower(strings.TrimSpace(stop))
}

func isMaxTokensStop(stop string) bool {
	switch normalizeStopReason(stop) {
	case "max_tokens", "max_output_tokens", "length":
		return true
	default:
		return false
	}
}

func assistantFinalText(messages []Message) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Message.Role != "assistant" {
			continue
		}
		if text := strings.TrimSpace(messages[i].text()); text != "" {
			return text
		}
	}
	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func intFromUsage(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	default:
		return 0
	}
}
