package kernel

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// 本尊/长任务会话的环境继承与长任务模型池轮询。
// 从 env.go 拆出：这些函数只做「选择键过滤 + 模型池解析/轮询」，不碰存储与读写编排。

// SessionTagFields 列表与 MCP 共用的会话标签字段。
func SessionTagFields(env map[string]string) map[string]any {
	if env == nil {
		env = map[string]string{}
	}
	return map[string]any{
		"keepalive": EnvFlag(env, KeySessionKeepalive),
	}
}

// SessionTagPatch 把创建会话时的 keepalive 写成平台键。
func SessionTagPatch(keepalive bool) map[string]string {
	if !keepalive {
		return map[string]string{}
	}
	return map[string]string{KeySessionKeepalive: "1"}
}

// ComposerSelectionPatch 本尊会话覆盖环境里长任务应继承的选择键
// （工作空间、模型、权限、插件字段、CWD 等）。不含提示词分段、keepalive、记忆路径、长任务模型池与轮询下标。
func ComposerSelectionPatch(parent map[string]string) map[string]string {
	out := map[string]string{}
	for key, value := range parent {
		if strings.TrimSpace(value) == "" {
			continue
		}
		switch {
		case IsPromptSectionKey(key), key == KeySessionKeepalive, key == KeyMemory,
			key == KeySubtaskModelProviderID, key == KeySubtaskModelProviderRR:
			continue
		}
		out[key] = value
	}
	return out
}

// ParseSubtaskModelProviderIDs 解析本尊长任务模型池：单 id、逗号分隔，或 JSON 字符串数组。
func ParseSubtaskModelProviderIDs(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if strings.HasPrefix(raw, "[") {
		var rows []any
		if err := json.Unmarshal([]byte(raw), &rows); err == nil {
			return dedupeSubtaskProviderIDs(stringListOf(rows))
		}
		var ids []string
		if err := json.Unmarshal([]byte(raw), &ids); err == nil {
			return dedupeSubtaskProviderIDs(ids)
		}
	}
	parts := strings.Split(raw, ",")
	return dedupeSubtaskProviderIDs(parts)
}

// FormatSubtaskModelProviderIDs 写入本尊环境：空串、单 id，或多个 id 的 JSON 数组。
func FormatSubtaskModelProviderIDs(ids []string) string {
	ids = dedupeSubtaskProviderIDs(ids)
	switch len(ids) {
	case 0:
		return ""
	case 1:
		return ids[0]
	default:
		raw, err := json.Marshal(ids)
		if err != nil {
			return strings.Join(ids, ",")
		}
		return string(raw)
	}
}

// NextSubtaskModelProvider 按轮询下标取池中下一个服务商，并给出写入本尊的下一轮下标。
func NextSubtaskModelProvider(ids []string, rrRaw string) (providerID string, nextRR string) {
	ids = dedupeSubtaskProviderIDs(ids)
	if len(ids) == 0 {
		return "", ""
	}
	rr := parseNonNegInt(rrRaw)
	return ids[rr%len(ids)], strconv.Itoa(rr + 1)
}

// LongTaskEnvFromBot 长任务会话环境：继承本尊 composer 选择，写 keepalive，CWD 空时用 bot-{id}。
// 本尊若配置了长任务模型池，按 KeySubtaskModelProviderRR 轮询取一个；parentPatch 推进下标，调用方写回本尊。
func LongTaskEnvFromBot(parent map[string]string, botID string) (env map[string]string, parentPatch map[string]string) {
	out := SessionTagPatch(true)
	for key, value := range ComposerSelectionPatch(parent) {
		out[key] = value
	}
	ids := ParseSubtaskModelProviderIDs(parent[KeySubtaskModelProviderID])
	if sub, nextRR := NextSubtaskModelProvider(ids, parent[KeySubtaskModelProviderRR]); sub != "" {
		out[KeyModelProviderID] = sub
		out[KeyModelProtocol] = ""
		out[KeyModelBaseURL] = ""
		out[KeyModel] = ""
		out[KeyModelAPIKey] = ""
		out[KeyModelAuthToken] = ""
		out[KeyContextWindow] = ""
		parentPatch = map[string]string{KeySubtaskModelProviderRR: nextRR}
	}
	if strings.TrimSpace(out[KeyCWD]) == "" {
		if cwd := AssistantCWD(botID); cwd != "" {
			out[KeyCWD] = cwd
		}
	}
	return out, parentPatch
}

func dedupeSubtaskProviderIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := map[string]struct{}{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func stringListOf(rows []any) []string {
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		switch v := row.(type) {
		case string:
			out = append(out, v)
		case json.Number:
			out = append(out, v.String())
		default:
			out = append(out, fmt.Sprint(v))
		}
	}
	return out
}

func parseNonNegInt(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0
	}
	return n
}
