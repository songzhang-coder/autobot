package store

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"
)

// 第一方 IM 通道信任链（v2 / R12，迁移 075_channel_im_trust.sql）。
//
// 隐私口径：sender 与外部 messageId 只存哈希，不存原值；审计表不存正文。
// 这里的方法只做存取，配对码/哈希/限流策略在 channel 包（im_trust.go）。

// IMChannelSender 是某 bot 下某个 IM 发送者的配对状态（sender_hash 已哈希）。
type IMChannelSender struct {
	Channel           string
	BotID             string
	SenderHash        string
	Status            string // pending | allowed | blocked
	Label             string
	PairingIssuedAt   time.Time
	PairingExpiresAt  time.Time
	PairingAttempts   int
	CreatedAt         time.Time
	UpdatedAt         time.Time
	ApprovedAt        time.Time
	LastSeenAt        time.Time
	HasPairingCode    bool
	PairingCodeActive bool
}

const imChannelSenderCols = `channel, bot_id, sender_hash, status, label,
	pairing_issued_at, pairing_expires_at, pairing_attempts,
	created_at, updated_at, approved_at, last_seen_at,
	(pairing_hash <> '') AS has_pairing,
	(pairing_hash <> '' AND pairing_expires_at IS NOT NULL AND pairing_expires_at > NOW()) AS pairing_active`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanIMChannelSender(row rowScanner) (IMChannelSender, error) {
	var (
		s          IMChannelSender
		issued     sql.NullTime
		expires    sql.NullTime
		approved   sql.NullTime
		lastSeen   sql.NullTime
		hasPairing bool
		pairActive bool
	)
	err := row.Scan(&s.Channel, &s.BotID, &s.SenderHash, &s.Status, &s.Label,
		&issued, &expires, &s.PairingAttempts, &s.CreatedAt, &s.UpdatedAt, &approved, &lastSeen,
		&hasPairing, &pairActive)
	if err != nil {
		return IMChannelSender{}, err
	}
	if issued.Valid {
		s.PairingIssuedAt = issued.Time
	}
	if expires.Valid {
		s.PairingExpiresAt = expires.Time
	}
	if approved.Valid {
		s.ApprovedAt = approved.Time
	}
	if lastSeen.Valid {
		s.LastSeenAt = lastSeen.Time
	}
	s.HasPairingCode = hasPairing
	s.PairingCodeActive = pairActive
	return s, nil
}

func imSenderKeyParts(channel, botID, senderHash string) (string, string, string, error) {
	channel = strings.TrimSpace(channel)
	botID = strings.TrimSpace(botID)
	senderHash = strings.TrimSpace(senderHash)
	if channel == "" || botID == "" || senderHash == "" {
		return "", "", "", errors.New("channel、botId、senderHash 都是必填")
	}
	return channel, botID, senderHash, nil
}

// GetIMChannelSender 读发送者状态；不存在返回 sql.ErrNoRows。
func (s *Store) GetIMChannelSender(ctx context.Context, channel, botID, senderHash string) (IMChannelSender, error) {
	if s == nil {
		return IMChannelSender{}, errors.New("store is not initialized")
	}
	channel, botID, senderHash, err := imSenderKeyParts(channel, botID, senderHash)
	if err != nil {
		return IMChannelSender{}, err
	}
	row := s.queryRow(ctx, `SELECT `+imChannelSenderCols+`
		FROM channel_im_senders WHERE channel = $1 AND bot_id = $2 AND sender_hash = $3`,
		channel, botID, senderHash)
	return scanIMChannelSender(row)
}

// EnsureIMChannelSender 确保发送者行存在（不存在则建 pending），并刷新 last_seen_at。
// 返回该行最新状态；已是 allowed/blocked 的行不会被改回 pending。
func (s *Store) EnsureIMChannelSender(ctx context.Context, channel, botID, senderHash, label string) (IMChannelSender, error) {
	if s == nil {
		return IMChannelSender{}, errors.New("store is not initialized")
	}
	channel, botID, senderHash, err := imSenderKeyParts(channel, botID, senderHash)
	if err != nil {
		return IMChannelSender{}, err
	}
	_, err = s.exec(ctx, `
		INSERT INTO channel_im_senders (channel, bot_id, sender_hash, status, label)
		VALUES ($1, $2, $3, 'pending', $4)
		ON CONFLICT (channel, bot_id, sender_hash) DO UPDATE
			SET last_seen_at = NOW(), updated_at = NOW()`,
		channel, botID, senderHash, strings.TrimSpace(label))
	if err != nil {
		return IMChannelSender{}, err
	}
	return s.GetIMChannelSender(ctx, channel, botID, senderHash)
}

// SetIMChannelSenderPairing 给 pending 发送者换发新配对码（旧码即失效）；已 allowed/blocked 的不动。
func (s *Store) SetIMChannelSenderPairing(ctx context.Context, channel, botID, senderHash, pairingHash string, expiresAt time.Time) (bool, error) {
	if s == nil {
		return false, errors.New("store is not initialized")
	}
	channel, botID, senderHash, err := imSenderKeyParts(channel, botID, senderHash)
	if err != nil {
		return false, err
	}
	pairingHash = strings.TrimSpace(pairingHash)
	if pairingHash == "" || expiresAt.IsZero() {
		return false, errors.New("pairingHash 与过期时间都是必填")
	}
	res, err := s.exec(ctx, `
		UPDATE channel_im_senders
		   SET pairing_hash = $4, pairing_issued_at = NOW(), pairing_expires_at = $5, updated_at = NOW()
		 WHERE channel = $1 AND bot_id = $2 AND sender_hash = $3 AND status = 'pending'`,
		channel, botID, senderHash, pairingHash, expiresAt.UTC())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// ApproveIMChannelSender 用配对码哈希批准某 bot 的发送者：
// 命中「pending + 未过期 + 码哈希一致」即置 allowed 并清空配对码；未命中返回 sql.ErrNoRows。
func (s *Store) ApproveIMChannelSender(ctx context.Context, botID, pairingHash string) (IMChannelSender, error) {
	if s == nil {
		return IMChannelSender{}, errors.New("store is not initialized")
	}
	botID = strings.TrimSpace(botID)
	pairingHash = strings.TrimSpace(pairingHash)
	if botID == "" || pairingHash == "" {
		return IMChannelSender{}, errors.New("botId 与配对码都是必填")
	}
	row := s.queryRow(ctx, `
		UPDATE channel_im_senders
		   SET status = 'allowed', approved_at = NOW(), updated_at = NOW(),
		       pairing_hash = '', pairing_issued_at = NULL, pairing_expires_at = NULL
		 WHERE bot_id = $1 AND pairing_hash = $2 AND status = 'pending'
		   AND pairing_expires_at IS NOT NULL AND pairing_expires_at > NOW()
		 RETURNING `+imChannelSenderCols,
		botID, pairingHash)
	return scanIMChannelSender(row)
}

// CountIMChannelPendingByPairing 统计某 bot 下待批准且带码的发送者数（批准失败时用于区分「码错」与「已批过」）。
func (s *Store) CountIMChannelPendingByPairing(ctx context.Context, botID string) (int, error) {
	if s == nil {
		return 0, errors.New("store is not initialized")
	}
	var n int
	err := s.queryRow(ctx, `
		SELECT COUNT(*) FROM channel_im_senders
		 WHERE bot_id = $1 AND status = 'pending' AND pairing_hash <> ''
		   AND pairing_expires_at IS NOT NULL AND pairing_expires_at > NOW()`, strings.TrimSpace(botID)).Scan(&n)
	return n, err
}

// BumpIMChannelPairingAttempts 给配对码尝试失败计数（不记具体码，只计数）。
func (s *Store) BumpIMChannelPairingAttempts(ctx context.Context, botID string) error {
	if s == nil {
		return errors.New("store is not initialized")
	}
	_, err := s.exec(ctx, `
		UPDATE channel_im_senders SET pairing_attempts = pairing_attempts + 1, updated_at = NOW()
		 WHERE bot_id = $1 AND status = 'pending'`, strings.TrimSpace(botID))
	return err
}

// RevokeIMChannelSender 撤销某发送者：allowed → blocked 并清空配对码；返回是否命中。
func (s *Store) RevokeIMChannelSender(ctx context.Context, channel, botID, senderHash string) (bool, error) {
	if s == nil {
		return false, errors.New("store is not initialized")
	}
	channel, botID, senderHash, err := imSenderKeyParts(channel, botID, senderHash)
	if err != nil {
		return false, err
	}
	res, err := s.exec(ctx, `
		UPDATE channel_im_senders
		   SET status = 'blocked', updated_at = NOW(),
		       pairing_hash = '', pairing_issued_at = NULL, pairing_expires_at = NULL
		 WHERE channel = $1 AND bot_id = $2 AND sender_hash = $3`,
		channel, botID, senderHash)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// ListIMChannelSenders 列出某 bot 的发送者（status 空=全部），按最近活跃倒序。
func (s *Store) ListIMChannelSenders(ctx context.Context, botID, status string, limit int) ([]IMChannelSender, error) {
	if s == nil {
		return nil, errors.New("store is not initialized")
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return nil, errors.New("botId 是必填")
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{botID}
	where := `bot_id = $1`
	if st := strings.TrimSpace(status); st != "" {
		where += ` AND status = $2`
		args = append(args, st)
	}
	args = append(args, limit)
	rows, err := s.query(ctx, `SELECT `+imChannelSenderCols+`
		FROM channel_im_senders WHERE `+where+`
		ORDER BY last_seen_at DESC LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []IMChannelSender
	for rows.Next() {
		item, err := scanIMChannelSender(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// IMChannelMessage 是一条已受理的 IM 入站（幂等键：channel + botId + messageId）。
type IMChannelMessage struct {
	Channel    string
	BotID      string
	MessageID  string
	SenderHash string
	Status     string // accepted | dispatched | rate_limited | failed
	RunID      string
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

const imChannelMessageCols = `channel, bot_id, message_id, sender_hash, status, run_id, created_at, updated_at`

// InsertIMChannelMessageIfAbsent 幂等插入一条入站记录；已存在返回既有行且 inserted=false。
// 调用方只对「重复且已派发（accepted/dispatched）」的行做幂等短路：
// 被限流 / 失败的行允许同一 messageId 重试（插件重投）。
func (s *Store) InsertIMChannelMessageIfAbsent(ctx context.Context, channel, botID, messageID, senderHash string) (IMChannelMessage, bool, error) {
	if s == nil {
		return IMChannelMessage{}, false, errors.New("store is not initialized")
	}
	channel = strings.TrimSpace(channel)
	botID = strings.TrimSpace(botID)
	messageID = strings.TrimSpace(messageID)
	senderHash = strings.TrimSpace(senderHash)
	if channel == "" || botID == "" || messageID == "" || senderHash == "" {
		return IMChannelMessage{}, false, errors.New("channel、botId、messageId、senderHash 都是必填")
	}
	var inserted bool
	err := s.queryRow(ctx, `
		INSERT INTO channel_im_messages (channel, bot_id, message_id, sender_hash, status)
		VALUES ($1, $2, $3, $4, 'accepted')
		ON CONFLICT (channel, bot_id, message_id) DO NOTHING
		RETURNING TRUE`,
		channel, botID, messageID, senderHash).Scan(&inserted)
	if err == nil {
		return IMChannelMessage{Channel: channel, BotID: botID, MessageID: messageID, SenderHash: senderHash, Status: "accepted"}, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return IMChannelMessage{}, false, err
	}
	existing, gerr := s.GetIMChannelMessage(ctx, channel, botID, messageID)
	if gerr != nil {
		return IMChannelMessage{}, false, gerr
	}
	return existing, false, nil
}

// GetIMChannelMessage 读一条入站记录（不存在返回 sql.ErrNoRows）。
func (s *Store) GetIMChannelMessage(ctx context.Context, channel, botID, messageID string) (IMChannelMessage, error) {
	if s == nil {
		return IMChannelMessage{}, errors.New("store is not initialized")
	}
	row := s.queryRow(ctx, `SELECT `+imChannelMessageCols+`
		FROM channel_im_messages WHERE channel = $1 AND bot_id = $2 AND message_id = $3`,
		strings.TrimSpace(channel), strings.TrimSpace(botID), strings.TrimSpace(messageID))
	var m IMChannelMessage
	err := row.Scan(&m.Channel, &m.BotID, &m.MessageID, &m.SenderHash, &m.Status, &m.RunID, &m.CreatedAt, &m.UpdatedAt)
	return m, err
}

// SetIMChannelMessageState 更新入站记录状态与 runId。
func (s *Store) SetIMChannelMessageState(ctx context.Context, channel, botID, messageID, status, runID string) error {
	if s == nil {
		return errors.New("store is not initialized")
	}
	status = strings.TrimSpace(status)
	if status == "" {
		return errors.New("status 是必填")
	}
	_, err := s.exec(ctx, `
		UPDATE channel_im_messages SET status = $4, run_id = $5, updated_at = NOW()
		 WHERE channel = $1 AND bot_id = $2 AND message_id = $3`,
		strings.TrimSpace(channel), strings.TrimSpace(botID), strings.TrimSpace(messageID), status, strings.TrimSpace(runID))
	return err
}

// IMChannelAudit 是一条 IM 信任链审计：只有哈希与结果码，无正文。
type IMChannelAudit struct {
	ID          int64
	Channel     string
	BotID       string
	SenderHash  string
	MessageHash string
	Outcome     string
	Detail      string
	CreatedAt   time.Time
}

// InsertIMChannelAudit 追加一条审计。
func (s *Store) InsertIMChannelAudit(ctx context.Context, a IMChannelAudit) error {
	if s == nil {
		return errors.New("store is not initialized")
	}
	if strings.TrimSpace(a.Channel) == "" || strings.TrimSpace(a.BotID) == "" || strings.TrimSpace(a.Outcome) == "" {
		return errors.New("channel、botId、outcome 都是必填")
	}
	_, err := s.exec(ctx, `
		INSERT INTO channel_im_audit (channel, bot_id, sender_hash, message_hash, outcome, detail)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		strings.TrimSpace(a.Channel), strings.TrimSpace(a.BotID), strings.TrimSpace(a.SenderHash),
		strings.TrimSpace(a.MessageHash), strings.TrimSpace(a.Outcome), strings.TrimSpace(a.Detail))
	return err
}

// ListIMChannelAudit 按 bot 倒序分页（beforeID=0 表示首页；outcome 空=全部），返回行与下一页游标。
func (s *Store) ListIMChannelAudit(ctx context.Context, botID, outcome string, beforeID int64, limit int) ([]IMChannelAudit, int64, error) {
	if s == nil {
		return nil, 0, errors.New("store is not initialized")
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return nil, 0, errors.New("botId 是必填")
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	args := []any{botID}
	where := `bot_id = $1`
	if oc := strings.TrimSpace(outcome); oc != "" {
		where += ` AND outcome = $2`
		args = append(args, oc)
	}
	if beforeID > 0 {
		args = append(args, beforeID)
		where += ` AND id < $` + strconv.Itoa(len(args))
	}
	args = append(args, limit)
	rows, err := s.query(ctx, `SELECT id, channel, bot_id, sender_hash, message_hash, outcome, detail, created_at
		FROM channel_im_audit WHERE `+where+` ORDER BY id DESC LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []IMChannelAudit
	for rows.Next() {
		var a IMChannelAudit
		if err := rows.Scan(&a.ID, &a.Channel, &a.BotID, &a.SenderHash, &a.MessageHash, &a.Outcome, &a.Detail, &a.CreatedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var next int64
	if len(out) == limit && len(out) > 0 {
		next = out[len(out)-1].ID
	}
	return out, next, nil
}
