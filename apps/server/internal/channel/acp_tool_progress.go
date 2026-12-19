package channel

import (
	"context"
	"strings"
	"time"

	"autoai/agent/internal/common/wsx"
	"autoai/agent/internal/kernel"

	"github.com/google/uuid"
)

// acpActiveTool 跟踪进行中的 Cursor ACP 工具调用，供耗时展示与 toolDurationMs 拆分。
type acpActiveTool struct {
	startedAt  time.Time
	toolName   string
	outputTail string
}

// markACPToolStarted 记录工具开始时刻，用于拆分 toolDurationMs 与 UI 耗时展示。
// 新工具波（ActiveTools 从空到非空）计一次模型轮次；超过 MaxPromptTurns 则 compact 续跑。
// 返回 true：新建工具或展示名变更，调用方应推 turn.progress executing_tools。
func (m *Manager) markACPToolStarted(sessionID, toolCallID, toolName string) bool {
	if m == nil {
		return false
	}
	sessionID = NormalizeSessionID(sessionID)
	toolCallID = strings.TrimSpace(toolCallID)
	toolName = strings.TrimSpace(toolName)
	if sessionID == "" || toolCallID == "" {
		return false
	}
	if toolName == "" {
		toolName = "Tool"
	}
	hitCompact := false
	announce := false
	m.mu.Lock()
	ts := m.turnState(sessionID)
	if ts.ActiveTools == nil {
		ts.ActiveTools = make(map[string]*acpActiveTool)
	}
	if existing, ok := ts.ActiveTools[toolCallID]; ok && existing != nil {
		next := acpPreferToolName(existing.toolName, toolName)
		announce = next != "" && next != existing.toolName
		existing.toolName = next
		m.mu.Unlock()
		return announce
	}
	if len(ts.ActiveTools) == 0 {
		ts.PromptModelTurns++
		if ts.PromptModelTurns > kernel.MaxPromptTurns {
			ts.CompactContinueHit = true
			hitCompact = true
		}
	}
	ts.ActiveTools[toolCallID] = &acpActiveTool{
		startedAt: time.Now(),
		toolName:  toolName,
	}
	announce = true
	m.mu.Unlock()
	if hitCompact {
		m.cancelActivePrompt(sessionID, "compact_continue")
	}
	return announce
}

// acpActiveToolName 返回进行中工具已记录的展示名。
func (m *Manager) acpActiveToolName(sessionID, toolCallID string) string {
	if m == nil {
		return ""
	}
	sessionID = NormalizeSessionID(sessionID)
	toolCallID = strings.TrimSpace(toolCallID)
	if sessionID == "" || toolCallID == "" {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	ts := m.turnStreams[sessionID]
	if ts == nil || ts.ActiveTools == nil {
		return ""
	}
	tool := ts.ActiveTools[toolCallID]
	if tool == nil {
		return ""
	}
	return strings.TrimSpace(tool.toolName)
}

// updateACPToolProgress 刷新进行中工具的展示名与输出尾（供 1Hz tick 推送）。
func (m *Manager) updateACPToolProgress(sessionID, toolCallID, toolName, outputTail string) {
	if m == nil {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	toolCallID = strings.TrimSpace(toolCallID)
	if sessionID == "" || toolCallID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ts := m.turnStreams[sessionID]
	if ts == nil || ts.ActiveTools == nil {
		return
	}
	tool := ts.ActiveTools[toolCallID]
	if tool == nil {
		return
	}
	if name := strings.TrimSpace(toolName); name != "" {
		tool.toolName = acpPreferToolName(tool.toolName, name)
	}
	tool.outputTail = outputTail
}

// acpToolElapsedSeconds 返回进行中工具的已运行秒数；未知则 0。
func (m *Manager) acpToolElapsedSeconds(sessionID, toolCallID string) int {
	if m == nil {
		return 0
	}
	sessionID = NormalizeSessionID(sessionID)
	toolCallID = strings.TrimSpace(toolCallID)
	if sessionID == "" || toolCallID == "" {
		return 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	ts := m.turnStreams[sessionID]
	if ts == nil || ts.ActiveTools == nil {
		return 0
	}
	tool := ts.ActiveTools[toolCallID]
	if tool == nil || tool.startedAt.IsZero() {
		return 0
	}
	return acpToolElapsedSecondsSince(tool.startedAt, time.Now())
}

// finishACPTool 把单次工具墙钟耗时累加到会话与本轮 toolDurationMs，返回墙钟毫秒供落库与 UI。
func (m *Manager) finishACPTool(sessionID, toolCallID string) int {
	if m == nil {
		return 0
	}
	sessionID = NormalizeSessionID(sessionID)
	toolCallID = strings.TrimSpace(toolCallID)
	if sessionID == "" || toolCallID == "" {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ts := m.turnStreams[sessionID]
	if ts == nil || ts.ActiveTools == nil {
		return 0
	}
	tool, ok := ts.ActiveTools[toolCallID]
	if !ok || tool == nil {
		return 0
	}
	delete(ts.ActiveTools, toolCallID)
	elapsedMs := int(time.Since(tool.startedAt).Milliseconds())
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	st := m.ensureACPUsageStateLocked(sessionID)
	st.toolDurationMs += elapsedMs
	ts.TurnToolDurationMs += elapsedMs
	if len(ts.ActiveTools) == 0 {
		m.stopACPToolProgressTickerLocked(sessionID)
	}
	return elapsedMs
}

// acpToolStartedAtRFC 返回进行中工具的 startedAt（RFC3339Nano）；未知则空串。
func (m *Manager) acpToolStartedAtRFC(sessionID, toolCallID string) string {
	if m == nil {
		return ""
	}
	sessionID = NormalizeSessionID(sessionID)
	toolCallID = strings.TrimSpace(toolCallID)
	if sessionID == "" || toolCallID == "" {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	ts := m.turnStreams[sessionID]
	if ts == nil || ts.ActiveTools == nil {
		return ""
	}
	tool := ts.ActiveTools[toolCallID]
	if tool == nil || tool.startedAt.IsZero() {
		return ""
	}
	return tool.startedAt.UTC().Format(time.RFC3339Nano)
}

// ensureACPToolProgressTicker 为会话启动 1Hz tool.progress 推送（Cursor ACP 无内置 bash 进度）。
func (m *Manager) ensureACPToolProgressTicker(sessionID, userID string) {
	if m == nil {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	userID = strings.TrimSpace(userID)
	if sessionID == "" {
		return
	}
	m.mu.Lock()
	ts := m.turnState(sessionID)
	if ts.ToolTickerCancel != nil {
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	ts.ToolTickerCancel = cancel
	m.mu.Unlock()
	go m.runACPToolProgressTicker(ctx, sessionID, userID)
}

func (m *Manager) stopACPToolProgressTicker(sessionID string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopACPToolProgressTickerLocked(sessionID)
}

func (m *Manager) stopACPToolProgressTickerLocked(sessionID string) {
	ts := m.turnStreams[sessionID]
	if ts == nil || ts.ToolTickerCancel == nil {
		return
	}
	ts.ToolTickerCancel()
	ts.ToolTickerCancel = nil
}

type acpToolProgressSnapshot struct {
	toolCallID string
	toolName   string
	outputTail string
	elapsedSec int
}

func (m *Manager) snapshotACPActiveTools(sessionID string) []acpToolProgressSnapshot {
	if m == nil {
		return nil
	}
	sessionID = NormalizeSessionID(sessionID)
	m.mu.RLock()
	defer m.mu.RUnlock()
	ts := m.turnStreams[sessionID]
	if ts == nil || len(ts.ActiveTools) == 0 {
		return nil
	}
	slots := ts.ActiveTools
	now := time.Now()
	out := make([]acpToolProgressSnapshot, 0, len(slots))
	for id, tool := range slots {
		if tool == nil {
			continue
		}
		sec := acpToolElapsedSecondsSince(tool.startedAt, now)
		name := tool.toolName
		if name == "" {
			name = "Tool"
		}
		out = append(out, acpToolProgressSnapshot{
			toolCallID: id,
			toolName:   name,
			outputTail: tool.outputTail,
			elapsedSec: sec,
		})
	}
	return out
}

func (m *Manager) runACPToolProgressTicker(ctx context.Context, sessionID, userID string) {
	defer m.stopACPToolProgressTicker(sessionID)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			snaps := m.snapshotACPActiveTools(sessionID)
			if len(snaps) == 0 {
				return
			}
			for _, snap := range snaps {
				env := wsx.Envelope{
					ProtocolVersion: wsx.ProtocolVersion,
					EventID:         uuid.NewString(),
					SessionID:       sessionID,
					RunID:           "main",
					Seq:             m.nextSeq(sessionID),
					Timestamp:       time.Now().UTC(),
					OwnerUserID:     userID,
					Kind:            "delta",
					Type:            "tool.progress",
					Data: map[string]any{
						"toolUseId":          snap.toolCallID,
						"toolName":           snap.toolName,
						"elapsedTimeSeconds": snap.elapsedSec,
						"totalLines":         acpOutputLineCount(snap.outputTail),
						"outputTail":         snap.outputTail,
					},
				}
				_ = m.pushEnvelope(sessionID, env)
			}
		}
	}
}

// acpToolElapsedSecondsSince 返回 startedAt 到 now 的整秒耗时；零值或时钟回拨返回 0。
func acpToolElapsedSecondsSince(startedAt, now time.Time) int {
	if startedAt.IsZero() || now.Before(startedAt) {
		return 0
	}
	return int(now.Sub(startedAt).Seconds())
}
