package channel

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"autoai/agent/internal/agentloop"
	"autoai/agent/internal/bots"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/common/wsx"
	"autoai/agent/internal/kernel"
	"autoai/agent/internal/runner"

	"github.com/google/uuid"
)

// PromptItem 是立刻启动一轮 prompt 的入站项（无持久化队列）。
type PromptItem struct {
	UserID      string
	SessionID   string
	ChannelType string
	EventID     string
	Text        string
	RawPayload  []byte
	Meta        map[string]any
	Beat        string
	// StopGen 续跑入队时记下的停止代数；被停下后这一轮不再开跑。
	StopGen int
}

// errSessionBusy 本会话已有一轮 prompt 在跑；表单超时后续接先等这轮退出再入队。
var errSessionBusy = errors.New("会话正在执行中")

// startPromptItem 立刻启动一轮 prompt。
// 空 Beat = 开口（忙时可 Steer）；Beat=wake = 唤醒（忙则返回 busy，由 startPromptWhenIdle 等闲再开）。
func (m *Manager) startPromptItem(ctx context.Context, item PromptItem) (string, error) {
	sessionID := NormalizeSessionID(item.SessionID)
	if sessionID == "" {
		return "", errors.New("session id is required")
	}
	userID := strings.TrimSpace(item.UserID)
	if userID == "" {
		return "", errors.New("user id is required")
	}
	channelType := strings.TrimSpace(item.ChannelType)
	if channelType == "" {
		return "", errors.New("channel type is required")
	}
	if strings.TrimSpace(item.Beat) == resumeBeat && m.stoppedSince(sessionID, item.StopGen) {
		slog.Info("skip resume after user stop", "sessionId", sessionID)
		return "", nil
	}
	text := item.Text
	if m.life != nil {
		_ = m.life.SyncBaseline(ctx, userID, sessionID)
	}

	beat := strings.TrimSpace(item.Beat)
	if beat == "" {
		text = m.carryDueWake(ctx, userID, sessionID, text)
		if be := m.backendForSession(sessionID); be != nil {
			if err := be.Steer(text); err == nil {
				m.pushChannelIngress(sessionID, userID, text)
				return "", nil
			} else if !errors.Is(err, agentloop.ErrSteerInactive) {
				return "", err
			}
		}
		// 门闩被占（含 backend 尚未挂上）：排队等注入，避免开口入站被丢掉。
		if m.sessionHasActivePromptJob(sessionID) {
			m.enqueueSteer(sessionID, userID, channelType, text)
			m.pushChannelIngress(sessionID, userID, text)
			return "", nil
		}
	}

	if m.isWaitingBackgroundDrain(sessionID) {
		m.preemptBackgroundDrain(sessionID)
		m.waitPromptJobSettled(ctx, sessionID)
	}

	runID := uuid.NewString()
	eventID := strings.TrimSpace(item.EventID)
	if eventID == "" {
		eventID = runID
	}
	meta := map[string]any{}
	for key, value := range item.Meta {
		meta[key] = value
	}
	meta["ingress_source"] = channelType
	meta["workspace_user_id"] = userID
	meta["event_id"] = eventID
	if beat != "" {
		meta["beat"] = beat
	}
	if len(item.RawPayload) > 0 {
		meta["raw_payload"] = string(item.RawPayload)
	}

	if !m.tryBeginPromptJob(sessionID, runID) {
		// 抢门闩失败且无 Beat：再排 Steer，不向 UI 报忙。
		if beat == "" {
			m.enqueueSteer(sessionID, userID, channelType, text)
			m.pushChannelIngress(sessionID, userID, text)
			return "", nil
		}
		return "", errSessionBusy
	}
	if beat == "wake" && m.life != nil {
		refreshed, finalBeat, err := m.life.ConsumeScheduled(ctx, userID, sessionID, channelType, text, beat)
		if err == nil {
			text = refreshed
			if finalBeat != "" {
				beat = finalBeat
				meta["beat"] = finalBeat
			}
		} else if !errors.Is(err, bots.ErrNotAssistantSession) {
			m.endPromptJob(sessionID, runID)
			return "", err
		}
	}
	m.rememberChannel(sessionID, channelType)
	if beat != resumeBeat {
		m.pushQueryProgress(sessionID, userID, "loading_context", "发送中")
		m.resetPromptTurnStream(sessionID)
	}
	go m.runPromptItem(context.Background(), runID, userID, channelType, sessionID, text, meta)
	return runID, nil
}

// startPromptWhenIdle 入队一轮 prompt；门闩被即将结束的一轮占着时等它退出再入队。
// 空 Beat 开口在仍忙时改走 Steer 队列；wake 则等闲再开。
func (m *Manager) startPromptWhenIdle(ctx context.Context, item PromptItem) (string, error) {
	id, err := m.startPromptItem(ctx, item)
	if err == nil || !errors.Is(err, errSessionBusy) {
		return id, err
	}
	m.waitPromptJobSettled(ctx, item.SessionID)
	return m.startPromptItem(ctx, item)
}

func (m *Manager) tryBeginPromptJob(sessionID, runID string) bool {
	sessionID = NormalizeSessionID(sessionID)
	runID = strings.TrimSpace(runID)
	if m == nil || sessionID == "" || runID == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.activePromptJobs == nil {
		m.activePromptJobs = map[string]string{}
	}
	if strings.TrimSpace(m.activePromptJobs[sessionID]) != "" {
		return false
	}
	m.activePromptJobs[sessionID] = runID
	return true
}

func (m *Manager) endPromptJob(sessionID, runID string) {
	sessionID = NormalizeSessionID(sessionID)
	if m == nil || sessionID == "" {
		return
	}
	m.mu.Lock()
	if m.activePromptJobs[sessionID] == runID {
		delete(m.activePromptJobs, sessionID)
	}
	m.mu.Unlock()
	m.kickSteerPump(sessionID)
}

// sessionHasActivePromptJob 当前会话是否已有正在执行的 prompt 工人。
func (m *Manager) sessionHasActivePromptJob(sessionID string) bool {
	sessionID = NormalizeSessionID(sessionID)
	if m == nil || sessionID == "" {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return strings.TrimSpace(m.activePromptJobs[sessionID]) != ""
}

// waitPromptJobSettled 等被停下的 prompt 工人退出（最多 5 秒），避免它在截断之后再写消息。
func (m *Manager) waitPromptJobSettled(ctx context.Context, sessionID string) {
	deadline := time.Now().Add(5 * time.Second)
	for m.sessionHasActivePromptJob(sessionID) && time.Now().Before(deadline) && ctx.Err() == nil {
		time.Sleep(100 * time.Millisecond)
	}
}

// runPromptItem 执行已占用门闩的 prompt；独立 goroutine，避免阻塞入站。
func (m *Manager) runPromptItem(ctx context.Context, runID, userID, channelName, sessionID, text string, meta map[string]any) {
	sessionID = NormalizeSessionID(sessionID)
	resumeDelay := time.Duration(-1)
	compactContinue := false
	itemBeat := metaString(meta, "beat")
	startGen := m.currentUserStopGen(sessionID)
	defer func() {
		if m.life != nil {
			bg := context.Background()
			if err := m.life.CommitSleep(bg, userID, sessionID); err != nil {
				slog.Warn("assistant commit sleep", "sessionId", sessionID, "err", err)
			}
			if err := m.life.EnsureWake(bg, userID, sessionID); err != nil {
				slog.Warn("assistant ensure wake", "sessionId", sessionID, "err", err)
			}
		}
		m.endPromptJob(sessionID, runID)
		if resumeDelay >= 0 {
			m.spawnResumeTurn(sessionID, userID, resumeDelay)
		}
		if compactContinue {
			m.spawnCompactContinue(sessionID, userID)
		}
	}()
	m.markSessionRunning(sessionID, userID)

	if channelName == ingressSourceResume || itemBeat == resumeBeat {
		m.pushQueryProgress(sessionID, userID, "loading_context", "正在恢复")
	} else {
		m.pushQueryProgress(sessionID, userID, "loading_context", "加载会话")
		m.resetPromptTurnStream(sessionID)
	}

	runCtx, cancel := context.WithTimeout(ctx, runner.PromptTimeout())
	defer cancel()
	ingress := ingressFromPromptItem(userID, channelName, sessionID, text, meta)
	ingress.QueueID = runID
	ingress.UserID = userID
	err := m.DispatchIngress(runCtx, ingress)
	if m.stoppedSince(sessionID, startGen) {
		m.markSessionIdle(sessionID, runID)
		m.pushQueryProgress(sessionID, userID, "idle")
		waited := m.hasPromptWaiter(sessionID)
		if waited {
			m.completePromptWaiter(sessionID, "turn stopped")
		}
		if m.life != nil && !waited {
			if err := m.life.ReportTask(context.Background(), userID, sessionID, kernel.TaskReportStopped); err != nil {
				slog.Warn("assistant report stopped task", "sessionId", sessionID, "err", err)
			}
		}
		return
	}
	if m.shuttingDown.Load() {
		if m.hasPromptWaiter(sessionID) {
			m.completePromptWaiter(sessionID, "server shutting down")
		}
		m.markSessionRunning(sessionID, userID)
		return
	}
	if err != nil {
		if delay, ok := m.prepareRecoverableResume(sessionID, err); ok {
			resumeDelay = delay
			if m.hasPromptWaiter(sessionID) {
				m.completePromptWaiter(sessionID, err.Error())
			}
			return
		}
		m.notifyUnexpectedRunnerExit(sessionID, userID, err.Error())
		waited := m.hasPromptWaiter(sessionID)
		if waited {
			m.completePromptWaiter(sessionID, err.Error())
		}
		// 启动前（如 turn.started 插件失败、设备未在线）或运行中出错的回合不会走到 turn.ended，这里补一条失败回报，让父助手醒来告诉用户。
		if m.life != nil && !waited {
			if rerr := m.life.ReportTask(context.Background(), userID, sessionID, kernel.TaskReportFailed); rerr != nil {
				slog.Warn("assistant report failed task", "sessionId", sessionID, "err", rerr)
			}
		}
		return
	}
	m.clearResumeAttempts(sessionID)
	if m.hasPromptWaiter(sessionID) {
		m.completePromptWaiter(sessionID, "")
	}
	if m.takeCompactContinueArmed(sessionID) {
		used := m.sessionContextUsed(sessionID)
		if cerr := m.CompressSessionContext(context.Background(), userID, sessionID, used); cerr != nil {
			slog.Warn("compact continue compress", "sessionId", sessionID, "err", cerr)
		}
		compactContinue = true
	}
	m.markSessionIdle(sessionID, runID)
	// 本轮结束后收成 idle，含 scheduled 等后台通道。
	m.pushQueryProgress(sessionID, userID, "idle")
}

// spawnCompactContinue 满轮次压缩后入队续跑；门闩已在 defer 里释放。
func (m *Manager) spawnCompactContinue(sessionID, userID string) {
	go func() {
		if m == nil || m.shuttingDown.Load() {
			return
		}
		text := kernel.CompactContinueText(m.compactPolicy(context.Background(), userID, sessionID))
		_, err := m.EnqueuePrompt(context.Background(), app.PromptEnqueueRequest{
			UserID:      userID,
			SessionID:   sessionID,
			ChannelType: ingressSourceResume,
			Text:        text,
			Beat:        resumeBeat,
		})
		if err != nil {
			slog.Warn("compact continue enqueue", "sessionId", sessionID, "err", err)
		}
	}()
}

func ingressFromPromptItem(userID, channelType, sessionID, text string, meta map[string]any) IngressMessage {
	var rawPayload []byte
	if raw := stringValue(meta["raw_payload"], ""); raw != "" {
		rawPayload = []byte(raw)
	}
	return IngressMessage{
		Plan: SessionPlan{
			UserSessionID: NormalizeSessionID(sessionID),
			ChannelType:   strings.TrimSpace(channelType),
		},
		Text:       text,
		Meta:       meta,
		RawPayload: rawPayload,
		Beat:       metaString(meta, "beat"),
	}
}

// notifyUnexpectedRunnerExit 向 UI 推送 session.error + idle；失败必达，不做去重吞没。
func (m *Manager) notifyUnexpectedRunnerExit(sessionID, userID, message string) {
	sessionID = NormalizeSessionID(sessionID)
	message = strings.TrimSpace(message)
	if sessionID == "" || message == "" {
		return
	}
	if userID == "" {
		if session, ok := m.sessionInfo(sessionID); ok {
			userID = session.UserID
		}
	}
	_ = m.pushEnvelope(sessionID, wsx.NewSnapshot(sessionID, userID, "session.error", httpx.ErrorPayload(message)))
	// 持久化 turn.terminal，避免仅靠 live-only idle；迟到 listen / 重放也能收口 UI。
	_ = m.pushEnvelope(sessionID, wsx.Envelope{
		ProtocolVersion: wsx.ProtocolVersion,
		EventID:         uuid.NewString(),
		SessionID:       sessionID,
		RunID:           "main",
		Seq:             m.nextSeq(sessionID),
		Timestamp:       time.Now().UTC(),
		OwnerUserID:     userID,
		Kind:            "delta",
		Type:            "turn.terminal",
		Data:            map[string]any{"status": "failed", "reason": message},
	})
	_ = m.pushEnvelope(sessionID, wsx.Envelope{
		ProtocolVersion: wsx.ProtocolVersion,
		EventID:         uuid.NewString(),
		SessionID:       sessionID,
		RunID:           "main",
		Seq:             m.nextSeq(sessionID),
		Timestamp:       time.Now().UTC(),
		OwnerUserID:     userID,
		Kind:            "delta",
		Type:            "turn.progress",
		Data:            map[string]any{"phase": "idle"},
	})
	m.markSessionIdle(sessionID, "")
}

// clearPromptJobForSession 停 turn 时清掉门闩（工人退出时也会再清一次）。
func (m *Manager) clearPromptJobForSession(sessionID, message string) {
	sessionID = NormalizeSessionID(sessionID)
	if m == nil || sessionID == "" {
		return
	}
	if strings.TrimSpace(message) != "" {
		slog.Warn("clearPromptJobForSession",
			"sessionId", sessionID,
			"message", message,
			"via", callerFunc(1),
		)
	}
	m.mu.Lock()
	delete(m.activePromptJobs, sessionID)
	m.mu.Unlock()
	m.kickSteerPump(sessionID)
}
