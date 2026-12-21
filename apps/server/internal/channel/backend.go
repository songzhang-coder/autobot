package channel

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"autoai/agent/internal/agentloop"
	agentlooptools "autoai/agent/internal/agentloop/tools"
	"autoai/agent/internal/kernel"
	"autoai/agent/internal/runner"
)

const (
	backendProtocolCursor = "cursor"
	backendProtocolLoop   = "agentloop"
)

// promptRun 是 Backend.RunPrompt 的入参：规格已在 Orchestrator 解析完毕。
type promptRun struct {
	Job      PromptJob
	UserID   string
	OperDir  string
	Spec     kernel.RuntimeSpec
	Snapshot runner.RuntimeConfigSnapshot
	Payload  []byte
}

// sessionBackend 统一 Cursor ACP 与 AgentLoop：执行、取消、权限、回收、Host。
type sessionBackend interface {
	Protocol() string
	Alive() bool
	RunPrompt(ctx context.Context, run promptRun) error
	AbortHard()
	Close(reason string)
	release(reason string)
	NotifyCancel()
	ReplayPermissions(onEvent func(runner.Event) error)
	RespondPermission(msg map[string]any) error
	EndTurnAwaitingUser() bool
	HostToolContext(emit func(agentlooptools.PluginCallEvent)) (*agentlooptools.Context, bool)
	SetSessionMode(ctx context.Context, modeID string) error
	Steer(text string) error
}

type cursorACPBackend struct {
	m              *Manager
	sessionID      string
	proc           runner.Backend
	envFingerprint string
	// authExpiresAt 本进程启动时换到的 Cursor accessToken 过期时刻。
	authExpiresAt time.Time
}

func (b *cursorACPBackend) Protocol() string { return backendProtocolCursor }

func (b *cursorACPBackend) Alive() bool {
	return b != nil && b.proc != nil && b.proc.IsAlive()
}

func (b *cursorACPBackend) AbortHard() {
	agentlooptools.BrowserOnSessionDetach(b.sessionID)
}

func (b *cursorACPBackend) Close(reason string) {
	if b == nil || b.m == nil {
		return
	}
	if taken := b.m.takeCursorIfProc(b.sessionID, b.proc); taken != nil {
		taken.release(reason)
		return
	}
	if b.proc != nil {
		_ = b.proc.Close()
	}
}

func (b *cursorACPBackend) release(reason string) {
	if b == nil || b.m == nil {
		return
	}
	host := b.m.hostExecTarget(b.sessionID)
	slog.Warn("closeRunner",
		"sessionId", b.sessionID,
		"kind", runnerKindOrEmpty(b.proc),
		"alive", b.Alive(),
		"reason", reason,
		"via", callerFunc(1),
	)
	if b.proc != nil {
		_ = b.proc.Close()
	}
	b.m.killCursorACPTagged(b.sessionID, host)
}

func (b *cursorACPBackend) NotifyCancel() {
	if b.Alive() {
		_ = b.proc.Notify("session/cancel", map[string]any{})
	}
}

func (b *cursorACPBackend) ReplayPermissions(onEvent func(runner.Event) error) {
	if !b.Alive() {
		return
	}
	b.proc.ReplayPendingPermissions(onEvent)
}

func (b *cursorACPBackend) RespondPermission(msg map[string]any) error {
	if !b.Alive() {
		return errBackendNotReady
	}
	params := map[string]any{}
	for _, key := range []string{"requestId", "acpRequestId", "behavior", "updatedInput", "message", "toolName"} {
		if value, ok := msg[key]; ok {
			params[key] = value
		}
	}
	return b.proc.SendPermissionResponse(params)
}

func (b *cursorACPBackend) EndTurnAwaitingUser() bool { return false }

func (b *cursorACPBackend) HostToolContext(func(agentlooptools.PluginCallEvent)) (*agentlooptools.Context, bool) {
	return nil, false
}

func (b *cursorACPBackend) SetSessionMode(ctx context.Context, modeID string) error {
	if !b.Alive() {
		return nil
	}
	return b.proc.SetSessionMode(ctx, modeID)
}

func (b *cursorACPBackend) Steer(text string) error {
	if b == nil || !b.Alive() || b.m == nil || !b.m.hasActivePrompt(b.sessionID) {
		return agentloop.ErrSteerInactive
	}
	// sleep/表单已收口：不要再写进即将被 cancel 的 Cursor，改走排队 / 新开轮。
	if b.m.peekAskEndedTurn(b.sessionID) {
		return agentloop.ErrSteerInactive
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("steer text is required")
	}
	if err := b.proc.SteerPrompt(text); err != nil {
		if errors.Is(err, runner.ErrSteerInactive) {
			return agentloop.ErrSteerInactive
		}
		return err
	}
	b.m.noteSteerAccepted(b.sessionID, text)
	userID := ""
	if sess, ok := b.m.sessionInfo(b.sessionID); ok {
		userID = sess.UserID
	}
	return b.m.pushACPUserPromptMessage(b.sessionID, userID, text, "")
}

func (b *cursorACPBackend) RunPrompt(ctx context.Context, run promptRun) error {
	m := b.m
	sessionID := b.sessionID
	proc := b.proc
	if proc == nil {
		return errBackendNotReady
	}

	m.seedACPTranscriptFromSnapshot(ctx, sessionID, run.Snapshot)
	m.beginACPPrompt(sessionID, run.Snapshot.SessionUsage)
	text := strings.TrimSpace(run.Job.Text)
	if text == "" {
		text = strings.TrimSpace(promptTextFromPayload(run.Payload))
	}
	skipUserBubble := metaBool(run.Job.Metadata, "steer_replay")
	if args, ok := compactCommandArgs(text); ok {
		if !skipUserBubble {
			_ = m.pushACPUserPromptMessage(sessionID, run.UserID, text, jobBeat(run.Job))
		}
		limit := kernel.CompactRawMaxTokens(m.compactPolicy(ctx, run.UserID, sessionID), 0)
		if err := m.compactCursorACP(ctx, sessionID, run.UserID, args, false, 0, limit, compactReasonCommand); err != nil {
			m.finalizeCursorACPPrompt(sessionID, run.UserID, err)
			return err
		}
		m.pushACPCompactAck(sessionID, run.UserID)
		m.finalizeCursorACPPrompt(sessionID, run.UserID, nil)
		return nil
	}
	if !skipUserBubble {
		_ = m.pushACPUserPromptMessage(sessionID, run.UserID, text, jobBeat(run.Job))
	}
	memoryBody := m.pushAccountMemory(ctx, run.UserID, sessionID)
	cursorPrefix := kernel.CursorPromptPrefix(run.Spec.SessionContext(), run.Spec.Env, memoryBody)
	if block := m.workspaceEnvironmentsPrompt(run.UserID, run.Spec.Env); block != "" {
		if cursorPrefix != "" {
			cursorPrefix += "\n\n"
		}
		cursorPrefix += block
	}
	payload := prependTextToPromptPayload(run.Payload, cursorPrefix)
	payload = prependTextToPromptPayload(payload, m.takeRecallNote(sessionID))
	payload = prependTextToPromptPayload(payload, m.takeCompactNote(sessionID))

	promptCtx, promptCancel := context.WithCancel(ctx)
	m.registerPromptCancel(sessionID, promptCancel)
	defer m.unregisterPromptCancel(sessionID)
	m.pushQueryProgress(sessionID, run.UserID, "calling_model")

	dispatched := false
	callOnce := func(target runner.Backend) error {
		_, callErr := target.CallStream(promptCtx, runner.Request{
			Type:       "prompt",
			SessionID:  sessionID,
			OperDir:    run.OperDir,
			AgentsRoot: m.config.AgentsRoot,
			Payload:    payload,
		}, func(event runner.Event) error {
			dispatched = true
			return m.translateAndDeliver(sessionID, run.UserID, run.Job.OnEvent, event)
		})
		return callErr
	}

	err := m.concludeCursorPrompt(sessionID, callOnce(proc))
	if shouldRetryCursorPromptOnDeadRunner(dispatched, runner.BackendCursorACP, err, promptCtx.Err() != nil) {
		reason := "CallStream_dead_runner_retry:" + truncateErrText(err, 200)
		slog.Warn("cursor acp prompt retry on dead runner",
			"sessionId", sessionID,
			"userId", run.UserID,
			"err", err.Error(),
		)
		m.closeRunnerIfSame(sessionID, proc, reason)
		next, ensureErr := m.ensureCursorBackend(ctx, sessionID, run.UserID, run.Spec)
		if ensureErr != nil {
			err = ensureErr
		} else {
			proc = next.proc
			b.proc = next.proc
			b.envFingerprint = next.envFingerprint
			err = m.concludeCursorPrompt(sessionID, callOnce(proc))
		}
	}
	m.finalizeCursorACPPrompt(sessionID, run.UserID, err)
	if err != nil {
		if isUnavailableError(err) {
			return err
		}
		closeReason := "CallStream_error"
		if isUserPromptCancel(err) {
			closeReason = "CallStream_user_cancel"
		}
		m.closeRunnerIfSame(sessionID, proc, closeReason+":"+truncateErrText(err, 200))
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

var errBackendNotReady = errSessionBackendNotReady{}

type errSessionBackendNotReady struct{}

func (errSessionBackendNotReady) Error() string {
	return "session backend 未就绪，无法应答 Build/权限"
}

// openBackend 按协议复用或拉起后端；协议切换时先关旧后端。
// 本尊开启快速模式时走 botfast（Realtime 文本追加），与模型 cursor/agentloop 分流独立。
func (m *Manager) openBackend(
	ctx context.Context,
	sessionID, userID, operDir string,
	spec kernel.RuntimeSpec,
	snapshot runner.RuntimeConfigSnapshot,
) (sessionBackend, error) {
	if bot, ok := m.botFastEligible(ctx, sessionID, userID); ok {
		want := backendProtocolBotFast
		if be := m.backendForSession(sessionID); be != nil && be.Protocol() != want {
			be.Close("protocol_switch")
		}
		return m.ensureBotFastBackend(ctx, sessionID, userID, bot, snapshot)
	}
	if kernel.IsRealtimeModelProtocol(spec.Model.Protocol) {
		return nil, errors.New("主 bot 为 Realtime 协议时请开启快速模式，或改用 openai / anthropic / cursor 模型")
	}
	want := backendProtocolLoop
	if spec.Model.Protocol == "cursor" {
		want = backendProtocolCursor
	}
	if be := m.backendForSession(sessionID); be != nil && be.Protocol() != want {
		be.Close("protocol_switch")
	}
	if want == backendProtocolCursor {
		return m.ensureCursorBackend(ctx, sessionID, userID, spec)
	}
	return m.ensureLoopBackend(ctx, sessionID, userID, operDir, snapshot)
}

func (m *Manager) backendForSession(sessionID string) sessionBackend {
	sessionID = NormalizeSessionID(sessionID)
	if m == nil || sessionID == "" {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.backends == nil {
		return nil
	}
	return m.backends[sessionID]
}

func (m *Manager) putBackend(sessionID string, be sessionBackend) {
	sessionID = NormalizeSessionID(sessionID)
	if m == nil || sessionID == "" || be == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.backends == nil {
		m.backends = map[string]sessionBackend{}
	}
	m.backends[sessionID] = be
}

// takeBackend 摘掉会话当前后端。
func (m *Manager) takeBackend(sessionID string) sessionBackend {
	sessionID = NormalizeSessionID(sessionID)
	if m == nil || sessionID == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	be := m.backends[sessionID]
	delete(m.backends, sessionID)
	delete(m.pendingSessionMode, sessionID)
	delete(m.pendingPlanExecute, sessionID)
	return be
}

func (m *Manager) takeCursorIfProc(sessionID string, expected runner.Backend) *cursorACPBackend {
	sessionID = NormalizeSessionID(sessionID)
	if m == nil || sessionID == "" || expected == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	be, _ := m.backends[sessionID].(*cursorACPBackend)
	if be == nil || be.proc != expected {
		return nil
	}
	delete(m.backends, sessionID)
	delete(m.pendingSessionMode, sessionID)
	delete(m.pendingPlanExecute, sessionID)
	return be
}

func (m *Manager) cursorBackend(sessionID string) *cursorACPBackend {
	be, _ := m.backendForSession(sessionID).(*cursorACPBackend)
	return be
}

func (m *Manager) loopBackend(sessionID string) *agentLoopBackend {
	be, _ := m.backendForSession(sessionID).(*agentLoopBackend)
	return be
}

func (m *Manager) hostExecTarget(sessionID string) hostExecTarget {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.hostExec == nil {
		return hostExecTarget{}
	}
	return m.hostExec[sessionID]
}

// closeRunner 关闭会话当前后端（测试与兼容入口）。
func (m *Manager) closeRunner(sessionID, reason string) {
	if be := m.takeBackend(sessionID); be != nil {
		be.release(reason)
	}
}

func (m *Manager) closeRunnerIfSame(sessionID string, expected runner.Backend, reason string) {
	be := m.takeCursorIfProc(sessionID, expected)
	if be == nil {
		slog.Warn("closeRunnerIfSame skipped",
			"sessionId", sessionID,
			"reason", reason,
			"via", callerFunc(1),
		)
		return
	}
	be.release(reason)
}

func runnerKindOrEmpty(proc runner.Backend) string {
	if proc == nil {
		return ""
	}
	return string(proc.Kind())
}
