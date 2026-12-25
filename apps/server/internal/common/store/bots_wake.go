package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// SetBotWake 整槽写入下次醒来（时间 + 编码后的块表）；nextWakeAt / wakeText 皆空即清空。
func (s *Store) SetBotWake(ctx context.Context, ownerUserID, botID, nextWakeAt, wakeText string) (Bot, error) {
	now := nowRFC3339Nano()
	res, err := s.exec(ctx, `UPDATE bots SET next_wake_at = $1, wake_text = $2, updated_at = $3 WHERE id = $4 AND owner_user_id = $5`,
		strings.TrimSpace(nextWakeAt), strings.TrimSpace(wakeText), now, strings.TrimSpace(botID), strings.TrimSpace(ownerUserID))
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

// SetBotWakeAt 只改工作闹钟时间，不碰唤醒词块。
func (s *Store) SetBotWakeAt(ctx context.Context, ownerUserID, botID, nextWakeAt string) (Bot, error) {
	ownerUserID, botID = strings.TrimSpace(ownerUserID), strings.TrimSpace(botID)
	nextWakeAt = strings.TrimSpace(nextWakeAt)
	now := nowRFC3339Nano()
	res, err := s.exec(ctx, `UPDATE bots SET next_wake_at = $1, updated_at = $2 WHERE id = $3 AND owner_user_id = $4`,
		nextWakeAt, now, botID, ownerUserID)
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

// ClearBotWake 清空闹钟与全部唤醒词块。
func (s *Store) ClearBotWake(ctx context.Context, ownerUserID, botID string) (Bot, error) {
	return s.SetBotWake(ctx, ownerUserID, botID, "", "")
}

// ReplaceBotWakeBlock 模型设定：覆盖本块正文；其它设定块不动。
// until 非空时覆盖模型侧闹钟；若插件设定块已把 next_wake_at 拨得更早，与之取更早。
func (s *Store) ReplaceBotWakeBlock(ctx context.Context, ownerUserID, botID, key, text, until string) (Bot, error) {
	return s.writeBotWakeBlock(ctx, ownerUserID, botID, key, text, until, false)
}

// AppendBotWakeBlock 插件设定：本块按行追加去重；until 非空时与现有闹钟取更早。
func (s *Store) AppendBotWakeBlock(ctx context.Context, ownerUserID, botID, key, text, until string) (Bot, error) {
	return s.writeBotWakeBlock(ctx, ownerUserID, botID, key, text, until, true)
}

func (s *Store) writeBotWakeBlock(ctx context.Context, ownerUserID, botID, key, text, until string, appendMode bool) (Bot, error) {
	ownerUserID, botID = strings.TrimSpace(ownerUserID), strings.TrimSpace(botID)
	key = strings.TrimSpace(key)
	text = strings.TrimSpace(text)
	until = strings.TrimSpace(until)
	if key == "" {
		return Bot{}, errors.New("wake block key is required")
	}
	b, err := s.GetBot(ctx, ownerUserID, botID)
	if err != nil {
		return Bot{}, err
	}
	blocks := ParseWakeBlocks(b.WakeText)
	if appendMode {
		if text != "" {
			blocks[key] = MergeWakeFocus(blocks[key], text)
		}
	} else {
		if text == "" {
			delete(blocks, key)
		} else {
			blocks[key] = text
		}
	}
	next := b.NextWakeAt
	if until != "" {
		if appendMode {
			// 插件设定：只把自己的尽快醒意向并进共享闹钟。
			if strings.TrimSpace(next) == "" {
				next = until
			} else {
				next = earlierRFC3339(next, until)
			}
		} else {
			// 模型设定：覆盖自己的闹钟；仍有插件/任务块且共享闹钟为空或已到期时，与现在取更早（急件收工后马上再醒）。
			// 共享闹钟还在未来（例如已排好时间的 session 块）时不动它，只与模型闹钟取更早。
			next = until
			if wakeHasOtherBlocks(blocks, key) {
				if strings.TrimSpace(b.NextWakeAt) == "" || WakeAtDue(b.NextWakeAt, time.Now().UTC()) {
					next = earlierRFC3339(next, nowRFC3339Nano())
				}
				if strings.TrimSpace(b.NextWakeAt) != "" {
					next = earlierRFC3339(next, b.NextWakeAt)
				}
			}
		}
		next = FoldCronWakeAt(next, b.WakeCron, time.Now().UTC())
	}
	return s.SetBotWake(ctx, ownerUserID, botID, next, EncodeWakeBlocks(blocks))
}

// wakeHasOtherBlocks 是否还有本 key 以外的设定块。
func wakeHasOtherBlocks(blocks map[string]string, key string) bool {
	for k, v := range blocks {
		if strings.TrimSpace(k) == "" || strings.TrimSpace(v) == "" || k == key {
			continue
		}
		return true
	}
	return false
}

// CancelAssistantWake 取消模型闹钟意图：清时间与 assistant 块；其它块保留并在仍有块时补 defaultUntil。
func (s *Store) CancelAssistantWake(ctx context.Context, ownerUserID, botID string, defaultUntil string) (Bot, error) {
	ownerUserID, botID = strings.TrimSpace(ownerUserID), strings.TrimSpace(botID)
	defaultUntil = strings.TrimSpace(defaultUntil)
	b, err := s.GetBot(ctx, ownerUserID, botID)
	if err != nil {
		return Bot{}, err
	}
	blocks := ParseWakeBlocks(b.WakeText)
	delete(blocks, WakeBlockAssistant)
	now := time.Now().UTC()
	next := ""
	if len(blocks) > 0 {
		next = defaultUntil
		if next == "" {
			next = now.Add(6 * time.Hour).Format(time.RFC3339Nano)
		}
	}
	next = FoldCronWakeAt(next, b.WakeCron, now)
	return s.SetBotWake(ctx, ownerUserID, botID, next, EncodeWakeBlocks(blocks))
}

// SetBotWakeCron 整槽写入 wake_cron，并重拨 next_wake_at：
// 仍有一次焦点块时保留现有闹钟与 cron 取更早；无一次块时只按 cron（可拨空）。
func (s *Store) SetBotWakeCron(ctx context.Context, ownerUserID, botID, wakeCron string) (Bot, error) {
	ownerUserID, botID = strings.TrimSpace(ownerUserID), strings.TrimSpace(botID)
	wakeCron = strings.TrimSpace(wakeCron)
	b, err := s.GetBot(ctx, ownerUserID, botID)
	if err != nil {
		return Bot{}, err
	}
	stamp := nowRFC3339Nano()
	res, err := s.exec(ctx, `UPDATE bots SET wake_cron = $1, updated_at = $2 WHERE id = $3 AND owner_user_id = $4`,
		wakeCron, stamp, botID, ownerUserID)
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
	candidate := ""
	if strings.TrimSpace(BotWakeFocus(b.WakeText)) != "" {
		candidate = b.NextWakeAt
	}
	next := FoldCronWakeAt(candidate, wakeCron, time.Now().UTC())
	if next != b.NextWakeAt {
		return s.SetBotWakeAt(ctx, ownerUserID, botID, next)
	}
	return s.GetBot(ctx, ownerUserID, botID)
}

// UpsertBotWakeCron 按 id 覆盖或删除一条 cron，并重拨闹钟。
func (s *Store) UpsertBotWakeCron(ctx context.Context, ownerUserID, botID string, entry WakeCronEntry) (Bot, error) {
	b, err := s.GetBot(ctx, ownerUserID, botID)
	if err != nil {
		return Bot{}, err
	}
	entry = normalizeWakeCronEntry(entry)
	if entry.Expr != "" {
		if err := ValidateWakeCronEntry(entry); err != nil {
			return Bot{}, err
		}
	}
	encoded := UpsertWakeCron(b.WakeCron, entry)
	return s.SetBotWakeCron(ctx, ownerUserID, botID, encoded)
}

// ClearBotWakeCron 清空全部 cron 并重拨（仅保留一次块对应的闹钟语义由 Fold 处理）。
func (s *Store) ClearBotWakeCron(ctx context.Context, ownerUserID, botID string) (Bot, error) {
	return s.SetBotWakeCron(ctx, ownerUserID, botID, ClearWakeCron())
}

// ArmBotWakeFromCron 在 next_wake_at 为空时按 cron 拨闹钟；已有闹钟则与 cron 取更早。
func (s *Store) ArmBotWakeFromCron(ctx context.Context, ownerUserID, botID string) (Bot, error) {
	b, err := s.GetBot(ctx, ownerUserID, botID)
	if err != nil {
		return Bot{}, err
	}
	next := FoldCronWakeAt(b.NextWakeAt, b.WakeCron, time.Now().UTC())
	if next == b.NextWakeAt {
		return b, nil
	}
	return s.SetBotWakeAt(ctx, ownerUserID, botID, next)
}

// ListRunningBots 列出全部 running 助手，供网关启动时逐个拉起。
func (s *Store) ListRunningBots(ctx context.Context) ([]Bot, error) {
	rows, err := s.query(ctx, `SELECT `+botSelectCols+`
		FROM bots
		WHERE status = $1
		ORDER BY owner_user_id ASC, id ASC`,
		BotStatusRunning)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Bot{}
	for rows.Next() {
		b, err := scanBot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ListDueBots 列出 running 且工作钟已到期的助手；不清空闹钟（投递成功后再清）。
func (s *Store) ListDueBots(ctx context.Context, now string) ([]Bot, error) {
	now = strings.TrimSpace(now)
	if now == "" {
		now = nowRFC3339Nano()
	}
	rows, err := s.query(ctx, `SELECT `+botSelectCols+`
		FROM bots
		WHERE status = $1 AND next_wake_at <> '' AND next_wake_at <= $2
		ORDER BY next_wake_at ASC`,
		BotStatusRunning, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Bot{}
	for rows.Next() {
		b, err := scanBot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}
