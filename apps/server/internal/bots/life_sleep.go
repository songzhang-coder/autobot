package bots

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"autoai/agent/internal/common/store"
)

type pendingSleep struct {
	user    string
	payload map[string]any
}

// takePendingSleep 取出并删除指定会话的暂存 sleep；调用方负责持有 sleepMu。
func takePendingSleep(pending map[string]pendingSleep, sessionID string) (pendingSleep, bool) {
	entry, ok := pending[sessionID]
	if ok {
		delete(pending, sessionID)
	}
	return entry, ok
}

// Sleep 模型设定：覆盖 assistant 唤醒词块并定模型侧闹钟；插件设定块不动。普通会话失败返回。
func (m *Module) Sleep(ctx context.Context, user, sessionID string, payload map[string]any) error {
	if m.ctx == nil || m.ctx.Store == nil {
		return errors.New("store is required")
	}
	b, err := m.ctx.Store.GetBotBySession(ctx, user, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return errAssistantSleep
	}
	if err != nil {
		return err
	}
	until, text, cancel, err := parseSleep(payload)
	if err != nil {
		return err
	}
	m.clearPendingSleep(sessionID)
	if cancel {
		_, err = m.ctx.Store.CancelAssistantWake(ctx, user, b.ID, time.Now().UTC().Add(defaultWakeAfter).Format(time.RFC3339Nano))
		return err
	}
	_, err = m.ctx.Store.ReplaceBotWakeBlock(ctx, user, b.ID, store.WakeBlockAssistant, text, until)
	return err
}

// StageSleep 回合进行中只暂存 sleep；turn 结束后 CommitSleep 再写入，seconds 从提交时刻起算。
// 同回合多次 sleep 后写覆盖暂存（模型块是覆盖语义）。
func (m *Module) StageSleep(ctx context.Context, user, sessionID string, payload map[string]any) error {
	if m.ctx == nil || m.ctx.Store == nil {
		return errors.New("store is required")
	}
	sessionID = strings.TrimSpace(sessionID)
	user = strings.TrimSpace(user)
	if sessionID == "" || user == "" {
		return errors.New("session id is required")
	}
	if _, err := m.ctx.Store.GetBotBySession(ctx, user, sessionID); errors.Is(err, sql.ErrNoRows) {
		return errAssistantSleep
	} else if err != nil {
		return err
	}
	if _, _, _, err := parseSleep(payload); err != nil {
		return err
	}
	cp := map[string]any{}
	for k, v := range payload {
		cp[k] = v
	}
	m.sleepMu.Lock()
	defer m.sleepMu.Unlock()
	if m.pendingSleep == nil {
		m.pendingSleep = map[string]pendingSleep{}
	}
	m.pendingSleep[sessionID] = pendingSleep{user: user, payload: cp}
	return nil
}

// NextPark 收工挂起：下一工作钟与到点应开的 wake。做梦由做梦插件另开长任务。
func (m *Module) NextPark(ctx context.Context, user, sessionID string) (time.Time, string, error) {
	if m.ctx == nil || m.ctx.Store == nil {
		return time.Time{}, "", errors.New("store is required")
	}
	user, sessionID = strings.TrimSpace(user), strings.TrimSpace(sessionID)
	if user == "" || sessionID == "" {
		return time.Time{}, "", errors.New("session id is required")
	}
	b, err := m.ctx.Store.GetBotBySession(ctx, user, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, "", ErrNotAssistantSession
	}
	if err != nil {
		return time.Time{}, "", err
	}
	until, beat := nextPark(b, time.Now().UTC())
	return until, beat, nil
}

// CommitSleep 把本回合暂存的 sleep 写入 bots；无暂存则直接返回。
func (m *Module) CommitSleep(ctx context.Context, user, sessionID string) error {
	sessionID = strings.TrimSpace(sessionID)
	user = strings.TrimSpace(user)
	m.sleepMu.Lock()
	pending, ok := takePendingSleep(m.pendingSleep, sessionID)
	m.sleepMu.Unlock()
	if !ok {
		return nil
	}
	if user == "" {
		user = pending.user
	}
	return m.Sleep(ctx, user, sessionID, pending.payload)
}

func (m *Module) clearPendingSleep(sessionID string) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	m.sleepMu.Lock()
	defer m.sleepMu.Unlock()
	delete(m.pendingSleep, sessionID)
}

// ClearStagedSleep 丢掉本回合暂存的 session.sleep（用户开口打断收工）。
func (m *Module) ClearStagedSleep(sessionID string) {
	m.clearPendingSleep(sessionID)
}
