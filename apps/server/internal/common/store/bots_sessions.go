package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// BindBotSession 把主会话写到 Bot；空 session_id 表示尚未绑定。
func (s *Store) BindBotSession(ctx context.Context, ownerUserID, botID, sessionID string) (Bot, error) {
	ownerUserID, botID, sessionID = strings.TrimSpace(ownerUserID), strings.TrimSpace(botID), strings.TrimSpace(sessionID)
	if ownerUserID == "" || botID == "" {
		return Bot{}, errors.New("owner_user_id and bot_id are required")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.exec(ctx, `UPDATE bots SET session_id = $1, updated_at = $2 WHERE id = $3 AND owner_user_id = $4`,
		sessionID, now, botID, ownerUserID)
	if err != nil {
		return Bot{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Bot{}, err
	}
	if n == 0 {
		return Bot{}, sql.ErrNoRows
	}
	if sessionID != "" {
		if err := s.SetSessionBotID(ctx, ownerUserID, sessionID, botID); err != nil {
			return Bot{}, err
		}
	}
	return s.GetBot(ctx, ownerUserID, botID)
}

// SessionBotID 读 sessions.bot_id；没有该会话则空串。
func (s *Store) SessionBotID(ctx context.Context, ownerUserID, sessionID string) (string, error) {
	ownerUserID, sessionID = strings.TrimSpace(ownerUserID), strings.TrimSpace(sessionID)
	if ownerUserID == "" || sessionID == "" {
		return "", nil
	}
	var botID string
	err := s.queryRow(ctx, `SELECT COALESCE(bot_id, '') FROM sessions WHERE id = $1 AND owner_user_id = $2`,
		sessionID, ownerUserID).Scan(&botID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return NormalizeSessionBotID(botID), err
}

// SetSessionBotID 给会话写 bot_id，不改 bots.session_id。
func (s *Store) SetSessionBotID(ctx context.Context, ownerUserID, sessionID, botID string) error {
	ownerUserID, sessionID, botID = strings.TrimSpace(ownerUserID), strings.TrimSpace(sessionID), strings.TrimSpace(botID)
	if ownerUserID == "" || sessionID == "" {
		return errors.New("owner_user_id and session_id are required")
	}
	_, err := s.exec(ctx, `UPDATE sessions SET bot_id = $1 WHERE id = $2 AND owner_user_id = $3`,
		botID, sessionID, ownerUserID)
	return err
}

// ListLiveSessionIDsByBot bot_id 为该 Bot 的会话。
func (s *Store) ListLiveSessionIDsByBot(ctx context.Context, ownerUserID, botID string) ([]string, error) {
	ownerUserID, botID = strings.TrimSpace(ownerUserID), strings.TrimSpace(botID)
	if ownerUserID == "" || botID == "" {
		return nil, errors.New("owner_user_id and bot_id are required")
	}
	rows, err := s.query(ctx, `SELECT id FROM sessions WHERE owner_user_id = $1 AND bot_id = $2`,
		ownerUserID, botID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if id = strings.TrimSpace(id); id != "" {
			out = append(out, id)
		}
	}
	return out, rows.Err()
}

// LiveSessionID 属于该用户的会话；没有则 sql.ErrNoRows。
func (s *Store) LiveSessionID(ctx context.Context, ownerUserID, sessionID string) (string, error) {
	ownerUserID, sessionID = strings.TrimSpace(ownerUserID), strings.TrimSpace(sessionID)
	if ownerUserID == "" || sessionID == "" {
		return "", sql.ErrNoRows
	}
	var id string
	err := s.queryRow(ctx, `SELECT id FROM sessions WHERE id = $1 AND owner_user_id = $2`,
		sessionID, ownerUserID).Scan(&id)
	return strings.TrimSpace(id), err
}

// ListLiveSessionIDSet 一次判断这批会话里哪些还活着。
func (s *Store) ListLiveSessionIDSet(ctx context.Context, ownerUserID string, sessionIDs []string) (map[string]struct{}, error) {
	out := map[string]struct{}{}
	ownerUserID = strings.TrimSpace(ownerUserID)
	ids := make([]string, 0, len(sessionIDs))
	seen := map[string]struct{}{}
	for _, id := range sessionIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if ownerUserID == "" || len(ids) == 0 {
		return out, nil
	}
	placeholders := make([]string, 0, len(ids))
	args := make([]any, 0, len(ids)+1)
	args = append(args, ownerUserID)
	for _, id := range ids {
		placeholders = append(placeholders, fmt.Sprintf("$%d", len(args)+1))
		args = append(args, id)
	}
	rows, err := s.query(ctx, `SELECT id FROM sessions WHERE owner_user_id = $1 AND id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if id = strings.TrimSpace(id); id != "" {
			out[id] = struct{}{}
		}
	}
	return out, rows.Err()
}

// DeleteBot 删除助手行，并解绑它关联的会话（清 sessions.bot_id，会话保留可继续使用）。
func (s *Store) DeleteBot(ctx context.Context, ownerUserID, botID string) (sessionID string, ok bool, err error) {
	ownerUserID, botID = strings.TrimSpace(ownerUserID), strings.TrimSpace(botID)
	if ownerUserID == "" || botID == "" {
		return "", false, errors.New("owner_user_id and bot_id are required")
	}
	b, err := s.GetBot(ctx, ownerUserID, botID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", false, nil
		}
		return "", false, err
	}
	if _, err := s.exec(ctx, `UPDATE sessions SET bot_id = '' WHERE owner_user_id = $1 AND bot_id = $2`, ownerUserID, botID); err != nil {
		return "", false, err
	}
	if sid := strings.TrimSpace(b.SessionID); sid != "" {
		if _, err := s.exec(ctx, `UPDATE sessions SET bot_id = '' WHERE owner_user_id = $1 AND id = $2`, ownerUserID, sid); err != nil {
			return "", false, err
		}
	}
	res, err := s.exec(ctx, `DELETE FROM bots WHERE id = $1 AND owner_user_id = $2`, botID, ownerUserID)
	if err != nil {
		return "", false, err
	}
	n, err := res.RowsAffected()
	return b.SessionID, n > 0, err
}
