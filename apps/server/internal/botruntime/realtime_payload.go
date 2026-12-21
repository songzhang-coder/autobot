package botruntime

import (
	"fmt"
	"net/url"
	"strings"

	"autoai/agent/internal/agentloop/llm"
)

// 本文件承载 Realtime 协议帧的纯函数助手：状态判定、文本裁剪、payload 解析、
// 工具与拨号地址换算。它们不持有连接状态，便于单测；连接生命周期仍留在
// realtime_driver.go 的 realtimeDriver 上。

func isCancelledResponseStatus(status string) bool {
	s := strings.ToLower(strings.TrimSpace(status))
	return s == "cancelled" || s == "canceled"
}

func isDuplexWrapperResponse(resp map[string]any) bool {
	if resp == nil {
		return false
	}
	id := strings.TrimSpace(fmt.Sprint(resp["id"]))
	if strings.HasPrefix(id, "resp-duplex-") {
		return true
	}
	meta, _ := resp["metadata"].(map[string]any)
	if meta == nil {
		return false
	}
	if _, ok := meta["duplex_event"].(map[string]any); ok {
		return true
	}
	if v, ok := meta["end_of_turn"].(bool); ok && v {
		return true
	}
	return false
}

func clipRealtimeText(s string) string {
	const max = 8000
	if len(s) <= max {
		return s
	}
	return s[:2500] + "\n…\n" + s[len(s)-5500:]
}

func isDuplexCapacity(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "duplex_session_capacity_exhausted")
}

func deltaText(payload map[string]any) string {
	if t, _ := payload["delta"].(string); t != "" {
		return t
	}
	if part, _ := payload["delta"].(map[string]any); part != nil {
		return firstStr(part["text"], part["transcript"])
	}
	return firstStr(payload["text"], payload["transcript"])
}

func textFromContent(raw any) string {
	rows, ok := raw.([]any)
	if !ok {
		return ""
	}
	var b strings.Builder
	for _, row := range rows {
		item, _ := row.(map[string]any)
		if item == nil {
			continue
		}
		switch fmt.Sprint(item["type"]) {
		case "text", "output_text", "input_text", "audio_text", "output_audio", "audio":
			if t := firstStr(item["text"], item["transcript"]); t != "" {
				b.WriteString(t)
			}
		}
	}
	return b.String()
}

func realtimePayloadError(payload map[string]any) error {
	msg := ""
	if m := strings.TrimSpace(fmt.Sprint(payload["message"])); m != "" && m != "<nil>" {
		msg = m
	}
	if errObj, _ := payload["error"].(map[string]any); errObj != nil {
		if m := firstStr(errObj["message"], errObj["code"], errObj["type"]); m != "" {
			msg = m
		}
	}
	if msg == "" {
		msg = "realtime error"
	}
	low := strings.ToLower(msg)
	if strings.Contains(low, "replica") || strings.Contains(low, "unhealthy") || strings.Contains(low, "capacity") {
		return fmt.Errorf("上游 Realtime 服务异常（%s）：检查 omni 节点 /health 与 stage 副本", msg)
	}
	return fmt.Errorf("%s", msg)
}

func realtimeTools(tools []llm.ToolSpec) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		schema := t.InputSchema
		if schema == nil {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, map[string]any{
			"type":        "function",
			"name":        t.Name,
			"description": t.Description,
			"parameters":  schema,
		})
	}
	return out
}

func realtimeDialURL(baseURL, model string) (string, error) {
	raw := strings.TrimSpace(baseURL)
	if raw == "" {
		return "", fmt.Errorf("LLM_BASE_URL empty for realtime")
	}
	if strings.HasPrefix(raw, "http://") {
		raw = "ws://" + strings.TrimPrefix(raw, "http://")
	}
	if strings.HasPrefix(raw, "https://") {
		raw = "wss://" + strings.TrimPrefix(raw, "https://")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if u.Scheme != "ws" && u.Scheme != "wss" {
		return "", fmt.Errorf("realtime base URL scheme %q", u.Scheme)
	}
	model = strings.TrimSpace(model)
	if model != "" && u.Query().Get("model") == "" {
		q := u.Query()
		q.Set("model", model)
		u.RawQuery = q.Encode()
	}
	return u.String(), nil
}

func firstStr(vs ...any) string {
	for _, v := range vs {
		s := strings.TrimSpace(fmt.Sprint(v))
		if s != "" && s != "<nil>" {
			return s
		}
	}
	return ""
}
