package kernel

import (
	"encoding/json"
	"strconv"
)

// 平台保留键的写入规则（键常量仍集中在 env.go 的 Key* 块）。
// 本文件只放「键 → 规则 / 归属 / 类型」这类判定，读写编排留在 env.go。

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

// envKeyRule 「键 → 保留规则」的唯一查询入口；成对返回是否属于平台保留键。
func envKeyRule(key string) (reservedRule, bool) {
	rule, ok := ReservedKeys[key]
	return rule, ok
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
