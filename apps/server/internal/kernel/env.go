package kernel

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"autoai/agent/internal/common/config"
)

// 平台保留键：与契约 ReservedEnvKey 一一对应（单测锁住），人人可读，插件不能声明归属。
const (
	KeyCWD              = "CWD"
	KeyTerminal         = "WS_WORKSPACE_DEVICE"
	KeyTerminalLabel    = "WS_WORKSPACE_DEVICE_LABEL"
	KeyPermission       = "WS_PERMISSION_MODE"
	KeyAgentMode        = "WS_AGENT_MODE"
	KeyModelProtocol    = "LLM_PROVIDER"
	KeyModelBaseURL     = "LLM_BASE_URL"
	KeyModel            = "LLM_MODEL"
	KeyModelAPIKey      = "LLM_API_KEY"
	KeyModelAuthToken   = "LLM_AUTH_TOKEN"
	KeySessionKeepalive = "SESSION_KEEPALIVE"
	// KeyMemory 助手级 MEMORY.md 的工作区路径，由平台按 sessions.bot_id 注入，不进保留键表。
	KeyMemory = "AUTOAI_MEMORY"
	// KeyModelProviderID 会话所选模型服务商在目录里的行 id（llm 插件写入）；非保留键。
	// 设置页、syncModel 与语音回查用它定位那一行。模型提示和工具环境不带它，模型名在 LLM_MODEL。
	KeyModelProviderID = "LLM_PROVIDER_ID"
	// KeyContextWindow 会话模型上下文窗（token）；llm syncModel 按服务商 contextWindow 写入。
	KeyContextWindow = "AGENTLOOP_CONTEXT_WINDOW"
	// KeySubtaskModelProviderID 助手本尊上的长任务模型池（bots 写入：单 id 或 JSON 数组）；不进会话条、不继承到子会话。
	KeySubtaskModelProviderID = "LLM_SUBTASK_PROVIDER_ID"
	// KeySubtaskModelProviderRR 本尊长任务模型池的下一轮下标（十进制）；每次 CreateSession 推进。
	KeySubtaskModelProviderRR = "LLM_SUBTASK_PROVIDER_RR"
	// KeyVoiceProviderID 会话所选语音服务商 id（voice 插件写入）；非保留键。
	KeyVoiceProviderID  = "VOICE_PROVIDER_ID"
	KeyVoiceProtocol    = "VOICE_PROTOCOL"
	KeyVoiceBaseURL     = "VOICE_BASE_URL"
	KeyVoiceModel       = "VOICE_MODEL"
	KeyVoiceAPIKey      = "VOICE_API_KEY"
	KeyVoiceInputCodec  = "VOICE_INPUT_CODEC"
	KeyVoiceOutputCodec = "VOICE_OUTPUT_CODEC"
	KeyVoiceVoice       = "VOICE_VOICE"
	// 快速模式追加句柄（本尊 session_overrides；关闭快速模式时清空）。
	KeyFastPreviousResponseID = "BOT_FAST_PREVIOUS_RESPONSE_ID"
	KeyFastConversationID     = "BOT_FAST_CONVERSATION_ID"
	KeyFastAppendKind         = "BOT_FAST_APPEND_KIND"
)

type reservedRule int

const (
	// reservedShared 用户与任何插件都可写。
	reservedShared reservedRule = iota
	// reservedUser 只由用户写入（宿主会话条、终端列表）。
	reservedUser
	// reservedModel 会话的模型，只由持有 session.model 的插件写入会话级。
	reservedModel
	// reservedVoice 会话的语音 realtime 服务商，只由持有 session.voice 的插件写入会话级。
	reservedVoice
)

// ReservedKeys 平台保留键及其写入规则。
var ReservedKeys = map[string]reservedRule{
	KeyCWD:              reservedShared,
	KeyTerminal:         reservedUser,
	KeyTerminalLabel:    reservedUser,
	KeyPermission:       reservedUser,
	KeyAgentMode:        reservedUser,
	KeyModelProtocol:    reservedModel,
	KeyModelBaseURL:     reservedModel,
	KeyModel:            reservedModel,
	KeyModelAPIKey:      reservedModel,
	KeyModelAuthToken:   reservedModel,
	KeyContextWindow:    reservedModel,
	KeySessionKeepalive: reservedShared,
	KeyVoiceProtocol:    reservedVoice,
	KeyVoiceBaseURL:     reservedVoice,
	KeyVoiceModel:       reservedVoice,
	KeyVoiceAPIKey:      reservedVoice,
	KeyVoiceInputCodec:  reservedVoice,
	KeyVoiceOutputCodec: reservedVoice,
	KeyVoiceVoice:       reservedVoice,
}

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

// modelSecretKey 模型凭据键：只进运行时的 RuntimeSpec.Model，不进任何环境视图。
func modelSecretKey(key string) bool {
	return key == KeyModelAPIKey || key == KeyModelAuthToken || key == KeyVoiceAPIKey
}

// ModelRecordKey 服务商目录的行指针。会话存储里留着，供设置页、syncModel 与语音回查；
// 不进模型提示，也不进模型进程和工具环境。
func ModelRecordKey(key string) bool {
	switch key {
	case KeyModelProviderID, KeySubtaskModelProviderID, KeySubtaskModelProviderRR:
		return true
	default:
		return false
	}
}

func dropModelRecordKeys(env map[string]string) {
	for key := range env {
		if ModelRecordKey(key) {
			delete(env, key)
		}
	}
}

// holds 插件持有该能力；caller 为空串（用户）时为 false。
func (b Bundle) holds(caller string, cap Capability) bool {
	if caller == "" {
		return false
	}
	p, err := b.Find(caller)
	return err == nil && p.Has(cap)
}

// EnvOwner 键的归属插件（env.schema 声明了该键）；平台保留键与无人声明的键返回空串。
func (b Bundle) EnvOwner(key string) string {
	for _, p := range b.Plugins {
		if p.Package.UI.EnvProp(key) != nil {
			return p.Name()
		}
	}
	return ""
}

// envProp 键在归属插件 env.schema 里的 schema；无人声明时返回 nil。
func (b Bundle) envProp(key string) map[string]any {
	for _, p := range b.Plugins {
		if prop := p.Package.UI.EnvProp(key); prop != nil {
			return prop
		}
	}
	return nil
}

func isStructured(prop map[string]any) bool {
	t := prop["type"]
	return t == "array" || t == "object"
}

// sessionViewKey 已归属的键能否进入会话视图：非密钥、非 JSON 值。
func (b Bundle) sessionViewKey(key string) bool {
	prop := b.envProp(key)
	return prop != nil && prop["x-secret"] != true && !isStructured(prop)
}

// ErrEnvWrite 环境变量写入被拒绝。
type ErrEnvWrite struct {
	Key    string
	Reason string
}

func (e ErrEnvWrite) Error() string { return fmt.Sprintf("环境变量 %s %s", e.Key, e.Reason) }

// CheckEnvWrite 判定一次会话级写入。caller 为发起写入的插件，空串表示用户（宿主会话条、终端列表）。
// 平台保留键：CWD 谁都可写，会话设定只由用户写，模型键只由持有 session.model 的插件写。
// 插件键：用户与归属插件可写；密钥与 JSON 值只存用户级。
func (b Bundle) CheckEnvWrite(caller string, patch map[string]string) error {
	caller = strings.TrimSpace(caller)
	if caller != "" {
		if _, err := b.Find(caller); err != nil {
			return err
		}
	}
	for key := range patch {
		if rule, reserved := ReservedKeys[key]; reserved {
			switch {
			case rule == reservedModel && !b.holds(caller, CapSessionModel):
				return ErrEnvWrite{Key: key, Reason: "只能由声明了 " + string(CapSessionModel) + " 的插件写入"}
			case rule == reservedVoice && !b.holds(caller, CapSessionVoice):
				return ErrEnvWrite{Key: key, Reason: "只能由声明了 " + string(CapSessionVoice) + " 的插件写入"}
			case rule == reservedUser && caller != "":
				return ErrEnvWrite{Key: key, Reason: "只能由用户设置"}
			}
			continue
		}
		owner := b.EnvOwner(key)
		switch {
		case owner == "":
			return ErrEnvWrite{Key: key, Reason: "未在任何已安装插件的 env.schema 里声明"}
		case caller != "" && caller != owner:
			return ErrEnvWrite{Key: key, Reason: "归属插件 " + owner + "，插件 " + caller + " 不能写入"}
		case !b.sessionViewKey(key):
			return ErrEnvWrite{Key: key, Reason: "是密钥或 JSON 值，写入用户级环境"}
		}
	}
	return nil
}

// SessionEnv 会话视图，浏览器、插件页与提示词共用，不含密钥与 JSON 值：
// 用户级环境里已归属的键打底，会话级存储覆盖（含 PROMPT_* 分段）；会话未写模型且部署配置了默认模型时带它的协议、地址与模型名。
func (k *Kernel) SessionEnv(ctx context.Context, b Bundle, stored map[string]string) (map[string]string, error) {
	env, err := k.newStateReader(b).sessionEnv(ctx, stored)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(stored[KeyModelProtocol]) == "" && k.defaultModel != (config.Model{}) {
		binding, err := k.defaultBinding()
		if err != nil {
			return nil, err
		}
		binding.applyPublic(env)
	}
	return env, nil
}

// PluginEnv 插件动作进程的环境：会话视图里本插件可见的键，加上本插件用户级的全部键
// （密钥明文；JSON 值为 JSON 文本），会话级值覆盖用户级值。
func (k *Kernel) PluginEnv(ctx context.Context, b Bundle, plugin string, stored map[string]string) (map[string]string, error) {
	p, err := b.Find(plugin)
	if err != nil {
		return nil, err
	}
	st := k.newStateReader(b)
	user, err := st.userEnv(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, key := range p.Package.UI.EnvKeys {
		if value, ok := user[key]; ok {
			out[key] = envString(value)
		}
	}
	view, err := k.SessionEnv(ctx, b, stored)
	if err != nil {
		return nil, err
	}
	for key, value := range view {
		if b.EnvVisible(plugin, key) {
			out[key] = value
		}
	}
	return out, nil
}

// ReadUserEnv 插件设置表单的初值：settings.keys 列出的键在用户级的值，密钥换成掩码。
func (k *Kernel) ReadUserEnv(ctx context.Context, b Bundle, plugin string) (map[string]any, error) {
	p, err := b.Find(plugin)
	if err != nil {
		return nil, err
	}
	user, err := k.newStateReader(b).userEnv(ctx)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	for _, key := range p.Package.UI.Settings.Keys {
		if value, ok := user[string(key)]; ok {
			out[string(key)] = envRuleOf(p.Package.UI.EnvProp(string(key))).redact(value)
		}
	}
	return out, nil
}

// SettingsInput 设置表单提交给保存动作的值：键须在 plugin 的 settings.keys 里，
// 值仍为掩码的密钥位置换回用户级里的原值。
func (k *Kernel) SettingsInput(ctx context.Context, b Bundle, plugin string, patch map[string]any) (map[string]any, error) {
	p, err := b.Find(plugin)
	if err != nil {
		return nil, err
	}
	form := map[string]bool{}
	for _, key := range p.Package.UI.Settings.Keys {
		form[string(key)] = true
	}
	prev, err := k.store.GetBotEnv(ctx, b.User, b.BotID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]any, len(patch))
	for key, value := range patch {
		if !form[key] {
			return nil, ErrEnvWrite{Key: key, Reason: "不在插件 " + plugin + " 的设置表单里"}
		}
		out[key] = envRuleOf(p.Package.UI.EnvProp(key)).restore(prev[key], value)
	}
	return out, nil
}

// WriteUserEnv 插件写自己的用户级环境：键须在其 env.schema 里，值须符合声明的类型；nil 与空串删除该键。
// 本插件 schema 已不再声明、且当前无归属的键，允许用空值删除（迁移残留清理）。
func (k *Kernel) WriteUserEnv(ctx context.Context, b Bundle, plugin string, patch map[string]any) error {
	p, err := b.Find(plugin)
	if err != nil {
		return err
	}
	next := make(map[string]any, len(patch))
	for key, value := range patch {
		prop := p.Package.UI.EnvProp(key)
		if prop == nil {
			if value == nil || value == "" {
				if owner := b.EnvOwner(key); owner != "" {
					return ErrEnvWrite{Key: key, Reason: "键归属插件 " + owner}
				}
				next[key] = nil
				continue
			}
			return ErrEnvWrite{Key: key, Reason: "未在插件 " + plugin + " 的 env.schema 里声明"}
		}
		if value == nil || value == "" {
			next[key] = nil
			continue
		}
		if err := checkEnvType(key, prop, value); err != nil {
			return err
		}
		next[key] = value
	}
	if strings.TrimSpace(b.BotID) == "" {
		return ErrEnvWrite{Key: "", Reason: "会话没有助手，不能写插件设置"}
	}
	return k.store.PatchBotEnv(ctx, b.User, b.BotID, next)
}

// checkEnvType 值与 env.schema 声明的 type 一致；未声明 type 的键按字符串。
func checkEnvType(key string, prop map[string]any, value any) error {
	want, _ := prop["type"].(string)
	if want == "" {
		want = "string"
	}
	ok := false
	switch value.(type) {
	case string:
		ok = want == "string"
	case bool:
		ok = want == "boolean"
	case float64, json.Number:
		ok = want == "number" || want == "integer"
	case []any:
		ok = want == "array"
	case map[string]any:
		ok = want == "object"
	}
	if !ok {
		return ErrEnvWrite{Key: key, Reason: "须是 env.schema 声明的 " + want + " 类型"}
	}
	return nil
}

// stateReader 一次状态读取内缓存用户级环境。
type stateReader struct {
	k    *Kernel
	b    Bundle
	user map[string]any
}

func (k *Kernel) newStateReader(b Bundle) *stateReader {
	return &stateReader{k: k, b: b}
}

func (s *stateReader) userEnv(ctx context.Context) (map[string]any, error) {
	if s.user != nil {
		return s.user, nil
	}
	user, err := s.k.store.GetBotEnv(ctx, s.b.User, s.b.BotID)
	if err != nil {
		return nil, err
	}
	s.user = user
	return user, nil
}

func (s *stateReader) sessionEnv(ctx context.Context, stored map[string]string) (map[string]string, error) {
	user, err := s.userEnv(ctx)
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	for key, value := range user {
		if s.b.sessionViewKey(key) {
			if text := envString(value); text != "" {
				env[key] = text
			}
		}
	}
	for key, value := range stored {
		_, reserved := ReservedKeys[key]
		if reserved && !modelSecretKey(key) || !reserved && (s.b.sessionViewKey(key) || IsPromptSectionKey(key)) {
			env[key] = value
		}
	}
	return env, nil
}

// envString 用户级值在环境里的文本：字符串原样，数字与布尔按字面，数组与对象为紧凑 JSON。
func envString(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	case json.Number:
		return t.String()
	default:
		raw, err := json.Marshal(t)
		if err != nil {
			return ""
		}
		return string(raw)
	}
}
