package store

import (
	"encoding/json"
	"strings"
)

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
