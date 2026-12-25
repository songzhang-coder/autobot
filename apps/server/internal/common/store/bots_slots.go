package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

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

// normalizeChannelSlots 清洗插槽列表：去首尾空白、丢空项、按首次出现去重。
// ParseChannelSlots / EncodeChannelSlots 共用同一规则，避免读写两侧漂移。
func normalizeChannelSlots(slots []string) []string {
	clean := make([]string, 0, len(slots))
	seen := map[string]struct{}{}
	for _, item := range slots {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		clean = append(clean, item)
	}
	if len(clean) == 0 {
		return nil
	}
	return clean
}

// ParseChannelSlots 读 bots.channel_slots JSON 数组。
func ParseChannelSlots(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var decoded []string
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return nil
	}
	return normalizeChannelSlots(decoded)
}

// EncodeChannelSlots 编码插槽列表；空为 ""。
func EncodeChannelSlots(slots []string) string {
	clean := normalizeChannelSlots(slots)
	if len(clean) == 0 {
		return ""
	}
	raw, err := json.Marshal(clean)
	if err != nil {
		return ""
	}
	return string(raw)
}

// ParseWakeSlots 读 bots.wake_slots JSON 数组。
func ParseWakeSlots(raw string) []string {
	return ParseChannelSlots(raw)
}

// EncodeWakeSlots 编码唤醒插槽列表；空为 ""。
func EncodeWakeSlots(slots []string) string {
	return EncodeChannelSlots(slots)
}

// ChannelSlotRef 全局插槽 id：plugin/slotId。
func ChannelSlotRef(plugin, slotID string) string {
	plugin, slotID = strings.TrimSpace(plugin), strings.TrimSpace(slotID)
	if plugin == "" || slotID == "" {
		return ""
	}
	return plugin + "/" + slotID
}

// SplitChannelSlotRef 拆 "plugin/slotId"；不合规则空。
func SplitChannelSlotRef(ref string) (plugin, slotID string) {
	ref = strings.TrimSpace(ref)
	i := strings.IndexByte(ref, '/')
	if i <= 0 || i >= len(ref)-1 {
		return "", ""
	}
	return strings.TrimSpace(ref[:i]), strings.TrimSpace(ref[i+1:])
}
