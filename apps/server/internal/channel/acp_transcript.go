package channel

import (
	"context"
	"strings"

	"autoai/agent/internal/common/wsx"
	"autoai/agent/internal/runner"

	"github.com/google/uuid"
)

// acpTranscriptItemData 统一 ACP 时间线 item.delta 的字段集合。
// 前端按 itemId/index/itemKind/message 渲染，抽到独立文件后由单测守住不再漂移。
func acpTranscriptItemData(itemKind, itemID string, index int, message map[string]any) map[string]any {
	return map[string]any{
		"itemId":   itemID,
		"index":    index,
		"itemKind": itemKind,
		"message":  message,
	}
}

// seedACPNextIndex 抬高 ACP 展示下标下限；只升不降，保证跨 turn / 重启后不回写旧槽。
func (m *Manager) seedACPNextIndex(sessionID string, nextIndex int) {
	if m == nil || nextIndex <= 0 {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.acpNextIndex == nil {
		m.acpNextIndex = make(map[string]int)
	}
	if m.acpNextIndex[sessionID] < nextIndex {
		m.acpNextIndex[sessionID] = nextIndex
	}
}

// seedACPTranscriptFromSnapshot 按快照续写 ACP 展示下标。
// 冷启（内存下标为 0）时再与库内最大 item.completed+1 取高，避免 agentloop↔cursor 切换撞上旧槽、把墙钟冻在过去。
func (m *Manager) seedACPTranscriptFromSnapshot(ctx context.Context, sessionID string, snap runner.RuntimeConfigSnapshot) {
	if m == nil {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" {
		return
	}
	next := snapshotDisplayNextIndex(snap)
	m.mu.RLock()
	cur := 0
	if m.acpNextIndex != nil {
		cur = m.acpNextIndex[sessionID]
	}
	m.mu.RUnlock()
	if cur == 0 && m.store != nil {
		if max, err := m.store.MaxMainSessionDeltaIndex(ctx, sessionID); err == nil && max+1 > next {
			next = max + 1
		}
	}
	m.seedACPNextIndex(sessionID, next)
}

// pushACPUserPromptMessage 在 Cursor ACP prompt 开始时写入 user message_added，与助手共用 acpNextIndex。
// beat 非空时是开工、醒来或恢复：delta 带 scheduledTrigger，时间线按这个标题画一行。
func (m *Manager) pushACPUserPromptMessage(sessionID, userID, text, beat string) error {
	if m == nil {
		return nil
	}
	sessionID = NormalizeSessionID(sessionID)
	text = strings.TrimSpace(text)
	beat = strings.TrimSpace(beat)
	if sessionID == "" || (text == "" && beat == "") {
		return nil
	}
	m.mu.Lock()
	m.turnState(sessionID).PromptBeat = beat
	m.mu.Unlock()
	_, index := m.beginACPUserMessage(sessionID)
	m.addACPUsageText(sessionID, text, false)
	itemID := uuid.NewString()
	msg := acpUserPromptMessage(text)
	data := acpTranscriptItemData("user", itemID, index, msg)
	if beat != "" {
		data["scheduledTrigger"] = true
		data["beat"] = beat
	}
	if err := m.pushEnvelope(sessionID, m.itemEmitBase(sessionID, userID, "", "main", "delta", TypeItemStarted, data)); err != nil {
		m.rollbackACPUserMessage(sessionID, index)
		return err
	}
	if err := m.pushEnvelope(sessionID, m.itemEmitBase(sessionID, userID, "", "main", "delta", TypeItemCompleted, data)); err != nil {
		m.rollbackACPUserMessage(sessionID, index)
		return err
	}
	return nil
}

// rollbackACPUserMessage 撤销未落库成功的 user 槽位分配。
func (m *Manager) rollbackACPUserMessage(sessionID string, index int) {
	if m == nil {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.acpNextIndex != nil && m.acpNextIndex[sessionID] == index+1 {
		m.acpNextIndex[sessionID] = index
	}
	if st := m.turnStreams[sessionID]; st != nil {
		st.UserEmitted = false
	}
}

func (m *Manager) hasACPUserEmitted(sessionID string) bool {
	if m == nil {
		return false
	}
	sessionID = NormalizeSessionID(sessionID)
	m.mu.RLock()
	defer m.mu.RUnlock()
	st := m.turnStreams[sessionID]
	return st != nil && st.UserEmitted
}

// beginACPUserMessage 分配 user 槽位并标记本 turn 已发射。
func (m *Manager) beginACPUserMessage(sessionID string) (action string, index int) {
	if m == nil {
		return "message_added", 0
	}
	sessionID = NormalizeSessionID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.acpNextIndex == nil {
		m.acpNextIndex = make(map[string]int)
	}
	st := m.turnState(sessionID)
	index = m.acpNextIndex[sessionID]
	m.acpNextIndex[sessionID] = index + 1
	st.UserEmitted = true
	return "message_added", index
}

func (m *Manager) appendACPAssistantChunkLocked(sessionID, chunk string) string {
	st := m.turnState(sessionID)
	st.AssistantBuf += chunk
	m.rememberPromptAssistantTextLocked(sessionID, st.AssistantBuf)
	return st.AssistantBuf
}

// beginOrUpdateACPAssistant 首片开槽，后续同 turn 累加；返回 first、index、itemId、累积全文。
func (m *Manager) beginOrUpdateACPAssistant(sessionID, chunk string) (first bool, index int, itemID, full string) {
	if m == nil {
		return true, 0, uuid.NewString(), chunk
	}
	sessionID = NormalizeSessionID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	full = m.appendACPAssistantChunkLocked(sessionID, chunk)
	st := m.turnState(sessionID)
	if m.acpNextIndex == nil {
		m.acpNextIndex = make(map[string]int)
	}
	if !st.AssistantStarted {
		index = m.acpNextIndex[sessionID]
		st.AssistantSlot = index
		st.AssistantItemID = uuid.NewString()
		m.acpNextIndex[sessionID] = index + 1
		st.AssistantStarted = true
		return true, index, st.AssistantItemID, full
	}
	return false, st.AssistantSlot, m.acpAssistantItemIDLocked(sessionID), full
}

// takeACPAssistantHeldEnvelope 工具/思考/终态前把未提交正文收口为 item.completed。
func (m *Manager) takeACPAssistantHeldEnvelope(
	sessionID, userID string,
	base func(kind string, eventType string, data any, artifacts any) wsx.Envelope,
) []wsx.Envelope {
	if m == nil {
		return nil
	}
	sessionID = NormalizeSessionID(sessionID)
	m.mu.Lock()
	st := m.turnStreams[sessionID]
	if st == nil || !st.AssistantStarted || st.AssistantBuf == "" {
		m.mu.Unlock()
		return nil
	}
	if st.TextCoalescer != nil {
		_ = st.TextCoalescer.TakePending()
	}
	full := st.AssistantBuf
	index := st.AssistantSlot
	itemID := st.AssistantItemID
	if itemID == "" {
		itemID = uuid.NewString()
		st.AssistantItemID = itemID
	}
	m.mu.Unlock()
	_ = userID
	return []wsx.Envelope{base("delta", TypeItemCompleted, acpTranscriptItemData(
		"assistant", itemID, index, acpTranscriptMessage("assistant", full),
	), nil)}
}

// closeACPAssistantText 结束当前助手文本气泡，使后续 chunk / tool 占用新下标。
func (m *Manager) closeACPAssistantText(sessionID string) {
	if m == nil {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	if st := m.turnStreams[sessionID]; st != nil {
		st.AssistantBuf = ""
		st.AssistantStarted = false
		st.AssistantSlot = 0
		st.AssistantItemID = ""
		st.TextCoalescer = nil
	}
}

func (m *Manager) allocACPIndexLocked(sessionID string) int {
	if m.acpNextIndex == nil {
		m.acpNextIndex = make(map[string]int)
	}
	index := m.acpNextIndex[sessionID]
	m.acpNextIndex[sessionID] = index + 1
	return index
}

func (m *Manager) beginOrUpdateACPToolUse(sessionID, toolCallID string) (action string, index int) {
	sessionID = NormalizeSessionID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.turnState(sessionID)
	if st.ToolUseSlot == nil {
		st.ToolUseSlot = make(map[string]int)
	}
	if existing, ok := st.ToolUseSlot[toolCallID]; ok {
		return "message_updated", existing
	}
	index = m.allocACPIndexLocked(sessionID)
	st.ToolUseSlot[toolCallID] = index
	return "message_added", index
}

func (m *Manager) beginOrUpdateACPToolResult(sessionID, toolCallID string) (action string, index int) {
	sessionID = NormalizeSessionID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.turnState(sessionID)
	if st.ToolResultSlot == nil {
		st.ToolResultSlot = make(map[string]int)
	}
	if existing, ok := st.ToolResultSlot[toolCallID]; ok {
		return "message_updated", existing
	}
	index = m.allocACPIndexLocked(sessionID)
	st.ToolResultSlot[toolCallID] = index
	return "message_added", index
}

func (m *Manager) lookupACPToolUse(sessionID, toolCallID string) (int, bool) {
	if m == nil {
		return 0, false
	}
	sessionID = NormalizeSessionID(sessionID)
	m.mu.RLock()
	defer m.mu.RUnlock()
	st := m.turnStreams[sessionID]
	if st == nil || st.ToolUseSlot == nil {
		return 0, false
	}
	index, ok := st.ToolUseSlot[toolCallID]
	return index, ok
}

func (m *Manager) appendACPThoughtChunk(sessionID, chunk string) string {
	if m == nil {
		return chunk
	}
	sessionID = NormalizeSessionID(sessionID)
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.turnState(sessionID)
	st.ThoughtBuf += chunk
	return st.ThoughtBuf
}
