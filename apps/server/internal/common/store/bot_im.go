package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"autoai/agent/internal/common/wsx"
)

// BotImMessage 助手本尊 IM 气泡（与 HostBotImPane / listMessages 对齐）。
type BotImMessage struct {
	ID    string         `json:"id"`
	Role  string         `json:"role"`
	Type  string         `json:"type"`
	Text  string         `json:"text,omitempty"`
	Media map[string]any `json:"media,omitempty"`
	Meta  map[string]any `json:"meta,omitempty"`
	At    string         `json:"at,omitempty"`
}

// BotImPage 助手 IM 历史一页。
type BotImPage struct {
	Messages   []BotImMessage `json:"messages"`
	HasMore    bool           `json:"hasMore"`
	NextBefore string         `json:"nextBefore"`
}

// LoadBotImPage 读独立 bot_im_messages：SQL 末尾分页（before + limit），不扫 session_events。
// 某会话首次访问若尚未 sync，从旧 session_events 一次性灌表后再分页。
func (h *SessionHistory) LoadBotImPage(ctx context.Context, ownerUserID, sessionID string, limit int, before string) (BotImPage, error) {
	if h == nil || h.store == nil {
		return BotImPage{}, errors.New("session history store is not initialized")
	}
	ownerUserID = strings.TrimSpace(ownerUserID)
	sessionID = strings.TrimSpace(sessionID)
	if ownerUserID == "" {
		return BotImPage{}, errors.New("session history requires owner user id")
	}
	if sessionID == "" {
		return BotImPage{}, errors.New("session history requires session id")
	}
	owned, err := h.store.SessionOwnedByUser(ctx, sessionID, ownerUserID)
	if err != nil {
		return BotImPage{}, err
	}
	if !owned {
		return BotImPage{}, sql.ErrNoRows
	}
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	if err := h.store.EnsureBotImSynced(ctx, ownerUserID, sessionID); err != nil {
		return BotImPage{}, err
	}
	return h.store.ListBotImPage(ctx, sessionID, limit, before)
}

// ListBotImPage 按 created_at 倒序取一页，再翻成时间正序返回。
func (s *Store) ListBotImPage(ctx context.Context, sessionID string, limit int, before string) (BotImPage, error) {
	sessionID = strings.TrimSpace(sessionID)
	before = strings.TrimSpace(before)
	if sessionID == "" {
		return BotImPage{}, errors.New("list bot im requires session id")
	}
	if limit <= 0 {
		limit = 100
	}
	fetch := limit + 1
	var (
		rows *sql.Rows
		err  error
	)
	if before == "" {
		rows, err = s.query(ctx, `SELECT id, role, msg_type, text, media_json, meta_json, created_at
			FROM bot_im_messages
			WHERE session_id = $1
			ORDER BY created_at DESC, id DESC
			LIMIT $2`, sessionID, fetch)
	} else {
		rows, err = s.query(ctx, `SELECT id, role, msg_type, text, media_json, meta_json, created_at
			FROM bot_im_messages
			WHERE session_id = $1
			  AND (
			    created_at < (SELECT created_at FROM bot_im_messages WHERE id = $2 AND session_id = $1)
			    OR (
			      created_at = (SELECT created_at FROM bot_im_messages WHERE id = $2 AND session_id = $1)
			      AND id < $2
			    )
			  )
			ORDER BY created_at DESC, id DESC
			LIMIT $3`, sessionID, before, fetch)
	}
	if err != nil {
		return BotImPage{}, err
	}
	defer rows.Close()
	desc, err := scanBotImMessages(rows)
	if err != nil {
		return BotImPage{}, err
	}
	hasMore := len(desc) > limit
	if hasMore {
		desc = desc[:limit]
	}
	nextBefore := ""
	if hasMore && len(desc) > 0 {
		nextBefore = desc[len(desc)-1].ID
	}
	// desc 为新→旧；UI 要旧→新。
	page := make([]BotImMessage, 0, len(desc))
	for i := len(desc) - 1; i >= 0; i-- {
		page = append(page, desc[i])
	}
	if page == nil {
		page = []BotImMessage{}
	}
	return BotImPage{Messages: page, HasMore: hasMore, NextBefore: nextBefore}, nil
}

func scanBotImMessages(rows *sql.Rows) ([]BotImMessage, error) {
	out := make([]BotImMessage, 0)
	for rows.Next() {
		var (
			id, role, msgType, text, mediaRaw, metaRaw, createdAt string
		)
		if err := rows.Scan(&id, &role, &msgType, &text, &mediaRaw, &metaRaw, &createdAt); err != nil {
			return nil, err
		}
		msg := BotImMessage{
			ID:   strings.TrimSpace(id),
			Role: strings.TrimSpace(role),
			Type: strings.TrimSpace(msgType),
			Text: text,
			At:   strings.TrimSpace(createdAt),
		}
		if raw := strings.TrimSpace(mediaRaw); raw != "" && raw != "{}" && raw != "null" {
			media := map[string]any{}
			if json.Unmarshal([]byte(raw), &media) == nil && len(media) > 0 {
				msg.Media = media
			}
		}
		if raw := strings.TrimSpace(metaRaw); raw != "" && raw != "{}" && raw != "null" {
			meta := map[string]any{}
			if json.Unmarshal([]byte(raw), &meta) == nil && len(meta) > 0 {
				msg.Meta = meta
			}
		}
		out = append(out, msg)
	}
	return out, rows.Err()
}

// MarkFormReplyAnswered 把这次会话表单标成已处理。
// 回放读 bot_im_messages；channel.reply 事件同步写下 answered，之后再投影仍是已处理。
func (s *Store) MarkFormReplyAnswered(ctx context.Context, sessionID, callID string) error {
	if s == nil {
		return errors.New("store is not initialized")
	}
	sessionID = strings.TrimSpace(sessionID)
	callID = strings.TrimSpace(callID)
	if sessionID == "" || callID == "" {
		return errors.New("form reply requires session id and call id")
	}
	msgID := "reply-form:" + sessionID + ":" + callID
	res, err := s.exec(ctx, `UPDATE bot_im_messages
		SET meta_json = jsonb_set(COALESCE(meta_json, '{}'::jsonb), '{answered}', 'true'::jsonb, true)
		WHERE session_id = $1 AND id = $2 AND msg_type = 'form'`, sessionID, msgID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("form reply %s is not in bot im", msgID)
	}
	_, err = s.exec(ctx, `UPDATE session_events
		SET payload_json = jsonb_set(payload_json, '{data,answered}', 'true'::jsonb, true)
		WHERE session_id = $1
		  AND event_type = 'channel.reply'
		  AND payload_json #>> '{data,kind}' = 'form'
		  AND payload_json #>> '{data,callId}' = $2`, sessionID, callID)
	return err
}

// UpsertBotImMessage 写入一条 IM 气泡；同 id 覆盖（item.completed 合并场景）。
func (s *Store) UpsertBotImMessage(ctx context.Context, sessionID, botID string, msg BotImMessage) error {
	sessionID = strings.TrimSpace(sessionID)
	id := strings.TrimSpace(msg.ID)
	if sessionID == "" || id == "" {
		return errors.New("bot im message requires session id and id")
	}
	role := strings.TrimSpace(msg.Role)
	if role == "" {
		role = "assistant"
	}
	msgType := strings.TrimSpace(msg.Type)
	if msgType == "" {
		msgType = "text"
	}
	at := strings.TrimSpace(msg.At)
	if at == "" {
		at = time.Now().UTC().Format(time.RFC3339Nano)
	}
	mediaJSON, err := json.Marshal(msg.Media)
	if err != nil {
		return err
	}
	if msg.Media == nil {
		mediaJSON = []byte("{}")
	}
	metaJSON, err := json.Marshal(msg.Meta)
	if err != nil {
		return err
	}
	if msg.Meta == nil {
		metaJSON = []byte("{}")
	}
	return s.Exec(ctx, `INSERT INTO bot_im_messages
		(id, session_id, bot_id, role, msg_type, text, media_json, meta_json, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8::jsonb, $9)
		ON CONFLICT (id) DO UPDATE SET
			session_id = excluded.session_id,
			bot_id = CASE WHEN excluded.bot_id <> '' THEN excluded.bot_id ELSE bot_im_messages.bot_id END,
			role = excluded.role,
			msg_type = excluded.msg_type,
			text = excluded.text,
			media_json = excluded.media_json,
			meta_json = excluded.meta_json,
			created_at = excluded.created_at`,
		id, sessionID, strings.TrimSpace(botID), role, msgType, msg.Text, string(mediaJSON), string(metaJSON), at)
}

// MaterializeBotImFromEnvelope 把 channel.reply / 用户开口 / 醒来等信封写入独立 IM 表。
func (s *Store) MaterializeBotImFromEnvelope(ctx context.Context, envelope wsx.Envelope) error {
	if s == nil {
		return errors.New("store is not initialized")
	}
	sessionID := strings.TrimSpace(envelope.SessionID)
	typ := strings.TrimSpace(envelope.Type)
	if sessionID == "" {
		return nil
	}
	switch typ {
	case "channel.reply", "item.completed":
	default:
		// voice.utterance 只走控制面给通话页签，不落 bot_im。
		return nil
	}
	owner := strings.TrimSpace(envelope.OwnerUserID)
	botID := ""
	if owner != "" {
		if id, err := s.SessionBotID(ctx, owner, sessionID); err == nil {
			botID = id
		}
	}
	payload, err := json.Marshal(envelope)
	if err != nil {
		return err
	}
	createdAt := envelope.Timestamp.Format(time.RFC3339Nano)
	if envelope.Timestamp.IsZero() {
		createdAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	rows := []SessionEventRecord{{
		ID:          strings.TrimSpace(envelope.EventID),
		SessionID:   sessionID,
		EventType:   typ,
		PayloadJSON: string(payload),
		CreatedAt:   createdAt,
	}}
	for _, msg := range ProjectBotIm(sessionID, rows) {
		if err := s.UpsertBotImMessage(ctx, sessionID, botID, msg); err != nil {
			return err
		}
	}
	return nil
}

// EnsureBotImSynced 首次把旧 session_events 投影灌进 bot_im_messages；之后只读 IM 表。
func (s *Store) EnsureBotImSynced(ctx context.Context, ownerUserID, sessionID string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	var marker string
	err := s.queryRow(ctx, `SELECT session_id FROM bot_im_sync WHERE session_id = $1`, sessionID).Scan(&marker)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	botID := ""
	if owner := strings.TrimSpace(ownerUserID); owner != "" {
		if id, bidErr := s.SessionBotID(ctx, owner, sessionID); bidErr == nil {
			botID = id
		}
	}
	rows, err := s.ListBotImSourceEvents(ctx, sessionID)
	if err != nil {
		return err
	}
	// 一次性 sync：首条 channel.reply 之前的助手正文也从 item.completed 灌进 IM
	//（Reply 出现前，对用户说话就落在 transcript 的 assistant 条上）。
	for _, msg := range ProjectBotImForSync(sessionID, rows) {
		if err := s.UpsertBotImMessage(ctx, sessionID, botID, msg); err != nil {
			return err
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	return s.Exec(ctx, `INSERT INTO bot_im_sync (session_id, synced_at) VALUES ($1, $2)
		ON CONFLICT (session_id) DO NOTHING`, sessionID, now)
}

// ListBotImSourceEvents 仅供一次性 sync：拉 IM 投影所需事件。
func (s *Store) ListBotImSourceEvents(ctx context.Context, sessionID string) ([]SessionEventRecord, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, errors.New("list bot im events requires session id")
	}
	rows, err := s.query(ctx, `SELECT id, session_id, event_type, payload_json, created_at
		FROM session_events
		WHERE session_id = $1 AND event_type IN ('channel.reply', 'item.completed')
		ORDER BY created_at ASC, id ASC`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSessionEventRecords(rows)
}
