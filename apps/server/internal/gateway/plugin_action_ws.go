package gateway

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"

	"autoai/agent/internal/access"
	"autoai/agent/internal/runtimepkg"
)

// pluginActionSlotsPerConn 限制单条 WS 上并发执行的插件动作数，超出的排队等待空位。
const pluginActionSlotsPerConn = 4

// handlePluginActionWS 处理 WS 上行的 plugin.action，调 runtimepkg 执行插件声明的 runtime action 后回推 plugin.action.result。
// 不经外部 HTTP，凭据由 env 注入，仅回传脚本 stdout 的 JSON。
// 动作在独立 goroutine 执行：脚本可能跑数十秒，不能阻塞同连接上的聊天消息。超时由 manifest 声明在执行核心里统一控制。
// 请求带 sessionId 时在该会话的终端执行，否则按 terminal 执行。
func (s *Server) handlePluginActionWS(ctx context.Context, payload []byte, p access.Principal, slots chan struct{}, writeJSON func(any) error) (bool, error) {
	var msg map[string]any
	if err := json.Unmarshal(payload, &msg); err != nil {
		return false, nil
	}
	if strings.TrimSpace(stringFromWSValue(msg["type"], "")) != "plugin.action" {
		return false, nil
	}
	requestID := strings.TrimSpace(stringFromWSValue(msg["requestId"], ""))
	if requestID == "" {
		_ = writeJSON(map[string]any{
			"type":          "plugin.action.result",
			"error":         true,
			"ok":            false,
			"error_message": "缺少 requestId，无法对应回包：请刷新页面后重试",
		})
		return true, nil
	}
	sessionID := strings.TrimSpace(stringFromWSValue(msg["sessionId"], ""))
	if sessionID != "" {
		if err := s.authorizeSession(ctx, p, sessionID); err != nil {
			_ = writeJSON(map[string]any{
				"type":      "plugin.action.result",
				"requestId": requestID,
				"sessionId": sessionID,
				"ok":        false,
				"error":     err.Error(),
			})
			return true, nil
		}
	}
	mod := s.runtimepkgModule()
	if mod == nil {
		_ = writeJSON(map[string]any{
			"type":      "plugin.action.result",
			"requestId": requestID,
			"sessionId": sessionID,
			"ok":        false,
			"error":     "runtime 未就绪，无法执行插件动作：请确认网关与 runtime 服务可用后重试",
		})
		return true, nil
	}

	input, isObject := msg["input"].(map[string]any)
	if msg["input"] != nil && !isObject {
		_ = writeJSON(map[string]any{
			"type":      "plugin.action.result",
			"requestId": requestID,
			"sessionId": sessionID,
			"ok":        false,
			"error":     "插件动作参数格式错误：input 必须是对象（JSON object）",
		})
		return true, nil
	}
	req := runtimepkg.PluginActionRequest{
		SessionID: sessionID,
		BotID:     stringFromWSValue(msg["botId"], ""),
		Terminal:  stringFromWSValue(msg["terminal"], ""),
		Caller:    stringFromWSValue(msg["caller"], ""),
		Plugin:    stringFromWSValue(msg["plugin"], ""),
		Action:    stringFromWSValue(msg["action"], ""),
		Input:     input,
		Progress: func(chunk string) {
			if strings.TrimSpace(chunk) == "" {
				return
			}
			_ = writeJSON(map[string]any{
				"type":      "plugin.action.progress",
				"requestId": requestID,
				"sessionId": sessionID,
				"chunk":     chunk,
			})
		},
	}

	go func() {
		resp := map[string]any{
			"type":      "plugin.action.result",
			"requestId": requestID,
			"sessionId": sessionID,
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		case <-ctx.Done():
			return
		}
		res := mod.ExecutePluginAction(ctx, p.UserID, req)
		resp["ok"] = res.Err == ""
		if res.Err != "" {
			slog.Warn("plugin action failed", "plugin", req.Plugin, "action", req.Action, "user", p.UserID, "err", res.Err)
			resp["error"] = res.Err
		} else {
			resp["data"] = res.Data
		}
		_ = writeJSON(resp)
	}()
	return true, nil
}

// runtimepkgModule 遍历已注册模块，按名字找到 runtimepkg *Module。
func (s *Server) runtimepkgModule() *runtimepkg.Module {
	for _, m := range s.modules {
		if strings.EqualFold(m.Name(), "runtimepkg") {
			if rm, ok := m.(*runtimepkg.Module); ok {
				return rm
			}
		}
	}
	return nil
}
