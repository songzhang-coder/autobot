package channel

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"autoai/agent/internal/common/store"
	"autoai/agent/internal/nodes"

	"github.com/google/uuid"
)

// M4.7：IM / 渠道 ingress 经网关转 v2 节点。
//
// 入站：`POST /api/channel/ingress` 命中「归 v2 节点的助手」时不再走本地 EnqueuePrompt，
// 而是把正文作为 turn.prompt 交给节点（trigger="channel"），入站行落 v2_channel_messages(in)。
// 出站：监听已接受的 turn.event —— 收 item.completed 的最后一条 assistant 文本，turn.terminal
// 到达时构造既有 channel.reply 推给 IM/浏览器通道，回复行落 v2_channel_messages(out)。
// 幂等：同 channel_message_id / idempotency_key 重复入站直接返回既有 runId，不重复触发。
const (
	// relayTrigger 是 turn.prompt.data.trigger 的渠道取值（浏览器/调试端点为 "web"）。
	relayTrigger = "channel"
	// relayDefaultTimeoutSec 是入站待终态超时默认值（WS_V2_CHANNEL_TIMEOUT_SEC 覆盖）。
	relayDefaultTimeoutSec = 600
	// relayEmptyReplyText 兜底：节点跑完但本轮没有任何 assistant 文本。
	relayEmptyReplyText = "执行完成，但本轮没有可发送的文本回复"
	// relayErrorReplyText 终态失败时给用户看的固定文案（不带内部栈/原因细节）。
	relayErrorReplyText = "执行失败"
	// relayTimeoutReplyText 入站超时未终态时的固定文案。
	relayTimeoutReplyText = "执行超时"
	// relaySweepInterval 是超时扫描间隔上限（默认 60s）。
	relaySweepInterval = time.Minute
	// relaySweepBatch 单次扫描处理行数上限。
	relaySweepBatch = 50
)

// relayIngress 判断本次 ingress 是否要转 v2 节点。
// 返回 relayed=false 表示助手未分配节点，调用方继续既有本地路径（行为与 M4.7 前一致）。
func (m *IngressModule) relayIngress(ctx context.Context, userID, sessionID, channel, text string, attrs map[string]string) (bool, string, error) {
	if m == nil || m.ctx == nil || m.ctx.Store == nil {
		return false, "", nil
	}
	mgr, ok := m.ctx.Runtime.(*Manager)
	if !ok || mgr == nil || mgr.nodeBridge == nil {
		return false, "", nil
	}
	botID, err := m.relayBotID(ctx, userID, sessionID)
	if err != nil {
		return false, "", err
	}
	if botID == "" {
		return false, "", nil
	}
	// M5.6 / S8：host=gateway 或未命中灰度时，IM 入站也回落既有本地路径，不向节点发 turn.prompt。
	if !nodes.ShouldRouteToRuntime(botID, userID) {
		return false, "", nil
	}
	nodeID, err := m.ctx.Store.BotOwnerNodeID(ctx, botID)
	if err != nil {
		return false, "", err
	}
	if nodeID == "" {
		// 助手未分配节点：保持既有本地路径（M4.7 契约）。
		return false, "", nil
	}

	externalID := strings.TrimSpace(attrs["messageId"])
	if externalID == "" {
		externalID = uuid.NewString()
	}
	channelMessageID := channel + ":" + externalID
	idempotencyKey := "im:" + channel + ":" + botID + ":" + externalID

	existingKey, inserted, err := m.ctx.Store.InsertV2ChannelMessageIfAbsent(ctx, store.V2ChannelMessage{
		ChannelMessageID: channelMessageID,
		ChannelType:      channel,
		BotID:            botID,
		SessionID:        sessionID,
		NodeID:           nodeID,
		IdempotencyKey:   idempotencyKey,
		Direction:        "in",
		Text:             text,
		Status:           "accepted",
	})
	if err != nil {
		return true, "", err
	}
	if !inserted {
		// 同一条外部消息重复入站：不重复触发，直接回既有 runId。
		if existingKey == "" {
			existingKey = idempotencyKey
		}
		return true, existingKey, nil
	}

	res, err := mgr.nodeBridge.PromptNodeBotWithTrigger(ctx, nodeID, botID, sessionID, text, idempotencyKey, relayTrigger)
	if err != nil {
		_ = m.ctx.Store.SetV2ChannelMessageStatus(context.WithoutCancel(ctx), channelMessageID, "failed", "")
		return true, "", err
	}
	// 节点离线时 PromptNodeBot 已入 node_outbox，等重连补发；这里只是告诉调用方已受理。
	if res.Queued {
		slog.Info("v2 channel relay queued for offline node",
			"botId", botID, "nodeId", nodeID, "channel", channel)
	}
	return true, idempotencyKey, nil
}

// relayBotID 取该会话归属的助手：sessions.bot_id → bots.session_id → 用户第一个助手。
func (m *IngressModule) relayBotID(ctx context.Context, userID, sessionID string) (string, error) {
	botID, err := m.ctx.Store.SessionBotID(ctx, userID, sessionID)
	if err != nil {
		return "", err
	}
	if botID != "" {
		return botID, nil
	}
	bot, err := m.pickBot(ctx, userID, "")
	if err != nil {
		if strings.Contains(err.Error(), "assistant is required") {
			return "", nil
		}
		return "", err
	}
	return bot.ID, nil
}

// relayNodeEvent 在 v2 事件已推给浏览器之后驱动渠道回复聚合。
// 只处理与本进程内 relay 入站相关的 turn（terminal 携带 prompt 幂等键时才继续）。
func (m *Manager) relayNodeEvent(ev nodes.NodeTurnEvent) {
	if m == nil || m.store == nil {
		return
	}
	sessionID := NormalizeSessionID(ev.SessionID)
	if sessionID == "" || sessionID == "-" {
		return
	}
	switch strings.TrimSpace(ev.Type) {
	case "item.completed":
		text := assistantItemText(ev.Data)
		if text == "" {
			return
		}
		runID := strings.TrimSpace(ev.RunID)
		if runID == "" {
			return
		}
		m.mu.Lock()
		if m.relayReplies == nil {
			m.relayReplies = map[string]string{}
		}
		m.relayReplies[runID] = text
		m.mu.Unlock()
	case "turn.terminal":
		m.finishRelayTurn(context.Background(), sessionID, ev)
		// 无论是否渠道 relay 入站，terminal 后都清掉本 run 的聚合文本，避免进程内 map 长期累积。
		if runID := strings.TrimSpace(ev.RunID); runID != "" {
			m.mu.Lock()
			delete(m.relayReplies, runID)
			m.mu.Unlock()
		}
	}
}

// assistantItemText 取 item.completed 里的 assistant 纯文本；工具块/空文本返回 ""。
func assistantItemText(data map[string]any) string {
	if data == nil {
		return ""
	}
	msg, _ := data["message"].(map[string]any)
	if msg == nil {
		return ""
	}
	role, _ := msg["role"].(string)
	if strings.TrimSpace(role) != "assistant" {
		return ""
	}
	content, ok := msg["content"].(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(content)
}

// relayRunText 返回本 run 的最后一条 assistant 文本：先看进程内聚合，再回落到会话事件。
func (m *Manager) relayRunText(ctx context.Context, sessionID, runID string) string {
	if runID == "" {
		return ""
	}
	m.mu.RLock()
	text := strings.TrimSpace(m.relayReplies[runID])
	m.mu.RUnlock()
	if text != "" {
		return text
	}
	return m.relayRunTextFromStore(ctx, sessionID, runID)
}

// relayRunTextFromStore 从 session_events 兜底读本 run 最后一条 assistant item.completed
// （网关重启后进程内缓存为空，历史仍在库里）。
func (m *Manager) relayRunTextFromStore(ctx context.Context, sessionID, runID string) string {
	if m == nil || m.store == nil {
		return ""
	}
	text, err := m.store.LastV2AssistantItemText(ctx, sessionID, runID)
	if err != nil {
		slog.Debug("relay reply text lookup failed", "sessionId", sessionID, "err", err)
		return ""
	}
	return text
}

// finishRelayTurn 处理 turn.terminal：给对应入站行补回复、写 out 行、推 channel.reply。
func (m *Manager) finishRelayTurn(ctx context.Context, sessionID string, ev nodes.NodeTurnEvent) {
	key := relayPromptKey(ev.Data)
	if key == "" {
		return
	}
	in, err := m.store.GetV2ChannelMessageByKey(ctx, key)
	if err != nil {
		slog.Warn("relay ingress lookup failed", "sessionId", sessionID, "err", err)
		return
	}
	if in.ChannelMessageID == "" || in.Direction != "in" {
		// 浏览器/调试端点的 turn.prompt：不是渠道 relay，不做回复聚合。
		return
	}
	if in.Status != "accepted" {
		return
	}
	status := strings.TrimSpace(stringValue(ev.Data["status"], ""))
	runID := strings.TrimSpace(ev.RunID)
	switch status {
	case "ok":
		text := m.relayRunText(ctx, sessionID, runID)
		if text == "" {
			text = relayEmptyReplyText
		}
		m.completeRelayIngress(ctx, in, "replied", runID, map[string]any{
			"kind":        "text",
			"text":        text,
			"sessionId":   sessionID,
			"botId":       in.BotID,
			"runId":       runID,
			"channelType": in.ChannelType,
		}, text)
	case "duplicate":
		// runtime 已按 processed_prompts 去重：原 turn 已有终态，不重复推回复。
		_ = m.store.SetV2ChannelMessageStatus(ctx, in.ChannelMessageID, "replied", "")
	default:
		code := safeRelayCode(stringValue(ev.Data["reason"], ""))
		m.completeRelayIngress(ctx, in, "failed", runID, map[string]any{
			"kind":        "error",
			"text":        relayErrorReplyText,
			"code":        code,
			"sessionId":   sessionID,
			"botId":       in.BotID,
			"runId":       runID,
			"channelType": in.ChannelType,
		}, relayErrorReplyText)
	}
}

// completeRelayIngress 写 out 行（唯一约束保证只回一次）→ 推 channel.reply → 入站行置终态。
func (m *Manager) completeRelayIngress(ctx context.Context, in store.V2ChannelMessage, status, runID string, data map[string]any, text string) {
	outID := "out:" + in.ChannelMessageID
	_, inserted, err := m.store.InsertV2ChannelMessageIfAbsent(ctx, store.V2ChannelMessage{
		ChannelMessageID: outID,
		ChannelType:      in.ChannelType,
		BotID:            in.BotID,
		SessionID:        in.SessionID,
		NodeID:           in.NodeID,
		IdempotencyKey:   in.IdempotencyKey + ":out",
		Direction:        "out",
		Text:             text,
		Status:           status,
	})
	if err != nil {
		slog.Warn("relay reply row insert failed", "sessionId", in.SessionID, "err", err)
		return
	}
	_ = m.store.SetV2ChannelMessageStatus(ctx, in.ChannelMessageID, status, "")
	if !inserted {
		// 已回过这一条：不重复推（out 行唯一约束是最终防线）。
		return
	}
	owner := m.relayOwner(ctx, in.SessionID)
	if owner == "" {
		slog.Warn("relay reply owner missing", "sessionId", in.SessionID)
		return
	}
	m.pushChannelReply(in.SessionID, owner, data)
}

// relayOwner 取会话属主：先查本进程附着，再回落到 DB。
func (m *Manager) relayOwner(ctx context.Context, sessionID string) string {
	if sess, ok := m.sessionInfo(sessionID); ok && strings.TrimSpace(sess.UserID) != "" {
		return strings.TrimSpace(sess.UserID)
	}
	owner, err := m.store.ResolveSessionOwnerUser(ctx, sessionID)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(owner)
}

// relayPromptKey 取 terminal 事件里的 prompt 幂等键（runtime 两个字段都写过，兼容两种）。
func relayPromptKey(data map[string]any) string {
	for _, key := range []string{"promptIdempotencyKey", "idempotencyKey"} {
		if v := strings.TrimSpace(stringValue(data[key], "")); v != "" {
			return v
		}
	}
	return ""
}

// safeRelayCode 把 runtime 的 reason 收敛成安全短码：只放行 a-z0-9_ 且 ≤40 字节，
// 其余一律 failed —— 避免把内部错误串/凭据片段带进 channel.reply。
func safeRelayCode(reason string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" || len(reason) > 40 {
		return "failed"
	}
	for _, r := range reason {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' && r != '-' {
			return "failed"
		}
	}
	return reason
}

// sweepChannelRelay 把超时未终态的入站行置 expired 并推一条错误回复。
// 返回处理行数（供测试与日志）。
func (m *Manager) sweepChannelRelay(ctx context.Context) int {
	if m == nil || m.store == nil {
		return 0
	}
	timeout := m.config.V2ChannelTimeoutSec
	if timeout <= 0 {
		timeout = relayDefaultTimeoutSec
	}
	before := time.Now().UTC().Add(-time.Duration(timeout) * time.Second)
	rows, err := m.store.ListStaleV2ChannelMessages(ctx, before, relaySweepBatch)
	if err != nil {
		slog.Warn("relay timeout sweep failed", "err", err)
		return 0
	}
	handled := 0
	for _, in := range rows {
		runID := m.relayIngressRunID(ctx, in)
		m.completeRelayIngress(ctx, in, "expired", runID, map[string]any{
			"kind":        "error",
			"text":        relayTimeoutReplyText,
			"code":        "timeout",
			"sessionId":   in.SessionID,
			"botId":       in.BotID,
			"runId":       runID,
			"channelType": in.ChannelType,
		}, relayTimeoutReplyText)
		handled++
	}
	if handled > 0 {
		slog.Info("relay timeout sweep", "expired", handled, "timeoutSec", timeout)
	}
	return handled
}

// relayIngressRunID 找该入站行对应的 runId（outbox 载荷里由网关生成）。
func (m *Manager) relayIngressRunID(ctx context.Context, in store.V2ChannelMessage) string {
	runID, err := m.store.V2PromptRunID(ctx, in.BotID, in.IdempotencyKey)
	if err != nil {
		return ""
	}
	return runID
}

// runChannelRelaySweeper 周期扫描超时入站（默认 60s；Stop 时随 ctx 退出）。
func (m *Manager) runChannelRelaySweeper(ctx context.Context) {
	if m == nil {
		return
	}
	if m.config.V2ChannelTimeoutSec <= 0 {
		return
	}
	interval := relaySweepInterval
	if tick := time.Duration(m.config.V2ChannelTimeoutSec) * time.Second / 4; tick > 0 && tick < interval {
		interval = tick
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.sweepChannelRelay(ctx)
		}
	}
}
