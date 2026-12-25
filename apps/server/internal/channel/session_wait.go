package channel

import (
	"strings"

	"autoai/agent/internal/common/wsx"
)

// promptWaiter 一次「等目标会话本轮跑完」的登记：轮结束时收走这一轮的最终回答。
type promptWaiter struct {
	// ch 收到结果或错误后只发一次，缓冲 1 让完成方永不阻塞。
	ch chan promptWaitResult
}

// promptWaitResult 等一轮的结果：Text 与 Err 二选一。
type promptWaitResult struct {
	Text string
	Err  string
}

// registerPromptWaiter 登记一个等待者，返回登记本身；调用方取消等待时用 cancelPromptWaiter 摘掉。
func (m *Manager) registerPromptWaiter(sessionID string) *promptWaiter {
	sessionID = NormalizeSessionID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.promptWaiters == nil {
		m.promptWaiters = map[string][]*promptWaiter{}
	}
	w := &promptWaiter{ch: make(chan promptWaitResult, 1)}
	m.promptWaiters[sessionID] = append(m.promptWaiters[sessionID], w)
	return w
}

// cancelPromptWaiter 把还没被轮次收走的等待者摘掉（入队失败或调用方 ctx 已取消时）。
func (m *Manager) cancelPromptWaiter(sessionID string, w *promptWaiter) {
	sessionID = NormalizeSessionID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	list := m.promptWaiters[sessionID]
	for i, cand := range list {
		if cand == w {
			m.promptWaiters[sessionID] = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(m.promptWaiters[sessionID]) == 0 {
		delete(m.promptWaiters, sessionID)
	}
}

// hasPromptWaiter 本会话登记中还有等待者。回合收口时据此跳过给本尊的回报，结果直接给等待者。
func (m *Manager) hasPromptWaiter(sessionID string) bool {
	sessionID = NormalizeSessionID(sessionID)
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.promptWaiters[sessionID]) > 0
}

// recordTurnResult 回合终态信封经过时记下这一轮的最终回答（turn.terminal 的 resultText），
// 供本轮收口时直接交给等待者。
func (m *Manager) recordTurnResult(sessionID string, envelope wsx.Envelope) {
	if envelope.Type != "turn.terminal" {
		return
	}
	data, _ := envelope.Data.(map[string]any)
	text := strings.TrimSpace(stringValue(data["resultText"], ""))
	sessionID = NormalizeSessionID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.turnResults == nil {
		m.turnResults = map[string]string{}
	}
	m.turnResults[sessionID] = text
}

// takeTurnResult 取出并清掉本会话上一轮记下的最终回答。
func (m *Manager) takeTurnResult(sessionID string) string {
	sessionID = NormalizeSessionID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	text := m.turnResults[sessionID]
	delete(m.turnResults, sessionID)
	return text
}

// completePromptWaiter 给本会话最老的等待者送本轮结果并摘掉它。
// cause 非空表示本轮没跑成（停机、被停、启动失败），直接把原因送过去；
// 为空时送回合终态里带出的最终回答。
func (m *Manager) completePromptWaiter(sessionID, cause string) {
	sessionID = NormalizeSessionID(sessionID)
	text := m.takeTurnResult(sessionID)
	m.mu.Lock()
	list := m.promptWaiters[sessionID]
	if len(list) == 0 {
		m.mu.Unlock()
		return
	}
	w := list[0]
	if len(list) == 1 {
		delete(m.promptWaiters, sessionID)
	} else {
		m.promptWaiters[sessionID] = list[1:]
	}
	m.mu.Unlock()

	if cause = strings.TrimSpace(cause); cause != "" {
		w.ch <- promptWaitResult{Err: cause}
		return
	}
	if text == "" {
		w.ch <- promptWaitResult{Err: "that turn produced no assistant text"}
		return
	}
	w.ch <- promptWaitResult{Text: text}
}
