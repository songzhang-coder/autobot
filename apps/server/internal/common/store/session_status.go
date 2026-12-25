package store

import (
	"context"
	"strings"
	"time"
)

const (
	SessionStatusIdle    = "idle"
	SessionStatusRunning = "running"
	SessionStatusFailed  = "failed"
)

// SessionOwner 是跨用户扫描用的会话归属。
type SessionOwner struct {
	SessionID   string
	OwnerUserID string
}

// MarkSessionTurnRunning 把会话标成进行中，供重启后扫出续跑。
func (s *Store) MarkSessionTurnRunning(ctx context.Context, sessionID, userID string) error {
	if s == nil {
		return nil
	}
	sessionID = strings.TrimSpace(sessionID)
	userID = strings.TrimSpace(userID)
	if sessionID == "" {
		return nil
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.exec(ctx, `INSERT INTO sessions (id, owner_user_id, status, title, first_prompt, event_count, last_error, created_at, updated_at)
		VALUES ($1, $2, $3, '', '', 0, '', $4, $4)
		ON CONFLICT(id) DO UPDATE SET
			status = excluded.status,
			owner_user_id = CASE WHEN excluded.owner_user_id <> '' THEN excluded.owner_user_id ELSE sessions.owner_user_id END,
			updated_at = excluded.updated_at`,
		sessionID, userID, SessionStatusRunning, now)
	return err
}

// MarkSessionTurnIdle 回合结束或用户停止后写成空闲。
func (s *Store) MarkSessionTurnIdle(ctx context.Context, sessionID string) error {
	if s == nil {
		return nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.exec(ctx, `UPDATE sessions SET status = $2, updated_at = $3 WHERE id = $1`,
		sessionID, SessionStatusIdle, now)
	return err
}

// SessionHasTurn 会话已经有过入队正文或落盘事件，重启才续跑。
func (s *Store) SessionHasTurn(ctx context.Context, sessionID string) (bool, error) {
	if s == nil {
		return false, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false, nil
	}
	var count int
	var first string
	err := s.queryRow(ctx, `SELECT event_count, first_prompt FROM sessions WHERE id = $1`, sessionID).Scan(&count, &first)
	if err != nil {
		return false, err
	}
	return count > 0 || strings.TrimSpace(first) != "", nil
}

// ListRunningSessions 未归档且仍标为 running 的会话，网关启动时据此续跑。
func (s *Store) ListRunningSessions(ctx context.Context) ([]SessionOwner, error) {
	if s == nil {
		return nil, nil
	}
	rows, err := s.query(ctx, `SELECT id, owner_user_id FROM sessions
		WHERE status = $1 AND archived_at = ''
		ORDER BY updated_at ASC`, SessionStatusRunning)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionOwner
	for rows.Next() {
		var item SessionOwner
		if err := rows.Scan(&item.SessionID, &item.OwnerUserID); err != nil {
			return nil, err
		}
		item.SessionID = strings.TrimSpace(item.SessionID)
		item.OwnerUserID = strings.TrimSpace(item.OwnerUserID)
		if item.SessionID == "" {
			continue
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
