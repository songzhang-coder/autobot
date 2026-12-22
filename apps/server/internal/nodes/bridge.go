package nodes

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/v2proto"

	"github.com/google/uuid"
)

// NodeRoute 描述一个网关会话是否归属 v2 节点。
// Managed=false 时调用方必须保持既有本地 backend 路径不变。
type NodeRoute struct {
	Managed bool
	BotID   string
	// NodeID 为空表示会话曾绑定 v2 节点，但对应 bot 当前未分配节点（v2_not_assigned）。
	NodeID string
}

// NodeTurnEvent 是一条已接受的 turn.event，供 channel 映射为 v4 信封推给浏览器。
type NodeTurnEvent struct {
	EventID   string
	NodeID    string
	BotID     string
	SessionID string
	RunID     string
	BotSeq    int64
	Kind      string
	Type      string
	Data      map[string]any
	CreatedAt time.Time
}

// EventSink 接收已接受（非重复、非乱序）的 turn.event；由 channel.Manager 实现。
// 返回错误不影响入库结果：直播帧丢失时浏览器仍可从回放恢复历史。
type EventSink interface {
	PushNodeTurnEvent(ev NodeTurnEvent) error
}

// CancelResult 是 CancelNodeBot 的结果。
type CancelResult struct {
	Sent    bool
	RunID   string
	Offline bool
}

// SetEventSink 组装期注入实时事件出口（网关 channel）。
func (m *Module) SetEventSink(sink EventSink) {
	if m == nil {
		return
	}
	m.eventSink = sink
}

// BuildIdempotencyKey 生成 turn.prompt 幂等键：`<botId>:<sessionId>:<clientMsgId>`；
// 浏览器未带 clientMsgId 时回退 uuid，保证同一请求重发可去重、不同请求不互相覆盖。
func BuildIdempotencyKey(botID, sessionID, clientMsgID string) string {
	bot := strings.TrimSpace(botID)
	sess := strings.TrimSpace(sessionID)
	if sess == "" {
		sess = "-"
	}
	client := strings.TrimSpace(clientMsgID)
	if client == "" {
		client = uuid.NewString()
	}
	return bot + ":" + sess + ":" + client
}

// RouteNodeSession 判定会话是否归属 v2 节点：sessions.bot_id → bots.session_id →
// v2_node_sessions 绑定；bot 的 owner_node_id 非空才算 managed（节点路径）。
func (m *Module) RouteNodeSession(ctx context.Context, ownerUserID, sessionID string) (NodeRoute, error) {
	if m == nil || m.store == nil || m.store.db == nil {
		return NodeRoute{}, errors.New("nodes store is not initialized")
	}
	owner := strings.TrimSpace(ownerUserID)
	sid := strings.TrimSpace(sessionID)
	if owner == "" || sid == "" {
		return NodeRoute{}, nil
	}
	var botID string
	err := m.store.db.QueryRowContext(ctx, `
		SELECT COALESCE(bot_id, '') FROM sessions WHERE id = $1 AND owner_user_id = $2`,
		sid, owner).Scan(&botID)
	switch {
	case err == nil:
		if strings.TrimSpace(botID) != "" {
			return m.routeForBot(ctx, owner, strings.TrimSpace(botID), sid)
		}
	case errors.Is(err, sql.ErrNoRows):
	default:
		return NodeRoute{}, err
	}

	err = m.store.db.QueryRowContext(ctx, `
		SELECT id FROM bots WHERE session_id = $1 AND owner_user_id = $2
		ORDER BY updated_at DESC LIMIT 1`, sid, owner).Scan(&botID)
	switch {
	case err == nil:
		return m.routeForBot(ctx, owner, strings.TrimSpace(botID), sid)
	case errors.Is(err, sql.ErrNoRows):
	default:
		return NodeRoute{}, err
	}

	err = m.store.db.QueryRowContext(ctx, `
		SELECT COALESCE(bot_id, '') FROM v2_node_sessions WHERE session_id = $1 AND owner_user_id = $2`,
		sid, owner).Scan(&botID)
	switch {
	case err == nil:
		if strings.TrimSpace(botID) != "" {
			return m.routeForBot(ctx, owner, strings.TrimSpace(botID), sid)
		}
	case errors.Is(err, sql.ErrNoRows):
	default:
		return NodeRoute{}, err
	}
	return NodeRoute{}, nil
}

// routeForBot 读取 bot 的 owner_node_id。bot 未分配节点但该会话已在 v2_node_sessions 登记时，
// 仍按 managed 返回（NodeID 为空），由调用方回 v2_not_assigned。
func (m *Module) routeForBot(ctx context.Context, owner, botID, sessionID string) (NodeRoute, error) {
	var botOwner, ownerNode string
	err := m.store.db.QueryRowContext(ctx, `
		SELECT owner_user_id, COALESCE(owner_node_id, '') FROM bots WHERE id = $1`, botID).
		Scan(&botOwner, &ownerNode)
	if errors.Is(err, sql.ErrNoRows) {
		return NodeRoute{}, nil
	}
	if err != nil {
		return NodeRoute{}, err
	}
	if strings.TrimSpace(botOwner) != owner {
		return NodeRoute{}, nil
	}
	if nodeID := strings.TrimSpace(ownerNode); nodeID != "" {
		return NodeRoute{Managed: true, BotID: botID, NodeID: nodeID}, nil
	}
	if m.sessionBoundV2(ctx, owner, botID, sessionID) {
		return NodeRoute{Managed: true, BotID: botID}, nil
	}
	return NodeRoute{}, nil
}

// sessionBoundV2 判断该会话是否已登记在 v2_node_sessions（节点曾处理过这条会话）。
func (m *Module) sessionBoundV2(ctx context.Context, owner, botID, sessionID string) bool {
	if strings.TrimSpace(sessionID) == "" {
		return false
	}
	var one int
	err := m.store.db.QueryRowContext(ctx, `
		SELECT 1 FROM v2_node_sessions
		WHERE session_id = $1 AND bot_id = $2 AND owner_user_id = $3`,
		sessionID, botID, owner).Scan(&one)
	return err == nil
}

// ActiveNodeRun 返回会话最近一个未收口（非 terminal）事件的 runId。
func (m *Module) ActiveNodeRun(ctx context.Context, botID, sessionID string) (string, bool, error) {
	if m == nil || m.store == nil || m.store.db == nil {
		return "", false, errors.New("nodes store is not initialized")
	}
	bot := strings.TrimSpace(botID)
	sess := strings.TrimSpace(sessionID)
	if bot == "" || sess == "" || sess == "-" {
		return "", false, nil
	}
	// 1) 在途 prompt：已投递给节点但尚未被 terminal ack（acked_at IS NULL）。runId 由网关派发时生成并
	// 持久化在 outbox payload 里，浏览器 abort 据此精确命中运行中的 run。
	var runID string
	err := m.store.db.QueryRowContext(ctx, `
		SELECT COALESCE(payload_json::jsonb ->> 'runId', '') FROM node_outbox
		WHERE bot_id = $1 AND kind = 'turn.prompt' AND status = 'delivered'
		  AND acked_at IS NULL AND COALESCE(payload_json::jsonb ->> 'sessionId', '') = $2
		ORDER BY id DESC LIMIT 1`, bot, sess).Scan(&runID)
	if err == nil {
		return strings.TrimSpace(runID), true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", false, err
	}
	// 2) 兜底：最新一条非 terminal 事件所属的 run（事件已入库但 terminal 未到的短暂窗口）。
	var kind string
	err = m.store.db.QueryRowContext(ctx, `
		SELECT run_id, kind FROM v2_node_events
		WHERE bot_id = $1 AND session_id = $2
		ORDER BY bot_seq DESC LIMIT 1`, bot, sess).Scan(&runID, &kind)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	runID = strings.TrimSpace(runID)
	if kind == turnEventKindTerm || runID == "" {
		return "", false, nil
	}
	return runID, true, nil
}

// CancelNodeBot 向 bot 归属节点转发 turn.cancel（不落 outbox：取消只对当前 run 有意义）。
// 节点离线时只写审计并返回 Offline=true，由调用方回 session.error。
func (m *Module) CancelNodeBot(ctx context.Context, botID, sessionID, runID string) (CancelResult, error) {
	if m == nil || m.store == nil || m.store.db == nil {
		return CancelResult{}, errors.New("nodes store is not initialized")
	}
	bot := strings.TrimSpace(botID)
	sess := strings.TrimSpace(sessionID)
	target := strings.TrimSpace(runID)
	if bot == "" {
		return CancelResult{}, ErrBotNotFound
	}
	var owner, ownerNode string
	err := m.store.db.QueryRowContext(ctx, `
		SELECT owner_user_id, COALESCE(owner_node_id, '') FROM bots WHERE id = $1`, bot).
		Scan(&owner, &ownerNode)
	if errors.Is(err, sql.ErrNoRows) {
		return CancelResult{}, ErrBotNotFound
	}
	if err != nil {
		return CancelResult{}, err
	}
	nodeID := strings.TrimSpace(ownerNode)
	if nodeID == "" {
		return CancelResult{}, app.ErrV2NotAssigned
	}
	if target == "" {
		active, ok, aerr := m.ActiveNodeRun(ctx, bot, sess)
		if aerr != nil {
			return CancelResult{}, aerr
		}
		if !ok {
			m.recordAudit(ctx, nodeID, owner, "turn.cancel", map[string]any{
				"botId": bot, "sent": false, "reason": "no_active_run",
			})
			return CancelResult{}, nil
		}
		target = active
	}

	res := CancelResult{RunID: target, Offline: true}
	if m.hub != nil && m.hub.Online(nodeID) {
		data := map[string]any{"botId": bot, "runId": target}
		if sess != "" {
			data["sessionId"] = sess
		}
		env := newEnvelope(v2proto.MsgTurnCancel, nodeID, bot, data)
		if sess != "" {
			env.SessionID = sess
		}
		if raw, encErr := encodeEnvelope(env); encErr == nil {
			if sendErr := m.hub.Send(nodeID, raw); sendErr == nil {
				res.Sent = true
				res.Offline = false
			}
		}
	}
	detail := map[string]any{"botId": bot, "runId": target, "sent": res.Sent}
	if sess != "" {
		detail["sessionId"] = sess
	}
	if !res.Sent {
		detail["reason"] = "node_offline"
	}
	m.recordAudit(ctx, nodeID, owner, "turn.cancel", detail)
	return res, nil
}
