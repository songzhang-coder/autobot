package channel

import (
	"context"
	"strconv"
	"strings"
	"time"

	"autoai/agent/internal/common/store"
	"autoai/agent/internal/common/wsx"
)

// intFromAny 把 JSON 数字转成非负整数。
func intFromAny(v any) int {
	switch n := v.(type) {
	case int:
		if n < 0 {
			return 0
		}
		return n
	case int64:
		if n < 0 {
			return 0
		}
		return int(n)
	case float64:
		if n < 0 {
			return 0
		}
		return int(n)
	case string:
		i, err := strconv.Atoi(strings.TrimSpace(n))
		if err != nil || i < 0 {
			return 0
		}
		return i
	default:
		return 0
	}
}

type fileChangeLineStat struct {
	Additions int
	Deletions int
}

// sessionFileChangeState 内存中的长任务状态累计（与 DB session_code_changes 同步）。
type sessionFileChangeState struct {
	Paths            []string
	Additions        int
	Deletions        int
	ToolCount        int
	TotalTokens      int
	InputTokens      int
	OutputTokens     int
	ActiveDurationMs int
	// perTool 每个工具调用当前计入的增删行；ACP 多次 update 时按最新值替换。
	perTool map[string]fileChangeLineStat
	// countedTools 已计入次数的工具调用 id。
	countedTools map[string]struct{}
}

// noteACPFileChange 按 Cursor Review 口径记录文件编辑：kind/edit 工具或 content.diff.path。
// 权威在服务端；不依赖前端扫 transcript 工具名。
func (m *Manager) noteACPFileChange(sessionID, userID string, update map[string]any, toolName string) {
	if m == nil || update == nil {
		return
	}
	if !acpIsFileChange(update, toolName) {
		return
	}
	path := acpFileChangePath(update, toolName)
	if path == "" {
		return
	}
	toolKey := strings.TrimSpace(stringValue(update["toolCallId"], ""))
	if toolKey == "" {
		toolKey = strings.TrimSpace(stringValue(update["id"], ""))
	}
	add, del := acpDiffLineStats(update)
	m.noteSessionFileChange(sessionID, userID, path, toolKey, add, del)
}

// noteAgentLoopFileChange 从 AgentLoop item.*（itemKind=tool_use）记工具次数与文件变更。
func (m *Manager) noteAgentLoopFileChange(sessionID, userID string, data map[string]any) {
	if m == nil || data == nil {
		return
	}
	// AgentLoop 出站权威字段是 itemKind=tool_use（由 stage tool_call 映射）。
	if !strings.EqualFold(strings.TrimSpace(stringValue(data["itemKind"], "")), "tool_use") {
		return
	}
	msg, _ := data["message"].(map[string]any)
	if msg == nil {
		return
	}
	inner, _ := msg["message"].(map[string]any)
	if inner == nil {
		return
	}
	content, _ := inner["content"].([]any)
	for _, item := range content {
		block, ok := item.(map[string]any)
		if !ok || stringValue(block["type"], "") != "tool_use" {
			continue
		}
		toolKey := strings.TrimSpace(stringValue(block["id"], ""))
		m.noteSessionToolUse(sessionID, userID, toolKey)
		name := stringValue(block["name"], "")
		input, _ := block["input"].(map[string]any)
		path := toolMutateFilePath(name, input)
		if path == "" {
			continue
		}
		add, del := toolMutateLineStats(name, input)
		m.noteSessionFileChange(sessionID, userID, path, toolKey, add, del)
	}
}

// noteSessionToolUse 工具调用次数 +1（按 tool id 去重），写入落盘快照。
func (m *Manager) noteSessionToolUse(sessionID, userID, toolKey string) {
	sessionID = NormalizeSessionID(sessionID)
	userID = strings.TrimSpace(userID)
	toolKey = strings.TrimSpace(toolKey)
	if m == nil || sessionID == "" || userID == "" {
		return
	}
	if toolKey == "" {
		toolKey = "anon:" + strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	st := m.loadSessionFileChangeState(sessionID, userID)
	if st.countedTools == nil {
		st.countedTools = map[string]struct{}{}
	}
	if _, seen := st.countedTools[toolKey]; seen {
		return
	}
	st.countedTools[toolKey] = struct{}{}
	st.ToolCount++
	m.persistSessionFileChangeState(sessionID, userID, st)
}

// projectWorkStatsUsage 把 turn.terminal / session.meta 的 sessionUsage 写入落盘快照。
func (m *Manager) projectWorkStatsUsage(sessionID, userID string, data map[string]any) {
	if m == nil || data == nil {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	userID = strings.TrimSpace(userID)
	if sessionID == "" || userID == "" {
		return
	}
	raw, _ := data["sessionUsage"].(map[string]any)
	if raw == nil {
		return
	}
	total := intFromAny(raw["totalTokens"])
	inTok := intFromAny(raw["inputTokens"])
	outTok := intFromAny(raw["outputTokens"])
	active := intFromAny(raw["activeDurationMs"])
	if total <= 0 {
		total = inTok + outTok + intFromAny(raw["cacheReadTokens"]) + intFromAny(raw["cacheCreationTokens"])
	}
	if total <= 0 && active <= 0 {
		return
	}
	st := m.loadSessionFileChangeState(sessionID, userID)
	changed := false
	if total > st.TotalTokens {
		st.TotalTokens = total
		changed = true
	}
	if inTok > st.InputTokens {
		st.InputTokens = inTok
		changed = true
	}
	if outTok > st.OutputTokens {
		st.OutputTokens = outTok
		changed = true
	}
	if active > st.ActiveDurationMs {
		st.ActiveDurationMs = active
		changed = true
	}
	if changed {
		m.persistSessionFileChangeState(sessionID, userID, st)
	}
}

// noteSessionFileChange 把路径与增删行并入本会话改动：内存 + DB，并向浏览器推 operatedFiles。
func (m *Manager) noteSessionFileChange(sessionID, userID, path, toolKey string, add, del int) {
	path = strings.TrimSpace(path)
	sessionID = NormalizeSessionID(sessionID)
	userID = strings.TrimSpace(userID)
	toolKey = strings.TrimSpace(toolKey)
	if m == nil || path == "" || sessionID == "" || userID == "" {
		return
	}
	if add < 0 {
		add = 0
	}
	if del < 0 {
		del = 0
	}

	st := m.loadSessionFileChangeState(sessionID, userID)
	pathAdded := false
	for _, existing := range st.Paths {
		if existing == path {
			pathAdded = true
			break
		}
	}
	statsChanged := false
	if toolKey != "" && (add > 0 || del > 0) {
		if st.perTool == nil {
			st.perTool = map[string]fileChangeLineStat{}
		}
		prev := st.perTool[toolKey]
		if add != prev.Additions || del != prev.Deletions {
			st.Additions += add - prev.Additions
			st.Deletions += del - prev.Deletions
			if st.Additions < 0 {
				st.Additions = 0
			}
			if st.Deletions < 0 {
				st.Deletions = 0
			}
			st.perTool[toolKey] = fileChangeLineStat{Additions: add, Deletions: del}
			statsChanged = true
		}
	}
	if !pathAdded {
		st.Paths = append(append([]string{}, st.Paths...), path)
	}
	if !pathAdded || statsChanged {
		m.persistSessionFileChangeState(sessionID, userID, st)
	}
}

// noteSessionFilePath 兼容旧调用：只记路径。
func (m *Manager) noteSessionFilePath(sessionID, userID, path string) {
	m.noteSessionFileChange(sessionID, userID, path, "", 0, 0)
}

func (m *Manager) loadSessionFileChangeState(sessionID, userID string) *sessionFileChangeState {
	m.mu.Lock()
	if m.sessionFileChanges == nil {
		m.sessionFileChanges = map[string]*sessionFileChangeState{}
	}
	if st, ok := m.sessionFileChanges[sessionID]; ok && st != nil {
		m.mu.Unlock()
		return st
	}
	m.mu.Unlock()

	var fromDB store.SessionCodeChanges
	var err error
	if m.store != nil {
		fromDB, err = m.store.GetSessionCodeChanges(context.Background(), userID, sessionID)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.sessionFileChanges == nil {
		m.sessionFileChanges = map[string]*sessionFileChangeState{}
	}
	if st, ok := m.sessionFileChanges[sessionID]; ok && st != nil {
		return st
	}
	st := &sessionFileChangeState{
		Paths:        []string{},
		perTool:      map[string]fileChangeLineStat{},
		countedTools: map[string]struct{}{},
	}
	if err == nil {
		st.Paths = append([]string{}, fromDB.Paths...)
		st.Additions = fromDB.Additions
		st.Deletions = fromDB.Deletions
		st.ToolCount = fromDB.ToolCount
		st.TotalTokens = fromDB.TotalTokens
		st.InputTokens = fromDB.InputTokens
		st.OutputTokens = fromDB.OutputTokens
		st.ActiveDurationMs = fromDB.ActiveDurationMs
	}
	m.sessionFileChanges[sessionID] = st
	// 同步旧字段，供 ListSessionFilePaths 读取。
	if m.sessionFilePaths == nil {
		m.sessionFilePaths = map[string][]string{}
	}
	m.sessionFilePaths[sessionID] = append([]string{}, st.Paths...)
	return st
}

func (m *Manager) persistSessionFileChangeState(sessionID, userID string, st *sessionFileChangeState) {
	if m == nil || st == nil {
		return
	}
	m.mu.Lock()
	if m.sessionFileChanges == nil {
		m.sessionFileChanges = map[string]*sessionFileChangeState{}
	}
	m.sessionFileChanges[sessionID] = st
	if m.sessionFilePaths == nil {
		m.sessionFilePaths = map[string][]string{}
	}
	snapshotPaths := append([]string{}, st.Paths...)
	m.sessionFilePaths[sessionID] = snapshotPaths
	snapshot := store.SessionWorkStats{
		Paths:            snapshotPaths,
		Additions:        st.Additions,
		Deletions:        st.Deletions,
		ToolCount:        st.ToolCount,
		TotalTokens:      st.TotalTokens,
		InputTokens:      st.InputTokens,
		OutputTokens:     st.OutputTokens,
		ActiveDurationMs: st.ActiveDurationMs,
	}
	m.mu.Unlock()

	if m.store != nil {
		_ = m.store.UpsertSessionWorkStats(context.Background(), userID, sessionID, snapshot)
	}
	_ = m.pushEnvelope(sessionID, wsx.NewSnapshot(sessionID, userID, "session.snapshot", map[string]any{
		"operatedFiles": snapshotPaths,
	}))
}

// ListSessionFilePaths 供附着首包读取；优先内存，否则读 DB 并回填缓存。
func (m *Manager) ListSessionFilePaths(ctx context.Context, userID, sessionID string) []string {
	sessionID = NormalizeSessionID(sessionID)
	userID = strings.TrimSpace(userID)
	if m == nil || sessionID == "" || userID == "" {
		return []string{}
	}
	m.mu.RLock()
	if st, ok := m.sessionFileChanges[sessionID]; ok && st != nil {
		out := append([]string{}, st.Paths...)
		m.mu.RUnlock()
		return out
	}
	if paths, ok := m.sessionFilePaths[sessionID]; ok {
		out := append([]string{}, paths...)
		m.mu.RUnlock()
		return out
	}
	m.mu.RUnlock()

	if m.store == nil {
		return []string{}
	}
	fromDB, err := m.store.GetSessionCodeChanges(ctx, userID, sessionID)
	if err != nil {
		return []string{}
	}
	m.mu.Lock()
	if m.sessionFileChanges == nil {
		m.sessionFileChanges = map[string]*sessionFileChangeState{}
	}
	if _, ok := m.sessionFileChanges[sessionID]; !ok {
		m.sessionFileChanges[sessionID] = &sessionFileChangeState{
			Paths:     append([]string{}, fromDB.Paths...),
			Additions: fromDB.Additions,
			Deletions: fromDB.Deletions,
			perTool:   map[string]fileChangeLineStat{},
		}
	}
	if m.sessionFilePaths == nil {
		m.sessionFilePaths = map[string][]string{}
	}
	m.sessionFilePaths[sessionID] = append([]string{}, fromDB.Paths...)
	out := append([]string{}, m.sessionFileChanges[sessionID].Paths...)
	m.mu.Unlock()
	return out
}
