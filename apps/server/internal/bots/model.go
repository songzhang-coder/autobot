package bots

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"autoai/agent/internal/common/store"
	"autoai/agent/internal/kernel"
)

const userKeyLLMProviders = "LLM_PROVIDERS"

var errUnknownModelProvider = errors.New("unknown model provider")

// modelSessionKeys syncModel 写入本尊会话的键，清空时整组置空。
var modelSessionKeys = []string{
	kernel.KeyModelProviderID,
	kernel.KeyModelProtocol,
	kernel.KeyModelBaseURL,
	kernel.KeyModel,
	kernel.KeyModelAPIKey,
	kernel.KeyModelAuthToken,
	kernel.KeyContextWindow,
}

// resolveModelProviderPatch 按用户级 LLM_PROVIDERS 把服务商 id 解析成会话 LLM_*（对齐 llm syncModel）。
func resolveModelProviderPatch(providers any, providerID string) (map[string]string, error) {
	pid := strings.TrimSpace(providerID)
	if pid == "" {
		out := map[string]string{}
		for _, key := range modelSessionKeys {
			out[key] = ""
		}
		return out, nil
	}
	item, err := findLLMProvider(providers, pid)
	if err != nil {
		return nil, err
	}
	protocol := textOf(item["provider"])
	if protocol == "" {
		protocol = "openai"
	}
	model := textOf(item["defaultModel"])
	if model == "" {
		model = textOf(item["model"])
	}
	if model == "" {
		model = firstProviderModelID(item["models"])
	}
	return map[string]string{
		kernel.KeyModelProviderID: pid,
		kernel.KeyModelProtocol:   protocol,
		kernel.KeyModelBaseURL:    strings.TrimRight(textOf(item["baseUrl"]), "/"),
		kernel.KeyModel:           model,
		kernel.KeyModelAPIKey:     textOf(item["apiKey"]),
		kernel.KeyModelAuthToken:  textOf(item["authToken"]),
		kernel.KeyContextWindow:   providerContextWindow(item),
	}, nil
}

func providerContextWindow(item map[string]any) string {
	raw := textOf(item["contextWindow"])
	if raw == "" {
		return strconv.Itoa(kernel.DefaultModelContextWindow)
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return strconv.Itoa(kernel.DefaultModelContextWindow)
	}
	return strconv.Itoa(n)
}

func (m *Module) userLLMProviders(ctx context.Context, user, botID string) (any, error) {
	if m.ctx == nil || m.ctx.Store == nil {
		return nil, nil
	}
	env, err := m.ctx.Store.GetBotEnv(ctx, user, botID)
	if err != nil {
		return nil, err
	}
	return env[userKeyLLMProviders], nil
}

// modelPatchFromDBProvider 把设置页保存的 llm_providers 记录解析成会话级 LLM_*。
func modelPatchFromDBProvider(p store.LLMProvider) map[string]string {
	return map[string]string{
		kernel.KeyModelProviderID: p.ID,
		kernel.KeyModelProtocol:   strings.ToLower(strings.TrimSpace(p.Protocol)),
		kernel.KeyModelBaseURL:    strings.TrimRight(strings.TrimSpace(p.BaseURL), "/"),
		kernel.KeyModel:           strings.TrimSpace(p.Model),
		kernel.KeyModelAPIKey:     strings.TrimSpace(p.APIKey),
		kernel.KeyModelAuthToken:  strings.TrimSpace(p.AuthToken),
		kernel.KeyContextWindow:   strconv.Itoa(kernel.DefaultModelContextWindow),
	}
}

func (m *Module) writeModelProvider(ctx context.Context, user, botID, sessionID, providerID string) error {
	pid := strings.TrimSpace(providerID)
	if pid == "" {
		patch, err := resolveModelProviderPatch(nil, "")
		if err != nil {
			return err
		}
		return m.writeSessionEnv(ctx, user, sessionID, patch)
	}
	if m.ctx != nil && m.ctx.Store != nil {
		if rec, ok, err := m.ctx.Store.GetLLMProvider(ctx, pid); err != nil {
			return err
		} else if ok {
			return m.writeSessionEnv(ctx, user, sessionID, modelPatchFromDBProvider(rec))
		}
	}
	providers, err := m.userLLMProviders(ctx, user, botID)
	if err != nil {
		return err
	}
	patch, err := resolveModelProviderPatch(providers, providerID)
	if err != nil {
		return err
	}
	return m.writeSessionEnv(ctx, user, sessionID, patch)
}

func (m *Module) writeSubtaskModelProviders(ctx context.Context, user, botID, sessionID string, providerIDs []string) error {
	ids := kernel.ParseSubtaskModelProviderIDs(kernel.FormatSubtaskModelProviderIDs(providerIDs))
	if len(ids) > 0 {
		providers, err := m.userLLMProviders(ctx, user, botID)
		if err != nil {
			return err
		}
		ids = m.filterKnownModelProviderIDs(ctx, providers, ids)
	}
	return m.writeSessionEnv(ctx, user, sessionID, map[string]string{
		kernel.KeySubtaskModelProviderID: kernel.FormatSubtaskModelProviderIDs(ids),
		kernel.KeySubtaskModelProviderRR: "0",
	})
}

// filterKnownModelProviderIDs 同时识别设置页的数据库 provider 与插件商店 llm 服务商。
func (m *Module) filterKnownModelProviderIDs(ctx context.Context, providers any, ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, raw := range ids {
		pid := strings.TrimSpace(raw)
		if pid == "" || seen[pid] {
			continue
		}
		known := false
		if m.ctx != nil && m.ctx.Store != nil {
			if _, ok, err := m.ctx.Store.GetLLMProvider(ctx, pid); err == nil && ok {
				known = true
			}
		}
		if !known {
			if _, err := findLLMProvider(providers, pid); err == nil {
				known = true
			}
		}
		if known {
			seen[pid] = true
			out = append(out, pid)
		}
	}
	return out
}

// filterKnownProviderIDs 去掉目录里已不存在的服务商 id，保持原有顺序与去重。
func filterKnownProviderIDs(providers any, ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := map[string]bool{}
	for _, raw := range ids {
		pid := strings.TrimSpace(raw)
		if pid == "" || seen[pid] {
			continue
		}
		if _, err := findLLMProvider(providers, pid); err != nil {
			continue
		}
		seen[pid] = true
		out = append(out, pid)
	}
	return out
}

func findLLMProvider(providers any, providerID string) (map[string]any, error) {
	rows, err := asProviderRows(providers)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if textOf(row["id"]) == providerID {
			return row, nil
		}
	}
	return nil, fmt.Errorf("%w: %s", errUnknownModelProvider, providerID)
}

func asProviderRows(providers any) ([]map[string]any, error) {
	switch v := providers.(type) {
	case nil:
		return nil, nil
	case []any:
		out := make([]map[string]any, 0, len(v))
		for _, item := range v {
			row, ok := item.(map[string]any)
			if !ok {
				continue
			}
			out = append(out, row)
		}
		return out, nil
	case string:
		raw := strings.TrimSpace(v)
		if raw == "" {
			return nil, nil
		}
		var decoded any
		if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
			return nil, fmt.Errorf("LLM_PROVIDERS: %w", err)
		}
		return asProviderRows(decoded)
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return nil, fmt.Errorf("LLM_PROVIDERS: %w", err)
		}
		var decoded any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			return nil, fmt.Errorf("LLM_PROVIDERS: %w", err)
		}
		return asProviderRows(decoded)
	}
}

func firstProviderModelID(raw any) string {
	rows, ok := raw.([]any)
	if !ok {
		return ""
	}
	for _, item := range rows {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if id := textOf(row["id"]); id != "" {
			return id
		}
	}
	return ""
}

func textOf(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(v)
	case json.Number:
		return strings.TrimSpace(v.String())
	case float64:
		return strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(fmt.Sprintf("%f", v), "0"), "."))
	case bool:
		if v {
			return "true"
		}
		return "false"
	default:
		return strings.TrimSpace(fmt.Sprint(v))
	}
}

// applyLlmSlot 把助手绑定的模型插槽交给归属插件的 syncModel，由插件写会话 LLM_*。
// slotRef 为空时，对 previouslyBound 所属插件传入空 value，清空会话模型键。
func (m *Module) applyLlmSlot(ctx context.Context, user, sessionID, slotRef, previouslyBound string) error {
	slotRef = strings.TrimSpace(slotRef)
	plugin, slotID := store.SplitChannelSlotRef(slotRef)
	if slotRef != "" && (plugin == "" || slotID == "") {
		return fmt.Errorf("模型插槽格式须为 plugin/slotId：%s", slotRef)
	}
	if slotRef == "" {
		plugin, _ = store.SplitChannelSlotRef(previouslyBound)
		if plugin == "" {
			return nil
		}
		slotID = ""
	}
	return m.runPluginAction(ctx, user, sessionID, plugin, "syncModel", map[string]any{"value": slotID})
}

// bindLlmSlot 写入主模型插槽并立刻让归属插件展开会话 LLM_*。
func (m *Module) bindLlmSlot(ctx context.Context, user, botID, sessionID, slotRef string) (store.Bot, error) {
	prev, err := m.ctx.Store.GetBot(ctx, user, botID)
	if err != nil {
		return store.Bot{}, err
	}
	b, err := m.ctx.Store.SetBotLlmSlot(ctx, user, botID, slotRef)
	if err != nil {
		return store.Bot{}, err
	}
	if err := m.applyLlmSlot(ctx, user, sessionID, slotRef, prev.LlmSlot); err != nil {
		return b, err
	}
	_ = m.clearFastAppendHandles(ctx, user, sessionID)
	return b, nil
}

// bindSubtaskLlmSlots 写入长任务模型池；新建工人时再按池轮询调用 syncModel。
func (m *Module) bindSubtaskLlmSlots(ctx context.Context, user, botID string, slots []string) (store.Bot, error) {
	clean := make([]string, 0, len(slots))
	for _, ref := range slots {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			continue
		}
		plugin, slotID := store.SplitChannelSlotRef(ref)
		if plugin == "" || slotID == "" {
			return store.Bot{}, fmt.Errorf("模型插槽格式须为 plugin/slotId：%s", ref)
		}
		clean = append(clean, store.ChannelSlotRef(plugin, slotID))
	}
	return m.ctx.Store.SetBotSubtaskLlmSlots(ctx, user, botID, clean)
}

// nextSubtaskLlmSlot 从长任务池按当前下标取一条插槽，并推进 bots.subtask_llm_rr。
func (m *Module) nextSubtaskLlmSlot(ctx context.Context, user string, b store.Bot) (string, error) {
	slots := store.ParseSubtaskLlmSlots(b.SubtaskLlmSlots)
	if len(slots) == 0 {
		return "", nil
	}
	idx := b.SubtaskLlmRR % len(slots)
	if _, err := m.ctx.Store.SetBotSubtaskLlmRR(ctx, user, b.ID, b.SubtaskLlmRR+1); err != nil {
		return "", err
	}
	return slots[idx], nil
}

func (m *Module) runPluginAction(ctx context.Context, user, sessionID, plugin, action string, input map[string]any) error {
	if m.pluginAction == nil {
		return errors.New("plugin action runner unavailable")
	}
	_, err := m.pluginAction(ctx, user, sessionID, plugin, action, input)
	return err
}
