package channel

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"autoai/agent/internal/agentloop"
	agentlooptools "autoai/agent/internal/agentloop/tools"
	"autoai/agent/internal/common/sessionenv"
	"autoai/agent/internal/common/wsx"
	"autoai/agent/internal/desktop"
	"autoai/agent/internal/kernel"
	"autoai/agent/internal/runner"
)

func loopPermissionData(data map[string]any) map[string]any {
	if data == nil {
		return map[string]any{}
	}
	return map[string]any{
		"requestId":  data["requestId"],
		"title":      data["toolName"],
		"toolCallId": data["toolUseId"],
		"message":    data["description"],
		"input":      data["input"],
	}
}

// ensureLoopBackend 复用或打开 AgentLoop 后端。
func (m *Manager) ensureLoopBackend(
	ctx context.Context,
	sessionID, userID string,
	operDir string,
	snapshot runner.RuntimeConfigSnapshot,
) (*agentLoopBackend, error) {
	env := snapshot.Spec.Env
	target, err := desktop.ResolveWorkspaceDevice(env)
	if err != nil {
		return nil, err
	}
	if cur := m.loopBackend(sessionID); cur != nil {
		if cur.Alive() && cur.deviceID == target.Ref {
			if err := cur.sess.ApplyRuntimeSnapshot(ctx, snapshot); err != nil {
				return nil, err
			}
			return cur, nil
		}
		m.closeRunner(sessionID, "device_or_dead")
	}

	cwdName := sessionenv.WorkDir(env)
	cwd, cwdOK := sessionenv.ResolveCWD(cwdName, operDir)
	if !cwdOK {
		cwd = operDir
	}
	if m.desktop == nil {
		return nil, errors.New("runtime manager is required")
	}
	desktop.ReportProgress(ctx, "就绪工作环境")
	desk, err := m.EnsureWorkspace(ctx, userID, target.Ref)
	if err != nil {
		return nil, err
	}
	deviceID := desk.DeviceID()
	guestCWD, cwdErr := desktop.GuestCWDForDesktop(desk, cwd)
	if cwdErr != nil {
		m.ReleaseWorkspace(userID, deviceID)
		return nil, cwdErr
	}
	if err := desk.Mkdir(ctx, guestCWD); err != nil {
		m.ReleaseWorkspace(userID, deviceID)
		return nil, err
	}
	titleSettled, err := m.store.SessionTitleSettled(ctx, sessionID)
	if err != nil {
		slog.Warn("session title settled", "sessionId", sessionID, "err", err)
	}
	sess, err := agentloop.Open(ctx, agentloop.OpenOptions{
		SessionID:    sessionID,
		TitleSettled: titleSettled,
		UserID:       userID,
		OperDir:      operDir,
		CWD:          guestCWD,
		Snapshot:     snapshot,
		Desktop:      desk,
		PluginAction: m.runPluginAction,
		DesktopOps:   m.desktopOps(),
		SchedulerBot: m.sessionIsAssistant(userID, sessionID),
		StartLive: func(ctx context.Context, text string) error {
			return m.startBoundLive(ctx, userID, sessionID, text)
		},
		OnAiTitle: func(sid, title, source string) {
			written, err := m.store.SetSessionAiTitle(context.Background(), sid, title, source)
			if err != nil {
				slog.Warn("ai title write", "sessionId", sid, "err", err)
				return
			}
			if !written {
				return
			}
			slog.Info("ai title written", "sessionId", sid, "source", source, "runes", len([]rune(title)))
			if err := m.pushEnvelope(sid, wsx.NewSnapshot(sid, userID, "session.snapshot", map[string]any{
				"sessionId": sid,
				"aiTitle":   title,
			})); err != nil {
				slog.Warn("ai title push", "sessionId", sid, "err", err)
			}
		},
	})
	if err != nil {
		m.ReleaseWorkspace(userID, deviceID)
		return nil, err
	}
	sess.SetCompactPolicy(m.compactPolicy(ctx, userID, sessionID))
	if race := m.loopBackend(sessionID); race != nil && race.Alive() {
		sess.Close()
		m.ReleaseWorkspace(userID, deviceID)
		return race, nil
	}
	be := &agentLoopBackend{m: m, sessionID: sessionID, sess: sess, deviceID: deviceID}
	m.putBackend(sessionID, be)
	return be, nil
}

type agentLoopBackend struct {
	m         *Manager
	sessionID string
	sess      *agentloop.Session
	deviceID  string
}

func (b *agentLoopBackend) Protocol() string { return backendProtocolLoop }

func (b *agentLoopBackend) Alive() bool {
	return b != nil && b.sess != nil && b.sess.Alive()
}

func (b *agentLoopBackend) AbortHard() {
	if b.Alive() {
		b.sess.AbortHard()
	}
}

func (b *agentLoopBackend) Close(reason string) {
	if b == nil || b.m == nil {
		return
	}
	cur := b.m.loopBackend(b.sessionID)
	if cur == nil || cur.sess != b.sess {
		if b.sess != nil {
			b.sess.Close()
		}
		return
	}
	if taken := b.m.takeBackend(b.sessionID); taken != nil {
		taken.release(reason)
	}
}

func (b *agentLoopBackend) release(reason string) {
	if b == nil || b.m == nil {
		return
	}
	userID := ""
	if b.sess != nil {
		userID = strings.TrimSpace(b.sess.UserID())
		b.sess.Close()
	}
	if userID != "" && b.deviceID != "" {
		b.m.ReleaseWorkspace(userID, b.deviceID)
	}
	if reason != "" {
		slog.Info("closeLoop", "sessionId", b.sessionID, "reason", reason)
	}
}

func (b *agentLoopBackend) NotifyCancel() {}

func (b *agentLoopBackend) ReplayPermissions(onEvent func(runner.Event) error) {
	if !b.Alive() {
		return
	}
	b.sess.ReplayPendingPermissions(func(data map[string]any) error {
		return onEvent(runner.Event{
			Type: "permission.request",
			Data: loopPermissionData(data),
		})
	})
}

func (b *agentLoopBackend) RespondPermission(msg map[string]any) error {
	if !b.Alive() {
		return errBackendNotReady
	}
	b.sess.RespondPermissionMap(msg)
	return nil
}

func (b *agentLoopBackend) EndTurnAwaitingUser() bool {
	if !b.Alive() {
		return false
	}
	b.sess.EndTurnAfterTools()
	return true
}

func (b *agentLoopBackend) HostToolContext(emit func(agentlooptools.PluginCallEvent)) (*agentlooptools.Context, bool) {
	if !b.Alive() {
		return nil, false
	}
	tc := b.sess.HostToolContext()
	tc.EmitPluginCall = emit
	return tc, true
}

func (b *agentLoopBackend) SetSessionMode(context.Context, string) error { return nil }

func (b *agentLoopBackend) Steer(text string) error {
	if b == nil || !b.Alive() || b.sess == nil {
		return agentloop.ErrSteerInactive
	}
	return b.sess.Steer(text)
}

func (b *agentLoopBackend) RunPrompt(ctx context.Context, run promptRun) error {
	m := b.m
	sessionID := b.sessionID
	sess := b.sess
	if sess == nil {
		return errBackendNotReady
	}
	text := agentLoopPromptText(run)
	images := promptImagesFromPayload(run.Payload)
	promptCtx, promptCancel := context.WithCancel(ctx)
	m.registerPromptCancel(sessionID, promptCancel)
	defer m.unregisterPromptCancel(sessionID)
	m.resetPromptReplyState(sessionID, jobBeat(run.Job))
	m.pushQueryProgress(sessionID, run.UserID, "calling_model")

	sink := func(ev agentloop.Event) error {
		data := stampBeatOnEvent(ev.Type, ev.Data, run.Job)
		if run.Job.OnEvent != nil {
			_ = run.Job.OnEvent(runner.Event{Type: ev.Type, Data: data})
		}
		return m.translateAndDeliver(sessionID, run.UserID, nil, runner.Event{
			Type: "agentloop.event",
			Data: map[string]any{
				"type":   ev.Type,
				"kind":   ev.Kind,
				"turnId": ev.TurnID,
				"runId":  ev.RunID,
				"data":   data,
			},
		})
	}
	err := sess.RunTurnOpts(promptCtx, text, agentloop.TurnOptions{
		Beat: jobBeat(run.Job),
	}, sink, images...)
	if status, reason := sess.LastTurnTerminal(); status == "failed" && reason == "max_turns" {
		m.setTaskReportKind(sessionID, kernel.TaskReportMaxTurns)
	}
	if err != nil {
		if isUserPromptCancel(err) {
			return nil
		}
		if strings.TrimSpace(run.Job.QueueID) == "" {
			m.notifyUnexpectedRunnerExit(sessionID, run.UserID, err.Error())
		}
		return err
	}
	return nil
}

// agentLoopPromptText 解析本轮提示文本：优先队列任务文本，其次 payload 里的 text 字段。
func agentLoopPromptText(run promptRun) string {
	text := strings.TrimSpace(run.Job.Text)
	if text == "" {
		text = strings.TrimSpace(promptTextFromPayload(run.Payload))
	}
	return text
}
