package agentloop

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"autoai/agent/internal/agentloop/tools"
	"autoai/agent/internal/desktop"
)

func restorePostCompact(ctx context.Context, desk desktop.Executor, files []tools.ReadFileEntry, preserved []Message) []Message {
	if len(files) == 0 || desk == nil {
		return nil
	}
	preservedPaths := collectReadToolFilePaths(preserved)
	var b strings.Builder
	b.WriteString("Restored after compact (recently read files still current):\n")
	used := 0
	n := 0
	for _, f := range files {
		if f.Path == "" || shouldExcludeFromPostCompactRestore(f.Path) {
			continue
		}
		if _, ok := preservedPaths[filepath.Clean(f.Path)]; ok {
			continue
		}
		raw, _, err := desk.Read(ctx, f.Path)
		if err != nil {
			continue
		}
		text := truncateToTokens(string(raw), tools.PostCompactMaxTokensPerFile)
		cost := roughTokenCount(text)
		if used+cost > tools.PostCompactTokenBudget {
			continue
		}
		fmt.Fprintf(&b, "\n# %s\n%s\n", f.Path, text)
		used += cost
		n++
		if n >= tools.PostCompactMaxFiles {
			break
		}
	}
	if n == 0 {
		return nil
	}
	return []Message{newUserTextMessage(b.String())}
}

func collectReadToolFilePaths(messages []Message) map[string]struct{} {
	stubIDs := map[string]struct{}{}
	for _, m := range messages {
		for _, b := range m.Message.Content {
			if b.Type == "tool_result" && strings.HasPrefix(contentString(b.Content), tools.FileUnchangedStub) {
				stubIDs[b.ToolUseID] = struct{}{}
			}
		}
	}
	paths := map[string]struct{}{}
	for _, m := range messages {
		for _, b := range m.Message.Content {
			if b.Type != "tool_use" || b.Name != "Read" || b.Input == nil {
				continue
			}
			if _, stub := stubIDs[b.ID]; stub {
				continue
			}
			if p, _ := b.Input["file_path"].(string); strings.TrimSpace(p) != "" {
				paths[filepath.Clean(strings.TrimSpace(p))] = struct{}{}
			}
			if p, _ := b.Input["path"].(string); strings.TrimSpace(p) != "" {
				paths[filepath.Clean(strings.TrimSpace(p))] = struct{}{}
			}
		}
	}
	return paths
}

func shouldExcludeFromPostCompactRestore(filename string) bool {
	base := strings.ToLower(filepath.Base(filename))
	switch base {
	case "claude.md", "agent.md", "agents.md", "readme.md", "memory.md":
		return true
	}
	return false
}

func truncateToTokens(content string, maxTokens int) string {
	if roughTokenCount(content) <= maxTokens {
		return content
	}
	charBudget := maxTokens*4 - len(skillTruncationMarker)
	if charBudget < 0 {
		charBudget = maxTokens * 4
	}
	runes := []rune(content)
	if len(runes) > charBudget {
		return string(runes[:charBudget]) + skillTruncationMarker
	}
	return content
}

// restoreInvokedSkills 按技能名去重（保留最新一次），再套 per-skill / total token 预算。
// 返回灌回消息与收敛后的账本（压缩成功后写回 s.invokedSkills）。
func (s *Session) restoreInvokedSkills() (msgs []Message, kept []invokedSkill) {
	if s == nil || len(s.invokedSkills) == 0 {
		return nil, nil
	}
	used := 0
	seen := map[string]struct{}{}
	var parts []string
	for i := len(s.invokedSkills) - 1; i >= 0; i-- {
		sk := s.invokedSkills[i]
		key := strings.ToLower(strings.TrimSpace(sk.Name))
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		body := truncateToTokens(sk.Content, tools.PostCompactMaxTokensPerSkill)
		cost := roughTokenCount(body)
		if used+cost > tools.PostCompactSkillsTokenBudget {
			continue
		}
		seen[key] = struct{}{}
		used += cost
		kept = append(kept, invokedSkill{Name: sk.Name, Path: sk.Path, Content: body})
		parts = append(parts, fmt.Sprintf("# skill %s (%s)\n%s", sk.Name, sk.Path, body))
	}
	if len(parts) == 0 {
		return nil, nil
	}
	// kept 目前是新→旧；账本存旧→新，与 rememberSkill 追加序一致。
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	msg := newUserTextMessage("Restored invoked skills after compact:\n\n" + strings.Join(parts, "\n\n"))
	msg.IsMeta = true
	return []Message{msg}, kept
}

// rememberSkill 按技能名登记：同名更新正文并移到末尾（最近用过），每种技能只留一份。
func (s *Session) rememberSkill(name, path, content string) {
	if s == nil {
		return
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return
	}
	key := strings.ToLower(name)
	for i, sk := range s.invokedSkills {
		if strings.ToLower(strings.TrimSpace(sk.Name)) != key {
			continue
		}
		sk.Name = name
		sk.Path = path
		sk.Content = content
		s.invokedSkills = append(append(s.invokedSkills[:i:i], s.invokedSkills[i+1:]...), sk)
		return
	}
	s.invokedSkills = append(s.invokedSkills, invokedSkill{Name: name, Path: path, Content: content})
}

func contentString(v any) string {
	s, _ := v.(string)
	return s
}

func envTruthy(env map[string]string, key string) bool {
	v := ""
	if env != nil {
		v = strings.TrimSpace(env[key])
	}
	if v == "" {
		v = strings.TrimSpace(os.Getenv(key))
	}
	switch strings.ToLower(v) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func envInt(env map[string]string, key string) int {
	v := ""
	if env != nil {
		v = strings.TrimSpace(env[key])
	}
	if v == "" {
		v = strings.TrimSpace(os.Getenv(key))
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0
	}
	return n
}
