package channel

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"autoai/agent/internal/kernel"
)

// botRuntimeSyncState 一次设置变更的刷新。full 为真时重解析插件并跑 turn.started。
// patch 是尚未写进常驻提示词的会话环境增量（空串表示删除）。
type botRuntimeSyncState struct {
	running bool
	again   bool
	full    bool
	patch   map[string]string
}

// botRuntimeNeedsFullSync 模型服务商或协议变了，常驻运行时要重解析并跑 turn.started。
func botRuntimeNeedsFullSync(changed map[string]string) bool {
	if len(changed) == 0 {
		return false
	}
	_, provider := changed[kernel.KeyModelProviderID]
	_, protocol := changed[kernel.KeyModelProtocol]
	return provider || protocol
}

// SyncBotRuntime 已装插件或用户级模型目录变了：刷新这个 bot 的常驻会话。
func (m *Manager) SyncBotRuntime(ctx context.Context, user, botID string) {
	if m == nil || m.store == nil {
		return
	}
	user, botID = strings.TrimSpace(user), strings.TrimSpace(botID)
	if user == "" || botID == "" {
		return
	}
	bot, err := m.store.GetBot(ctx, user, botID)
	if err != nil || strings.TrimSpace(bot.SessionID) == "" {
		return
	}
	m.kickBotRuntimeSync(user, bot.SessionID, true, nil)
}

// closeSessionBackendIfModelMismatch 设置页改模型后关掉仍按旧协议占着会话的后端（例如 Cursor ACP）。
func (m *Manager) closeSessionBackendIfModelMismatch(ctx context.Context, userID, sessionID string) {
	if m == nil || m.kernel == nil || m.store == nil {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	userID = strings.TrimSpace(userID)
	if sessionID == "" || userID == "" {
		return
	}
	be := m.backendForSession(sessionID)
	if be == nil || !be.Alive() {
		return
	}
	if _, ok := m.botFastEligible(ctx, sessionID, userID); ok {
		if be.Protocol() != backendProtocolBotFast {
			be.Close("model_switch")
		}
		return
	}
	stored, err := m.sessionOverrideEnv(ctx, userID, sessionID)
	if err != nil {
		return
	}
	proto := strings.ToLower(strings.TrimSpace(stored[kernel.KeyModelProtocol]))
	want := backendProtocolLoop
	switch {
	case proto == "cursor":
		want = backendProtocolCursor
	case kernel.IsRealtimeModelProtocol(proto):
		want = backendProtocolBotFast
	}
	if be.Protocol() != want {
		be.Close("model_switch")
	}
}

// kickBotRuntimeSync 常驻 loop 还在时安排一次刷新；模型/协议变更时先关掉与落库不一致的后端。
// 没有 loop 时冷启动会读到已落库的设置。
func (m *Manager) kickBotRuntimeSync(userID, sessionID string, full bool, patch map[string]string) {
	sessionID = NormalizeSessionID(sessionID)
	userID = strings.TrimSpace(userID)
	if m == nil || sessionID == "" || userID == "" {
		return
	}
	if full || botRuntimeNeedsFullSync(patch) {
		m.closeSessionBackendIfModelMismatch(context.Background(), userID, sessionID)
	}
	if m.loopBackend(sessionID) == nil {
		return
	}
	m.mu.Lock()
	if m.botRuntimeSync == nil {
		m.botRuntimeSync = map[string]*botRuntimeSyncState{}
	}
	st := m.botRuntimeSync[sessionID]
	if st == nil {
		st = &botRuntimeSyncState{}
		m.botRuntimeSync[sessionID] = st
	}
	if full {
		st.full = true
	}
	if len(patch) > 0 {
		if st.patch == nil {
			st.patch = map[string]string{}
		}
		for key, value := range patch {
			st.patch[key] = value
		}
	}
	if st.running {
		st.again = true
		m.mu.Unlock()
		return
	}
	st.running = true
	m.mu.Unlock()
	go m.runBotRuntimeSync(userID, sessionID)
}

func (m *Manager) runBotRuntimeSync(userID, sessionID string) {
	for {
		m.mu.Lock()
		st := m.botRuntimeSync[sessionID]
		var full bool
		var patch map[string]string
		if st != nil {
			full = st.full
			patch = st.patch
			st.full = false
			st.patch = nil
			st.again = false
		}
		m.mu.Unlock()
		ctx := context.Background()
		var err error
		if full {
			err = m.syncBotServeRuntime(ctx, userID, sessionID)
		} else {
			err = m.patchBotServeEnv(sessionID, patch)
		}
		if err != nil {
			slog.Warn("bot runtime sync", "sessionId", sessionID, "full", full, "err", err)
		}
		m.mu.Lock()
		st = m.botRuntimeSync[sessionID]
		if st != nil && st.again {
			m.mu.Unlock()
			continue
		}
		if st != nil {
			st.running = false
		}
		m.mu.Unlock()
		return
	}
}

// syncBotServeRuntime 重解析插件、跑 turn.started、把新 Bundle 写进常驻 loop。
func (m *Manager) syncBotServeRuntime(ctx context.Context, userID, sessionID string) error {
	loop := m.loopBackend(sessionID)
	if loop == nil || !loop.Alive() || m.kernel == nil {
		return nil
	}
	env, err := m.sessionOverrideEnv(ctx, userID, sessionID)
	if err != nil {
		return err
	}
	bundle, err := m.kernel.ResolveSession(ctx, userID, sessionID, env)
	if err != nil {
		return err
	}
	m.rememberBotBundle(sessionID, bundle)
	env, err = m.runTurnStarted(ctx, userID, sessionID, bundle, env)
	if err != nil {
		return err
	}
	return m.refreshBotServeRuntime(ctx, userID, sessionID, bundle, env)
}

// rememberBotBundle 设置同步得到新插件集后，下一句用户开口用这份缓存。
func (m *Manager) rememberBotBundle(sessionID string, bundle kernel.Bundle) {
	if m == nil {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	m.mu.RLock()
	bs := m.botServers[sessionID]
	m.mu.RUnlock()
	if bs == nil {
		return
	}
	bs.bundle.Store(botBundleSlot{bundle: bundle})
}

// cachedBotBundle 常驻 loop 上一次解析的插件集。
func (m *Manager) cachedBotBundle(sessionID string) (kernel.Bundle, bool) {
	if m == nil {
		return kernel.Bundle{}, false
	}
	sessionID = NormalizeSessionID(sessionID)
	m.mu.RLock()
	bs := m.botServers[sessionID]
	m.mu.RUnlock()
	if bs == nil {
		return kernel.Bundle{}, false
	}
	slot, ok := bs.bundle.Load().(botBundleSlot)
	if !ok {
		return kernel.Bundle{}, false
	}
	return slot.bundle, true
}

// noteUserSpoke 用户开口。常驻已有插件集时只投递其中的 session.user_message 订阅，不重解析。
// 订阅放在后台，用户消息回显不等它。没有常驻缓存时仍走一次解析。
func (m *Manager) noteUserSpoke(ctx context.Context, user, sessionID, text, beat string) {
	if m == nil {
		return
	}
	payload := map[string]any{"text": text}
	if strings.TrimSpace(beat) != "" {
		payload["beat"] = beat
	}
	if bundle, ok := m.cachedBotBundle(sessionID); ok {
		subs := bundle.Subscribers(kernel.EventSessionUserMessage, payload)
		if len(subs) == 0 {
			return
		}
		go func() {
			runCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			if err := m.deliverSubscribers(runCtx, user, sessionID, kernel.EventSessionUserMessage, bundle, payload, false); err != nil {
				slog.Warn("user message subscriber", "sessionId", sessionID, "err", err)
			}
		}()
		return
	}
	_ = m.runLifecycle(ctx, user, sessionID, kernel.EventSessionUserMessage, payload, false)
}

// patchBotServeEnv 会话环境变了、插件集没变：把增量写进常驻提示词。
func (m *Manager) patchBotServeEnv(sessionID string, patch map[string]string) error {
	loop := m.loopBackend(sessionID)
	if loop == nil || !loop.Alive() || len(patch) == 0 {
		return nil
	}
	return loop.sess.MergeRuntimeEnv(patch)
}
