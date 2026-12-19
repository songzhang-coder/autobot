package agentloop

import (
	"strings"
	"unicode/utf8"

	"autoai/agent/internal/agentloop/tools"
)

// truncateToolResultText 把超预算的工具结果截断到 budgetChars 个 rune 并追加截断标记。
// budgetChars<=0 时回落到 defaultBudgetChars；第二个返回值表示是否发生截断。
func truncateToolResultText(text string, budgetChars int) (string, bool) {
	if budgetChars <= 0 {
		budgetChars = defaultBudgetChars
	}
	runes := []rune(text)
	if len(runes) <= budgetChars {
		return text, false
	}
	return string(runes[:budgetChars]) + truncatedToolResultSuffix, true
}

func applyToolResultBudget(messages []Message, budgetChars int) []Message {
	out := make([]Message, len(messages))
	copy(out, messages)
	for i, msg := range out {
		changed := false
		blocks := append([]Block(nil), msg.Message.Content...)
		for j, b := range blocks {
			if b.Type != "tool_result" {
				continue
			}
			text, cut := truncateToolResultText(contentString(b.Content), budgetChars)
			if !cut {
				continue
			}
			b.Content = text
			blocks[j] = b
			changed = true
		}
		if changed {
			msg.Message.Content = blocks
			out[i] = msg
		}
	}
	return out
}

// microcompact 按工具条数清空较早的历史 tool_result，只保留最近若干条。
// changed 为 false 时原样返回。
func microcompact(messages []Message) ([]Message, bool) {
	return microcompactWith(messages, tools.MicrocompactTrigger, tools.MicrocompactKeepRecent)
}

func microcompactWith(messages []Message, trigger, keepN int) ([]Message, bool) {
	if trigger < 1 {
		trigger = tools.MicrocompactTrigger
	}
	if keepN < 1 {
		keepN = tools.MicrocompactKeepRecent
	}
	names := toolUseNames(messages)
	ids := compactableToolIDs(messages)
	if len(ids) < trigger {
		return messages, false
	}
	keepSet := map[string]struct{}{}
	start := len(ids) - keepN
	if start < 0 {
		start = 0
	}
	for _, id := range ids[start:] {
		keepSet[id] = struct{}{}
	}
	out := clearToolResults(messages, names, keepSet)
	for i := range out {
		if !sameToolResults(out[i], messages[i]) {
			return out, true
		}
	}
	return messages, false
}

func sameToolResults(a, b Message) bool {
	if len(a.Message.Content) != len(b.Message.Content) {
		return false
	}
	for i := range a.Message.Content {
		if a.Message.Content[i].Type == "tool_result" && contentString(a.Message.Content[i].Content) != contentString(b.Message.Content[i].Content) {
			return false
		}
	}
	return true
}

func clearToolResults(messages []Message, names map[string]string, keepSet map[string]struct{}) []Message {
	out := make([]Message, len(messages))
	copy(out, messages)
	for i, msg := range out {
		changed := false
		blocks := append([]Block(nil), msg.Message.Content...)
		for j, b := range blocks {
			if b.Type != "tool_result" {
				continue
			}
			if _, keep := keepSet[b.ToolUseID]; keep {
				continue
			}
			if !isCompactableTool(names[b.ToolUseID]) {
				continue
			}
			text := contentString(b.Content)
			if text == clearedToolResultMsg {
				continue
			}
			if utf8.RuneCountInString(text) < 400 {
				continue
			}
			b.Content = clearedToolResultMsg
			b.Images = nil
			blocks[j] = b
			changed = true
		}
		if changed {
			msg.Message.Content = blocks
			out[i] = msg
		}
	}
	return out
}

func compactableToolIDs(messages []Message) []string {
	var ids []string
	for _, m := range messages {
		for _, b := range m.Message.Content {
			if b.Type == "tool_use" && isCompactableTool(b.Name) {
				ids = append(ids, b.ID)
			}
		}
	}
	return ids
}

func isCompactableTool(name string) bool {
	switch name {
	case "Read", "Bash", "Grep", "Glob", "WebSearch", "WebFetch", "Edit", "Write", "NotebookEdit":
		return true
	default:
		return false
	}
}

func toolUseNames(messages []Message) map[string]string {
	names := map[string]string{}
	for _, m := range messages {
		for _, b := range m.Message.Content {
			if b.Type == "tool_use" && b.ID != "" {
				names[b.ID] = b.Name
			}
		}
	}
	return names
}

// forgetClearedReads 在 Read 结果内容被清空或被预算截断后丢弃对应路径的去重记录：
// 否则模型再次读同一路径会拿到 FileUnchangedStub，而它引用的 tool_result 已不在上下文里（或已被截短）。
func (s *Session) forgetClearedReads(messages []Message) {
	if s == nil || s.readFiles == nil {
		return
	}
	names := toolUseNames(messages)
	for _, m := range messages {
		for _, b := range m.Message.Content {
			if b.Type != "tool_result" || b.ToolUseID == "" {
				continue
			}
			if names[b.ToolUseID] != "Read" {
				continue
			}
			text := contentString(b.Content)
			if text != clearedToolResultMsg && !strings.HasSuffix(text, truncatedToolResultSuffix) {
				continue
			}
			s.readFiles.ForgetToolUse(b.ToolUseID)
		}
	}
}
