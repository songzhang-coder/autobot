package channel

func (m *Manager) resetPromptTurnStream(sessionID string) {
	if m == nil {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	m.mu.Lock()
	// TerminalEmitted 保留到下一轮 beginACPPrompt，供 CallStream 返回后判断是否已合成终态。
	// ChannelReplyOK / PromptBeat 也保留到 finalize 的 speakMissingReply：acp.response 先 reset
	// 再收口时，若此处清掉会把已 Reply 的回合误判成空白收口。
	// 助手正文在 promptAssistantText，不跟 turnStreams 一起清。
	prevTerm, replyOK, beat := false, false, ""
	if st := m.turnStreams[sessionID]; st != nil {
		prevTerm = st.TerminalEmitted
		replyOK = st.ChannelReplyOK
		beat = st.PromptBeat
	}
	st := &turnStreamState{
		TerminalEmitted: prevTerm,
		ChannelReplyOK:  replyOK,
		PromptBeat:      beat,
	}
	if m.turnStreams == nil {
		m.turnStreams = map[string]*turnStreamState{}
	}
	m.turnStreams[sessionID] = st
	// acpNextIndex 跨 turn 保留，保证下一轮 message_added 使用新下标。
	m.mu.Unlock()
}

func (m *Manager) clearPromptTurnDelta(sessionID string) {
	if m == nil {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	m.mu.Lock()
	if st := m.turnStreams[sessionID]; st != nil {
		st.HadConversationDelta = false
	}
	m.mu.Unlock()
}

func (m *Manager) markPromptTurnDelta(sessionID string) {
	if m == nil {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	m.mu.Lock()
	m.turnState(sessionID).HadConversationDelta = true
	m.mu.Unlock()
}

func (m *Manager) markPromptTurnTerminal(sessionID string) {
	if m == nil {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	m.mu.Lock()
	m.turnState(sessionID).TerminalEmitted = true
	m.mu.Unlock()
}

func (m *Manager) hasPromptTurnTerminal(sessionID string) bool {
	if m == nil {
		return false
	}
	sessionID = NormalizeSessionID(sessionID)
	m.mu.RLock()
	defer m.mu.RUnlock()
	st := m.turnStreams[sessionID]
	return st != nil && st.TerminalEmitted
}

// normalizeTurnTerminal 防止「无 conversation.delta 的空 resolved」被 UI 当成已成功完成。
// 本轮已出字、已调工具或助手缓冲非空时保留 resolved（Coalescer 收口帧可能尚未 mark delta）。
func (m *Manager) normalizeTurnTerminal(sessionID string, data map[string]any) map[string]any {
	if data == nil {
		data = map[string]any{}
	}
	sessionID = NormalizeSessionID(sessionID)
	m.mu.RLock()
	st := m.turnStreams[sessionID]
	sawWork := false
	if st != nil {
		sawWork = st.HadConversationDelta || st.AssistantStarted || len(st.ToolUseSlot) > 0 || len(st.ToolResultSlot) > 0
	}
	m.mu.RUnlock()
	return emptyTurnTerminalToFailed(data, sawWork)
}
