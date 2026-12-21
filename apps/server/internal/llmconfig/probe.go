package llmconfig

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"autoai/agent/internal/common/store"
	"autoai/agent/internal/kernel"
)

type probeResult struct {
	OK        bool   `json:"ok"`
	Status    int    `json:"status"`
	LatencyMs int64  `json:"latencyMs"`
	Message   string `json:"message"`
}

func probeProvider(p store.LLMProvider) probeResult {
	if p.Protocol == "cursor" || kernel.IsRealtimeModelProtocol(p.Protocol) {
		return probeResult{OK: false, Message: "该协议暂不支持自动连通性探测，请通过实际会话验证"}
	}
	key := strings.TrimSpace(p.APIKey)
	token := strings.TrimSpace(p.AuthToken)
	if key == "" && token == "" {
		return probeResult{OK: false, Message: "缺少 API Key 或 Auth Token，无法测试连通性"}
	}
	url := ""
	headers := map[string]string{}
	switch p.Protocol {
	case "openai":
		url = modelsURL(p.BaseURL, false)
		if key != "" {
			headers["Authorization"] = "Bearer " + key
		} else {
			headers["Authorization"] = "Bearer " + token
		}
	case "anthropic":
		url = modelsURL(p.BaseURL, true)
		if key == "" {
			key = token
		}
		if key != "" {
			headers["x-api-key"] = key
		}
		headers["anthropic-version"] = "2023-06-01"
	default:
		return probeResult{OK: false, Message: "不支持的协议"}
	}
	if url == "" {
		return probeResult{OK: false, Message: "Base URL 为空，无法测试"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return probeResult{OK: false, Message: "请求地址无效"}
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	start := time.Now()
	resp, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return probeResult{OK: false, LatencyMs: latency, Message: sanitizeProbeMessage(err.Error(), key, token)}
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	ok := resp.StatusCode >= 200 && resp.StatusCode < 300
	msg := "连通性正常"
	if !ok {
		msg = "上游返回 HTTP " + strconv.Itoa(resp.StatusCode)
		if text := strings.TrimSpace(string(body)); text != "" {
			msg += "：" + text
		}
	}
	return probeResult{OK: ok, Status: resp.StatusCode, LatencyMs: latency, Message: sanitizeProbeMessage(msg, key, token)}
}

func sanitizeProbeMessage(msg, key, token string) string {
	if key != "" {
		msg = strings.ReplaceAll(msg, key, "[redacted]")
	}
	if token != "" {
		msg = strings.ReplaceAll(msg, token, "[redacted]")
	}
	msg = strings.TrimSpace(msg)
	if utf8.RuneCountInString(msg) > 300 {
		r := []rune(msg)
		msg = string(r[:300]) + "…"
	}
	return msg
}

func modelsURL(base string, anthropic bool) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return ""
	}
	if strings.HasSuffix(base, "/models") {
		return base
	}
	if strings.HasSuffix(base, "/v1") {
		return base + "/models"
	}
	return base + "/v1/models"
}
