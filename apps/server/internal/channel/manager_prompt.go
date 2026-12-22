package channel

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"time"

	"autoai/agent/internal/bots"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/common/wsx"
	"autoai/agent/internal/desktop"
	"autoai/agent/internal/kernel"
	"autoai/agent/internal/nodes"

	"github.com/google/uuid"
)

// EnqueuePrompt 实现 RuntimeManager：立刻启动一轮 prompt（无持久化队列）；忙时等到上一轮退出。
// agentloop 本尊：投常驻 BotServe；Cursor / 快速模式：原 ExecutePrompt 路径。
func (m *Manager) EnqueuePrompt(ctx context.Context, req app.PromptEnqueueRequest) (string, error) {
	if m.life != nil {
		if err := m.life.AllowTurn(ctx, req.UserID, req.SessionID); err != nil {
			return "", err
		}
		switch strings.TrimSpace(req.Beat) {
		case "wake":
			if err := m.life.AllowWake(ctx, req.UserID, req.SessionID); err != nil {
				return "", err
			}
		case "dream":
			if err := m.life.AllowDream(ctx, req.UserID, req.SessionID); err != nil {
				return "", err
			}
			if err := m.stampDreamBaseline(ctx, req.UserID, req.SessionID); err != nil {
				return "", err
			}
		}
	}
	m.recordUserActivity(ctx, req)
	if m.botEternalEligible(ctx, req.UserID, req.SessionID) {
		return m.deliverBotServe(ctx, req)
	}
	return m.startPromptWhenIdle(ctx, PromptItem{
		UserID:      req.UserID,
		SessionID:   req.SessionID,
		ChannelType: req.ChannelType,
		EventID:     req.EventID,
		Text:        req.Text,
		RawPayload:  req.RawPayload,
		Meta:        req.Meta,
		Beat:        req.Beat,
	})
}

// stampDreamBaseline 把做梦长任务的角色写进会话基线。议程仍由插件唤醒词给出。
func (m *Manager) stampDreamBaseline(ctx context.Context, userID, sessionID string) error {
	if m == nil || m.store == nil {
		return nil
	}
	return m.store.UpsertSessionOverrideEnv(ctx, userID, sessionID, map[string]string{
		kernel.KeyPromptBaseline: bots.DreamBaseline,
	})
}

// HandleSessionMessage 处理通道控制消息。
// type=prompt（或缺省）：开口，空 Beat，忙时可 Steer。
// type=wake：唤醒，Beat=wake；忙则等闲再开。
// type=append：只追加本通道下次醒来词，不开轮。
// wakeTarget=worker 时带 workerId：平台保证这条长任务存在，wake 与 append 都直接入队到该会话。
func (m *Manager) HandleSessionMessage(ctx context.Context, sessionID, channel string, payload []byte) error {
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" {
		return errors.New("sessionId is required")
	}
	if handled, err := m.handleControlMessage(ctx, sessionID, payload); handled || err != nil {
		return err
	}
	isPrompt := wsPayloadIsUserPrompt(payload)
	isWake := wsPayloadIsWake(payload)
	isAppend := wsPayloadIsAppend(payload)
	if !isPrompt && !isWake && !isAppend {
		return nil
	}
	session, ok := m.sessionInfo(sessionID)
	if !ok {
		return errors.New("session is not attached")
	}
	channel = strings.TrimSpace(channel)
	if channel == "" {
		channel = app.ChannelWeb
	}
	// v2 节点路由（M4.2）：会话归属 owner_node_id 非空的 bot 时，prompt 直接发到节点；
	// M5.6 / S8 起受 WS_BOT_HOST（默认 gateway）与灰度约束：未命中时显式回落既有 backend，
	// 且不向节点发 turn.prompt（同一 bot 不双跑）。
	if isPrompt && m.nodeBridge != nil {
		route, routeErr := m.nodeBridge.RouteNodeSession(ctx, session.UserID, sessionID)
		if routeErr != nil {
			_ = m.pushNodeSessionError(sessionID, session.UserID, "v2_route_failed", "读取节点路由失败，请稍后重试")
			return routeErr
		}
		if route.Managed && nodes.ShouldRouteToRuntime(route.BotID, session.UserID) {
			return m.handleV2Prompt(ctx, session.UserID, sessionID, channel, payload, route)
		}
	}
	text := promptTextFromPayload(payload)
	target, err := m.pluginTurnTarget(ctx, session.UserID, sessionID, payload, isAppend || isWake)
	if err != nil {
		_ = m.pushEnvelope(sessionID, wsx.NewSnapshot(sessionID, session.UserID, "session.error", httpx.ErrorPayload(err.Error())))
		return err
	}
	if target.worker {
		sessionID = target.sessionID
		var ok bool
		session, ok = m.sessionInfo(sessionID)
		if !ok {
			return errors.New("session is not attached")
		}
	}
	if isAppend && !target.worker {
		if m.life == nil {
			return errors.New("assistant life unavailable")
		}
		if err := m.life.AppendWake(ctx, session.UserID, sessionID, channel, text); err != nil {
			_ = m.pushEnvelope(sessionID, wsx.NewSnapshot(sessionID, session.UserID, "session.error", httpx.ErrorPayload(err.Error())))
			return err
		}
		m.pushBotWakeChanged(ctx, session.UserID, sessionID)
		return nil
	}
	beat := target.beat
	if beat == "" {
		beat = wsIngressBeat(payload)
	}
	// 本尊常驻在回合里用冷启动留下的插件集投递。入队前再解析会挡在回显前面。
	if !m.botEternalEligible(ctx, session.UserID, sessionID) {
		_ = m.runLifecycle(ctx, session.UserID, sessionID, kernel.EventSessionUserMessage, map[string]any{"text": text}, false)
	}
	_, err = m.EnqueuePrompt(ctx, app.PromptEnqueueRequest{
		UserID:      session.UserID,
		SessionID:   sessionID,
		ChannelType: channel,
		Text:        text,
		Beat:        beat,
		RawPayload:  append([]byte(nil), payload...),
		Meta:        map[string]any{"raw_payload": string(payload)},
	})
	if err != nil {
		_ = m.pushEnvelope(sessionID, wsx.NewSnapshot(sessionID, session.UserID, "session.error", httpx.ErrorPayload(err.Error())))
		return err
	}
	return nil
}

// allowQueuedProgress 迟到的 queued 不能盖住已经出队后的阶段。
func (m *Manager) allowQueuedProgress(sessionID string) bool {
	_, current, _, _, _ := m.SessionTurnRuntimeSnapshot(sessionID)
	switch current {
	case "", "queued", queryProgressPhaseWaitingBackground:
		return true
	default:
		return false
	}
}

// pushQueryProgress 推真实 turn 阶段。phase 必须是当前正在做的事，禁止用 running 占位。
// detail 非空时写入 toolName，前端状态行优先显示该文案（例如「安装插件 foo」）。
func (m *Manager) pushQueryProgress(sessionID, userID, phase string, detail ...string) {
	sessionID = NormalizeSessionID(sessionID)
	phase = strings.TrimSpace(phase)
	if m == nil || sessionID == "" || phase == "" {
		return
	}
	if phase == "queued" && !m.allowQueuedProgress(sessionID) {
		return
	}
	data := map[string]any{"phase": phase}
	if len(detail) > 0 {
		if d := strings.TrimSpace(detail[0]); d != "" {
			data["toolName"] = d
		}
	}
	_ = m.pushEnvelope(sessionID, wsx.Envelope{
		ProtocolVersion: wsx.ProtocolVersion,
		EventID:         uuid.NewString(),
		SessionID:       sessionID,
		RunID:           "main",
		Seq:             m.nextSeq(sessionID),
		Timestamp:       time.Now().UTC(),
		OwnerUserID:     strings.TrimSpace(userID),
		Kind:            "delta",
		Type:            "turn.progress",
		Data:            data,
	})
}

// withTurnProgress 让 Ensure / 插件同步 / Cursor 安装把细节推到 loading_context。
func (m *Manager) withTurnProgress(ctx context.Context, sessionID, userID string) context.Context {
	sessionID = NormalizeSessionID(sessionID)
	userID = strings.TrimSpace(userID)
	if m == nil || sessionID == "" {
		return ctx
	}
	return desktop.WithProgress(ctx, func(detail string) {
		m.pushQueryProgress(sessionID, userID, "loading_context", detail)
	})
}

// queryProgressPhaseWaitingBackground 与 TS WS_PHASE_WAITING_BACKGROUND 对齐。
const queryProgressPhaseWaitingBackground = "waiting_background"

func (m *Manager) isWaitingBackgroundDrain(sessionID string) bool {
	_, phase, _, _, _ := m.SessionTurnRuntimeSnapshot(sessionID)
	return phase == queryProgressPhaseWaitingBackground
}

// preemptBackgroundDrain 发 session/cancel + 取消 CallStream，使 drain 经 isAborted 退出并释放 prompt 门闩。
func (m *Manager) preemptBackgroundDrain(sessionID string) {
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" {
		return
	}
	be := m.backendForSession(sessionID)
	slog.Warn("preemptBackgroundDrain",
		"sessionId", sessionID,
		"reason", "new_prompt_while_waiting_background",
		"hasBackend", be != nil,
		"hasActivePrompt", m.hasActivePrompt(sessionID),
	)
	if be != nil {
		be.NotifyCancel()
	}
	m.cancelActivePrompt(sessionID, "preemptBackgroundDrain")
}

// ExecutePrompt 是浏览器和 channel 共用的 prompt bridge。
func (m *Manager) ExecutePrompt(ctx context.Context, job PromptJob, payload []byte) error {
	if m == nil || m.store == nil {
		return errors.New("store is not initialized")
	}
	sessionID := NormalizeSessionID(job.SessionID)
	if sessionID == "" {
		return nil
	}
	if strings.TrimSpace(job.UserID) == "" {
		return errors.New("userId is required")
	}
	// M5.6 / S8：wake / dream / 计划续跑等不经过通道消息的入口，命中灰度时由 runtime 接管。
	if handled, err := m.executePromptOnRuntimeHost(ctx, job, sessionID); handled {
		return err
	}
	startGen := m.currentUserStopGen(sessionID)
	// 先加载会话/runner，此时还没调模型；细节经 withTurnProgress 推到状态行。
	m.pushQueryProgress(sessionID, job.UserID, "loading_context", "加载会话")
	ctx = m.withTurnProgress(ctx, sessionID, job.UserID)
	if payload == nil {
		payload, _ = json.Marshal(map[string]any{"type": "prompt", "text": job.Text, "source": job.Source, "meta": job.Metadata})
	}
	attached, err := m.AttachSession(ctx, app.SessionAttachRequest{UserID: job.UserID, SessionID: sessionID, Mode: app.SessionAttachHeadless})
	if err != nil {
		return err
	}
	operDir, err := m.operWorkspaceDir(attached.UserID)
	if err != nil {
		return err
	}
	desktop.ReportProgress(ctx, "读取会话配置")
	sessionEnv, err := m.sessionOverrideEnv(ctx, attached.UserID, sessionID)
	if err != nil {
		return err
	}
	desktop.ReportProgress(ctx, "解析插件与模型")
	bundle, err := m.kernel.ResolveSession(ctx, attached.UserID, sessionID, sessionEnv)
	if err != nil {
		return err
	}
	if sessionEnv, err = m.runTurnStarted(ctx, attached.UserID, sessionID, bundle, sessionEnv); err != nil {
		return err
	}
	desktop.ReportProgress(ctx, "准备运行时")
	spec, err := m.kernel.BuildRuntimeSpec(ctx, bundle, withSessionPermissionDefaults(sessionEnv), m.platformEnv(attached.UserID, sessionID, bundle.Terminal.Workspace))
	if err != nil {
		return err
	}
	spec = m.prepareRuntimeSpec(ctx, attached.UserID, sessionID, spec)
	runtimeSnapshot, err := m.createRuntimeSnapshot(ctx, sessionID, attached.UserID, spec)
	if err != nil {
		return err
	}
	slog.Info("runtime spec", "sessionId", sessionID, "userId", attached.UserID, "protocol", spec.Model.Protocol, "model", spec.Model.Name)
	desktop.ReportProgress(ctx, "连接工作环境")
	be, err := m.openBackend(ctx, sessionID, attached.UserID, operDir, spec, runtimeSnapshot)
	if err != nil {
		return err
	}
	if be == nil {
		return errBackendNotReady
	}
	if err := be.RunPrompt(ctx, promptRun{
		Job:      job,
		UserID:   attached.UserID,
		OperDir:  operDir,
		Spec:     spec,
		Snapshot: runtimeSnapshot,
		Payload:  payload,
	}); err != nil {
		return err
	}
	if m.stoppedSince(sessionID, startGen) {
		return nil
	}
	_ = m.runLifecycle(ctx, attached.UserID, sessionID, kernel.EventTurnEnded, map[string]any{
		"channel":     job.Plan.ChannelType,
		"source":      job.Source,
		"beat":        jobBeat(job),
		"contextUsed": m.sessionContextUsed(sessionID),
	}, false)
	if sessionEnv, err := m.sessionOverrideEnv(ctx, attached.UserID, sessionID); err == nil && kernel.EnvFlag(sessionEnv, kernel.KeySessionKeepalive) {
		return nil
	}
	be.Close("exit_policy_after_turn")
	return nil
}

// handleControlMessage 处理浏览器控制消息，避免被当成用户 prompt 进入模型上下文。
func (m *Manager) handleControlMessage(ctx context.Context, sessionID string, payload []byte) (bool, error) {
	var msg map[string]any
	if err := json.Unmarshal(payload, &msg); err != nil {
		return false, nil
	}
	msgType := stringValue(msg["type"], "")
	switch msgType {
	case "abort", "permission.response":
	default:
		return false, nil
	}
	session, ok := m.sessionInfo(sessionID)
	if !ok {
		return true, errors.New("session is not attached")
	}
	be := m.backendForSession(sessionID)
	proto := ""
	alive := false
	if be != nil {
		proto = be.Protocol()
		alive = be.Alive()
	}
	slog.Warn("session control message",
		"sessionId", sessionID,
		"userId", session.UserID,
		"type", msgType,
		"backend", proto,
		"backendAlive", alive,
		"turnRunning", m.IsSessionTurnRunning(sessionID),
		"hasActivePrompt", m.hasActivePrompt(sessionID),
	)
	switch msgType {
	case "abort":
		// v2 节点会话：abort 转发 turn.cancel（节点侧协作式取消），不走本地 stopSessionTurn。
		if m.nodeBridge != nil {
			if route, routeErr := m.nodeBridge.RouteNodeSession(ctx, session.UserID, sessionID); routeErr == nil && route.Managed {
				return true, m.handleV2Abort(ctx, session.UserID, sessionID, msg, route)
			}
		}
		m.stopSessionTurn(sessionID, session.UserID, "abort", "aborted by user")
		return true, nil
	case "permission.response":
		// v2 节点会话（M4.4）：命中待决时转交 nodes 并回 permission.response；未命中再走本地 backend。
		if m.nodeBridge != nil {
			requestID := strings.TrimSpace(stringValue(msg["requestId"], ""))
			behavior := strings.ToLower(strings.TrimSpace(stringValue(msg["behavior"], "")))
			if behavior == "" {
				behavior = strings.ToLower(strings.TrimSpace(stringValue(msg["decision"], "")))
			}
			if requestID != "" {
				handled, err := m.nodeBridge.RespondNodePermission(ctx, session.UserID, sessionID, requestID, behavior)
				if err != nil {
					return true, err
				}
				if handled {
					return true, nil
				}
			}
		}
		if be == nil || !be.Alive() {
			return true, errors.New("session backend 未就绪，无法应答 Build/权限")
		}
		if err := be.RespondPermission(msg); err != nil {
			return true, err
		}
		// Build 批准 CreatePlan：权威模式改为 agent，并记下待续跑。
		behavior := strings.TrimSpace(stringValue(msg["behavior"], ""))
		toolName := strings.TrimSpace(stringValue(msg["toolName"], ""))
		if behavior == "allow" && toolName == "CreatePlan" {
			m.rememberCursorUserMode(sessionID, "agent")
			m.markPendingPlanExecute(sessionID)
		}
		return true, nil
	default:
		return true, nil
	}
}
