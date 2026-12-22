package nodes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"autoai/agent/internal/common/v2proto"

	"github.com/google/uuid"
)

// M4.4：浏览器权限确认转发的网关侧实现（PG 071）。
//
// 方向（L9 修正）：runtime→gw `permission.request`；gw→runtime `permission.response`。
// 语义：待决行落库 → 推给会话浏览器（v4 permission.request，复用 channel.pushEnvelope）→
// 浏览器 permission.response 命中待决时回 permission.response；超时/无浏览器/离线一律 deny。
// 审计只记 requestId/tool/decision/时间等元信息，不写 argv 与任何凭据。

const (
	permStatusPending   = "pending"
	permStatusAllowed   = "allowed"
	permStatusDenied    = "denied"
	permStatusExpired   = "expired"
	permStatusCancelled = "cancelled"

	permDecisionAllow = "allow"
	permDecisionDeny  = "deny"

	permByTimeout   = "timeout"
	permByNoBrowser = "no_browser"

	defaultPermissionTimeout = 60 * time.Second
	maxPermissionTimeout     = 600 * time.Second
	maxPermissionArgvItems   = 16
	maxPermissionArgvLen     = 256
	maxPermissionReasonLen   = 512
	permExpireBatch          = 100
)

// ErrPermissionForbidden 表示当前用户无权处理该待决（owner 隔离；不回显存在性细节）。
var ErrPermissionForbidden = errors.New("permission request forbidden")

// NodePermissionRequest 是 runtime 发来、要推给浏览器确认的权限请求（不含凭据）。
type NodePermissionRequest struct {
	RequestID string
	NodeID    string
	BotID     string
	SessionID string
	RunID     string
	Tool      string
	Argv      []string
	Reason    string
	ExpiresAt time.Time
	CreatedAt time.Time
}

// PermissionSink 把权限请求推给会话浏览器；delivered=false 表示当前无浏览器连接（立即 deny）。
type PermissionSink interface {
	PushNodePermissionRequest(req NodePermissionRequest) (delivered bool, err error)
}

// NodePermissionRecord 是待决/已决行的只读视图（查询/测试用）。
type NodePermissionRecord struct {
	RequestID string
	NodeID    string
	BotID     string
	SessionID string
	RunID     string
	Tool      string
	Argv      []string
	Reason    string
	Status    string
	Decision  string
	DecidedBy string
	ExpiresAt time.Time
	CreatedAt time.Time
	DecidedAt *time.Time
}

func normalizeArgv(raw any) []string {
	var items []any
	switch v := raw.(type) {
	case []any:
		items = v
	case []string:
		items = make([]any, 0, len(v))
		for _, s := range v {
			items = append(items, s)
		}
	default:
		return nil
	}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if len(out) >= maxPermissionArgvItems {
			break
		}
		var text string
		if s, ok := item.(string); ok {
			text = s
		} else {
			text = strings.TrimSpace(strings.Trim(strings.ReplaceAll(jsonString(item), "\n", " "), `"`))
		}
		if len(text) > maxPermissionArgvLen {
			text = text[:maxPermissionArgvLen]
		}
		out = append(out, text)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func jsonString(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(raw)
}

// handlePermissionRequestFrame 处理 runtime→gw 的 permission.request：落库 + 推送浏览器（或立即拒绝）。
func (m *Module) handlePermissionRequestFrame(ctx context.Context, nodeID string, env *v2proto.Envelope) error {
	if env == nil || env.Data == nil {
		return errors.New("invalid permission.request")
	}
	requestID := strings.TrimSpace(stringValue(env.Data["requestId"], ""))
	tool := strings.TrimSpace(stringValue(env.Data["tool"], ""))
	if requestID == "" || tool == "" {
		return errors.New("permission.request requires requestId and tool")
	}
	if len(requestID) > 128 {
		requestID = requestID[:128]
	}
	if len(tool) > 64 {
		tool = tool[:64]
	}
	botID := strings.TrimSpace(env.BotID)
	if botID == "" {
		botID = strings.TrimSpace(stringValue(env.Data["botId"], ""))
	}
	sessionID := strings.TrimSpace(env.SessionID)
	if sessionID == "" {
		sessionID = strings.TrimSpace(stringValue(env.Data["sessionId"], ""))
	}
	runID := strings.TrimSpace(stringValue(env.Data["runId"], ""))
	reason := strings.TrimSpace(stringValue(env.Data["reason"], ""))
	if len(reason) > maxPermissionReasonLen {
		reason = reason[:maxPermissionReasonLen]
	}
	argv := normalizeArgv(env.Data["argv"])
	now := time.Now().UTC()
	expiresAt := now.Add(defaultPermissionTimeout)
	if raw := strings.TrimSpace(stringValue(env.Data["expiresAt"], "")); raw != "" {
		if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
			if parsed.After(now) && parsed.Before(now.Add(maxPermissionTimeout)) {
				expiresAt = parsed.UTC()
			} else if !parsed.After(now) {
				expiresAt = now
			}
		}
	}
	payload := map[string]any{}
	if len(argv) > 0 {
		payload["argv"] = argv
	}
	if reason != "" {
		payload["reason"] = reason
	}
	payloadRaw, _ := json.Marshal(payload)

	res, err := m.store.db.ExecContext(ctx, `
		INSERT INTO v2_node_permission_requests
			(request_id, node_id, bot_id, session_id, run_id, tool, payload_json, status, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9)
		ON CONFLICT (request_id) DO NOTHING`,
		requestID, nodeID, botID, sessionID, runID, tool, string(payloadRaw), permStatusPending, expiresAt)
	if err != nil {
		return err
	}
	owner := m.nodeOwner(ctx, nodeID)
	if n, _ := res.RowsAffected(); n == 0 {
		m.recordAudit(ctx, nodeID, owner, "permission.request.duplicate", map[string]any{
			"requestId": requestID, "tool": tool,
		})
		return nil
	}
	// 审计不写 argv（可能含命令参数）；只记元信息。
	detail := map[string]any{
		"requestId": requestID, "tool": tool, "expiresAt": expiresAt.Format(time.RFC3339),
	}
	if botID != "" {
		detail["botId"] = botID
	}
	if sessionID != "" {
		detail["sessionId"] = sessionID
	}
	if runID != "" {
		detail["runId"] = runID
	}
	m.recordAudit(ctx, nodeID, owner, "permission.request", detail)

	req := NodePermissionRequest{
		RequestID: requestID, NodeID: nodeID, BotID: botID, SessionID: sessionID,
		RunID: runID, Tool: tool, Argv: argv, Reason: reason,
		ExpiresAt: expiresAt, CreatedAt: now,
	}
	delivered := false
	if m.permissionSink != nil {
		delivered, _ = m.permissionSink.PushNodePermissionRequest(req)
	}
	if delivered {
		return nil
	}
	// 浏览器未连接/会话未附着：立刻拒绝（不等到超时）。
	marked, err := m.markPermissionDecided(ctx, requestID, permStatusDenied, permDecisionDeny, permByNoBrowser, now)
	if err != nil {
		return err
	}
	sent := false
	if marked {
		sent = m.sendPermissionResponse(ctx, nodeID, botID, sessionID, requestID, permDecisionDeny, permByNoBrowser)
	}
	m.recordAudit(ctx, nodeID, owner, "permission.denied", map[string]any{
		"requestId": requestID, "tool": tool, "reason": permByNoBrowser, "sent": sent,
	})
	return nil
}

// handlePermissionResponseFrame 记录 runtime 误发的入站 permission.response（方向已修正为 gw→runtime）。
func (m *Module) handlePermissionResponseFrame(ctx context.Context, nodeID string, env *v2proto.Envelope) {
	requestID, _ := env.Data["requestId"].(string)
	decision, _ := env.Data["decision"].(string)
	m.recordAudit(ctx, nodeID, m.nodeOwner(ctx, nodeID), "permission.response.ignored", map[string]any{
		"requestId": strings.TrimSpace(requestID),
		"decision":  strings.TrimSpace(decision),
		"reason":    "wrong_direction",
	})
}

func (m *Module) permissionOwner(ctx context.Context, sessionID, botID string) string {
	sid := strings.TrimSpace(sessionID)
	if sid != "" {
		var owner string
		if err := m.store.db.QueryRowContext(ctx,
			`SELECT owner_user_id FROM sessions WHERE id = $1`, sid).Scan(&owner); err == nil && strings.TrimSpace(owner) != "" {
			return strings.TrimSpace(owner)
		}
		if err := m.store.db.QueryRowContext(ctx,
			`SELECT owner_user_id FROM v2_node_sessions WHERE session_id = $1`, sid).Scan(&owner); err == nil && strings.TrimSpace(owner) != "" {
			return strings.TrimSpace(owner)
		}
	}
	bid := strings.TrimSpace(botID)
	if bid != "" {
		var owner string
		if err := m.store.db.QueryRowContext(ctx,
			`SELECT owner_user_id FROM bots WHERE id = $1`, bid).Scan(&owner); err == nil && strings.TrimSpace(owner) != "" {
			return strings.TrimSpace(owner)
		}
	}
	return ""
}

func (m *Module) markPermissionDecided(ctx context.Context, requestID, status, decision, decidedBy string, now time.Time) (bool, error) {
	res, err := m.store.db.ExecContext(ctx, `
		UPDATE v2_node_permission_requests
		SET status = $2, decision = $3, decided_by = $4, decided_at = $5
		WHERE request_id = $1 AND status = $6`,
		requestID, status, decision, decidedBy, now, permStatusPending)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (m *Module) sendPermissionResponse(ctx context.Context, nodeID, botID, sessionID, requestID, decision, by string) bool {
	if m.hub == nil || strings.TrimSpace(nodeID) == "" || !m.hub.Online(nodeID) {
		return false
	}
	data := map[string]any{"requestId": requestID, "decision": decision}
	if by != "" {
		data["by"] = by
	}
	env := newEnvelope(v2proto.MsgPermissionResponse, nodeID, botID, data)
	env.SessionID = sessionID
	raw, err := encodeEnvelope(env)
	if err != nil {
		return false
	}
	return m.hub.Send(nodeID, raw) == nil
}

// RespondNodePermission 处理浏览器 permission.response：命中 v2 待决时更新状态并回节点。
// handled=false 表示不是 v2 待决（调用方继续走本地 backend 路径）。
func (m *Module) RespondNodePermission(ctx context.Context, ownerUserID, sessionID, requestID, behavior string) (bool, error) {
	if m == nil || m.store == nil || m.store.db == nil {
		return false, errors.New("nodes store is not initialized")
	}
	reqID := strings.TrimSpace(requestID)
	if reqID == "" {
		return false, nil
	}
	owner := strings.TrimSpace(ownerUserID)
	sess := strings.TrimSpace(sessionID)

	var (
		rowNode, rowBot, rowSession, rowTool, rowStatus string
		rowExpires                                      time.Time
	)
	err := m.store.db.QueryRowContext(ctx, `
		SELECT node_id, bot_id, session_id, tool, status, expires_at
		FROM v2_node_permission_requests WHERE request_id = $1`, reqID).
		Scan(&rowNode, &rowBot, &rowSession, &rowTool, &rowStatus, &rowExpires)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	rowOwner := m.permissionOwner(ctx, rowSession, rowBot)
	if owner == "" || rowOwner == "" || rowOwner != owner {
		m.recordAudit(ctx, rowNode, rowOwner, "permission.response.forbidden", map[string]any{
			"requestId": reqID, "by": owner,
		})
		return true, ErrPermissionForbidden
	}
	if sess != "" && rowSession != "" && sess != rowSession {
		return true, ErrPermissionForbidden
	}
	decision := strings.ToLower(strings.TrimSpace(behavior)) // channel 传入 behavior(allow|deny) 已映射
	if decision != permDecisionAllow && decision != permDecisionDeny {
		return true, errors.New("permission behavior must be allow or deny")
	}
	now := time.Now().UTC()
	if rowStatus != permStatusPending {
		m.recordAudit(ctx, rowNode, rowOwner, "permission.response.ignored", map[string]any{
			"requestId": reqID, "reason": "already_" + rowStatus,
		})
		return true, nil
	}
	if !rowExpires.After(now) {
		// 已过期但扫描尚未跑到：按超时拒绝处理。
		if marked, err := m.markPermissionDecided(ctx, reqID, permStatusExpired, permDecisionDeny, permByTimeout, now); err == nil && marked {
			sent := m.sendPermissionResponse(ctx, rowNode, rowBot, rowSession, reqID, permDecisionDeny, permByTimeout)
			m.recordAudit(ctx, rowNode, rowOwner, "permission.expired", map[string]any{
				"requestId": reqID, "tool": rowTool, "sent": sent,
			})
		}
		m.recordAudit(ctx, rowNode, rowOwner, "permission.response.ignored", map[string]any{
			"requestId": reqID, "reason": "expired",
		})
		return true, nil
	}
	status := permStatusDenied
	if decision == permDecisionAllow {
		status = permStatusAllowed
	}
	marked, err := m.markPermissionDecided(ctx, reqID, status, decision, rowOwner, now)
	if err != nil {
		return false, err
	}
	if !marked {
		m.recordAudit(ctx, rowNode, rowOwner, "permission.response.ignored", map[string]any{
			"requestId": reqID, "reason": "already_decided",
		})
		return true, nil
	}
	sent := m.sendPermissionResponse(ctx, rowNode, rowBot, rowSession, reqID, decision, rowOwner)
	m.recordAudit(ctx, rowNode, rowOwner, "permission.response", map[string]any{
		"requestId": reqID, "tool": rowTool, "decision": decision, "by": rowOwner, "sent": sent,
	})
	return true, nil
}

// ExpireNodePermissions 扫描过期待决：置 expired 并向在线节点发 deny(by=timeout)。
func (m *Module) ExpireNodePermissions(ctx context.Context, now time.Time) (int, error) {
	if m == nil || m.store == nil || m.store.db == nil {
		return 0, errors.New("nodes store is not initialized")
	}
	rows, err := m.store.db.QueryContext(ctx, `
		SELECT request_id, node_id, bot_id, session_id, tool
		FROM v2_node_permission_requests
		WHERE status = $1 AND expires_at <= $2
		ORDER BY expires_at LIMIT $3`, permStatusPending, now, permExpireBatch)
	if err != nil {
		return 0, err
	}
	type due struct {
		requestID, nodeID, botID, sessionID, tool string
	}
	var list []due
	for rows.Next() {
		var d due
		if err := rows.Scan(&d.requestID, &d.nodeID, &d.botID, &d.sessionID, &d.tool); err != nil {
			_ = rows.Close()
			return 0, err
		}
		list = append(list, d)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	_ = rows.Close()
	expired := 0
	for _, d := range list {
		marked, err := m.markPermissionDecided(ctx, d.requestID, permStatusExpired, permDecisionDeny, permByTimeout, now)
		if err != nil {
			return expired, err
		}
		if !marked {
			continue
		}
		expired++
		sent := m.sendPermissionResponse(ctx, d.nodeID, d.botID, d.sessionID, d.requestID, permDecisionDeny, permByTimeout)
		owner := m.nodeOwner(ctx, d.nodeID)
		m.recordAudit(ctx, d.nodeID, owner, "permission.expired", map[string]any{
			"requestId": d.requestID, "tool": d.tool, "sent": sent,
		})
	}
	return expired, nil
}

// GetNodePermissionRequest 读取一条待决/已决记录（查询/测试用）。
func (m *Module) GetNodePermissionRequest(ctx context.Context, requestID string) (NodePermissionRecord, bool, error) {
	var (
		rec       NodePermissionRecord
		payload   string
		decidedAt sql.NullTime
	)
	err := m.store.db.QueryRowContext(ctx, `
		SELECT request_id, node_id, bot_id, session_id, run_id, tool, payload_json::text,
		       status, decision, decided_by, expires_at, created_at, decided_at
		FROM v2_node_permission_requests WHERE request_id = $1`, strings.TrimSpace(requestID)).
		Scan(&rec.RequestID, &rec.NodeID, &rec.BotID, &rec.SessionID, &rec.RunID, &rec.Tool,
			&payload, &rec.Status, &rec.Decision, &rec.DecidedBy, &rec.ExpiresAt, &rec.CreatedAt, &decidedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return NodePermissionRecord{}, false, nil
	}
	if err != nil {
		return NodePermissionRecord{}, false, err
	}
	var parsed struct {
		Argv   []string `json:"argv"`
		Reason string   `json:"reason"`
	}
	_ = json.Unmarshal([]byte(payload), &parsed)
	rec.Argv = parsed.Argv
	rec.Reason = parsed.Reason
	if decidedAt.Valid {
		t := decidedAt.Time
		rec.DecidedAt = &t
	}
	return rec, true, nil
}

// PendingNodePermissions 列出某会话当前待决（查询/测试用；不返回 argv 之外的敏感信息）。
func (m *Module) PendingNodePermissions(ctx context.Context, sessionID string) ([]NodePermissionRecord, error) {
	rows, err := m.store.db.QueryContext(ctx, `
		SELECT request_id FROM v2_node_permission_requests
		WHERE session_id = $1 AND status = $2 ORDER BY created_at`,
		strings.TrimSpace(sessionID), permStatusPending)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	_ = rows.Close()
	out := make([]NodePermissionRecord, 0, len(ids))
	for _, id := range ids {
		rec, ok, err := m.GetNodePermissionRequest(ctx, id)
		if err != nil {
			return out, err
		}
		if ok {
			out = append(out, rec)
		}
	}
	return out, nil
}

func stringValue(v any, fallback string) string {
	if s, ok := v.(string); ok {
		return s
	}
	return fallback
}

func newRequestUUID() string { return uuid.NewString() }
