package store

import (
	"context"
	"database/sql"
	"errors"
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
