package store

import (
	"context"
	"errors"
	"strings"
	"time"
)

// ArchiveSession 归档会话：只写 archived_at，数据（事件/标题/覆盖）全部保留，列表不再返回。
// 语义对齐左栏「归档」按钮：不可见但可恢复，区别于 DeleteSessionData 的物理删除。
func (s *Store) ArchiveSession(ctx context.Context, ownerUserID string, sessionID string) (bool, error) {
	return s.setSessionArchived(ctx, ownerUserID, sessionID, true)
}

// RestoreSession 取消归档，让会话重新出现在列表里。
func (s *Store) RestoreSession(ctx context.Context, ownerUserID string, sessionID string) (bool, error) {
	return s.setSessionArchived(ctx, ownerUserID, sessionID, false)
}

func (s *Store) setSessionArchived(ctx context.Context, ownerUserID string, sessionID string, archived bool) (bool, error) {
	ownerUserID = strings.TrimSpace(ownerUserID)
	sessionID = strings.TrimSpace(sessionID)
	if ownerUserID == "" {
		return false, errors.New("archive session requires owner user id")
	}
	if sessionID == "" {
		return false, errors.New("archive session requires session id")
	}
	// 归属按 owner_user_id 校验，避免串改他人会话。
	owned, err := s.SessionOwnedByUser(ctx, sessionID, ownerUserID)
	if err != nil {
		return false, err
	}
	if !owned {
		return false, nil
	}
	archivedAt := ""
	if archived {
		archivedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	// upsert：只有 session_overrides 没有 sessions 行的会话（老数据）也要能归档，
	// 已存在的行只改 archived_at，不动标题/计数/时间线。
	if _, err := s.exec(ctx, `INSERT INTO sessions (id, owner_user_id, status, title, first_prompt, event_count, last_error, archived_at, created_at, updated_at)
		VALUES ($1, $2, 'idle', '', '', 0, '', $3, $4, $4)
		ON CONFLICT (id) DO UPDATE SET archived_at = excluded.archived_at`,
		sessionID, ownerUserID, archivedAt, now); err != nil {
		return false, err
	}
	if archived {
		if _, err := s.exec(ctx, `UPDATE bots SET session_id = '', next_wake_at = '', wake_text = '', wake_cron = '', updated_at = $1
			WHERE session_id = $2 AND owner_user_id = $3`,
			now, sessionID, ownerUserID); err != nil {
			return false, err
		}
	}
	return true, nil
}

// DeleteSessionData 删除一个会话在 DB 真相源中的所有运行态数据。
func (s *Store) DeleteSessionData(ctx context.Context, ownerUserID string, sessionID string) (bool, error) {
	ownerUserID = strings.TrimSpace(ownerUserID)
	sessionID = strings.TrimSpace(sessionID)
	if ownerUserID == "" {
		return false, errors.New("delete session requires owner user id")
	}
	if sessionID == "" {
		return false, errors.New("delete session requires session id")
	}
	// 归属按 owner_user_id 校验，避免串删他人会话。
	owned, err := s.SessionOwnedByUser(ctx, sessionID, ownerUserID)
	if err != nil {
		return false, err
	}
	if !owned {
		return false, nil
	}
	if err := s.PurgeSessionAssociations(ctx, ownerUserID, sessionID); err != nil {
		return false, err
	}
	return true, nil
}

// DeleteContextCheckpointsAfter 删除 fromIndex 大于 index 的上下文检查点：
// 这些检查点的摘要覆盖了 index 之后的 main 消息，截断时间线后不再进入模型上下文。
func (s *Store) DeleteContextCheckpointsAfter(ctx context.Context, sessionID string, index int) error {
	return s.Exec(ctx, `DELETE FROM session_events
		WHERE session_id = $1
		  AND event_type = $2
		  AND (payload_json::jsonb -> 'data' ->> 'fromIndex')::int > $3`,
		strings.TrimSpace(sessionID), ContextCheckpointEvent, index)
}
