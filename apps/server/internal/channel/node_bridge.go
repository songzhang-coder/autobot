package channel

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/wsx"
	"autoai/agent/internal/nodes"

	"github.com/google/uuid"
)

// v2PromptMaxBytes 与节点调试端点的 text 上限一致（64 KiB）。
const v2PromptMaxBytes = 64 * 1024

// NodeBridge 是 channel 访问 v2 节点能力的最小接口。
// 组装期由 cmd/agent 注入 nodes.Module；nil 时所有会话都走既有本地 backend 路径。
type NodeBridge interface {
	RouteNodeSession(ctx context.Context, ownerUserID, sessionID string) (nodes.NodeRoute, error)
	PromptNodeBot(ctx context.Context, nodeID, botID, sessionID, text, idempotencyKey string) (nodes.PromptNodeResult, error)
	// PromptNodeBotWithTrigger 同 PromptNodeBot，但显式指定 turn.prompt.data.trigger
	//（M4.7：IM/渠道 ingress relay 传 "channel"）。
	PromptNodeBotWithTrigger(ctx context.Context, nodeID, botID, sessionID, text, idempotencyKey, trigger string) (nodes.PromptNodeResult, error)
	CancelNodeBot(ctx context.Context, botID, sessionID, runID string) (nodes.CancelResult, error)
	ActiveNodeRun(ctx context.Context, botID, sessionID string) (string, bool, error)
	// RespondNodePermission 处理浏览器 permission.response：命中 v2 待决时回节点并返回 true。
	RespondNodePermission(ctx context.Context, ownerUserID, sessionID, requestID, behavior string) (bool, error)
}

// SetNodeBridge 组装期注入 v2 节点桥。
func (m *Manager) SetNodeBridge(bridge NodeBridge) {
	if m == nil {
		return
	}
	m.nodeBridge = bridge
}

// PushNodeTurnEvent 实现 nodes.EventSink：把已接受的 turn.event 映射为既有 v4 信封推给浏览器。
// 落库已由 nodes 模块按 v2_node_events / session_events 完成，这里只推 WS（live-only 后不再二次落库）。
func (m *Manager) PushNodeTurnEvent(ev nodes.NodeTurnEvent) error {
	if m == nil {
		return nil
	}
	sessionID := NormalizeSessionID(ev.SessionID)
	if sessionID == "" || sessionID == "-" {
		return nil
	}
	// v4 既有 Kind 口径：delta 是流式片段，其余（item.started/item.completed/turn.terminal）为快照。
	kind := "snapshot"
	if strings.TrimSpace(ev.Kind) == "delta" {
		kind = "delta"
	}
	created := ev.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	data := any(ev.Data)
	if ev.Data == nil {
		data = map[string]any{}
	}
	envelope := wsx.Envelope{
		ProtocolVersion: wsx.ProtocolVersion,
		EventID:         strings.TrimSpace(ev.EventID),
		SessionID:       sessionID,
		TurnID:          strings.TrimSpace(ev.RunID),
		RunID:           strings.TrimSpace(ev.RunID),
		Seq:             int(ev.BotSeq),
		Timestamp:       created,
		Kind:            kind,
		Type:            strings.TrimSpace(ev.Type),
		Data:            data,
	}
	if err := m.pushV2Envelope(sessionID, envelope); err != nil {
		return err
	}
	// M4.7：渠道 relay 在同一批已接受事件上聚合回复（只处理带 relay 幂等键的 terminal）。
	m.relayNodeEvent(ev)
	return nil
}

// PushNodePermissionRequest 实现 nodes.PermissionSink：把 runtime→gw 的 permission.request
// 转成浏览器 v4 permission.request（复用 pushEnvelope），返回是否有连接可投递。
// 只转发工具名/argv/reason/expiresAt 等确认信息，不含凭据；argv 由 runtime 侧裁剪过。
func (m *Manager) PushNodePermissionRequest(req nodes.NodePermissionRequest) (bool, error) {
	if m == nil {
		return false, nil
	}
	sessionID := NormalizeSessionID(req.SessionID)
	userID := ""
	if sessionID != "" && sessionID != "-" {
		if session, ok := m.sessionInfo(sessionID); ok {
			userID = strings.TrimSpace(session.UserID)
		}
	}
	if userID == "" {
		if owner, err := m.store.ResolveSessionOwnerUser(context.Background(), sessionID); err == nil {
			userID = strings.TrimSpace(owner)
		}
	}
	if userID == "" {
		return false, nil
	}
	conns := m.sessionConnections(sessionID, userID)
	if len(conns) == 0 {
		return false, nil
	}
	created := req.CreatedAt
	if created.IsZero() {
		created = time.Now().UTC()
	}
	input := map[string]any{}
	if len(req.Argv) > 0 {
		input["argv"] = req.Argv
	}
	data := map[string]any{
		"requestId":   req.RequestID,
		"sessionId":   sessionID,
		"toolName":    req.Tool,
		"title":       req.Tool,
		"description": req.Reason,
		"input":       input,
		"expiresAt":   req.ExpiresAt.UTC().Format(time.RFC3339),
	}
	if strings.TrimSpace(req.RunID) != "" {
		data["runId"] = strings.TrimSpace(req.RunID)
	}
	if req.ExpiresAt.IsZero() {
		delete(data, "expiresAt")
	}
	envelope := wsx.Envelope{
		ProtocolVersion: wsx.ProtocolVersion,
		EventID:         uuid.NewString(),
		SessionID:       sessionID,
		OwnerUserID:     userID,
		TurnID:          strings.TrimSpace(req.RunID),
		RunID:           strings.TrimSpace(req.RunID),
		Timestamp:       created,
		Kind:            "snapshot",
		Type:            TypePermissionRequest,
		Data:            data,
	}
	if err := m.pushEnvelope(sessionID, envelope); err != nil {
		return false, err
	}
	return true, nil
}

// handleV2Prompt 把浏览器 prompt 分流到 v2 节点（与调试端点共用 PromptNodeBot）。
func (m *Manager) handleV2Prompt(ctx context.Context, userID, sessionID, channel string, payload []byte, route nodes.NodeRoute) error {
	text := v2PromptText(payload)
	if text == "" {
		_ = m.pushNodeSessionError(sessionID, userID, "invalid_prompt", "请输入要发送的内容")
		return nil
	}
	if len(text) > v2PromptMaxBytes {
		_ = m.pushNodeSessionError(sessionID, userID, "text_too_long", "消息过长，请缩短到 64 KiB 以内")
		return nil
	}
	if strings.TrimSpace(route.BotID) == "" || strings.TrimSpace(route.NodeID) == "" {
		_ = m.pushNodeSessionError(sessionID, userID, "v2_not_assigned", "该助手尚未分配到节点，请先在设置里分配节点")
		return nil
	}
	key := nodes.BuildIdempotencyKey(route.BotID, sessionID, promptClientMsgID(payload))
	res, err := m.nodeBridge.PromptNodeBot(ctx, route.NodeID, route.BotID, sessionID, text, key)
	if err != nil {
		if errors.Is(err, app.ErrV2NotAssigned) {
			_ = m.pushNodeSessionError(sessionID, userID, "v2_not_assigned", "该助手尚未分配到节点，请先在设置里分配节点")
			return nil
		}
		_ = m.pushNodeSessionError(sessionID, userID, "v2_prompt_failed", "发送到节点失败："+err.Error())
		return err
	}
	// 节点离线时已入 node_outbox，等重连补发；先告诉浏览器排队中。
	if res.Queued {
		m.pushQueryProgress(sessionID, userID, "queued")
	}
	return nil
}

// handleV2Abort 把浏览器 abort 分流为 turn.cancel；离线只审计并回 session.error。
func (m *Manager) handleV2Abort(ctx context.Context, userID, sessionID string, msg map[string]any, route nodes.NodeRoute) error {
	if strings.TrimSpace(route.BotID) == "" || strings.TrimSpace(route.NodeID) == "" {
		_ = m.pushNodeSessionError(sessionID, userID, "v2_not_assigned", "该助手尚未分配到节点，无法取消")
		return nil
	}
	runID := strings.TrimSpace(stringValue(msg["runId"], ""))
	if runID == "" {
		if active, ok, err := m.nodeBridge.ActiveNodeRun(ctx, route.BotID, sessionID); err == nil && ok {
			runID = active
		}
	}
	res, err := m.nodeBridge.CancelNodeBot(ctx, route.BotID, sessionID, runID)
	if err != nil {
		if errors.Is(err, app.ErrV2NotAssigned) {
			_ = m.pushNodeSessionError(sessionID, userID, "v2_not_assigned", "该助手尚未分配到节点，无法取消")
			return nil
		}
		_ = m.pushNodeSessionError(sessionID, userID, "v2_cancel_failed", "取消失败："+err.Error())
		return err
	}
	if res.Offline {
		_ = m.pushNodeSessionError(sessionID, userID, "v2_node_offline", "节点当前不在线，无法取消，请稍后重试")
		return nil
	}
	if res.Sent {
		m.pushQueryProgress(sessionID, userID, "cancelling")
	}
	return nil
}

// pushV2Envelope 只推不落库：v2 事件已由 nodes 模块按 v2_node_events / session_events 落库，
// 再走 pushEnvelope 会二次写入 session_events 造成重复。
func (m *Manager) pushV2Envelope(sessionID string, envelope wsx.Envelope) error {
	if envelope.ProtocolVersion == 0 {
		envelope.ProtocolVersion = wsx.ProtocolVersion
	}
	session, ok := m.sessionInfo(sessionID)
	if !ok {
		return nil
	}
	userID := strings.TrimSpace(session.UserID)
	if userID == "" {
		return nil
	}
	return m.pushToConnections(m.sessionConnections(sessionID, userID), envelope)
}

// pushNodeSessionError 推一条不落库的 v4 session.error（带 code 供前端映射中文下一步）。
func (m *Manager) pushNodeSessionError(sessionID, userID, code, message string) error {
	envelope := wsx.NewSnapshot(sessionID, userID, TypeSessionError, map[string]any{
		"error":   true,
		"code":    code,
		"message": message,
	})
	return m.pushV2Envelope(sessionID, envelope)
}

// v2PromptText 取浏览器 prompt 正文；与 promptTextFromPayload 的差别是不回退整段原始 JSON，
// 这样空文本能明确回 invalid_prompt，而不是把载荷当正文发给节点。
func v2PromptText(payload []byte) string {
	var obj map[string]any
	if err := json.Unmarshal(payload, &obj); err != nil {
		return ""
	}
	if v := strings.TrimSpace(stringValue(obj["text"], "")); v != "" {
		return v
	}
	if v := strings.TrimSpace(stringValue(obj["prompt"], "")); v != "" {
		return v
	}
	if msg, ok := obj["message"].(map[string]any); ok {
		if v := strings.TrimSpace(stringValue(msg["content"], "")); v != "" {
			return v
		}
		return ""
	}
	if v := strings.TrimSpace(stringValue(obj["message"], "")); v != "" {
		return v
	}
	return strings.TrimSpace(stringValue(obj["content"], ""))
}

// promptClientMsgID 读取浏览器入站 prompt 的 clientMsgId（兼容 clientMessageId）。
func promptClientMsgID(payload []byte) string {
	var obj map[string]any
	if err := json.Unmarshal(payload, &obj); err != nil {
		return ""
	}
	for _, key := range []string{"clientMsgId", "clientMessageId"} {
		if v, ok := obj[key].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
