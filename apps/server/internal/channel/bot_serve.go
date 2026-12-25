package channel

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"autoai/agent/internal/agentloop"
	"autoai/agent/internal/bots"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/desktop"
	"autoai/agent/internal/kernel"
	"autoai/agent/internal/runner"

	"github.com/google/uuid"
)

const botServeInboxSize = 16

// botServer 本尊常驻 agentloop：冷启动一次后挂起等 inbox / park 闹钟。
type botServer struct {
	sessionID string
	userID    string
	inbox     chan agentloop.BotInput
	cancel    context.CancelFunc
	done      chan struct{}

	scheduledPending atomic.Bool
	turnRunID        atomic.Value // string
	currentBeat      atomic.Value // string
	// bundle 冷启动或设置同步时解析的插件集。用户开口用它投递订阅，不再每轮重解析。
	bundle atomic.Value // botBundleSlot
}

// botBundleSlot 放进 atomic.Value 的已解析插件集。
type botBundleSlot struct {
	bundle kernel.Bundle
}

func (m *Manager) botServersMap() map[string]*botServer {
	if m.botServers == nil {
		m.botServers = map[string]*botServer{}
	}
	return m.botServers
}

// StopBotServe 暂停/删除助手时拆掉常驻 loop。
func (m *Manager) StopBotServe(sessionID string) {
	sessionID = NormalizeSessionID(sessionID)
	if m == nil || sessionID == "" {
		return
	}
	m.mu.Lock()
	bs := m.botServers[sessionID]
	delete(m.botServers, sessionID)
	m.mu.Unlock()
	if bs == nil {
		return
	}
	if bs.cancel != nil {
		bs.cancel()
	}
	select {
	case <-bs.done:
	case <-time.After(5 * time.Second):
	}
}

// botEternalEligible 本尊主会话走永远 loop：非快速模式，且协议不是 Cursor/Realtime。
func (m *Manager) botEternalEligible(ctx context.Context, userID, sessionID string) bool {
	if m == nil || m.store == nil {
		return false
	}
	userID, sessionID = strings.TrimSpace(userID), NormalizeSessionID(sessionID)
	if userID == "" || sessionID == "" {
		return false
	}
	bot, err := m.store.GetBotBySession(ctx, userID, sessionID)
	if err != nil {
		return false
	}
	if bot.FastMode {
		return false
	}
	env, err := m.sessionOverrideEnv(ctx, userID, sessionID)
	if err != nil {
		return true
	}
	proto := strings.ToLower(strings.TrimSpace(env[kernel.KeyModelProtocol]))
	return proto != "cursor" && !kernel.IsRealtimeModelProtocol(proto)
}

// StartRunningBot 网关启动时拉起一条 running 助手。
// 先登记会话，listen 才能订 /ws 投递；本尊再起常驻 loop。Cursor 等非本尊 loop 只登记会话。
func (m *Manager) StartRunningBot(ctx context.Context, userID, sessionID string) error {
	sessionID = NormalizeSessionID(sessionID)
	userID = strings.TrimSpace(userID)
	if m == nil || sessionID == "" || userID == "" {
		return errors.New("session id is required")
	}
	if _, err := m.AttachSession(ctx, app.SessionAttachRequest{
		UserID: userID, SessionID: sessionID, Mode: app.SessionAttachHeadless,
	}); err != nil {
		return err
	}
	err := m.EnsureBotServe(ctx, userID, sessionID)
	if errors.Is(err, errBotServeLegacy) {
		return nil
	}
	return err
}

// EnsureBotServe 冷启动本尊常驻 loop；已在跑则直接返回。
func (m *Manager) EnsureBotServe(ctx context.Context, userID, sessionID string) error {
	sessionID = NormalizeSessionID(sessionID)
	userID = strings.TrimSpace(userID)
	if m == nil || sessionID == "" || userID == "" {
		return errors.New("session id is required")
	}
	if !m.botEternalEligible(ctx, userID, sessionID) {
		return errBotServeLegacy
	}
	m.mu.Lock()
	if m.botServersMap()[sessionID] != nil {
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()

	be, bundle, err := m.coldOpenBotLoop(ctx, userID, sessionID)
	if err != nil {
		return err
	}
	loop, ok := be.(*agentLoopBackend)
	if !ok || loop == nil || loop.sess == nil {
		// 本尊选了 openai/anthropic 时不把协议盖成 cursor；仅会话里确实没写明模型时才落库 cursor。
		if be.Protocol() == backendProtocolCursor {
			env, envErr := m.sessionOverrideEnv(ctx, userID, sessionID)
			if envErr == nil {
				proto := strings.ToLower(strings.TrimSpace(env[kernel.KeyModelProtocol]))
				pid := strings.TrimSpace(env[kernel.KeyModelProviderID])
				if proto != "" && proto != "cursor" {
					be.Close("bot_serve_not_loop")
					return errBotServeLegacy
				}
				if proto == "" && pid == "" {
					_ = m.store.UpsertSessionOverrideEnv(ctx, userID, sessionID, map[string]string{
						kernel.KeyModelProtocol: "cursor",
					})
				}
			}
		}
		be.Close("bot_serve_not_loop")
		return errBotServeLegacy
	}

	serveCtx, cancel := context.WithCancel(context.Background())
	bs := &botServer{
		sessionID: sessionID,
		userID:    userID,
		inbox:     make(chan agentloop.BotInput, botServeInboxSize),
		cancel:    cancel,
		done:      make(chan struct{}),
	}
	bs.bundle.Store(botBundleSlot{bundle: bundle})
	m.mu.Lock()
	if existing := m.botServersMap()[sessionID]; existing != nil {
		m.mu.Unlock()
		cancel()
		return nil
	}
	m.botServersMap()[sessionID] = bs
	m.mu.Unlock()

	go m.runBotServe(serveCtx, bs, loop)
	slog.Info("bot serve started", "sessionId", sessionID, "userId", userID)
	return nil
}

var errBotServeLegacy = errors.New("bot serve not used for this session")

// coldOpenBotLoop 本尊只在第一次（或重启后）走完整加载。
// 加载期间状态行显示进度，结束时收回 idle 让显示归空；加载不是一轮对话、不占回合门闩，判忙只看门闩不看状态行。
func (m *Manager) coldOpenBotLoop(ctx context.Context, userID, sessionID string) (sessionBackend, kernel.Bundle, error) {
	m.pushQueryProgress(sessionID, userID, "loading_context", "加载会话")
	defer m.pushQueryProgress(sessionID, userID, "idle")
	ctx = m.withTurnProgress(ctx, sessionID, userID)
	if _, err := m.AttachSession(ctx, app.SessionAttachRequest{UserID: userID, SessionID: sessionID, Mode: app.SessionAttachHeadless}); err != nil {
		return nil, kernel.Bundle{}, err
	}
	operDir, err := m.operWorkspaceDir(userID)
	if err != nil {
		return nil, kernel.Bundle{}, err
	}
	desktop.ReportProgress(ctx, "读取会话配置")
	sessionEnv, err := m.sessionOverrideEnv(ctx, userID, sessionID)
	if err != nil {
		return nil, kernel.Bundle{}, err
	}
	desktop.ReportProgress(ctx, "解析插件与模型")
	bundle, err := m.kernel.ResolveSession(ctx, userID, sessionID, sessionEnv)
	if err != nil {
		return nil, kernel.Bundle{}, err
	}
	if sessionEnv, err = m.runTurnStarted(ctx, userID, sessionID, bundle, sessionEnv); err != nil {
		return nil, kernel.Bundle{}, err
	}
	desktop.ReportProgress(ctx, "准备运行时")
	spec, err := m.kernel.BuildRuntimeSpec(ctx, bundle, withSessionPermissionDefaults(sessionEnv), m.platformEnv(userID, sessionID, bundle.Terminal.Workspace))
	if err != nil {
		return nil, kernel.Bundle{}, err
	}
	spec = m.prepareRuntimeSpec(ctx, userID, sessionID, spec)
	runtimeSnapshot, err := m.createRuntimeSnapshot(ctx, sessionID, userID, spec)
	if err != nil {
		return nil, kernel.Bundle{}, err
	}
	desktop.ReportProgress(ctx, "连接工作环境")
	be, err := m.openBackend(ctx, sessionID, userID, operDir, spec, runtimeSnapshot)
	if err != nil {
		return nil, kernel.Bundle{}, err
	}
	return be, bundle, nil
}

func (m *Manager) runBotServe(ctx context.Context, bs *botServer, loop *agentLoopBackend) {
	defer close(bs.done)
	defer func() {
		m.mu.Lock()
		if m.botServers[bs.sessionID] == bs {
			delete(m.botServers, bs.sessionID)
		}
		m.mu.Unlock()
	}()
	sessionID := bs.sessionID
	userID := bs.userID
	sink := func(ev agentloop.Event) error {
		beat, _ := bs.currentBeat.Load().(string)
		data := stampBeatOnEvent(ev.Type, ev.Data, PromptJob{Beat: beat})
		return m.translateAndDeliver(sessionID, userID, nil, runner.Event{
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
	hooks := agentloop.BotServeHooks{
		TurnTimeout: runner.PromptTimeout(),
		Prepare: func(ctx context.Context, input agentloop.BotInput) (agentloop.BotInput, error) {
			return m.prepareBotServeInput(ctx, bs, input)
		},
		AfterTurn: func(ctx context.Context, beat string) (time.Time, string, error) {
			return m.afterBotServeTurn(ctx, bs, beat)
		},
	}
	err := loop.sess.BotServe(ctx, bs.inbox, hooks, sink)
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Warn("bot serve exit", "sessionId", sessionID, "err", err)
	} else {
		slog.Info("bot serve stopped", "sessionId", sessionID)
	}
}

func (m *Manager) prepareBotServeInput(ctx context.Context, bs *botServer, input agentloop.BotInput) (agentloop.BotInput, error) {
	sessionID := bs.sessionID
	userID := bs.userID
	beat := strings.TrimSpace(input.Beat)
	runID := uuid.NewString()
	if !m.tryBeginPromptJob(sessionID, runID) {
		// 理论上 serve 串行；若撞车则等一等再占门闩。
		m.waitPromptJobSettled(ctx, sessionID)
		if !m.tryBeginPromptJob(sessionID, runID) {
			return input, errors.New("bot serve turn busy")
		}
	}
	bs.turnRunID.Store(runID)
	m.markSessionRunning(sessionID, userID)
	m.resetPromptTurnStream(sessionID)
	m.resetPromptReplyState(sessionID, beat)
	m.pushQueryProgress(sessionID, userID, "calling_model")

	// 用户开口带上已到期的唤醒词。wake 走整表消费。
	if beat == "" {
		input.Text = m.carryDueWake(ctx, userID, sessionID, input.Text)
	} else if m.life != nil && beat == "wake" {
		text, finalBeat, err := m.life.ConsumeScheduled(ctx, userID, sessionID, "scheduled", input.Text, beat)
		if err == nil {
			input.Text = text
			if finalBeat != "" {
				input.Beat = finalBeat
				beat = finalBeat
			}
		} else if !errors.Is(err, bots.ErrNotAssistantSession) {
			m.endPromptJob(sessionID, runID)
			return input, err
		}
	}
	bs.scheduledPending.Store(false)
	bs.currentBeat.Store(beat)
	m.noteUserSpoke(ctx, userID, sessionID, input.Text, beat)
	return input, nil
}

// refreshBotServeRuntime 把一份已解析的 Bundle 写进常驻 agentloop（含 EnabledPlugins）。
// 冷启动写第一次；之后只在模型或已装插件变更时再写。
func (m *Manager) refreshBotServeRuntime(ctx context.Context, userID, sessionID string, bundle kernel.Bundle, env map[string]string) error {
	loop := m.loopBackend(sessionID)
	if loop == nil || !loop.Alive() || loop.sess == nil {
		return nil
	}
	spec, err := m.kernel.BuildRuntimeSpec(ctx, bundle, withSessionPermissionDefaults(env), m.platformEnv(userID, sessionID, bundle.Terminal.Workspace))
	if err != nil {
		return err
	}
	spec = m.prepareRuntimeSpec(ctx, userID, sessionID, spec)
	// Cursor/Realtime 不进 agentloop Transport；等下一轮 openBackend 按协议换后端。
	if spec.Model.Protocol == "cursor" || kernel.IsRealtimeModelProtocol(spec.Model.Protocol) {
		return nil
	}
	return loop.sess.ApplyRuntimeSnapshot(ctx, runner.RuntimeConfigSnapshot{Spec: spec})
}

func (m *Manager) afterBotServeTurn(ctx context.Context, bs *botServer, beat string) (time.Time, string, error) {
	sessionID := bs.sessionID
	userID := bs.userID
	runID, _ := bs.turnRunID.Load().(string)
	defer func() {
		m.endPromptJob(sessionID, runID)
		m.markSessionIdle(sessionID, runID)
		m.pushQueryProgress(sessionID, userID, "idle")
		bs.turnRunID.Store("")
	}()

	if m.life != nil {
		if err := m.life.CommitSleep(ctx, userID, sessionID); err != nil {
			slog.Warn("bot serve commit sleep", "sessionId", sessionID, "err", err)
		}
		if err := m.life.EnsureWake(ctx, userID, sessionID); err != nil {
			slog.Warn("bot serve ensure wake", "sessionId", sessionID, "err", err)
		}
	}
	_ = m.runLifecycle(ctx, userID, sessionID, kernel.EventTurnEnded, map[string]any{
		"channel":     "bot-serve",
		"source":      "bot-serve",
		"beat":        beat,
		"contextUsed": m.sessionContextUsed(sessionID),
	}, false)

	until, parkBeat := m.botNextPark(ctx, userID, sessionID)
	return until, parkBeat, nil
}

// botNextPark 收工挂起：下一工作钟与到点 beat。
func (m *Manager) botNextPark(ctx context.Context, userID, sessionID string) (time.Time, string) {
	if m != nil && m.life != nil {
		until, beat, err := m.life.NextPark(ctx, userID, sessionID)
		if err == nil {
			return until, beat
		}
		if !errors.Is(err, bots.ErrNotAssistantSession) {
			slog.Warn("bot serve next park", "sessionId", sessionID, "err", err)
		}
	}
	if m == nil || m.store == nil {
		return time.Time{}, ""
	}
	b, err := m.store.GetBotBySession(ctx, userID, sessionID)
	if err != nil {
		return time.Time{}, ""
	}
	if b.Status == store.BotStatusPaused {
		return time.Time{}, ""
	}
	raw := strings.TrimSpace(b.NextWakeAt)
	if raw == "" {
		return time.Time{}, ""
	}
	t, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		t, err = time.Parse(time.RFC3339, raw)
	}
	if err != nil {
		return time.Time{}, ""
	}
	return t.UTC(), "wake"
}

// deliverBotServe 把本尊入站投进常驻 inbox；忙时开口走 Steer，wake 入队等闲。
func (m *Manager) deliverBotServe(ctx context.Context, req app.PromptEnqueueRequest) (string, error) {
	sessionID := NormalizeSessionID(req.SessionID)
	userID := strings.TrimSpace(req.UserID)
	beat := strings.TrimSpace(req.Beat)
	runID := strings.TrimSpace(req.EventID)
	if runID == "" {
		runID = uuid.NewString()
	}
	if err := m.EnsureBotServe(ctx, userID, sessionID); err != nil {
		if errors.Is(err, errBotServeLegacy) {
			return m.startPromptWhenIdle(ctx, PromptItem{
				UserID:      userID,
				SessionID:   sessionID,
				ChannelType: req.ChannelType,
				EventID:     runID,
				Text:        req.Text,
				RawPayload:  req.RawPayload,
				Meta:        req.Meta,
				Beat:        beat,
			})
		}
		return "", err
	}
	m.mu.RLock()
	bs := m.botServers[sessionID]
	m.mu.RUnlock()
	if bs == nil {
		return "", errors.New("bot serve missing after ensure")
	}

	if m.sessionHasActivePromptJob(sessionID) {
		if beat == "" {
			text := m.carryDueWake(ctx, userID, sessionID, req.Text)
			m.enqueueSteer(sessionID, userID, req.ChannelType, text)
			m.pushChannelIngress(sessionID, userID, text)
			return "", nil
		}
		// wake：入 inbox，本轮结束后立刻取。
		m.nudgeBotScheduled(bs, agentloop.BotInput{Text: req.Text, Beat: beat})
		return runID, nil
	}

	input := agentloop.BotInput{Text: req.Text, Beat: beat}
	if beat == "wake" {
		m.nudgeBotScheduled(bs, input)
	} else {
		select {
		case bs.inbox <- input:
		case <-ctx.Done():
			return "", ctx.Err()
		default:
			return "", errors.New("bot serve inbox full")
		}
	}
	m.rememberChannel(sessionID, req.ChannelType)
	return runID, nil
}

// carryDueWake 用户开口附上已到期的唤醒词。非本尊或读取失败时保持原文。
func (m *Manager) carryDueWake(ctx context.Context, userID, sessionID, text string) string {
	if m == nil || m.life == nil {
		return text
	}
	out, err := m.life.CarryDueWake(ctx, userID, sessionID, text)
	if err != nil {
		if !errors.Is(err, bots.ErrNotAssistantSession) {
			slog.Warn("carry due wake", "sessionId", sessionID, "err", err)
		}
		return text
	}
	return out
}

func (m *Manager) nudgeBotScheduled(bs *botServer, input agentloop.BotInput) {
	if bs == nil {
		return
	}
	if !bs.scheduledPending.CompareAndSwap(false, true) {
		return
	}
	if strings.TrimSpace(input.Beat) == "" {
		input.Beat = "wake"
	}
	select {
	case bs.inbox <- input:
	default:
		bs.scheduledPending.Store(false)
		slog.Warn("bot serve scheduled drop", "sessionId", bs.sessionID)
	}
}
