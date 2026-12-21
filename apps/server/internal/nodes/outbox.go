package nodes

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"autoai/agent/internal/common/v2proto"
)

// nodeTurnOutboxMaxBatch 是单次重连补发 turn.prompt 的最大条数（M3.5）。
const nodeTurnOutboxMaxBatch = 50

// turnPromptOutboxRow 是 node_outbox 中 kind='turn.prompt' 的一行。
type turnPromptOutboxRow struct {
	ID             int64
	NodeID         string
	BotID          string
	IdempotencyKey string
	PayloadJSON    string
}

// buildTurnPromptEnvelope 把 outbox 里的 turn.prompt 载荷还原为协议帧。
func buildTurnPromptEnvelope(nodeID string, row turnPromptOutboxRow) (*v2proto.Envelope, error) {
	var payload map[string]any
	if err := json.Unmarshal([]byte(row.PayloadJSON), &payload); err != nil {
		return nil, err
	}
	botID, _ := payload["botId"].(string)
	if strings.TrimSpace(botID) == "" {
		botID = row.BotID
	}
	sessionID, _ := payload["sessionId"].(string)
	env := newEnvelope(v2proto.MsgTurnPrompt, nodeID, botID, payload)
	env.SessionID = sessionID
	env.IdempotencyKey = row.IdempotencyKey
	return env, nil
}

// queueTurnPrompt 把 turn.prompt 幂等写入 node_outbox（UNIQUE(node_id, idempotency_key)）。
// 返回 (outboxID, inserted)；已存在时 inserted=false 且 outboxID 仍为已有行 id。
func (m *Module) queueTurnPrompt(ctx context.Context, nodeID, botID, idempotencyKey string, payload map[string]any) (int64, bool, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, false, err
	}
	var id int64
	err = m.store.db.QueryRowContext(ctx, `
		INSERT INTO node_outbox (node_id, bot_id, kind, idempotency_key, payload_json)
		VALUES ($1, $2, 'turn.prompt', $3, $4)
		ON CONFLICT (node_id, idempotency_key) DO NOTHING
		RETURNING id`,
		nodeID, botID, idempotencyKey, string(raw)).Scan(&id)
	if err == nil {
		return id, true, nil
	}
	if err != sql.ErrNoRows {
		return 0, false, err
	}
	// 冲突：读取已有行。
	if gerr := m.store.db.QueryRowContext(ctx, `
		SELECT id FROM node_outbox
		WHERE node_id = $1 AND idempotency_key = $2`, nodeID, idempotencyKey).Scan(&id); gerr != nil {
		return 0, false, gerr
	}
	return id, false, nil
}

// markTurnPromptDelivered 把已发送的 turn.prompt 标为 delivered（保留 delivered_at）。
func (m *Module) markTurnPromptDelivered(ctx context.Context, id int64) {
	_, _ = m.store.db.ExecContext(ctx, `
		UPDATE node_outbox
		SET status = 'delivered', delivered_at = COALESCE(delivered_at, NOW())
		WHERE id = $1 AND status = 'pending'`, id)
}

// ackNodeOutboxByKey 由 runtime 的 turn.terminal（带 prompt idempotencyKey）触发：
// 把对应 turn.prompt 标记为 acked 并写 acked_at（ack 清理依据）。
func (m *Module) ackNodeOutboxByKey(ctx context.Context, nodeID, idempotencyKey string) int64 {
	key := strings.TrimSpace(idempotencyKey)
	if key == "" {
		return 0
	}
	res, err := m.store.db.ExecContext(ctx, `
		UPDATE node_outbox
		SET status = 'acked', acked_at = NOW(),
		    delivered_at = COALESCE(delivered_at, NOW())
		WHERE node_id = $1 AND idempotency_key = $2 AND status IN ('pending', 'delivered')`,
		nodeID, key)
	if err != nil {
		return 0
	}
	n, _ := res.RowsAffected()
	return n
}

// PruneNodeOutbox 清理已 ack（或已 delivered 且超过保留期）的节点下行队列行。
// 只删终态行；pending/delivered 未 ack 的行保留（重连可重发，runtime 幂等去重）。
func (m *Module) PruneNodeOutbox(ctx context.Context, retention time.Duration) (int64, error) {
	if retention <= 0 {
		retention = 7 * 24 * time.Hour
	}
	cutoff := time.Now().Add(-retention)
	res, err := m.store.db.ExecContext(ctx, `
		DELETE FROM node_outbox
		WHERE (status = 'acked' AND COALESCE(acked_at, delivered_at, created_at) < $1)
		   OR (kind IN ('provider.config', 'provider.revoke') AND status = 'delivered'
		       AND COALESCE(delivered_at, created_at) < $1)`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// TurnOutboxFlushResult 是重连补发 turn.prompt 的摘要（只含 idempotencyKey，不含正文）。
type TurnOutboxFlushResult struct {
	Pushed []string `json:"pushed"`
	Queued []string `json:"queued"`
}

// FlushTurnOutbox 在节点连接（含重连）后补发未 ack 的 turn.prompt。
// 重发 delivered-but-unacked 是安全的：runtime processed_prompts 幂等去重。
func (m *Module) FlushTurnOutbox(ctx context.Context, nodeID string) (TurnOutboxFlushResult, error) {
	out := TurnOutboxFlushResult{Pushed: []string{}, Queued: []string{}}
	if m == nil || m.store == nil || m.hub == nil || !m.hub.Online(nodeID) {
		return out, nil
	}
	rows, err := m.store.db.QueryContext(ctx, `
		SELECT id, node_id, bot_id, idempotency_key, payload_json
		FROM node_outbox
		WHERE node_id = $1 AND kind = 'turn.prompt'
		  AND status IN ('pending', 'delivered') AND acked_at IS NULL
		ORDER BY id ASC
		LIMIT $2`, nodeID, nodeTurnOutboxMaxBatch)
	if err != nil {
		return out, err
	}
	pending := make([]turnPromptOutboxRow, 0)
	for rows.Next() {
		var r turnPromptOutboxRow
		if err := rows.Scan(&r.ID, &r.NodeID, &r.BotID, &r.IdempotencyKey, &r.PayloadJSON); err != nil {
			rows.Close()
			return out, err
		}
		pending = append(pending, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, err
	}
	for _, row := range pending {
		env, err := buildTurnPromptEnvelope(nodeID, row)
		if err != nil {
			continue
		}
		raw, err := encodeEnvelope(env)
		if err != nil {
			continue
		}
		if err := m.hub.Send(nodeID, raw); err != nil {
			out.Queued = append(out.Queued, row.IdempotencyKey)
			continue
		}
		// 统一标 delivered（含此前 delivered 未 ack 的重发）。
		_, _ = m.store.db.ExecContext(ctx, `
			UPDATE node_outbox
			SET status = 'delivered', delivered_at = COALESCE(delivered_at, NOW())
			WHERE id = $1 AND status IN ('pending', 'delivered')`, row.ID)
		out.Pushed = append(out.Pushed, row.IdempotencyKey)
	}
	return out, nil
}
