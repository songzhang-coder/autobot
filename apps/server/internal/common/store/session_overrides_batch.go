package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// ListChatSessionIDs 返回用户全部未归档会话 id（含助手本尊与长任务）。
func (s *Store) ListChatSessionIDs(ctx context.Context, ownerUserID string) ([]string, error) {
	return s.listChatSessionIDs(ctx, ownerUserID, false)
}

// ListUserChatSessionIDs 返回 bot_id 为空的会话 id（历史普通聊天；助手本尊带 bot_id）。
func (s *Store) ListUserChatSessionIDs(ctx context.Context, ownerUserID string) ([]string, error) {
	return s.listChatSessionIDs(ctx, ownerUserID, true)
}

func (s *Store) listChatSessionIDs(ctx context.Context, ownerUserID string, userOnly bool) ([]string, error) {
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return nil, nil
	}
	q := `SELECT o.session_id FROM session_overrides o
		LEFT JOIN sessions s ON s.id = o.session_id
				WHERE o.owner_user_id = $1 AND COALESCE(s.archived_at, '') = ''`
	if userOnly {
		q += ` AND BTRIM(COALESCE(s.bot_id, '')) = ''`
	}
	q += ` ORDER BY COALESCE(NULLIF(s.updated_at, ''), o.updated_at) DESC`
	rows, err := s.query(ctx, q, ownerUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]string, 0, 32)
	seen := map[string]struct{}{}
	for rows.Next() {
		var sid string
		if err := rows.Scan(&sid); err != nil {
			return nil, err
		}
		sid = strings.TrimSpace(sid)
		if sid == "" {
			continue
		}
		if _, ok := seen[sid]; ok {
			continue
		}
		seen[sid] = struct{}{}
		out = append(out, sid)
	}
	return out, rows.Err()
}

// LatestChatWorkspaceDevice 取用户最近助手本尊的工作空间（新建会话种子用；客户端创建助手后会再写选定环境）。
func (s *Store) LatestChatWorkspaceDevice(ctx context.Context, ownerUserID string) (device, label string, err error) {
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return "", "", nil
	}
	bots, err := s.ListBots(ctx, ownerUserID)
	if err != nil {
		return "", "", err
	}
	ids := make([]string, 0, len(bots))
	for _, bot := range bots {
		sid := strings.TrimSpace(bot.SessionID)
		if sid != "" {
			ids = append(ids, sid)
		}
	}
	if len(ids) == 0 {
		return "", "", nil
	}
	limit := len(ids)
	if limit > 32 {
		limit = 32
	}
	envs, err := s.ListSessionOverrideEnvsBatch(ctx, ids[:limit])
	if err != nil {
		return "", "", err
	}
	for _, id := range ids[:limit] {
		env := envs[id]
		if env == nil {
			continue
		}
		device = strings.TrimSpace(env["WS_WORKSPACE_DEVICE"])
		if device == "" || strings.EqualFold(device, "docker") {
			continue
		}
		return device, strings.TrimSpace(env["WS_WORKSPACE_DEVICE_LABEL"]), nil
	}
	return "", "", nil
}

// ListSessionOverrideEnvsBatch 按 session_id 批量读取 session_overrides.env_json。
// 业务逻辑：任务列表需要一次查出本页会话的分支/环境，避免逐条 GetSessionOverrideEnv。
func (s *Store) ListSessionOverrideEnvsBatch(ctx context.Context, sessionIDs []string) (map[string]map[string]string, error) {
	out := map[string]map[string]string{}
	if len(sessionIDs) == 0 {
		return out, nil
	}
	placeholders := make([]string, 0, len(sessionIDs))
	args := make([]any, 0, len(sessionIDs))
	for _, id := range sessionIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		placeholders = append(placeholders, fmt.Sprintf("$%d", len(args)+1))
		args = append(args, id)
	}
	if len(args) == 0 {
		return out, nil
	}
	q := `SELECT session_id, env_json FROM session_overrides WHERE session_id IN (` + strings.Join(placeholders, ",") + `)`
	rows, err := s.query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var sid, raw string
		if err := rows.Scan(&sid, &raw); err != nil {
			return nil, err
		}
		env := map[string]string{}
		if strings.TrimSpace(raw) != "" {
			_ = json.Unmarshal([]byte(raw), &env)
		}
		out[strings.TrimSpace(sid)] = env
	}
	return out, rows.Err()
}
