package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	BotStatusRunning = "running"
	BotStatusPaused  = "paused"

	// WakeBlockAssistant 模型设定块（session.sleep 覆盖写）；插件设定各用通道名 / task:<id> 独立追加。
	WakeBlockAssistant = "assistant"
)

// Bot 用户的一条助手，绑定一条活着的会话；生命字段只写在这一行。
type Bot struct {
	ID              string
	OwnerUserID     string
	Title           string
	SessionID       string
	Status          string
	NextWakeAt      string // 工作钟：一次跟进 / cron / 急件
	WakeText        string
	WakeCron        string // JSON 数组：站立 cron，开轮不清
	AvatarURL       string
	ChannelSlots    string // JSON 数组，元素 "plugin/slotId"
	WakeSlots       string // JSON 数组，元素 "plugin/slotId"（唤醒插槽）
	LlmSlot         string // 主模型插槽 "plugin/slotId"；空表示未选
	SubtaskLlmSlots string // JSON 数组，元素 "plugin/slotId"（长任务模型池）
	SubtaskLlmRR    int    // 长任务模型池下一轮下标
	FastMode        bool   // 快速模式：主会话走追加协议；默认 false
	CreatedAt       string
	UpdatedAt       string
}

const botSelectCols = `id, owner_user_id, title, session_id, status, next_wake_at, wake_text, COALESCE(wake_cron, ''), avatar_url, COALESCE(channel_slots, ''), COALESCE(wake_slots, ''), COALESCE(llm_slot, ''), COALESCE(subtask_llm_slots, ''), COALESCE(subtask_llm_rr, 0), COALESCE(fast_mode, FALSE), created_at, updated_at`

func scanBot(row interface {
	Scan(dest ...any) error
}) (Bot, error) {
	var b Bot
	err := row.Scan(&b.ID, &b.OwnerUserID, &b.Title, &b.SessionID, &b.Status, &b.NextWakeAt, &b.WakeText, &b.WakeCron, &b.AvatarURL, &b.ChannelSlots, &b.WakeSlots, &b.LlmSlot, &b.SubtaskLlmSlots, &b.SubtaskLlmRR, &b.FastMode, &b.CreatedAt, &b.UpdatedAt)
	return b, err
}

// ListBots 按最近更新列出该用户的 Bot。
func (s *Store) ListBots(ctx context.Context, ownerUserID string) ([]Bot, error) {
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return nil, errors.New("owner_user_id is required")
	}
	rows, err := s.query(ctx, `SELECT `+botSelectCols+`
		FROM bots WHERE owner_user_id = $1 ORDER BY updated_at DESC, id DESC`, ownerUserID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Bot
	for rows.Next() {
		b, err := scanBot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ListBotOwnerIDs 列出至少有一个助手的登录。
func (s *Store) ListBotOwnerIDs(ctx context.Context) ([]string, error) {
	rows, err := s.query(ctx, `SELECT DISTINCT owner_user_id FROM bots ORDER BY owner_user_id`)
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

// GetBot 读取属于该用户的一个 Bot。
func (s *Store) GetBot(ctx context.Context, ownerUserID, botID string) (Bot, error) {
	ownerUserID, botID = strings.TrimSpace(ownerUserID), strings.TrimSpace(botID)
	if ownerUserID == "" || botID == "" {
		return Bot{}, sql.ErrNoRows
	}
	return scanBot(s.queryRow(ctx, `SELECT `+botSelectCols+`
		FROM bots WHERE id = $1 AND owner_user_id = $2`, botID, ownerUserID))
}

// GetBotBySession 只认 bots.session_id；没有则 sql.ErrNoRows。
func (s *Store) GetBotBySession(ctx context.Context, ownerUserID, sessionID string) (Bot, error) {
	ownerUserID, sessionID = strings.TrimSpace(ownerUserID), strings.TrimSpace(sessionID)
	if ownerUserID == "" || sessionID == "" {
		return Bot{}, sql.ErrNoRows
	}
	return scanBot(s.queryRow(ctx, `SELECT `+botSelectCols+`
		FROM bots WHERE owner_user_id = $1 AND session_id = $2`, ownerUserID, sessionID))
}

// InsertBot 新建 Bot；id 空则生成 UUID。
func (s *Store) InsertBot(ctx context.Context, ownerUserID, title string) (Bot, error) {
	return s.InsertBotID(ctx, "", ownerUserID, title)
}

// InsertBotID 用指定 id 新建 Bot；id 空则生成 UUID。已有同 id 时返回现有行。
func (s *Store) InsertBotID(ctx context.Context, id, ownerUserID, title string) (Bot, error) {
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return Bot{}, errors.New("owner_user_id is required")
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = "助手"
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	b := Bot{ID: strings.TrimSpace(id), OwnerUserID: ownerUserID, Title: title, CreatedAt: now, UpdatedAt: now}
	if b.ID == "" {
		b.ID = uuid.NewString()
	}
	_, err := s.exec(ctx, `INSERT INTO bots (id, owner_user_id, title, session_id, created_at, updated_at) VALUES ($1, $2, $3, '', $4, $5)
		ON CONFLICT (id) DO NOTHING`, b.ID, b.OwnerUserID, b.Title, b.CreatedAt, b.UpdatedAt)
	if err != nil {
		return Bot{}, err
	}
	return s.GetBot(ctx, ownerUserID, b.ID)
}

// UpdateBotTitle 改标题。
func (s *Store) UpdateBotTitle(ctx context.Context, ownerUserID, botID, title string) (Bot, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		title = "助手"
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.exec(ctx, `UPDATE bots SET title = $1, updated_at = $2 WHERE id = $3 AND owner_user_id = $4`,
		title, now, strings.TrimSpace(botID), strings.TrimSpace(ownerUserID))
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
	return s.GetBot(ctx, ownerUserID, botID)
}

// UpdateBotAvatar 改头像；空串清掉头像。
func (s *Store) UpdateBotAvatar(ctx context.Context, ownerUserID, botID, avatarURL string) (Bot, error) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.exec(ctx, `UPDATE bots SET avatar_url = $1, updated_at = $2 WHERE id = $3 AND owner_user_id = $4`,
		strings.TrimSpace(avatarURL), now, strings.TrimSpace(botID), strings.TrimSpace(ownerUserID))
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
	return s.GetBot(ctx, ownerUserID, botID)
}

// UpdateBotFastMode 开关快速模式（本尊追加协议）。
func (s *Store) UpdateBotFastMode(ctx context.Context, ownerUserID, botID string, fastMode bool) (Bot, error) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.exec(ctx, `UPDATE bots SET fast_mode = $1, updated_at = $2 WHERE id = $3 AND owner_user_id = $4`,
		fastMode, now, strings.TrimSpace(botID), strings.TrimSpace(ownerUserID))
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
	return s.GetBot(ctx, ownerUserID, botID)
}

// SetBotChannelSlots 整槽写入助手绑定的 channel 插槽；同一插槽可被多个助手同时绑定（入站复制）。
func (s *Store) SetBotChannelSlots(ctx context.Context, ownerUserID, botID string, slots []string) (Bot, error) {
	ownerUserID, botID = strings.TrimSpace(ownerUserID), strings.TrimSpace(botID)
	if ownerUserID == "" || botID == "" {
		return Bot{}, errors.New("owner_user_id and bot_id are required")
	}
	encoded := EncodeChannelSlots(slots)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.exec(ctx, `UPDATE bots SET channel_slots = $1, updated_at = $2 WHERE id = $3 AND owner_user_id = $4`,
		encoded, now, botID, ownerUserID)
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
	return s.GetBot(ctx, ownerUserID, botID)
}

// FindBotByChannelSlot 找绑定了该全局插槽的助手；没有则 sql.ErrNoRows。
func (s *Store) FindBotByChannelSlot(ctx context.Context, ownerUserID, slotRef string) (Bot, error) {
	ownerUserID, slotRef = strings.TrimSpace(ownerUserID), strings.TrimSpace(slotRef)
	if ownerUserID == "" || slotRef == "" {
		return Bot{}, sql.ErrNoRows
	}
	bots, err := s.ListBots(ctx, ownerUserID)
	if err != nil {
		return Bot{}, err
	}
	for _, b := range bots {
		for _, ref := range ParseChannelSlots(b.ChannelSlots) {
			if ref == slotRef {
				return b, nil
			}
		}
	}
	return Bot{}, sql.ErrNoRows
}

// ParseSubtaskLlmSlots 读 bots.subtask_llm_slots JSON 数组。
func ParseSubtaskLlmSlots(raw string) []string {
	return ParseChannelSlots(raw)
}

// EncodeSubtaskLlmSlots 编码长任务模型插槽列表；空为 ""。
func EncodeSubtaskLlmSlots(slots []string) string {
	return EncodeChannelSlots(slots)
}

// SetBotLlmSlot 写入助手绑定的主模型插槽；空串表示未选。
func (s *Store) SetBotLlmSlot(ctx context.Context, ownerUserID, botID, slot string) (Bot, error) {
	ownerUserID, botID = strings.TrimSpace(ownerUserID), strings.TrimSpace(botID)
	if ownerUserID == "" || botID == "" {
		return Bot{}, errors.New("owner_user_id and bot_id are required")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.exec(ctx, `UPDATE bots SET llm_slot = $1, updated_at = $2 WHERE id = $3 AND owner_user_id = $4`,
		strings.TrimSpace(slot), now, botID, ownerUserID)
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
	return s.GetBot(ctx, ownerUserID, botID)
}

// SetBotSubtaskLlmSlots 整槽写入助手绑定的长任务模型插槽，并把轮询下标归零。
func (s *Store) SetBotSubtaskLlmSlots(ctx context.Context, ownerUserID, botID string, slots []string) (Bot, error) {
	ownerUserID, botID = strings.TrimSpace(ownerUserID), strings.TrimSpace(botID)
	if ownerUserID == "" || botID == "" {
		return Bot{}, errors.New("owner_user_id and bot_id are required")
	}
	encoded := EncodeSubtaskLlmSlots(slots)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.exec(ctx, `UPDATE bots SET subtask_llm_slots = $1, subtask_llm_rr = 0, updated_at = $2 WHERE id = $3 AND owner_user_id = $4`,
		encoded, now, botID, ownerUserID)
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
	return s.GetBot(ctx, ownerUserID, botID)
}

// SetBotSubtaskLlmRR 写入长任务模型池的下一轮下标。
func (s *Store) SetBotSubtaskLlmRR(ctx context.Context, ownerUserID, botID string, rr int) (Bot, error) {
	ownerUserID, botID = strings.TrimSpace(ownerUserID), strings.TrimSpace(botID)
	if ownerUserID == "" || botID == "" {
		return Bot{}, errors.New("owner_user_id and bot_id are required")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.exec(ctx, `UPDATE bots SET subtask_llm_rr = $1, updated_at = $2 WHERE id = $3 AND owner_user_id = $4`,
		rr, now, botID, ownerUserID)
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
	return s.GetBot(ctx, ownerUserID, botID)
}

// SetBotWakeSlots 整槽写入助手绑定的唤醒插槽；同一插槽可被多个助手同时绑定（入站各自追加）。
func (s *Store) SetBotWakeSlots(ctx context.Context, ownerUserID, botID string, slots []string) (Bot, error) {
	ownerUserID, botID = strings.TrimSpace(ownerUserID), strings.TrimSpace(botID)
	if ownerUserID == "" || botID == "" {
		return Bot{}, errors.New("owner_user_id and bot_id are required")
	}
	encoded := EncodeWakeSlots(slots)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.exec(ctx, `UPDATE bots SET wake_slots = $1, updated_at = $2 WHERE id = $3 AND owner_user_id = $4`,
		encoded, now, botID, ownerUserID)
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
	return s.GetBot(ctx, ownerUserID, botID)
}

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

// SetBotStatus 写 running / paused。
func (s *Store) SetBotStatus(ctx context.Context, ownerUserID, botID, status string) (Bot, error) {
	status = strings.TrimSpace(status)
	if status != BotStatusRunning && status != BotStatusPaused {
		return Bot{}, errors.New("status must be running or paused")
	}
	now := nowRFC3339Nano()
	res, err := s.exec(ctx, `UPDATE bots SET status = $1, updated_at = $2 WHERE id = $3 AND owner_user_id = $4`,
		status, now, strings.TrimSpace(botID), strings.TrimSpace(ownerUserID))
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
	return s.GetBot(ctx, ownerUserID, botID)
}
