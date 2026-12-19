package channel

import (
	"context"
	"strings"
	"time"

	"autoai/agent/internal/common/wsx"
	"autoai/agent/internal/kernel"

	"github.com/google/uuid"
)

// Cursor ACP 多数版本不上报 usage_update：占用按本回合文本增量估算；
// 回落只发生在产品真压（MaybeCompress /compact → resetACPContextUsage）。
// 圆环上限与本尊压缩门闩一致：kernel.BotCompactTokens。

// acpSessionUsageState 累计 Cursor ACP 会话的估算 token 与实测耗时。
// inputTokens/outputTokens 是会话流入总量（只增，供用量趋势）；
// contextUsedTokens 是当前上下文占用（真压后归零，供占用率展示）。
type acpSessionUsageState struct {
	inputTokens      int
	outputTokens     int
	activeDurationMs int
	apiDurationMs    int
	toolDurationMs   int
	// contextUsedTokens 当前上下文占用；settledTokens 上次结算时的累计流入量。
	contextUsedTokens int
	settledTokens     int
}

// seedUsage 来自 DB 解析的 sessionUsage；仅在本进程尚未累计过时灌入，避免与落库权威分叉。
func (m *Manager) beginACPPrompt(sessionID string, seedUsage map[string]any) {
	if m == nil {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stopACPToolProgressTickerLocked(sessionID)
	ts := m.turnState(sessionID)
	ts.TerminalEmitted = false
	ts.PromptStartedAt = time.Now()
	delete(m.promptAssistantText, sessionID)
	ts.ActiveTools = make(map[string]*acpActiveTool)
	ts.TurnToolDurationMs = 0
	ts.PromptModelTurns = 0
	ts.MaxTurnsHit = false
	ts.CompactContinueHit = false
	ts.PromptBeat = ""
	ts.ChannelReplyOK = false
	ts.SteerReplayText = ""
	ts.SteerSeenModel = false
	st := m.ensureACPUsageStateLocked(sessionID)
	if st.inputTokens == 0 && st.outputTokens == 0 && st.activeDurationMs == 0 {
		seedACPUsageStateLocked(st, seedUsage)
	}
}

// addACPUsageText 按字符估算把文本计入 input/output token（与仓内 chars/4 口径一致）。
func (m *Manager) addACPUsageText(sessionID string, text string, asOutput bool) {
	if asOutput {
		m.addACPUsageTokens(sessionID, 0, estimateACPTokens(text))
		return
	}
	m.addACPUsageTokens(sessionID, estimateACPTokens(text), 0)
}

// addACPUsageTokens 累加会话估算 input/output token。
func (m *Manager) addACPUsageTokens(sessionID string, inputDelta, outputDelta int) {
	if m == nil {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" || (inputDelta <= 0 && outputDelta <= 0) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.ensureACPUsageStateLocked(sessionID)
	if inputDelta > 0 {
		st.inputTokens += inputDelta
	}
	if outputDelta > 0 {
		st.outputTokens += outputDelta
	}
}

// acpSessionUsageSnapshot 返回当前累计 sessionUsage（不结算本轮耗时）。
func (m *Manager) acpSessionUsageSnapshot(sessionID string) map[string]any {
	if m == nil {
		return nil
	}
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return snapshotACPSessionUsage(m.acpSessionUsage[sessionID])
}

// commitACPPromptUsage 结算本轮墙钟耗时，返回会话累计 sessionUsage 快照。
func (m *Manager) commitACPPromptUsage(sessionID string) map[string]any {
	if m == nil {
		return nil
	}
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.ensureACPUsageStateLocked(sessionID)
	ts := m.turnStreams[sessionID]
	if ts != nil && !ts.PromptStartedAt.IsZero() {
		elapsed := int(time.Since(ts.PromptStartedAt).Milliseconds())
		if elapsed < 0 {
			elapsed = 0
		}
		turnToolMs := ts.TurnToolDurationMs
		if turnToolMs < 0 {
			turnToolMs = 0
		}
		if turnToolMs > elapsed {
			turnToolMs = elapsed
		}
		st.activeDurationMs += elapsed
		st.apiDurationMs += elapsed - turnToolMs
		ts.PromptStartedAt = time.Time{}
	}
	if ts != nil {
		ts.ActiveTools = nil
		ts.TurnToolDurationMs = 0
	}
	m.stopACPToolProgressTickerLocked(sessionID)
	settleACPContextUsageLocked(st)
	return snapshotACPSessionUsage(st)
}

// takeMaxTurnsHit 取出并清除本回合 max_turns 熔断标记。
func (m *Manager) takeMaxTurnsHit(sessionID string) bool {
	if m == nil {
		return false
	}
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ts := m.turnStreams[sessionID]
	if ts == nil || !ts.MaxTurnsHit {
		return false
	}
	ts.MaxTurnsHit = false
	return true
}

const taskReportSkip = "skip"

// takeCompactContinueHit 取出满轮次压缩续跑标记。
func (m *Manager) takeCompactContinueHit(sessionID string) bool {
	if m == nil {
		return false
	}
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ts := m.turnStreams[sessionID]
	if ts == nil || !ts.CompactContinueHit {
		return false
	}
	ts.CompactContinueHit = false
	return true
}

func (m *Manager) peekCompactContinueHit(sessionID string) bool {
	if m == nil {
		return false
	}
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ts := m.turnStreams[sessionID]
	return ts != nil && ts.CompactContinueHit
}

func (m *Manager) armCompactContinue(sessionID string) {
	if m == nil {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.turnState(sessionID).CompactContinueArmed = true
}

func (m *Manager) takeCompactContinueArmed(sessionID string) bool {
	if m == nil {
		return false
	}
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ts := m.turnStreams[sessionID]
	if ts == nil || !ts.CompactContinueArmed {
		return false
	}
	ts.CompactContinueArmed = false
	return true
}

func (m *Manager) setTaskReportKind(sessionID, kind string) {
	if m == nil {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.turnState(sessionID).TaskReportKind = strings.TrimSpace(kind)
}

func (m *Manager) takeTaskReportKind(sessionID string) string {
	if m == nil {
		return ""
	}
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ts := m.turnStreams[sessionID]
	if ts == nil {
		return ""
	}
	kind := ts.TaskReportKind
	ts.TaskReportKind = ""
	return kind
}

// finalizeCursorACPPrompt 在 CallStream 返回后收口：已有 terminal 则只保证耗时已结算；否则补发终态带上用量。
func (m *Manager) finalizeCursorACPPrompt(sessionID, userID string, callErr error) {
	if m == nil {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" {
		return
	}
	m.sealOrphanACPTools(sessionID, userID)
	if m.hasPromptTurnTerminal(sessionID) {
		_ = m.commitACPPromptUsage(sessionID)
		m.speakMissingReplyIfNeeded(sessionID, userID)
		m.replayUnconsumedSteer(sessionID, userID)
		return
	}
	usage := m.commitACPPromptUsage(sessionID)
	status := "resolved"
	reason := ""
	if m.takeMaxTurnsHit(sessionID) {
		status = "failed"
		reason = "max_turns"
		m.setTaskReportKind(sessionID, kernel.TaskReportMaxTurns)
	} else if callErr != nil {
		if isUserPromptCancel(callErr) {
			status = "canceled"
			if m.takeAskEndedTurn(sessionID) {
				status = "resolved"
				m.setTaskReportKind(sessionID, taskReportSkip)
			} else if m.peekCompactContinueHit(sessionID) {
				status = "resolved"
				reason = "compact_continue"
			}
		} else {
			status = "failed"
			reason = callErr.Error()
		}
	}
	if status == "resolved" {
		m.speakMissingReplyIfNeeded(sessionID, userID)
	}
	m.replayUnconsumedSteer(sessionID, userID)
	data := map[string]any{"status": status}
	if reason != "" {
		data["reason"] = reason
	}
	if usage != nil {
		data["sessionUsage"] = usage
	}
	terminalData := m.normalizeTurnTerminal(sessionID, data)
	envelope := wsx.Envelope{
		ProtocolVersion: wsx.ProtocolVersion,
		EventID:         uuid.NewString(),
		SessionID:       sessionID,
		RunID:           "main",
		Seq:             m.nextSeq(sessionID),
		Timestamp:       time.Now().UTC(),
		OwnerUserID:     userID,
		Kind:            "terminal",
		Type:            "turn.terminal",
		Data:            terminalData,
	}
	m.projectWorkStatsUsage(sessionID, userID, terminalData)
	m.markPromptTurnTerminal(sessionID)
	_ = m.pushEnvelope(sessionID, envelope)
	meta := map[string]any{}
	if usage != nil {
		meta["sessionUsage"] = usage
	}
	if contextUsage := m.acpContextUsagePayload(sessionID); contextUsage != nil {
		meta["contextUsage"] = contextUsage
	}
	if len(meta) > 0 {
		_ = m.pushEnvelope(sessionID, wsx.NewSnapshot(sessionID, userID, "session.snapshot", meta))
	}
}

const missingReplyText = "这一轮工具跑完了，但我没有通过 Reply 把结论发给你。请再发一句，我接着算完并回复。"

// resetPromptReplyState 新一轮开口时清零 Reply 送达标记，并记下 beat（AgentLoop / Cursor 共用）。
func (m *Manager) resetPromptReplyState(sessionID, beat string) {
	if m == nil {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ts := m.turnState(sessionID)
	ts.PromptBeat = strings.TrimSpace(beat)
	ts.ChannelReplyOK = false
}

// speakMissingReplyIfNeeded 助手本尊、用户开口回合结束仍未 Reply 时，补一条可见说明，避免 IM 空白收口。
func (m *Manager) speakMissingReplyIfNeeded(sessionID, userID string) {
	if m == nil {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	userID = strings.TrimSpace(userID)
	if sessionID == "" || userID == "" {
		return
	}
	m.mu.Lock()
	ts := m.turnStreams[sessionID]
	ok, beat := false, ""
	if ts != nil {
		ok = ts.ChannelReplyOK
		beat = strings.TrimSpace(ts.PromptBeat)
	}
	m.mu.Unlock()
	if ok || beat != "" {
		return
	}
	if !m.sessionIsAssistant(userID, sessionID) {
		return
	}
	m.pushChannelReply(sessionID, userID, map[string]any{
		"kind": "text",
		"text": missingReplyText,
	})
}

func (m *Manager) sessionIsAssistant(userID, sessionID string) bool {
	if m == nil || m.store == nil {
		return false
	}
	_, err := m.store.GetBotBySession(context.Background(), userID, sessionID)
	return err == nil
}

// sessionIsLongTask 助手名下的长任务：挂了 bot_id，且不是本尊会话。
func (m *Manager) sessionIsLongTask(userID, sessionID string) bool {
	if m == nil || m.store == nil || m.sessionIsAssistant(userID, sessionID) {
		return false
	}
	botID, err := m.store.SessionBotID(context.Background(), userID, sessionID)
	return err == nil && strings.TrimSpace(botID) != ""
}

// sealOrphanACPTools 回合收口时给仍未 completed 的 ACP 工具补 cancelled 结果，UI 显示失败而非「已结束」。
func (m *Manager) sealOrphanACPTools(sessionID, userID string) {
	if m == nil {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	userID = strings.TrimSpace(userID)
	snaps := m.snapshotACPActiveTools(sessionID)
	if len(snaps) == 0 {
		return
	}
	for _, snap := range snaps {
		toolCallID := strings.TrimSpace(snap.toolCallID)
		if toolCallID == "" {
			continue
		}
		elapsedMs := m.finishACPTool(sessionID, toolCallID)
		raction, rindex := m.beginOrUpdateACPToolResult(sessionID, toolCallID)
		msg := acpToolResultMessage(toolCallID, "tool call ended without a result", true, elapsedMs)
		itemID := "tool-result:" + toolCallID
		data := map[string]any{
			"itemId": itemID, "index": rindex, "itemKind": "tool_result", "message": msg,
		}
		if raction == "message_added" {
			_ = m.pushEnvelope(sessionID, m.itemEmitBase(sessionID, userID, "", "main", "delta", TypeItemStarted, data))
		}
		_ = m.pushEnvelope(sessionID, m.itemEmitBase(sessionID, userID, "", "main", "delta", TypeItemCompleted, data))
		_ = m.pushEnvelope(sessionID, m.itemEmitBase(sessionID, userID, "", "main", "delta", TypeToolProgress, map[string]any{
			"toolUseId":          toolCallID,
			"toolName":           snap.toolName,
			"elapsedTimeSeconds": elapsedMs / 1000,
			"totalLines":         0,
			"outputTail":         "tool call ended without a result",
		}))
	}
}
