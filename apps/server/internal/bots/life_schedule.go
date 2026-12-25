package bots

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"time"

	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/store"

	"github.com/google/uuid"
)

// Start 拉起全部 running 助手，并认领到期醒来。
func (m *Module) Start(ctx context.Context) error {
	go m.serveRunningBots(ctx)
	go m.run(ctx)
	return nil
}

// serveRunningBots 网关启动后把每条 running 助手拉起来。
// 暂停的助手不在名单里。工作区尚未连回时隔两秒再拉，直到成功或进程退出。
func (m *Module) serveRunningBots(ctx context.Context) {
	if m.ctx == nil || m.ctx.Store == nil || m.ctx.Runtime == nil {
		return
	}
	pending := map[string]store.Bot{}
	listed := false
	for {
		if ctx.Err() != nil {
			return
		}
		if !listed {
			rows, err := m.ctx.Store.ListRunningBots(ctx)
			if err != nil {
				slog.Warn("assistant start list", "err", err)
			} else {
				listed = true
				for _, b := range rows {
					pending[b.ID] = b
				}
			}
		}
		for id, b := range pending {
			sid := strings.TrimSpace(b.SessionID)
			user := strings.TrimSpace(b.OwnerUserID)
			if sid == "" || user == "" {
				delete(pending, id)
				continue
			}
			if err := m.ctx.Runtime.StartRunningBot(ctx, user, sid); err != nil {
				slog.Warn("assistant start", "user", user, "bot", b.ID, "err", err)
				continue
			}
			slog.Info("assistant started", "user", user, "bot", b.ID, "sessionId", sid)
			delete(pending, id)
		}
		if listed && len(pending) == 0 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}

func (m *Module) run(ctx context.Context) {
	if m.ctx == nil || m.ctx.Store == nil || m.ctx.Runtime == nil {
		return
	}
	slog.Info("assistant life started")
	m.tick(ctx)
	t := time.NewTicker(tickInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			slog.Info("assistant life stopped")
			return
		case <-t.C:
			m.tick(ctx)
		}
	}
}

func (m *Module) tick(ctx context.Context) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	rows, err := m.ctx.Store.ListDueBots(ctx, now)
	if err != nil {
		slog.Warn("assistant wake list", "err", err)
		return
	}
	for _, b := range rows {
		if _, ok := m.kickScheduled(ctx, b); !ok {
			continue
		}
		// 投递成功后再清工作钟；未投成则保持到期，下一 tick 再试。
		if _, err := m.ctx.Store.SetBotWakeAt(ctx, b.OwnerUserID, b.ID, ""); err != nil {
			slog.Warn("assistant clear due wake", "botId", b.ID, "err", err)
		}
	}
}

// kickScheduled 空闲则 EnqueuePrompt（channel 内分 BotServe / Cursor）；忙则跳过。
// 成功返回入队 beat；调用方清工作钟。
func (m *Module) kickScheduled(ctx context.Context, b store.Bot) (beat string, ok bool) {
	if m.ctx == nil || m.ctx.Runtime == nil {
		return "", false
	}
	sid := strings.TrimSpace(b.SessionID)
	if sid == "" {
		return "", false
	}
	if m.ctx.Runtime.IsSessionTurnRunning(sid) {
		return "", false
	}
	botID := strings.TrimSpace(b.ID)
	if botID == "" {
		return "", false
	}
	m.wakeMu.Lock()
	if m.waking == nil {
		m.waking = map[string]struct{}{}
	}
	if _, busy := m.waking[botID]; busy {
		m.wakeMu.Unlock()
		return "", false
	}
	m.waking[botID] = struct{}{}
	m.wakeMu.Unlock()
	defer func() {
		m.wakeMu.Lock()
		delete(m.waking, botID)
		m.wakeMu.Unlock()
	}()

	now := time.Now().UTC()
	text, beat := pickScheduled(b, now)
	if beat == "" {
		return "", false
	}
	runID, err := m.ctx.Runtime.EnqueuePrompt(ctx, app.PromptEnqueueRequest{
		UserID:      b.OwnerUserID,
		SessionID:   sid,
		ChannelType: channelScheduled,
		EventID:     uuid.NewString(),
		Text:        text,
		Beat:        beat,
	})
	if err != nil {
		slog.Warn("assistant scheduled enqueue", "sessionId", sid, "beat", beat, "err", err)
		return "", false
	}
	if strings.TrimSpace(runID) == "" {
		return "", false
	}
	slog.Info("assistant scheduled", "sessionId", sid, "beat", beat)
	return beat, true
}

// clearWakeAtIfDue 有事踢醒成功后：若工作钟已到期则清掉，避免 tick 再投一枪；未来工作钟不动。
func (m *Module) clearWakeAtIfDue(ctx context.Context, b store.Bot) {
	if m.ctx == nil || m.ctx.Store == nil {
		return
	}
	if !store.WakeAtDue(b.NextWakeAt, time.Now().UTC()) {
		return
	}
	if _, err := m.ctx.Store.SetBotWakeAt(ctx, b.OwnerUserID, b.ID, ""); err != nil {
		slog.Warn("assistant clear due after kick", "botId", b.ID, "err", err)
	}
}

const dueWakeLabel = "到期唤醒："

// dueWakePlan 合并已到期的唤醒焦点：非 assistant 块总是到期；assistant 块与工作钟
// 仅在工作钟已到时带走；本 cron 文案一并并入。返回焦点正文、保留块与工作钟是否到期。
func dueWakePlan(b store.Bot, now time.Time) (focus string, kept map[string]string, workDue bool) {
	workDue = store.WakeAtDue(b.NextWakeAt, now)
	due, kept := store.DueWakeParts(b.WakeText, workDue)
	focus = store.MergeWakeFocus(store.RenderWakeBlocks(due), store.DueCronFocus(b.WakeCron, now))
	return focus, kept, workDue
}

// CarryDueWake 用户开口：把已到期的唤醒词接到正文后，并清掉这些块。
// 非 assistant 块到期；assistant 块与工作钟仅在钟点已到时带走，未到期的承诺跟进留着。
// 本期 cron 文案一并带上；工作钟已到时清掉这次闹钟再按 cron 重拨。
// 非本尊返回 ErrNotAssistantSession，正文原样返回。
func (m *Module) CarryDueWake(ctx context.Context, user, sessionID, userText string) (string, error) {
	if m.ctx == nil || m.ctx.Store == nil {
		return userText, errors.New("store is required")
	}
	user, sessionID = strings.TrimSpace(user), strings.TrimSpace(sessionID)
	if user == "" || sessionID == "" {
		return userText, errors.New("session id is required")
	}
	b, err := m.ctx.Store.GetBotBySession(ctx, user, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return userText, ErrNotAssistantSession
	}
	if err != nil {
		return userText, err
	}
	now := time.Now().UTC()
	focus, kept, workDue := dueWakePlan(b, now)
	if strings.TrimSpace(focus) == "" {
		return userText, nil
	}
	next := b.NextWakeAt
	if workDue {
		next = ""
	}
	if _, err := m.ctx.Store.SetBotWake(ctx, user, b.ID, next, store.EncodeWakeBlocks(kept)); err != nil {
		return userText, err
	}
	if workDue {
		if _, err := m.ctx.Store.ArmBotWakeFromCron(ctx, user, b.ID); err != nil {
			return userText, err
		}
	}
	userText = strings.TrimSpace(userText)
	body := dueWakeLabel + "\n" + focus
	if userText == "" {
		return body, nil
	}
	return userText + "\n\n" + body, nil
}

// ConsumeScheduled 开 wake 回合：合并焦点后清空工作块与工作钟，按 cron 重拨工作钟。
// 非本尊返回 ErrNotAssistantSession。dream 打到本尊返回 errDreamOnAssistant，不改工作钟。
func (m *Module) ConsumeScheduled(ctx context.Context, user, sessionID, channel, promptText, enqueueBeat string) (text, beat string, err error) {
	if m.ctx == nil || m.ctx.Store == nil {
		return "", "", errors.New("store is required")
	}
	user, sessionID = strings.TrimSpace(user), strings.TrimSpace(sessionID)
	channel = strings.TrimSpace(channel)
	enqueueBeat = strings.TrimSpace(enqueueBeat)
	if user == "" || sessionID == "" {
		return "", "", errors.New("session id is required")
	}
	if channel == "" {
		channel = channelScheduled
	}
	b, err := m.ctx.Store.GetBotBySession(ctx, user, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotAssistantSession
	}
	if err != nil {
		return "", "", err
	}
	if enqueueBeat == dreamBeat {
		return "", "", errDreamOnAssistant
	}
	now := time.Now().UTC()
	merged := store.MergeWakeFocus(store.BotWakeFocus(b.WakeText), wakeFocusFromPrompt(promptText))
	merged = store.MergeWakeFocus(merged, store.DueCronFocus(b.WakeCron, now))
	_ = channel
	if _, err := m.ctx.Store.ClearBotWake(ctx, user, b.ID); err != nil {
		return "", "", err
	}
	if _, err := m.ctx.Store.ArmBotWakeFromCron(ctx, user, b.ID); err != nil {
		return "", "", err
	}
	return wakePrompt(merged), wakeBeat, nil
}

// EnsureWake 回合结束补工作钟：急件拨到现在；已有保留；否则拨下一档 cron。
func (m *Module) EnsureWake(ctx context.Context, user, sessionID string) error {
	if m.ctx == nil || m.ctx.Store == nil {
		return nil
	}
	b, err := m.ctx.Store.GetBotBySession(ctx, user, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if hasUrgentWakeBlocks(b.WakeText) {
		_, err = m.ctx.Store.SetBotWakeAt(ctx, user, b.ID, now.Format(time.RFC3339Nano))
		return err
	}
	if strings.TrimSpace(b.NextWakeAt) == "" {
		if until := store.NextCronWakeAt(b.WakeCron, now); until != "" {
			_, err = m.ctx.Store.SetBotWakeAt(ctx, user, b.ID, until)
			return err
		}
	}
	return nil
}
