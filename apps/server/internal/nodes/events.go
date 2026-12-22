package nodes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"autoai/agent/internal/common/httpx"
)

const (
	defaultNodeEventsLimit = 100
	maxNodeEventsLimit     = 200
	nodeEventIDPrefix      = "v2:"
)

// ingestOutcome 汇总一次 turn.event 入库结果（供 turn.event 直发与 sync.push 共用）。
type ingestOutcome struct {
	// Duplicate 表示 eventId 已存在（跨网关重启仍成立）。
	Duplicate bool
	// OutOfOrder 表示同 (bot_id, run_id) 的 seq 未严格递增。
	OutOfOrder bool
	// Accepted 表示本次真正写入。
	Accepted bool
	// BotSeq 是网关按 bot 分配的单调序号；重复事件返回已有值，乱序返回当前游标。
	BotSeq int64
	// SessionID 是归一化后的会话 id。
	SessionID string
	// PromptKey 是 terminal 事件携带的 prompt 幂等键（供调用方 ack node_outbox）。
	PromptKey string
}

// nodeEventView 是回放 API 的事件视图（字段名与 M4.1 契约一致）。
type nodeEventView struct {
	EventID   string         `json:"eventId"`
	BotSeq    int64          `json:"botSeq"`
	RunID     string         `json:"runId"`
	Seq       int64          `json:"seq"`
	Kind      string         `json:"kind"`
	Type      string         `json:"type"`
	SessionID string         `json:"sessionId"`
	Data      map[string]any `json:"data"`
	CreatedAt time.Time      `json:"createdAt"`
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "23505") || strings.Contains(msg, "duplicate key") || strings.Contains(msg, "SQLSTATE 23505")
}

func truncateText(text string, max int) string {
	if max <= 0 || len(text) <= max {
		return text
	}
	return text[:max]
}

// canonicalTurnEventPayload 规范化事件载荷（DB 与回放统一形态）。
func canonicalTurnEventPayload(f turnEventFields, sessionID string, data map[string]any) (string, error) {
	if data == nil {
		data = map[string]any{}
	}
	raw, err := json.Marshal(map[string]any{
		"eventId":   f.EventID,
		"runId":     f.RunID,
		"seq":       f.Seq,
		"kind":      f.Kind,
		"type":      f.Type,
		"sessionId": sessionID,
		"data":      data,
	})
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// ensureV2Session 绑定网关会话（prompt 路径，event_count 不变）。
func (m *Module) ensureV2Session(ctx context.Context, nodeID, botID, sessionID, firstPrompt string) error {
	if m == nil || m.store == nil || m.store.db == nil {
		return errors.New("nodes store is not initialized")
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || sessionID == "-" {
		return nil
	}
	tx, err := m.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := m.ensureV2SessionTx(ctx, tx, nodeID, botID, sessionID, 0, firstPrompt); err != nil {
		return err
	}
	return tx.Commit()
}

// ensureV2SessionTx 确保 sessions 与 v2_node_sessions 行存在且归属当前节点 owner。
// eventInc 为本次事件对 sessions.event_count 的增量（prompt 路径传 0）。
func (m *Module) ensureV2SessionTx(ctx context.Context, tx *sql.Tx, nodeID, botID, sessionID string, eventInc int, firstPrompt string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || sessionID == "-" {
		return nil
	}
	var ownerID string
	if err := tx.QueryRowContext(ctx, `SELECT owner_user_id FROM runtime_nodes WHERE node_id = $1`, nodeID).Scan(&ownerID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	ownerID = strings.TrimSpace(ownerID)
	var botTitle, botSessionID string
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(title, ''), COALESCE(session_id, '')
		FROM bots WHERE id = $1`, botID).Scan(&botTitle, &botSessionID); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	title := strings.TrimSpace(botTitle)
	if title == "" {
		title = "v2 会话 " + time.Now().UTC().Format("2006-01-02 15:04")
	}
	firstPrompt = truncateText(strings.TrimSpace(firstPrompt), 200)
	now := time.Now().UTC().Format(time.RFC3339Nano)

	// sessions：已存在时校验归属，只追加计数/更新时间，不覆盖已有标题与首条 prompt。
	var existingOwner string
	err := tx.QueryRowContext(ctx, `SELECT owner_user_id FROM sessions WHERE id = $1`, sessionID).Scan(&existingOwner)
	switch {
	case err == nil:
		if strings.TrimSpace(existingOwner) != ownerID {
			return ErrNotFound
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE sessions
			SET updated_at = $2,
			    event_count = event_count + $3,
			    bot_id = CASE WHEN bot_id = '' THEN $4 ELSE bot_id END,
			    first_prompt = CASE WHEN first_prompt = '' THEN $5 ELSE first_prompt END
			WHERE id = $1`, sessionID, now, eventInc, botID, firstPrompt); err != nil {
			return err
		}
	case errors.Is(err, sql.ErrNoRows):
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO sessions (id, owner_user_id, status, title, first_prompt, event_count, created_at, updated_at, title_source, bot_id)
			VALUES ($1, $2, 'active', $3, $4, $5, $6, $6, 'fallback', $7)`,
			sessionID, ownerID, title, firstPrompt, eventInc, now, botID); err != nil {
			return err
		}
	default:
		return err
	}

	// v2_node_sessions：会话与节点/bot 的绑定。
	var v2Owner string
	err = tx.QueryRowContext(ctx, `SELECT owner_user_id FROM v2_node_sessions WHERE session_id = $1`, sessionID).Scan(&v2Owner)
	switch {
	case err == nil:
		if strings.TrimSpace(v2Owner) != ownerID {
			return ErrNotFound
		}
		_, err = tx.ExecContext(ctx, `
			UPDATE v2_node_sessions
			SET updated_at = NOW(),
			    title = CASE WHEN title = '' THEN $2 ELSE title END,
			    runtime_session_id = CASE WHEN runtime_session_id = '' THEN $3 ELSE runtime_session_id END
			WHERE session_id = $1`, sessionID, title, sessionID)
		return err
	case errors.Is(err, sql.ErrNoRows):
		_, err = tx.ExecContext(ctx, `
			INSERT INTO v2_node_sessions (session_id, owner_user_id, bot_id, node_id, runtime_session_id, title, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, NOW(), NOW())`,
			sessionID, ownerID, botID, nodeID, sessionID, title)
		return err
	default:
		return err
	}
}

// ingestTurnEvent 把一条 turn.event 幂等写入 v2_node_events，并投影 session_events / 会话绑定。
// 通过 v2_node_bot_cursor 行锁串行化同一 bot 的 bot_seq 分配；重复 eventId 不消耗序号。
func (m *Module) ingestTurnEvent(ctx context.Context, nodeID string, f turnEventFields, eventData map[string]any) (ingestOutcome, error) {
	out := ingestOutcome{SessionID: strings.TrimSpace(f.SessionID), PromptKey: f.PromptKey}
	if m == nil || m.store == nil || m.store.db == nil {
		return out, errors.New("nodes store is not initialized")
	}
	nodeID = strings.TrimSpace(nodeID)
	botID := strings.TrimSpace(f.BotID)
	f.EventID = strings.TrimSpace(f.EventID)
	f.RunID = strings.TrimSpace(f.RunID)
	f.Type = strings.TrimSpace(f.Type)
	f.Kind = strings.TrimSpace(f.Kind)
	if nodeID == "" || botID == "" || f.EventID == "" || f.RunID == "" || f.Type == "" || f.Seq < 1 {
		return out, errTurnEventInvalid
	}
	switch f.Kind {
	case turnEventKindSnap, turnEventKindDelta, turnEventKindTerm:
	default:
		return out, errTurnEventInvalid
	}
	tx, err := m.store.db.BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback() }()

	// 行锁：同一 bot 的重复检查、seq 单调检查与 bot_seq 分配串行化。
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO v2_node_bot_cursor (bot_id, last_seq) VALUES ($1, 0)
		ON CONFLICT (bot_id) DO NOTHING`, botID); err != nil {
		return out, err
	}
	var lastSeq int64
	if err := tx.QueryRowContext(ctx, `SELECT last_seq FROM v2_node_bot_cursor WHERE bot_id = $1 FOR UPDATE`, botID).Scan(&lastSeq); err != nil {
		return out, err
	}

	// eventId 去重（跨网关重启）：命中时不消耗 bot_seq。
	var existingSeq int64
	err = tx.QueryRowContext(ctx, `SELECT bot_seq FROM v2_node_events WHERE event_id = $1`, f.EventID).Scan(&existingSeq)
	if err == nil {
		out.Duplicate = true
		out.BotSeq = existingSeq
		if err := tx.Commit(); err != nil {
			return out, err
		}
		return out, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}

	// 会话解析：事件帧/正文未带 sessionId 时回退到该 bot 在节点上的最新绑定，
	// 再回退 bots.session_id；保证 sync.push 与直发都落到同一网关会话。
	out.SessionID, err = m.resolveV2SessionIDTx(ctx, tx, nodeID, botID, out.SessionID, eventData)
	if err != nil {
		return out, err
	}
	payload, err := canonicalTurnEventPayload(f, out.SessionID, eventData)
	if err != nil {
		return out, err
	}

	// 同 (bot_id, run_id) 的 seq 必须严格递增（DB 为准，重启后仍生效）。
	var maxSeq int64
	if err := tx.QueryRowContext(ctx, `
		SELECT COALESCE(MAX(seq), 0) FROM v2_node_events
		WHERE bot_id = $1 AND run_id = $2`, botID, f.RunID).Scan(&maxSeq); err != nil {
		return out, err
	}
	if int64(f.Seq) <= maxSeq {
		out.OutOfOrder = true
		out.BotSeq = lastSeq
		if err := tx.Commit(); err != nil {
			return out, err
		}
		return out, nil
	}

	var botSeq int64
	if err := tx.QueryRowContext(ctx, `
		UPDATE v2_node_bot_cursor
		SET last_seq = last_seq + 1, updated_at = NOW()
		WHERE bot_id = $1
		RETURNING last_seq`, botID).Scan(&botSeq); err != nil {
		return out, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO v2_node_events
			(event_id, bot_id, bot_seq, node_id, session_id, run_id, seq, kind, event_type, payload_json)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		f.EventID, botID, botSeq, nodeID, out.SessionID, f.RunID, f.Seq, f.Kind, f.Type, payload); err != nil {
		if isUniqueViolation(err) {
			_ = tx.Rollback()
			out.Duplicate = true
			_ = m.store.db.QueryRowContext(ctx, `SELECT bot_seq FROM v2_node_events WHERE event_id = $1`, f.EventID).Scan(&out.BotSeq)
			return out, nil
		}
		return out, err
	}

	if err := m.ensureV2SessionTx(ctx, tx, nodeID, botID, out.SessionID, 1, ""); err != nil {
		return out, err
	}

	// session_events 投影：id 加 v2: 前缀，payload 附带 v2/botId/nodeId 便于区分来源。
	// live-only 规则沿用 v4：item.delta 只推 WS（M4.2），不落 session_events；
	// 其余 item.started / item.completed / turn.terminal 推 + 落库。
	if f.Kind != turnEventKindDelta {
		var projected map[string]any
		if err := json.Unmarshal([]byte(payload), &projected); err != nil {
			return out, err
		}
		if projected == nil {
			projected = map[string]any{}
		}
		projected["v2"] = true
		projected["botId"] = botID
		projected["nodeId"] = nodeID
		projectedRaw, err := json.Marshal(projected)
		if err != nil {
			return out, err
		}
		if _, err := tx.ExecContext(ctx, `
		INSERT INTO session_events (id, session_id, event_type, payload_json, created_at)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (id) DO NOTHING`,
			nodeEventIDPrefix+f.EventID, out.SessionID, f.Type, string(projectedRaw), time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			return out, err
		}
	}
	if err := tx.Commit(); err != nil {
		if isUniqueViolation(err) {
			out.Duplicate = true
			_ = m.store.db.QueryRowContext(ctx, `SELECT bot_seq FROM v2_node_events WHERE event_id = $1`, f.EventID).Scan(&out.BotSeq)
			return out, nil
		}
		return out, err
	}
	out.Accepted = true
	out.BotSeq = botSeq
	// 实时推送：只推真正 accepted 的事件（重复/乱序不推）。落库已提交，推送失败不影响历史。
	if m.eventSink != nil {
		data := eventData
		if data == nil {
			data = map[string]any{}
		}
		_ = m.eventSink.PushNodeTurnEvent(NodeTurnEvent{
			EventID:   f.EventID,
			NodeID:    nodeID,
			BotID:     botID,
			SessionID: out.SessionID,
			RunID:     f.RunID,
			BotSeq:    botSeq,
			Kind:      f.Kind,
			Type:      f.Type,
			Data:      data,
			CreatedAt: time.Now().UTC(),
		})
	}
	return out, nil
}

// resolveV2SessionIDTx 解析事件归属的网关会话 id：显式 sessionId → 事件正文 sessionId →
// 该节点上该 bot 的最新 v2_node_sessions 绑定 → bots.session_id → "-"。
func (m *Module) resolveV2SessionIDTx(ctx context.Context, tx *sql.Tx, nodeID, botID, sessionID string, eventData map[string]any) (string, error) {
	sid := strings.TrimSpace(sessionID)
	if (sid == "" || sid == "-") && eventData != nil {
		if v, ok := eventData["sessionId"].(string); ok {
			sid = strings.TrimSpace(v)
		}
	}
	if sid == "" || sid == "-" {
		var latest string
		err := tx.QueryRowContext(ctx, `
			SELECT session_id FROM v2_node_sessions
			WHERE node_id = $1 AND bot_id = $2
			ORDER BY updated_at DESC LIMIT 1`, nodeID, botID).Scan(&latest)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		if strings.TrimSpace(latest) != "" {
			sid = strings.TrimSpace(latest)
		}
	}
	if sid == "" || sid == "-" {
		var botSession string
		err := tx.QueryRowContext(ctx, `SELECT COALESCE(session_id, '') FROM bots WHERE id = $1`, botID).Scan(&botSession)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", err
		}
		if strings.TrimSpace(botSession) != "" {
			sid = strings.TrimSpace(botSession)
		}
	}
	if sid == "" {
		return "-", nil
	}
	return sid, nil
}

// listNodeEvents 按 bot_seq 升序回放事件；limit 已由调用方 clamp。
func (m *Module) listNodeEvents(ctx context.Context, nodeID, botID, sessionID string, afterSeq int64, limit int) ([]nodeEventView, int64, bool, error) {
	args := make([]any, 0, 4)
	where := make([]string, 0, 3)
	// nodeID 为空表示按 bot 维度跨节点读取（M4.5 sync.pull 新节点历史恢复）。
	if nodeID != "" {
		args = append(args, nodeID)
		where = append(where, fmt.Sprintf("node_id = $%d", len(args)))
	}
	if botID != "" {
		args = append(args, botID)
		where = append(where, fmt.Sprintf("bot_id = $%d", len(args)))
	}
	if sessionID != "" {
		args = append(args, sessionID)
		where = append(where, fmt.Sprintf("session_id = $%d", len(args)))
	}
	args = append(args, afterSeq)
	where = append(where, fmt.Sprintf("bot_seq > $%d", len(args)))
	args = append(args, limit+1)
	if len(where) == 0 {
		where = append(where, "TRUE")
	}
	query := `SELECT event_id, bot_seq, run_id, seq, kind, event_type, session_id, payload_json, created_at
		FROM v2_node_events WHERE ` + strings.Join(where, " AND ") + `
		ORDER BY bot_seq ASC LIMIT $` + strconv.Itoa(len(args))
	rows, err := m.store.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, false, err
	}
	defer rows.Close()
	items := make([]nodeEventView, 0, limit+1)
	for rows.Next() {
		var item nodeEventView
		var payload string
		if err := rows.Scan(&item.EventID, &item.BotSeq, &item.RunID, &item.Seq, &item.Kind, &item.Type, &item.SessionID, &payload, &item.CreatedAt); err != nil {
			return nil, 0, false, err
		}
		var decoded map[string]any
		if err := json.Unmarshal([]byte(payload), &decoded); err != nil {
			return nil, 0, false, err
		}
		if data, ok := decoded["data"].(map[string]any); ok {
			item.Data = data
		} else {
			item.Data = map[string]any{}
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, false, err
	}
	hasMore := len(items) > limit
	if hasMore {
		items = items[:limit]
	}
	nextSeq := afterSeq
	if len(items) > 0 {
		nextSeq = items[len(items)-1].BotSeq
	}
	return items, nextSeq, hasMore, nil
}

// handleNodeEvents 处理 GET /api/runtime/nodes/<ref>/events（Web 鉴权，owner only）。
func (m *Module) handleNodeEvents(w http.ResponseWriter, r *http.Request, user, ref string) {
	if r.Method != http.MethodGet {
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持"))
		return
	}
	node, err := m.store.GetNode(r.Context(), user, ref)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	q := r.URL.Query()
	botID := strings.TrimSpace(q.Get("botId"))
	sessionID := strings.TrimSpace(q.Get("sessionId"))
	if botID == "" && sessionID == "" {
		httpx.Error(w, http.StatusBadRequest, errors.New("botId 或 sessionId 至少一个必填"))
		return
	}
	if botID != "" {
		var owner string
		if err := m.store.db.QueryRowContext(r.Context(), `SELECT owner_user_id FROM bots WHERE id = $1`, botID).Scan(&owner); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				httpx.Error(w, http.StatusNotFound, ErrNotFound)
				return
			}
			writeStoreError(w, err)
			return
		}
		if strings.TrimSpace(owner) != strings.TrimSpace(node.OwnerUserID) {
			httpx.Error(w, http.StatusNotFound, ErrNotFound)
			return
		}
	}
	if sessionID != "" {
		var owner string
		if err := m.store.db.QueryRowContext(r.Context(), `SELECT owner_user_id FROM v2_node_sessions WHERE session_id = $1`, sessionID).Scan(&owner); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				httpx.Error(w, http.StatusNotFound, ErrNotFound)
				return
			}
			writeStoreError(w, err)
			return
		}
		if strings.TrimSpace(owner) != strings.TrimSpace(node.OwnerUserID) {
			httpx.Error(w, http.StatusNotFound, ErrNotFound)
			return
		}
	}
	afterSeq := int64(0)
	if raw := strings.TrimSpace(q.Get("afterSeq")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, errors.New("afterSeq 必须是整数"))
			return
		}
		if parsed > 0 {
			afterSeq = parsed
		}
	}
	limit := defaultNodeEventsLimit
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, errors.New("limit 必须是整数"))
			return
		}
		if parsed > 0 {
			limit = parsed
		}
	}
	if limit > maxNodeEventsLimit {
		limit = maxNodeEventsLimit
	}
	if limit < 1 {
		limit = 1
	}
	items, nextSeq, hasMore, err := m.listNodeEvents(r.Context(), node.NodeID, botID, sessionID, afterSeq, limit)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	httpx.Success(w, map[string]any{
		"items":   items,
		"nextSeq": nextSeq,
		"hasMore": hasMore,
	})
}
