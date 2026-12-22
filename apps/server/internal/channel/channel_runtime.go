package channel

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"autoai/agent/internal/agentloop"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/linuxhost"
)

// Start 扫出上次未收口的 running 会话并续跑。
// 续跑放后台：EnsureDevice 要等 runtime 连回网关，而 HTTP/WS 在 Start 返回后才 Listen；
// 同步续跑会卡死启动（端口一直没人听，runtime 永远连不上）。
func (m *Manager) Start(ctx context.Context) {
	if m == nil {
		return
	}
	go m.resumeRunningSessions(ctx)
	// M4.7：渠道 relay 入站待终态超时扫描（WS_V2_CHANNEL_TIMEOUT_SEC，未配置时不启动）。
	go m.runChannelRelaySweeper(ctx)
	if m.store != nil {
		linuxhost.StartIdleReaper(ctx, m.store, time.Duration(m.config.DesktopIdleStopHours)*time.Hour, m.linuxHost)
	}
}

// InterruptAllRunning 停机收尾：硬停 turn，保持 running 供新进程续跑。
func (m *Manager) InterruptAllRunning(message string) {
	if m == nil {
		return
	}
	message = strings.TrimSpace(message)
	if message == "" {
		message = shutdownResumeHint
	}
	targets := m.runningSessionOwners()
	if len(targets) == 0 {
		return
	}
	slog.Info("shutdown interrupt running turns", "count", len(targets), "message", message)
	for sid, userID := range targets {
		m.stopSessionTurn(sid, userID, "shutdown", message)
		m.pushQueryProgress(sid, userID, "loading_context", message)
		m.markSessionRunning(sid, userID)
	}
}

// runningSessionOwners 收集当前仍在跑回合的会话及其属主。keepalive 空闲后端不在这里。
func (m *Manager) runningSessionOwners() map[string]string {
	out := map[string]string{}
	take := func(sessionID, userID string) {
		sessionID = NormalizeSessionID(sessionID)
		if sessionID == "" {
			return
		}
		if userID == "" {
			if sess, ok := m.sessionInfo(sessionID); ok {
				userID = sess.UserID
			}
		}
		if prev, ok := out[sessionID]; !ok || (prev == "" && userID != "") {
			out[sessionID] = userID
		}
	}
	m.mu.RLock()
	for sid := range m.sessionRuntime {
		take(sid, "")
	}
	for sid := range m.activePromptJobs {
		take(sid, "")
	}
	m.mu.RUnlock()
	return out
}

// Stop 先收尾 running 回合（页面仍能收到即将续跑），再关工作环境缓存；云桌面容器由 linuxhost 保持常驻。
func (m *Manager) Stop(ctx context.Context) {
	_ = ctx
	if m != nil {
		m.shuttingDown.Store(true)
	}
	m.InterruptAllRunning(shutdownResumeHint)
	m.stopAllBotServes()
	if m.desktop != nil {
		m.desktop.Close()
	}
	if m.linuxHost != nil {
		m.linuxHost.Close()
	}
}

func (m *Manager) stopAllBotServes() {
	if m == nil {
		return
	}
	m.mu.Lock()
	ids := make([]string, 0, len(m.botServers))
	for sid := range m.botServers {
		ids = append(ids, sid)
	}
	m.mu.Unlock()
	for _, sid := range ids {
		m.StopBotServe(sid)
	}
}

func wsPayloadIsUserPrompt(payload []byte) bool {
	var obj map[string]any
	if err := json.Unmarshal(payload, &obj); err != nil {
		return false
	}
	t := stringValue(obj["type"], "")
	return t == "" || t == "prompt"
}

// wsPayloadIsWake 插件选「唤醒下一轮」时上行 type=wake。
func wsPayloadIsWake(payload []byte) bool {
	var obj map[string]any
	if err := json.Unmarshal(payload, &obj); err != nil {
		return false
	}
	return stringValue(obj["type"], "") == "wake"
}

// wsPayloadIsAppend 插件追加下次醒来词时上行 type=append。
func wsPayloadIsAppend(payload []byte) bool {
	var obj map[string]any
	if err := json.Unmarshal(payload, &obj); err != nil {
		return false
	}
	return stringValue(obj["type"], "") == "append"
}

func wsIngressBeat(payload []byte) string {
	if wsPayloadIsWake(payload) {
		return "wake"
	}
	return ""
}

func promptTextFromPayload(raw []byte) string {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return string(raw)
	}
	for _, key := range []string{"text", "prompt", "message", "content"} {
		if text := stringValue(obj[key], ""); text != "" {
			return text
		}
	}
	return string(raw)
}

// promptImagesFromPayload 读取 WS/入站 payload 里的用户附图（mime + base64）。
func promptImagesFromPayload(raw []byte) []agentloop.ImageBlob {
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil
	}
	list, ok := obj["images"].([]any)
	if !ok || len(list) == 0 {
		return nil
	}
	out := make([]agentloop.ImageBlob, 0, len(list))
	for _, item := range list {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		b64 := strings.TrimSpace(stringValue(row["base64"], ""))
		if b64 == "" {
			b64 = strings.TrimSpace(stringValue(row["data"], ""))
		}
		if b64 == "" {
			continue
		}
		mime := strings.TrimSpace(stringValue(row["mime"], ""))
		if mime == "" {
			mime = strings.TrimSpace(stringValue(row["mediaType"], ""))
		}
		if mime == "" {
			mime = "image/png"
		}
		out = append(out, agentloop.ImageBlob{MIME: mime, Base64: b64})
	}
	return out
}

// Ensure Manager still satisfies the runtime interface after adding channel bridge methods.
var _ app.RuntimeManager = (*Manager)(nil)
