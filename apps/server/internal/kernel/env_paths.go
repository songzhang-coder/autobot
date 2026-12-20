package kernel

import (
	"strings"

	"autoai/agent/internal/desktop"
)

// 助手级路径与平台布尔会话键（P59-B 从 env.go 拆出，纯函数、无状态）。
// 拆出后 env.go 只保留环境变量内核逻辑，便于单测与复用。

// MemoryTemplate 助手记忆空文件骨架。
const MemoryTemplate = "# Index\n- 偏好 / 纠错 / 项目决策 / 外部入口\n\n# Notes\n"

// normalizeBotID 归一化助手 id：去首尾空白，空串、含路径分隔符或点段时返回空串。
func normalizeBotID(botID string) string {
	id := strings.TrimSpace(botID)
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, `/\`) || strings.Contains(id, "..") {
		return ""
	}
	return id
}

// botWorkspaceRel 助手工作目录相对工作区根的路径（`.autoai/bots/<id>`），非法 id 返回空串。
func botWorkspaceRel(botID string) string {
	id := normalizeBotID(botID)
	if id == "" {
		return ""
	}
	return ".autoai/bots/" + id
}

// MemoryRel 助手记忆相对工作区根的路径。
func MemoryRel(botID string) string {
	base := botWorkspaceRel(botID)
	if base == "" {
		return ""
	}
	return base + "/MEMORY.md"
}

// BotSkillsRel 助手可写技能相对工作区根的路径（Dream 晋升落点，按助手隔离）。
func BotSkillsRel(botID string) string {
	base := botWorkspaceRel(botID)
	if base == "" {
		return ""
	}
	return base + "/skills"
}

// BotAgentsRel 助手站立约定 AGENTS.md（助手根目录 bot-{id}/ 下，按助手隔离）。
func BotAgentsRel(botID string) string {
	home := AssistantCWD(botID)
	if home == "" {
		return ""
	}
	return home + "/AGENTS.md"
}

// AssistantCWD 助手本尊的工作目录名：相对用户工作区的单段名，供 ResolveCWD 使用。
func AssistantCWD(botID string) string {
	id := normalizeBotID(botID)
	if id == "" {
		return ""
	}
	return "bot-" + id
}

// MemoryPath 助手记忆路径：有 workspaceRoot 时拼设备绝对路径，否则返回相对工作区根的 MemoryRel。
func MemoryPath(workspaceRoot, botID string) string {
	rel := MemoryRel(botID)
	if rel == "" {
		return ""
	}
	if root := strings.TrimSpace(workspaceRoot); root != "" {
		return desktop.WorkspacePath(root, rel)
	}
	return rel
}

// BotIDFromMemoryPath 从绝对或相对路径取出助手 id。
func BotIDFromMemoryPath(path string) string {
	path = strings.ReplaceAll(strings.TrimSpace(path), `\`, "/")
	const mark = ".autoai/bots/"
	i := strings.Index(path, mark)
	if i < 0 {
		return ""
	}
	id := strings.TrimSuffix(path[i+len(mark):], "/MEMORY.md")
	id = strings.Trim(id, "/")
	if MemoryRel(id) == "" {
		return ""
	}
	return id
}

// EnvFlag 平台布尔会话键：1 / true / yes 为开。
func EnvFlag(env map[string]string, key string) bool {
	v := strings.ToLower(strings.TrimSpace(env[key]))
	return v == "1" || v == "true" || v == "yes"
}
