package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// R10 / O4a：签名 webhook 入口的持久层。
//
// 三张表（迁移 074）：
//   - bot_event_hooks：每 bot 一条凭据；secret 由调用方用 secretbox 封装后传入（本层不碰明文）。
//   - bot_event_deliveries：一次入站事件；UNIQUE(bot_id, event_id) 提供幂等（重复事件只触发一次）。
//   - bot_event_replays：已通过验签的请求指纹；同指纹再次出现即判为重放。
const (
	BotEventDeliveryQueued    = "queued"
	BotEventDeliveryDelivered = "delivered"
	BotEventDeliveryFailed    = "failed"
	BotEventTriggerEvent      = "event"
)

// BotEventHook 是某 bot 的 webhook 凭据与限流参数（SecretEnc 只在本层与网关内部流转）。
type BotEventHook struct {
	BotID       string
	OwnerUserID string
	SecretEnc   string
	WindowSec   int
	RatePerMin  int
	Enabled     bool
	CreatedAt   time.Time
	RotatedAt   *time.Time
}

// BotEventDelivery 是一条入站事件的下发记录。
type BotEventDelivery struct {
	DeliveryID  string
	BotID       string
	EventID     string
	Trigger     string
	Text        string
	Status      string
	NodeID      string
	Attempts    int
	LastError   string
	CreatedAt   time.Time
	DeliveredAt *time.Time
}

// UpsertBotEventHook 创建或轮转 webhook 凭据；窗口/限流非正数时保留既有值（新建用 300/30）。
func (s *Store) UpsertBotEventHook(ctx context.Context, ownerUserID, botID, secretEnc string, windowSec, ratePerMin int) (BotEventHook, error) {
	ownerUserID, botID, secretEnc = strings.TrimSpace(ownerUserID), strings.TrimSpace(botID), strings.TrimSpace(secretEnc)
	if ownerUserID == "" || botID == "" || secretEnc == "" {
		return BotEventHook{}, errors.New("ownerUserId, botId and secret are required")
	}
	if windowSec <= 0 {
		windowSec = 300
	}
	if ratePerMin <= 0 {
		ratePerMin = 30
	}
	windowSec = clampBotEventWindow(windowSec)
	ratePerMin = clampBotEventRate(ratePerMin)
	now := nowRFC3339Nano()
	if _, err := s.exec(ctx, `
		INSERT INTO bot_event_hooks (bot_id, owner_user_id, secret_enc, window_sec, rate_per_min, enabled, created_at)
		VALUES ($1, $2, $3, $4, $5, TRUE, $6)
		ON CONFLICT (bot_id) DO UPDATE SET
			owner_user_id = EXCLUDED.owner_user_id,
			secret_enc = EXCLUDED.secret_enc,
			window_sec = EXCLUDED.window_sec,
			rate_per_min = EXCLUDED.rate_per_min,
			enabled = TRUE,
			rotated_at = $6`,
		botID, ownerUserID, secretEnc, windowSec, ratePerMin, now,
	); err != nil {
		return BotEventHook{}, err
	}
	return s.GetBotEventHook(ctx, botID)
}

func clampBotEventWindow(v int) int {
	if v < 30 {
		return 30
	}
	if v > 3600 {
		return 3600
	}
	return v
}

func clampBotEventRate(v int) int {
	if v < 1 {
		return 1
	}
	if v > 600 {
		return 600
	}
	return v
}

// GetBotEventHook 读取凭据行（不存在返回 sql.ErrNoRows）。
func (s *Store) GetBotEventHook(ctx context.Context, botID string) (BotEventHook, error) {
	row := s.queryRow(ctx, `
		SELECT bot_id, owner_user_id, secret_enc, window_sec, rate_per_min, enabled, created_at, rotated_at
		FROM bot_event_hooks WHERE bot_id = $1`, strings.TrimSpace(botID))
	var h BotEventHook
	var rotated sql.NullTime
	if err := row.Scan(&h.BotID, &h.OwnerUserID, &h.SecretEnc, &h.WindowSec, &h.RatePerMin, &h.Enabled, &h.CreatedAt, &rotated); err != nil {
		return BotEventHook{}, err
	}
	if rotated.Valid {
		t := rotated.Time
		h.RotatedAt = &t
	}
	return h, nil
}

// SetBotEventHookEnabled 启用/停用入口（停用后验签一律 403）。
func (s *Store) SetBotEventHookEnabled(ctx context.Context, ownerUserID, botID string, enabled bool) (BotEventHook, error) {
	res, err := s.exec(ctx, `UPDATE bot_event_hooks SET enabled = $3 WHERE bot_id = $1 AND owner_user_id = $2`,
		strings.TrimSpace(botID), strings.TrimSpace(ownerUserID), enabled)
	if err != nil {
		return BotEventHook{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return BotEventHook{}, sql.ErrNoRows
	}
	return s.GetBotEventHook(ctx, botID)
}

// InsertBotEventDelivery 幂等插入一条入站事件：同 (bot_id,event_id) 已存在时返回既有行且 inserted=false。
func (s *Store) InsertBotEventDelivery(ctx context.Context, d BotEventDelivery) (BotEventDelivery, bool, error) {
	d.BotID = strings.TrimSpace(d.BotID)
	d.EventID = strings.TrimSpace(d.EventID)
	if d.BotID == "" || d.EventID == "" {
		return BotEventDelivery{}, false, errors.New("botId and eventId are required")
	}
	if strings.TrimSpace(d.Trigger) == "" {
		d.Trigger = BotEventTriggerEvent
	}
	if strings.TrimSpace(d.DeliveryID) == "" {
		d.DeliveryID = d.BotID + ":" + d.EventID
	}
	row := s.queryRow(ctx, `
		INSERT INTO bot_event_deliveries (delivery_id, bot_id, event_id, trigger, text, status, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, NOW())
		ON CONFLICT (bot_id, event_id) DO NOTHING
		RETURNING delivery_id`,
		d.DeliveryID, d.BotID, d.EventID, d.Trigger, d.Text, BotEventDeliveryQueued)
	var insertedID string
	err := row.Scan(&insertedID)
	if err == nil {
		d.Status = BotEventDeliveryQueued
		return s.getBotEventDelivery(ctx, insertedID)
	}
	if errors.Is(err, sql.ErrNoRows) {
		existing, getErr := s.getBotEventDeliveryByEvent(ctx, d.BotID, d.EventID)
		return existing, false, getErr
	}
	return BotEventDelivery{}, false, err
}

func (s *Store) getBotEventDelivery(ctx context.Context, deliveryID string) (BotEventDelivery, bool, error) {
	row := s.queryRow(ctx, `
		SELECT delivery_id, bot_id, event_id, trigger, text, status, node_id, attempts, last_error, created_at, delivered_at
		FROM bot_event_deliveries WHERE delivery_id = $1`, deliveryID)
	d, err := scanBotEventDelivery(row)
	if err != nil {
		return BotEventDelivery{}, false, err
	}
	return d, true, nil
}

func (s *Store) getBotEventDeliveryByEvent(ctx context.Context, botID, eventID string) (BotEventDelivery, error) {
	row := s.queryRow(ctx, `
		SELECT delivery_id, bot_id, event_id, trigger, text, status, node_id, attempts, last_error, created_at, delivered_at
		FROM bot_event_deliveries WHERE bot_id = $1 AND event_id = $2`, botID, eventID)
	d, err := scanBotEventDelivery(row)
	if err != nil {
		return BotEventDelivery{}, err
	}
	return d, nil
}

func scanBotEventDelivery(row interface{ Scan(dest ...any) error }) (BotEventDelivery, error) {
	var d BotEventDelivery
	var delivered sql.NullTime
	if err := row.Scan(&d.DeliveryID, &d.BotID, &d.EventID, &d.Trigger, &d.Text, &d.Status,
		&d.NodeID, &d.Attempts, &d.LastError, &d.CreatedAt, &delivered); err != nil {
		return BotEventDelivery{}, err
	}
	if delivered.Valid {
		t := delivered.Time
		d.DeliveredAt = &t
	}
	return d, nil
}

// UpdateBotEventDelivery 记录下发结果（delivered/failed）与尝试信息。
func (s *Store) UpdateBotEventDelivery(ctx context.Context, deliveryID, status, nodeID, lastError string, attempts int) error {
	if status != BotEventDeliveryDelivered && status != BotEventDeliveryFailed && status != BotEventDeliveryQueued {
		return errors.New("invalid delivery status")
	}
	var deliveredArg any
	if status == BotEventDeliveryDelivered {
		deliveredArg = nowRFC3339Nano()
	}
	_, err := s.exec(ctx, `
		UPDATE bot_event_deliveries
		SET status = $2, node_id = $3, last_error = $4, attempts = $5,
		    delivered_at = CASE WHEN $2 = 'delivered' THEN $6 ELSE delivered_at END
		WHERE delivery_id = $1`,
		strings.TrimSpace(deliveryID), status, strings.TrimSpace(nodeID), truncateBotEventError(lastError), attempts, deliveredArg)
	return err
}

func truncateBotEventError(text string) string {
	text = strings.TrimSpace(text)
	if len(text) <= 500 {
		return text
	}
	return text[:500]
}

// ListPendingBotEventDeliveries 列出待下发事件（按创建时间正序）。
func (s *Store) ListPendingBotEventDeliveries(ctx context.Context, botID string, limit int) ([]BotEventDelivery, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.query(ctx, `
		SELECT delivery_id, bot_id, event_id, trigger, text, status, node_id, attempts, last_error, created_at, delivered_at
		FROM bot_event_deliveries
		WHERE bot_id = $1 AND status = 'queued'
		ORDER BY created_at ASC LIMIT $2`, strings.TrimSpace(botID), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]BotEventDelivery, 0, limit)
	for rows.Next() {
		d, err := scanBotEventDelivery(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// RecordBotEventReplay 记录已验签请求指纹；返回 recorded=false 表示该指纹已存在（重放）。
func (s *Store) RecordBotEventReplay(ctx context.Context, botID, fingerprint string, seenAt time.Time) (bool, error) {
	fingerprint = strings.TrimSpace(fingerprint)
	if fingerprint == "" {
		return false, errors.New("fingerprint is required")
	}
	row := s.queryRow(ctx, `
		INSERT INTO bot_event_replays (fingerprint, bot_id, seen_at)
		VALUES ($1, $2, $3)
		ON CONFLICT (fingerprint) DO NOTHING
		RETURNING fingerprint`, fingerprint, strings.TrimSpace(botID), seenAt.UTC())
	var got string
	if err := row.Scan(&got); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// PruneBotEventReplays 清理早于 cutoff 的重放指纹（时间戳窗口外的重放已由 401 拦截）。
func (s *Store) PruneBotEventReplays(ctx context.Context, cutoff time.Time) (int64, error) {
	res, err := s.exec(ctx, `DELETE FROM bot_event_replays WHERE seen_at < $1`, cutoff.UTC())
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return n, nil
}
