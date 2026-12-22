package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// V2ChannelMessage 是 v2 渠道 relay 的一条消息（in=入站请求，out=回复）。
// M4.7 迁移 073_v2_channel_relay.sql。
type V2ChannelMessage struct {
	ChannelMessageID string
	ChannelType      string
	BotID            string
	SessionID        string
	NodeID           string
	IdempotencyKey   string
	Direction        string
	Text             string
	Status           string
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

const v2ChannelMessageCols = `channel_message_id, channel_type, bot_id, session_id, node_id,
	idempotency_key, direction, text, status, created_at, updated_at`

func scanV2ChannelMessage(row interface {
	Scan(dest ...any) error
}) (V2ChannelMessage, error) {
	var m V2ChannelMessage
	err := row.Scan(&m.ChannelMessageID, &m.ChannelType, &m.BotID, &m.SessionID, &m.NodeID,
		&m.IdempotencyKey, &m.Direction, &m.Text, &m.Status, &m.CreatedAt, &m.UpdatedAt)
	return m, err
}

// InsertV2ChannelMessageIfAbsent 幂等插入一行：主键冲突时返回既有行的 idempotencyKey 且 inserted=false。
// 调用方据此判定「同一条外部消息重复入站」，直接返回既有结果而不重复触发。
func (s *Store) InsertV2ChannelMessageIfAbsent(ctx context.Context, msg V2ChannelMessage) (string, bool, error) {
	if s == nil {
		return "", false, errors.New("store is not initialized")
	}
	channelMessageID := strings.TrimSpace(msg.ChannelMessageID)
	idempotencyKey := strings.TrimSpace(msg.IdempotencyKey)
	if channelMessageID == "" || idempotencyKey == "" {
		return "", false, errors.New("channel_message_id and idempotency_key are required")
	}
	var insertedKey string
	err := s.queryRow(ctx, `
		INSERT INTO v2_channel_messages
			(channel_message_id, channel_type, bot_id, session_id, node_id, idempotency_key, direction, text, status)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (channel_message_id) DO NOTHING
		RETURNING idempotency_key`,
		channelMessageID, strings.TrimSpace(msg.ChannelType), strings.TrimSpace(msg.BotID),
		strings.TrimSpace(msg.SessionID), strings.TrimSpace(msg.NodeID), idempotencyKey,
		strings.TrimSpace(msg.Direction), msg.Text, v2ChannelDefaultStatus(msg.Status)).Scan(&insertedKey)
	if err == nil {
		return insertedKey, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		// 同一 idempotency_key 但不同主键（极端情况）也按「已存在」处理，避免二次触发。
		if existing, gerr := s.getV2ChannelMessageByKey(ctx, idempotencyKey); gerr == nil && existing.ChannelMessageID != "" {
			return existing.IdempotencyKey, false, nil
		}
		return "", false, err
	}
	existing, gerr := s.getV2ChannelMessageByID(ctx, channelMessageID)
	if gerr != nil {
		return "", false, gerr
	}
	return existing.IdempotencyKey, false, nil
}

func v2ChannelDefaultStatus(status string) string {
	if s := strings.TrimSpace(status); s != "" {
		return s
	}
	return "accepted"
}

func (s *Store) getV2ChannelMessageByID(ctx context.Context, channelMessageID string) (V2ChannelMessage, error) {
	row := s.queryRow(ctx, `SELECT `+v2ChannelMessageCols+` FROM v2_channel_messages WHERE channel_message_id = $1`, channelMessageID)
	msg, err := scanV2ChannelMessage(row)
	if errors.Is(err, sql.ErrNoRows) {
		return V2ChannelMessage{}, nil
	}
	return msg, err
}

func (s *Store) getV2ChannelMessageByKey(ctx context.Context, idempotencyKey string) (V2ChannelMessage, error) {
	row := s.queryRow(ctx, `SELECT `+v2ChannelMessageCols+` FROM v2_channel_messages WHERE idempotency_key = $1`, idempotencyKey)
	msg, err := scanV2ChannelMessage(row)
	if errors.Is(err, sql.ErrNoRows) {
		return V2ChannelMessage{}, nil
	}
	return msg, err
}

// GetV2ChannelMessageByID 按主键读取；不存在返回零值与 nil。
func (s *Store) GetV2ChannelMessageByID(ctx context.Context, channelMessageID string) (V2ChannelMessage, error) {
	if s == nil {
		return V2ChannelMessage{}, errors.New("store is not initialized")
	}
	return s.getV2ChannelMessageByID(ctx, strings.TrimSpace(channelMessageID))
}

// GetV2ChannelMessageByKey 按 idempotency_key 读取；不存在返回零值与 nil。
func (s *Store) GetV2ChannelMessageByKey(ctx context.Context, idempotencyKey string) (V2ChannelMessage, error) {
	if s == nil {
		return V2ChannelMessage{}, errors.New("store is not initialized")
	}
	return s.getV2ChannelMessageByKey(ctx, strings.TrimSpace(idempotencyKey))
}

// SetV2ChannelMessageStatus 更新一行的状态与正文（正文为空时不覆盖）。
func (s *Store) SetV2ChannelMessageStatus(ctx context.Context, channelMessageID, status, text string) error {
	if s == nil {
		return errors.New("store is not initialized")
	}
	channelMessageID = strings.TrimSpace(channelMessageID)
	status = strings.TrimSpace(status)
	if channelMessageID == "" || status == "" {
		return errors.New("channel_message_id and status are required")
	}
	_, err := s.exec(ctx, `
		UPDATE v2_channel_messages
		SET status = $2,
		    text = CASE WHEN $3 = '' THEN text ELSE $3 END,
		    updated_at = NOW()
		WHERE channel_message_id = $1`, channelMessageID, status, text)
	return err
}

// LastV2AssistantItemText 返回某 run 最后一条 assistant item.completed 的正文
// （供渠道 relay 在网关重启后仍能取到回复文本；无则空串）。
func (s *Store) LastV2AssistantItemText(ctx context.Context, sessionID, runID string) (string, error) {
	if s == nil {
		return "", errors.New("store is not initialized")
	}
	sessionID, runID = strings.TrimSpace(sessionID), strings.TrimSpace(runID)
	if sessionID == "" || runID == "" {
		return "", nil
	}
	var text string
	err := s.queryRow(ctx, `
		SELECT COALESCE(payload_json::jsonb -> 'data' -> 'message' ->> 'content', '')
		FROM session_events
		WHERE session_id = $1 AND event_type = 'item.completed'
		  AND payload_json::jsonb ->> 'runId' = $2
		  AND payload_json::jsonb -> 'data' -> 'message' ->> 'role' = 'assistant'
		ORDER BY created_at DESC, id DESC LIMIT 1`, sessionID, runID).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(text), nil
}

// V2PromptRunID 返回 node_outbox 里该幂等键 turn.prompt 载荷中的 runId（无则空串）。
func (s *Store) V2PromptRunID(ctx context.Context, botID, idempotencyKey string) (string, error) {
	if s == nil {
		return "", errors.New("store is not initialized")
	}
	botID, idempotencyKey = strings.TrimSpace(botID), strings.TrimSpace(idempotencyKey)
	if botID == "" || idempotencyKey == "" {
		return "", nil
	}
	var runID string
	err := s.queryRow(ctx, `
		SELECT COALESCE(payload_json::jsonb ->> 'runId', '') FROM node_outbox
		WHERE bot_id = $1 AND kind = 'turn.prompt' AND idempotency_key = $2
		ORDER BY id DESC LIMIT 1`, botID, idempotencyKey).Scan(&runID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(runID), nil
}

// ListStaleV2ChannelMessages 列出 direction=in、status=accepted 且早于 before 的行（待终态超时）。
func (s *Store) ListStaleV2ChannelMessages(ctx context.Context, before time.Time, limit int) ([]V2ChannelMessage, error) {
	if s == nil {
		return nil, errors.New("store is not initialized")
	}
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	rows, err := s.query(ctx, `SELECT `+v2ChannelMessageCols+`
		FROM v2_channel_messages
		WHERE direction = 'in' AND status = 'accepted' AND created_at < $1
		ORDER BY created_at ASC LIMIT $2`, before.UTC(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]V2ChannelMessage, 0, limit)
	for rows.Next() {
		msg, serr := scanV2ChannelMessage(rows)
		if serr != nil {
			return nil, serr
		}
		out = append(out, msg)
	}
	return out, rows.Err()
}
