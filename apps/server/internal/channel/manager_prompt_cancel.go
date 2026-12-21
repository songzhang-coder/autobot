package channel

import (
	"context"
	"log/slog"
)

// registerPromptCancel 登记当前会话 CallStream 的取消函数，供 abort 控制面立刻打断。
func (m *Manager) registerPromptCancel(sessionID string, cancel context.CancelFunc) {
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" || cancel == nil {
		return
	}
	m.mu.Lock()
	m.promptCancels[sessionID] = cancel
	delete(m.askEndedTurn, sessionID)
	m.mu.Unlock()
	m.kickSteerPump(sessionID)
}

// unregisterPromptCancel 在 CallStream 结束后移除取消登记，避免误伤下一轮 prompt。
func (m *Manager) unregisterPromptCancel(sessionID string) {
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.promptCancels, sessionID)
}

// cancelActivePrompt 取消当前会话正在进行的 CallStream。
// TS / 超时路径可能 Kill；Cursor ACP 在 CallStream 内软等待 cancel 收口，默认不杀进程。
func (m *Manager) cancelActivePrompt(sessionID string, reason string) {
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" {
		return
	}
	m.mu.Lock()
	cancel := m.promptCancels[sessionID]
	m.mu.Unlock()
	be := m.backendForSession(sessionID)
	proto := ""
	if be != nil {
		proto = be.Protocol()
	}
	slog.Warn("cancelActivePrompt",
		"sessionId", sessionID,
		"reason", reason,
		"hadCancel", cancel != nil,
		"backend", proto,
		"via", callerFunc(1),
	)
	if cancel != nil {
		cancel()
	}
}
