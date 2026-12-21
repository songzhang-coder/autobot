package bots

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"time"

	"autoai/agent/internal/common/store"
	"autoai/agent/internal/kernel"
)

const (
	channelScheduled  = "scheduled"
	defaultWakeAfter  = 6 * time.Hour // 缺省工作闹钟；急件靠插件、工人或用户提前叫醒
	tickInterval      = 2 * time.Second
	wakeBeat          = "wake"
	dreamBeat         = "dream"
	wakeBlockTaskPref = "task:"
)

var (
	errAssistantSleep   = errors.New("session.sleep is for the assistant session")
	errAssistantDuty    = errors.New("session.duty is for the assistant session")
	errAssistantCron    = errors.New("session.cron is for the assistant session")
	errDreamOnAssistant = errors.New("dream runs on the standing dream session")
	errPaused           = errors.New("assistant is paused")
	errBadUntil         = errors.New("until must be RFC3339")
	// ErrNotAssistantSession append/wake 忙回写只认助手本尊。
	ErrNotAssistantSession = errors.New("not an assistant session")
)

// DreamBaseline 做梦长任务的系统提示。步骤在插件唤醒词里；这里只定这条会话的角色。
const DreamBaseline = `You are this assistant's standing dream session. This turn's user message is the agenda: read sessions, then write skills, duty, AGENTS.md, and Notes. Finish when those writes are done. Reply only when the agenda asks for a form.`

// WorkerBaseline 工人会话的系统提示。任务正文由 WakeSession 传入。
const WorkerBaseline = `You are a worker session for this assistant. Carry out the task in this session. Write the conclusion in this session; the assistant reads it with ViewSession.`

const standingWakeText = "继续岗位职责"

// Duty 把岗位职责写回本尊会话的 PROMPT_SESSION_RULES。
// 本尊会话直接写；名下长任务（做梦）写到本尊，不写进长任务自己的环境。
// 正文取 payload.text；旧 Emit 也曾用 payload.duty。空正文直接拒绝，避免误清站立职责。
func (m *Module) Duty(ctx context.Context, user, sessionID string, payload map[string]any) error {
	if m.ctx == nil || m.ctx.Store == nil {
		return errors.New("store is required")
	}
	b, err := m.assistantOfSession(ctx, user, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return errAssistantDuty
	}
	if err != nil {
		return err
	}
	text := ""
	if payload != nil {
		text = strings.TrimSpace(anyString(payload["text"]))
		if text == "" {
			text = strings.TrimSpace(anyString(payload["duty"]))
		}
	}
	if text == "" {
		return errors.New("session.duty text is required")
	}
	return m.writeDuty(ctx, user, b.SessionID, text)
}

// assistantOfSession 本尊会话或名下长任务对应的助手行。都不是则 sql.ErrNoRows。
func (m *Module) assistantOfSession(ctx context.Context, user, sessionID string) (store.Bot, error) {
	b, err := m.ctx.Store.GetBotBySession(ctx, user, sessionID)
	if err == nil {
		return b, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return store.Bot{}, err
	}
	botID, idErr := m.ctx.Store.SessionBotID(ctx, user, sessionID)
	if idErr != nil {
		return store.Bot{}, idErr
	}
	if strings.TrimSpace(botID) == "" {
		return store.Bot{}, sql.ErrNoRows
	}
	return m.ctx.Store.GetBot(ctx, user, botID)
}

// Cron 登记 / 改 / 删站立周期唤醒；立刻写入并重拨 next_wake_at。paused 拒绝。
func (m *Module) Cron(ctx context.Context, user, sessionID string, payload map[string]any) error {
	if m.ctx == nil || m.ctx.Store == nil {
		return errors.New("store is required")
	}
	user, sessionID = strings.TrimSpace(user), strings.TrimSpace(sessionID)
	if user == "" || sessionID == "" {
		return errors.New("session id is required")
	}
	b, err := m.ctx.Store.GetBotBySession(ctx, user, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return errAssistantCron
	}
	if err != nil {
		return err
	}
	if b.Status == store.BotStatusPaused {
		return errPaused
	}
	if m.isBotMigrating(b.ID) {
		return errWorkspaceMigrating
	}
	clear, entry, err := parseCron(payload)
	if err != nil {
		return err
	}
	if clear {
		_, err = m.ctx.Store.ClearBotWakeCron(ctx, user, b.ID)
		return err
	}
	_, err = m.ctx.Store.UpsertBotWakeCron(ctx, user, b.ID, entry)
	return err
}

// AppendWake 有事醒：追加本通道唤醒词块并立刻 kick；不改 next_wake_at（定时闹钟仍由 sleep/cron 管）。
// 忙则块留下，收工 EnsureWake / CommitSleep 见急件再续。paused 拒绝。
func (m *Module) AppendWake(ctx context.Context, user, sessionID, channel, text string) error {
	if m.ctx == nil || m.ctx.Store == nil {
		return errors.New("store is required")
	}
	user, sessionID = strings.TrimSpace(user), strings.TrimSpace(sessionID)
	channel, text = strings.TrimSpace(channel), strings.TrimSpace(text)
	if user == "" || sessionID == "" {
		return errors.New("session id is required")
	}
	if channel == "" {
		return errors.New("channel is required")
	}
	if text == "" {
		return nil
	}
	b, err := m.ctx.Store.GetBotBySession(ctx, user, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotAssistantSession
	}
	if err != nil {
		return err
	}
	if b.Status == store.BotStatusPaused {
		return errPaused
	}
	if m.isBotMigrating(b.ID) {
		return errWorkspaceMigrating
	}
	b, err = m.ctx.Store.AppendBotWakeBlock(ctx, user, b.ID, channel, text, "")
	if err != nil {
		return err
	}
	if beat, ok := m.kickScheduled(ctx, b); ok && beat == wakeBeat {
		m.clearWakeAtIfDue(ctx, b)
	}
	return nil
}

// AllowDream 做梦回合只开在长任务上。本尊会话失败返回。
func (m *Module) AllowDream(ctx context.Context, user, sessionID string) error {
	if m.ctx == nil || m.ctx.Store == nil {
		return errors.New("store is required")
	}
	user, sessionID = strings.TrimSpace(user), strings.TrimSpace(sessionID)
	if user == "" || sessionID == "" {
		return errors.New("session id is required")
	}
	_, err := m.ctx.Store.GetBotBySession(ctx, user, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return errDreamOnAssistant
}

// ReportTask 长任务回合结束后给本尊写 task:<sessionID> 唤醒块并把闹钟拨到现在，与IM入站同一条 tick → ConsumeScheduled 链路。
// 正文带 ViewSession id。kind 为 kernel.TaskReportEnded / TaskReportStopped / TaskReportMaxTurns / TaskReportFailed。
func (m *Module) ReportTask(ctx context.Context, user, sessionID, kind string) error {
	if m.ctx == nil || m.ctx.Store == nil || m.ctx.Runtime == nil {
		return nil
	}
	user, sessionID = strings.TrimSpace(user), strings.TrimSpace(sessionID)
	if user == "" || sessionID == "" {
		return nil
	}
	if _, err := m.ctx.Store.GetBotBySession(ctx, user, sessionID); err == nil {
		return nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	botID, err := m.ctx.Store.SessionBotID(ctx, user, sessionID)
	if err != nil || botID == "" {
		return err
	}
	b, err := m.ctx.Store.GetBot(ctx, user, botID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	}
	main := strings.TrimSpace(b.SessionID)
	if main == "" || main == sessionID {
		return nil
	}
	if err := m.AllowWake(ctx, user, main); err != nil {
		slog.Info("assistant task report skipped", "sessionId", sessionID, "err", err)
		return nil
	}
	title := ""
	if rows, err := m.ctx.Store.ListSessionSummariesByIDs(ctx, user, []string{sessionID}); err == nil {
		if row, ok := rows[sessionID]; ok {
			title = strings.TrimSpace(row.Title)
			if title == "" {
				title = strings.TrimSpace(row.FirstPrompt)
			}
		}
	}
	text := taskReportWakeText(kind, sessionID, title)
	// 同一长任务的后一次回报覆盖前一次（结束→停止/轮次上限），不按行累加。
	mainBot, err := m.ctx.Store.ReplaceBotWakeBlock(ctx, user, b.ID, wakeBlockTaskPref+sessionID, text, "")
	if err != nil {
		return err
	}
	if beat, ok := m.kickScheduled(ctx, mainBot); ok && beat == wakeBeat {
		m.clearWakeAtIfDue(ctx, mainBot)
	}
	slog.Info("assistant task report", "sessionId", sessionID, "main", main, "kind", kind)
	return nil
}

// MaybeCompress bot 本尊策略：wake 回合结束且占用达到门闩时，交给压缩模块。
// 不区分 Cursor / AgentLoop；基座适配在 CompressSessionContext 内部。
func (m *Module) MaybeCompress(ctx context.Context, user, sessionID string, used int, beat string) error {
	if m.ctx == nil || m.ctx.Runtime == nil || m.ctx.Store == nil {
		return nil
	}
	beat = strings.TrimSpace(beat)
	if beat != wakeBeat {
		return nil
	}
	if _, err := m.ctx.Store.GetBotBySession(ctx, user, sessionID); err != nil {
		return nil
	}
	if used < kernel.CompactTriggerTokens(kernel.CompactBot) {
		return nil
	}
	return m.ctx.Runtime.CompressSessionContext(ctx, user, sessionID, used)
}

// AllowWake paused / 迁移中的助手拒绝自主入队。
func (m *Module) AllowWake(ctx context.Context, user, sessionID string) error {
	if m.ctx == nil || m.ctx.Store == nil {
		return errors.New("store is required")
	}
	b, err := m.ctx.Store.GetBotBySession(ctx, user, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if b.Status == store.BotStatusPaused {
		return errPaused
	}
	if m.isBotMigrating(b.ID) {
		return errWorkspaceMigrating
	}
	m.syncBaseline(ctx, user, sessionID)
	return nil
}

// AllowTurn 迁移中拒绝本尊与长任务开口。
func (m *Module) AllowTurn(ctx context.Context, user, sessionID string) error {
	if m.ctx == nil || m.ctx.Store == nil {
		return nil
	}
	user, sessionID = strings.TrimSpace(user), strings.TrimSpace(sessionID)
	if user == "" || sessionID == "" {
		return nil
	}
	botID, err := m.ctx.Store.SessionBotID(ctx, user, sessionID)
	if err != nil {
		return err
	}
	if botID == "" {
		return nil
	}
	if m.isBotMigrating(botID) {
		return errWorkspaceMigrating
	}
	return nil
}

// SyncBaseline 本尊会话把平台基线写进当前 env；普通会话直接返回。
func (m *Module) SyncBaseline(ctx context.Context, user, sessionID string) error {
	m.syncBaseline(ctx, user, sessionID)
	return nil
}

func (m *Module) syncBaseline(ctx context.Context, user, sessionID string) {
	if m.ctx == nil || m.ctx.Store == nil {
		return
	}
	if _, err := m.ctx.Store.GetBotBySession(ctx, user, sessionID); err != nil {
		return
	}
	if err := m.writeAssistantBaseline(ctx, user, sessionID); err != nil {
		slog.Warn("assistant baseline", "sessionId", sessionID, "err", err)
	}
}
