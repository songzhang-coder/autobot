package channel

import (
	"context"
	"errors"
	"strings"

	"autoai/agent/internal/common/app"
	"autoai/agent/internal/nodes"

	"github.com/google/uuid"
)

// M5.6 / S8：执行后端切换（gateway ↔ runtime）。
//
// 浏览器/渠道入站在 HandleSessionMessage / relayIngress 已经按 host + 灰度分流；
// 这里补上「不经过通道消息」的 EnqueuePrompt（wake / dream / 计划续跑等）路径：
// 命中 runtime 时直接下发 turn.prompt，绝不再启本地 backend（同一 bot 不双跑）。
// 未命中或无法判定时返回 handled=false，调用方继续既有网关路径。

// runtimeRouteForSession 读取会话归属的 v2 节点路由。
func (m *Manager) runtimeRouteForSession(ctx context.Context, userID, sessionID string) (nodes.NodeRoute, bool) {
	if m == nil || m.nodeBridge == nil {
		return nodes.NodeRoute{}, false
	}
	route, err := m.nodeBridge.RouteNodeSession(ctx, userID, sessionID)
	if err != nil || !route.Managed {
		return nodes.NodeRoute{}, false
	}
	if !nodes.ShouldRouteToRuntime(route.BotID, userID) {
		return nodes.NodeRoute{}, false
	}
	return route, true
}

// executePromptOnRuntimeHost 在 runtime 模式下把一轮 prompt 交给 v2 节点。
// 返回 handled=true 表示已由 runtime 接管（无论成功失败）；调用方必须直接返回。
func (m *Manager) executePromptOnRuntimeHost(ctx context.Context, job PromptJob, sessionID string) (bool, error) {
	text := strings.TrimSpace(job.Text)
	if text == "" {
		return false, nil
	}
	route, ok := m.runtimeRouteForSession(ctx, job.UserID, sessionID)
	if !ok {
		return false, nil
	}
	if strings.TrimSpace(route.NodeID) == "" {
		_ = m.pushNodeSessionError(sessionID, job.UserID, "v2_not_assigned", "该助手尚未分配到节点，请先在设置里分配节点")
		return true, nil
	}
	clientMsgID := strings.TrimSpace(job.QueueID)
	if clientMsgID == "" {
		clientMsgID = uuid.NewString()
	}
	key := nodes.BuildIdempotencyKey(route.BotID, sessionID, clientMsgID)
	trigger := runtimeHostTrigger(job.Beat)
	res, err := m.nodeBridge.PromptNodeBotWithTrigger(ctx, route.NodeID, route.BotID, sessionID, text, key, trigger)
	if err != nil {
		if errors.Is(err, app.ErrV2NotAssigned) {
			_ = m.pushNodeSessionError(sessionID, job.UserID, "v2_not_assigned", "该助手尚未分配到节点，请先在设置里分配节点")
			return true, nil
		}
		_ = m.pushNodeSessionError(sessionID, job.UserID, "v2_prompt_failed", "发送到节点失败："+err.Error())
		return true, err
	}
	if res.Queued {
		m.pushQueryProgress(sessionID, job.UserID, "queued")
	}
	return true, nil
}

// runtimeHostTrigger 把平台 beat 映射为 turn.prompt.data.trigger（runtime 只做透传/日志）。
func runtimeHostTrigger(beat string) string {
	switch strings.ToLower(strings.TrimSpace(beat)) {
	case "wake":
		return "wake"
	case "dream":
		return "dream"
	default:
		return "web"
	}
}
