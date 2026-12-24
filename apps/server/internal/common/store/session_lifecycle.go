package store

import (
	"context"
	"errors"
	"strings"
)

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
