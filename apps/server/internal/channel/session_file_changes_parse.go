package channel

import "strings"

// acpIsFileChange 判断是否为文件变更类调用（Cursor：edit/write/delete 或带 diff.path）。
func acpIsFileChange(update map[string]any, toolName string) bool {
	kind := strings.ToLower(strings.TrimSpace(stringValue(update["kind"], "")))
	switch kind {
	case "edit", "write", "delete":
		return true
	}
	switch strings.TrimSpace(toolName) {
	case "Write", "Edit", "Delete", "CreatePlan", "Create Plan":
		return true
	}
	if name := acpUpdateToolName(stringValue(update["name"], "")); name == "Write" || name == "Edit" || name == "Delete" {
		return true
	}
	// content.diff.path 即编辑快照，即使后续 update 把展示名盖成 tool 也算。
	if acpContentPath(update["content"]) != "" {
		return true
	}
	return false
}

// acpFileChangePath 从 ACP update 取变更路径（rawInput / locations / content.diff）。
func acpFileChangePath(update map[string]any, toolName string) string {
	if input, ok := acpToolInput(update).(map[string]any); ok && input != nil {
		if path := toolMutateFilePath(toolName, input); path != "" {
			return path
		}
		if path := strings.TrimSpace(stringValue(input["file_path"], "")); path != "" {
			return path
		}
		if path := strings.TrimSpace(stringValue(input["path"], "")); path != "" {
			return path
		}
		if path := strings.TrimSpace(stringValue(input["planFilePath"], "")); path != "" {
			return path
		}
	}
	if path := acpLocationsPath(update["locations"]); path != "" {
		return path
	}
	return acpContentPath(update["content"])
}

// acpDiffLineStats 从 ACP content.diff 的 oldText/newText 累计增删行。
func acpDiffLineStats(update map[string]any) (additions, deletions int) {
	if update == nil {
		return 0, 0
	}
	return contentDiffLineStats(update["content"])
}

func contentDiffLineStats(value any) (additions, deletions int) {
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			a, d := contentDiffLineStats(item)
			additions += a
			deletions += d
		}
	case map[string]any:
		switch stringValue(typed["type"], "") {
		case "diff":
			oldText, _ := typed["oldText"].(string)
			newText, _ := typed["newText"].(string)
			return countTextLines(newText), countTextLines(oldText)
		case "content":
			return contentDiffLineStats(typed["content"])
		}
	}
	return additions, deletions
}

// toolMutateFilePath 从变更类工具入参取路径。
func toolMutateFilePath(name string, input map[string]any) string {
	if input == nil {
		return ""
	}
	switch strings.TrimSpace(name) {
	case "Write", "Edit", "Delete":
		if path := strings.TrimSpace(stringValue(input["file_path"], "")); path != "" {
			return path
		}
		return strings.TrimSpace(stringValue(input["path"], ""))
	case "CreatePlan", "Create Plan":
		return strings.TrimSpace(stringValue(input["planFilePath"], ""))
	default:
		return ""
	}
}

// toolMutateLineStats 从 Write/Edit 入参估增删行。
func toolMutateLineStats(name string, input map[string]any) (additions, deletions int) {
	if input == nil {
		return 0, 0
	}
	switch strings.TrimSpace(name) {
	case "Edit":
		oldText := stringValue(input["old_string"], "")
		if oldText == "" {
			oldText = stringValue(input["oldText"], "")
		}
		newText := stringValue(input["new_string"], "")
		if newText == "" {
			newText = stringValue(input["newText"], "")
		}
		return countTextLines(newText), countTextLines(oldText)
	case "Write":
		contents := stringValue(input["contents"], "")
		if contents == "" {
			contents = stringValue(input["content"], "")
		}
		return countTextLines(contents), 0
	default:
		return 0, 0
	}
}

// countTextLines 按文本行数计；空串为 0，末行无换行也算一行。
func countTextLines(text string) int {
	if text == "" {
		return 0
	}
	n := strings.Count(text, "\n")
	if !strings.HasSuffix(text, "\n") {
		n++
	}
	return n
}
