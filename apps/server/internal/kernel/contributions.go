package kernel

import (
	"sort"
	"strings"

	"autoai/agent/internal/agentloop/plugins"
)

// pluginMeta 贡献快照里每条记录引用的插件信息；pluginId 即插件名。
type pluginMeta struct{ Name, ID, DisplayName, Description string }

// HostContributions 由解析结果组装宿主贡献快照（GET /api/plugins/contributions 与 WS channel.ready 同形）。
func HostContributions(b Bundle) map[string]any {

	var settings []map[string]any
	var commands []map[string]any
	var views []map[string]any
	var overlays []map[string]any
	var channelSlots []map[string]any
	var wakeSlots []map[string]any
	var llmSlots []map[string]any
	var workspaceSlots []map[string]any
	envKeys := make([]string, 0, len(ReservedKeys))
	for key := range ReservedKeys {
		if !modelSecretKey(key) {
			envKeys = append(envKeys, key)
		}
	}
	var pluginNames []string
	loadErrors := make([]LoadError, 0, len(b.Errors))
	loadErrors = append(loadErrors, b.Errors...)

	for _, p := range b.Plugins {
		pkg, ui := p.Package, p.Package.UI
		rec := pluginMeta{Name: p.Name(), ID: p.Name(), DisplayName: pkg.Manifest.DisplayName(), Description: pkg.Manifest.Description}
		pluginNames = append(pluginNames, rec.Name)
		if len(ui.Settings.Keys) == 0 && len(ui.Commands) == 0 && len(ui.EnvKeys) == 0 &&
			len(ui.Views) == 0 && len(ui.Overlays) == 0 &&
			strings.TrimSpace(ui.ChannelSlots.Action) == "" &&
			strings.TrimSpace(ui.WakeSlots.Action) == "" &&
			strings.TrimSpace(ui.LlmSlots.Action) == "" &&
			strings.TrimSpace(ui.WorkspaceSlots.Action) == "" {
			continue
		}
		if len(ui.Settings.Keys) > 0 {
			settings = append(settings, settingsForm(rec, ui))
		}
		for _, c := range ui.Commands {
			id := strings.TrimSpace(c.ID)
			if id == "" {
				id = rec.Name
			}
			insert := strings.TrimSpace(c.InsertText)
			if insert == "" {
				insert = "/" + id + " "
			}
			commands = append(commands, map[string]any{
				"id":          id,
				"plugin":      rec.Name,
				"pluginId":    rec.ID,
				"description": firstNonEmpty(c.Description, rec.Description),
				"insertText":  insert,
			})
		}
		for _, item := range ui.Views {
			row := map[string]any{
				"id":       item.ID,
				"plugin":   rec.Name,
				"pluginId": rec.ID,
				"title":    firstNonEmpty(item.Title, rec.DisplayName),
				"order":    item.Order,
				"content":  item.Content,
				"grants":   p.Grants,
			}
			if item.Hidden {
				row["hidden"] = true
			}
			if icon := strings.TrimSpace(item.Icon); icon != "" {
				row["icon"] = icon
			}
			if entry := strings.TrimSpace(item.HostEntry); entry != "" {
				row["hostEntry"] = entry
			}
			if len(item.WatchEnvKeys) > 0 {
				row["watchEnvKeys"] = item.WatchEnvKeys
			}
			views = append(views, row)
		}
		for _, item := range ui.Overlays {
			id := strings.TrimSpace(item.ID)
			slot := strings.TrimSpace(item.Slot)
			if id == "" || slot == "" {
				continue
			}
			overlays = append(overlays, map[string]any{
				"id":       id,
				"plugin":   rec.Name,
				"pluginId": rec.ID,
				"title":    firstNonEmpty(item.Title, rec.DisplayName),
				"slot":     slot,
				"order":    item.Order,
				"content":  item.Content,
				"view":     strings.TrimSpace(item.View),
				"grants":   p.Grants,
			})
		}
		if action := strings.TrimSpace(ui.ChannelSlots.Action); action != "" {
			row := map[string]any{
				"plugin":   rec.Name,
				"pluginId": rec.ID,
				"action":   action,
			}
			if view := strings.TrimSpace(ui.ChannelSlots.View); view != "" {
				row["view"] = view
			}
			channelSlots = append(channelSlots, row)
		}
		if action := strings.TrimSpace(ui.WakeSlots.Action); action != "" {
			row := map[string]any{
				"plugin":   rec.Name,
				"pluginId": rec.ID,
				"action":   action,
			}
			if view := strings.TrimSpace(ui.WakeSlots.View); view != "" {
				row["view"] = view
			}
			wakeSlots = append(wakeSlots, row)
		}
		if action := strings.TrimSpace(ui.LlmSlots.Action); action != "" {
			row := map[string]any{
				"plugin":   rec.Name,
				"pluginId": rec.ID,
				"action":   action,
			}
			if view := strings.TrimSpace(ui.LlmSlots.View); view != "" {
				row["view"] = view
			}
			llmSlots = append(llmSlots, row)
		}
		if action := strings.TrimSpace(ui.WorkspaceSlots.Action); action != "" {
			row := map[string]any{
				"plugin":   rec.Name,
				"pluginId": rec.ID,
				"action":   action,
			}
			if view := strings.TrimSpace(ui.WorkspaceSlots.View); view != "" {
				row["view"] = view
			}
			workspaceSlots = append(workspaceSlots, row)
		}
		for _, key := range ui.EnvKeys {
			if b.sessionViewKey(key) {
				envKeys = append(envKeys, key)
			}
		}
	}

	sort.SliceStable(settings, func(i, j int) bool {
		return intOr(settings[i]["order"]) < intOr(settings[j]["order"])
	})
	sort.SliceStable(views, func(i, j int) bool {
		return intOr(views[i]["order"]) < intOr(views[j]["order"])
	})
	sort.SliceStable(overlays, func(i, j int) bool {
		return intOr(overlays[i]["order"]) < intOr(overlays[j]["order"])
	})
	if settings == nil {
		settings = []map[string]any{}
	}
	if commands == nil {
		commands = []map[string]any{}
	}
	if views == nil {
		views = []map[string]any{}
	}
	if overlays == nil {
		overlays = []map[string]any{}
	}
	if channelSlots == nil {
		channelSlots = []map[string]any{}
	}
	if wakeSlots == nil {
		wakeSlots = []map[string]any{}
	}
	if llmSlots == nil {
		llmSlots = []map[string]any{}
	}
	if workspaceSlots == nil {
		workspaceSlots = []map[string]any{}
	}
	if pluginNames == nil {
		pluginNames = []string{}
	}
	sort.Strings(envKeys)
	envVisible := make(map[string][]string, len(b.Plugins))
	for _, p := range b.Plugins {
		visible := []string{}
		for _, key := range envKeys {
			if b.EnvVisible(p.Name(), key) {
				visible = append(visible, key)
			}
		}
		envVisible[p.Name()] = visible
	}

	return map[string]any{
		"bundle":         b.ID,
		"botId":          b.BotID,
		"terminal":       b.Terminal,
		"settings":       settings,
		"commands":       commands,
		"sessionFields":  []map[string]any{}, // 恒空：选择改到各插件 views 页签
		"views":          views,
		"overlays":       overlays,
		"channelSlots":   channelSlots,
		"wakeSlots":      wakeSlots,
		"llmSlots":       llmSlots,
		"workspaceSlots": workspaceSlots,
		"subscriptions":  uiSubscriptions(b),
		"envVisible":     envVisible,
		"plugins":        pluginNames,
		"errors":         loadErrors,
	}
}

// settingsForm 插件设置表单：schemaDoc 是 env.schema 只保留 settings.keys 的副本，
// 标题、说明、排序与分类取 env.schema 顶层的 title、description、x-order、x-category。
func settingsForm(rec pluginMeta, ui plugins.HostUI) map[string]any {
	doc := make(map[string]any, len(ui.EnvSchema))
	for k, v := range ui.EnvSchema {
		doc[k] = v
	}
	props := make(map[string]any, len(ui.Settings.Keys))
	for _, key := range ui.Settings.Keys {
		props[string(key)] = ui.EnvProp(string(key))
	}
	doc["properties"] = props
	title, _ := doc["title"].(string)
	description, _ := doc["description"].(string)
	category, _ := doc["x-category"].(string)
	order := intOr(doc["x-order"])
	if order == 0 {
		order = 50
	}
	return map[string]any{
		"id":          rec.Name + ".settings",
		"plugin":      rec.Name,
		"pluginId":    rec.ID,
		"namespace":   rec.Name,
		"title":       firstNonEmpty(title, rec.DisplayName),
		"category":    firstNonEmpty(category, "插件"),
		"order":       order,
		"description": strings.TrimSpace(description),
		"schemaDoc":   doc,
	}
}

// uiSubscriptions 全部事件订阅（含 when），按事件、order、插件名排序；宿主在没有会话时按它直接执行订阅动作。
func uiSubscriptions(b Bundle) []map[string]any {
	type row struct {
		sub  Subscriber
		when map[string][]string
	}
	var rows []row
	for _, p := range b.Plugins {
		pkg := p.Package
		for _, on := range pkg.UI.On {
			when := map[string][]string{}
			for field, globs := range on.When {
				when[field] = append([]string{}, globs...)
			}
			rows = append(rows, row{sub: Subscriber{
				Event:  on.Event,
				Plugin: pkg.Name,
				Action: on.Action,
				View:   strings.TrimSpace(pkg.Manifest.AutoAI.Runtime.Actions[on.Action].View),
				Title:  firstNonEmpty(on.Title, pkg.Manifest.DisplayName()),
				Order:  on.Order,
			}, when: when})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		a, c := rows[i].sub, rows[j].sub
		if a.Event != c.Event {
			return a.Event < c.Event
		}
		if a.Order != c.Order {
			return a.Order < c.Order
		}
		return a.Plugin < c.Plugin
	})
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		out = append(out, map[string]any{
			"event": r.sub.Event, "plugin": r.sub.Plugin, "action": r.sub.Action,
			"view": r.sub.View, "title": r.sub.Title, "order": r.sub.Order, "when": r.when,
		})
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func intOr(v any) int {
	switch t := v.(type) {
	case int:
		return t
	case float64:
		return int(t)
	default:
		return 0
	}
}
