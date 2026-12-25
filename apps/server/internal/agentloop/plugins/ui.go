package plugins

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"

	"autoai/agent/internal/plugincontract"
)

const UIRelPath = "ui.json"

var envKeyPattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)

// HostUI 是 ui.json 声明的宿主槽位与环境变量（不进 Codex/Cursor 导出包）。
type HostUI struct {
	Commands       []CommandContribution
	Env            plugincontract.EnvContribution
	Settings       plugincontract.SettingsForm
	SessionFields  []SessionFieldContribution
	Views          []ViewContribution
	Overlays       []OverlayContribution
	ChannelSlots   plugincontract.ChannelSlotsContribution
	WakeSlots      plugincontract.WakeSlotsContribution
	LlmSlots       plugincontract.LlmSlotsContribution
	WorkspaceSlots plugincontract.WorkspaceSlotsContribution
	On             []plugincontract.Subscription
	// EnvSchema 是 env.schema 指向的 JSON Schema 文档；EnvKeys 是其 properties 的键（升序），即本插件持有的环境变量。
	EnvSchema map[string]any
	EnvKeys   []string
}

// EnvProp 本插件 env.schema 里某个键的 schema；键不归本插件时返回 nil。
func (u HostUI) EnvProp(key string) map[string]any {
	props, _ := u.EnvSchema["properties"].(map[string]any)
	prop, _ := props[key].(map[string]any)
	return prop
}

// loadHostUI 解析包根 ui.json（按契约校验）与它引用的 env.schema；包里没有 ui.json 时为空。
func loadHostUI(files Files) (HostUI, error) {
	out := HostUI{}
	raw, ok := files[UIRelPath]
	if !ok {
		return out, nil
	}
	if err := plugincontract.ValidateUIJSON(raw); err != nil {
		return HostUI{}, err
	}
	var doc plugincontract.UI
	if err := json.Unmarshal(raw, &doc); err != nil {
		return HostUI{}, fmt.Errorf("解析 ui.json: %w", err)
	}
	out.Commands = doc.Commands
	out.Env = doc.Env
	out.Settings = doc.Settings
	out.SessionFields = doc.SessionFields
	out.Views = doc.Views
	out.Overlays = doc.Overlays
	out.ChannelSlots = doc.ChannelSlots
	out.WakeSlots = doc.WakeSlots
	out.LlmSlots = doc.LlmSlots
	out.WorkspaceSlots = doc.WorkspaceSlots
	out.On = doc.On
	if out.Env.Schema == "" {
		if len(out.Settings.Keys) > 0 {
			return HostUI{}, fmt.Errorf("ui.json settings 须配合 env.schema 声明")
		}
		return out, nil
	}
	if err := loadEnvSchema(files, &out); err != nil {
		return HostUI{}, err
	}
	return out, nil
}

// loadEnvSchema 读 env.schema：须是 properties 为对象的 JSON Schema，每个键符合环境变量名格式。
func loadEnvSchema(files Files, out *HostUI) error {
	rel, err := relPath(out.Env.Schema)
	if err != nil {
		return fmt.Errorf("env.schema: %w", err)
	}
	raw, ok := files[rel]
	if !ok {
		return fmt.Errorf("缺少 env.schema %s", rel)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("解析 env.schema: %w", err)
	}
	props, ok := doc["properties"].(map[string]any)
	if !ok || len(props) == 0 {
		return fmt.Errorf("env.schema 须声明 properties")
	}
	keys := make([]string, 0, len(props))
	for key, prop := range props {
		if !envKeyPattern.MatchString(key) {
			return fmt.Errorf("env.schema 的键 %s 不是环境变量名（大写字母、数字、下划线，字母开头）", key)
		}
		if _, ok := prop.(map[string]any); !ok {
			return fmt.Errorf("env.schema 的键 %s 须是对象", key)
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range out.Settings.Keys {
		if _, ok := props[string(key)]; !ok {
			return fmt.Errorf("settings.keys 的 %s 须在 env.schema 里声明", key)
		}
	}
	out.EnvSchema = doc
	out.EnvKeys = keys
	return nil
}
