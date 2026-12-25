package channel

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"autoai/agent/internal/agentloop/tools"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/wsx"
	"autoai/agent/internal/desktop"
	"autoai/agent/internal/kernel"
)

// EmitEvent 实现 RuntimeManager：在会话插件里匹配订阅者并投递。
// 通知投给全部订阅者、后台执行。请求交给一个订阅者（指定的、唯一的或按 order 第一个）并等待结果。
// im.reply 不走插件动作：宿主把它推成唤醒通道上的 wake.reply，每个绑定各自发送。
func (m *Manager) EmitEvent(ctx context.Context, sessionID string, req app.EventRequest) (app.EventResult, error) {
	sessionID = NormalizeSessionID(sessionID)
	req.Event = strings.TrimSpace(req.Event)
	if sessionID == "" || req.Event == "" {
		return app.EventResult{}, errors.New("sessionId and event are required")
	}
	if req.Payload == nil {
		req.Payload = map[string]any{}
	}
	if req.Event == kernel.EventSessionSleep || req.Event == kernel.EventSessionDuty || req.Event == kernel.EventSessionCron {
		sess, ok := m.sessionInfo(sessionID)
		if !ok {
			return app.EventResult{}, errors.New("session is not attached")
		}
		if m.life == nil {
			return app.EventResult{}, errors.New("assistant life unavailable")
		}
		var err error
		if req.Event == kernel.EventSessionSleep {
			if m.sessionHasActivePromptJob(sessionID) {
				err = m.life.StageSleep(ctx, sess.UserID, sessionID, req.Payload)
			} else {
				err = m.life.Sleep(ctx, sess.UserID, sessionID, req.Payload)
			}
			if err != nil {
				return app.EventResult{}, err
			}
			// sleep 表示本轮收工：停掉 Cursor/AgentLoop，defer 里 CommitSleep 才写入闹钟与唤醒词。
			m.endTurnAwaitingUser(sessionID, "session_sleep")
			return app.EventResult{Delivered: 1}, nil
		}
		if req.Event == kernel.EventSessionCron {
			err = m.life.Cron(ctx, sess.UserID, sessionID, req.Payload)
			if err != nil {
				return app.EventResult{}, err
			}
			m.pushBotWakeChanged(ctx, sess.UserID, sessionID)
			return app.EventResult{Delivered: 1}, nil
		}
		err = m.life.Duty(ctx, sess.UserID, sessionID, req.Payload)
		if err != nil {
			return app.EventResult{}, err
		}
		return app.EventResult{Delivered: 1}, nil
	}
	// Emit question：与 Reply type=form 同形（登记待决策 + channel.reply，立刻返回）。
	if req.Event == EventQuestion && req.Mode == kernel.EventRequest {
		return m.emitQuestionHostForm(ctx, sessionID, req)
	}
	if req.Event == EventIMReply {
		return m.pushWakeReply(ctx, sessionID, req.Payload)
	}
	sess, ok := m.sessionInfo(sessionID)
	if !ok {
		return app.EventResult{}, errors.New("session is not attached")
	}
	tc, err := m.hostToolContext(ctx, sessionID, sess)
	if err != nil {
		return app.EventResult{}, err
	}
	tc.ToolUseID = strings.TrimSpace(req.ToolUseID)
	subs := kernel.SubscribersOf(tc.EnabledPlugins, req.Event, req.Payload)
	if m.sessionIsLongTask(sess.UserID, sessionID) {
		subs = kernel.WithoutChannelSubscribers(subs, tc.EnabledPlugins)
	}
	if req.Plugin != "" {
		subs = pickSubscriber(subs, req.Plugin, req.Action)
		if len(subs) == 0 {
			return app.EventResult{}, fmt.Errorf("插件 %s 的动作 %s 未订阅事件 %s", req.Plugin, req.Action, req.Event)
		}
	}
	switch req.Mode {
	case kernel.EventNotify:
		for _, sub := range subs {
			go m.deliverNotify(tc, sessionID, req, sub)
		}
		return app.EventResult{Delivered: len(subs)}, nil
	case kernel.EventRequest:
		if len(subs) == 0 {
			return app.EventResult{NoSubscriber: true}, nil
		}
		if req.Choose && len(subs) > 1 {
			out := make([]app.EventSubscriber, 0, len(subs))
			for _, sub := range subs {
				out = append(out, app.EventSubscriber{Plugin: sub.Plugin, Action: sub.Action, Title: sub.Title})
			}
			return app.EventResult{Candidates: out}, nil
		}
		data, err := tools.InvokeAction(ctx, tc, subs[0].Plugin, subs[0].Action, req.Payload)
		if err != nil {
			return app.EventResult{}, err
		}
		return app.EventResult{Result: data, Delivered: 1}, nil
	default:
		return app.EventResult{}, fmt.Errorf("unknown event mode %q", req.Mode)
	}
}

// toolEventEmitter 是会话里 Emit 工具的广播入口。
func (m *Manager) toolEventEmitter(sessionID string) func(context.Context, string, map[string]any, string) (tools.EventOutcome, error) {
	return func(ctx context.Context, event string, payload map[string]any, mode string) (tools.EventOutcome, error) {
		res, err := m.EmitEvent(ctx, sessionID, app.EventRequest{Event: event, Payload: payload, Mode: mode})
		if err != nil {
			return tools.EventOutcome{}, err
		}
		return tools.EventOutcome{Result: res.Result, Delivered: res.Delivered, NoSubscriber: res.NoSubscriber}, nil
	}
}

// runTurnStarted 本轮开始前并行执行 turn.started 的订阅者，返回执行后的会话级存储；任一订阅者失败则本轮不开始。
func (m *Manager) runTurnStarted(ctx context.Context, user, sessionID string, b kernel.Bundle, stored map[string]string) (map[string]string, error) {
	subs := b.Subscribers(kernel.EventTurnStarted, map[string]any{})
	if len(subs) == 0 {
		return stored, nil
	}
	desktop.ReportProgress(ctx, fmt.Sprintf("执行插件（%d）", len(subs)))
	errCh := make(chan error, len(subs))
	for _, sub := range subs {
		sub := sub
		go func() {
			started := time.Now()
			call := tools.PluginActionCall{Plugin: sub.Plugin, Action: sub.Action, Input: map[string]any{}}
			_, err := m.runPluginAction(ctx, user, sessionID, call)
			slog.Info("turn.started subscriber", "sessionId", sessionID, "plugin", sub.Plugin, "action", sub.Action, "ms", time.Since(started).Milliseconds(), "ok", err == nil)
			if err != nil {
				errCh <- fmt.Errorf("%s：插件 %s 的动作 %s 失败: %w", kernel.EventTurnStarted, sub.Plugin, sub.Action, err)
				return
			}
			errCh <- nil
		}()
	}
	var first error
	for range subs {
		if err := <-errCh; err != nil && first == nil {
			first = err
		}
	}
	if first != nil {
		return nil, first
	}
	return m.sessionOverrideEnv(ctx, user, sessionID)
}

// runLifecycle 按订阅顺序执行平台生命周期事件。failTurn 为真时任一订阅者失败则返回错误。
func (m *Manager) runLifecycle(ctx context.Context, user, sessionID, event string, payload map[string]any, failTurn bool) error {
	if m == nil || m.kernel == nil || strings.TrimSpace(event) == "" {
		return nil
	}
	env, err := m.sessionOverrideEnv(ctx, user, sessionID)
	if err != nil {
		if failTurn {
			return err
		}
		slog.Warn("lifecycle env", "sessionId", sessionID, "event", event, "err", err)
		return nil
	}
	b, err := m.kernel.ResolveSession(ctx, user, sessionID, env)
	if err != nil {
		if failTurn {
			return err
		}
		slog.Warn("lifecycle resolve", "sessionId", sessionID, "event", event, "err", err)
		return nil
	}
	if payload == nil {
		payload = map[string]any{}
	}
	if err := m.deliverSubscribers(ctx, user, sessionID, event, b, payload, failTurn); err != nil {
		return err
	}
	if event == kernel.EventTurnEnded && m.life != nil {
		beat := stringValue(payload["beat"], "")
		if m.takeCompactContinueHit(sessionID) {
			m.armCompactContinue(sessionID)
		} else {
			kind := m.takeTaskReportKind(sessionID)
			if beat != "dream" && kind != taskReportSkip && !m.hasPromptWaiter(sessionID) {
				if kind == "" {
					kind = kernel.TaskReportEnded
				}
				if err := m.life.ReportTask(ctx, user, sessionID, kind); err != nil {
					slog.Warn("assistant report task", "sessionId", sessionID, "err", err)
				}
			}
		}
		used := intFromUsageAny(payload["contextUsed"])
		if err := m.life.MaybeCompress(ctx, user, sessionID, used, beat); err != nil {
			slog.Warn("assistant compact", "sessionId", sessionID, "err", err)
		}
	}
	return nil
}

func (m *Manager) deliverSubscribers(ctx context.Context, user, sessionID, event string, b kernel.Bundle, payload map[string]any, failTurn bool) error {
	if payload == nil {
		payload = map[string]any{}
	}
	for _, sub := range b.Subscribers(event, payload) {
		desktop.ReportProgress(ctx, "执行插件 "+sub.Plugin+" · "+sub.Action)
		started := time.Now()
		call := tools.PluginActionCall{Plugin: sub.Plugin, Action: sub.Action, Input: payload}
		_, err := m.runPluginAction(ctx, user, sessionID, call)
		slog.Info("lifecycle subscriber", "sessionId", sessionID, "event", event, "plugin", sub.Plugin, "action", sub.Action, "ms", time.Since(started).Milliseconds(), "ok", err == nil)
		if err != nil {
			if failTurn {
				return fmt.Errorf("%s：插件 %s 的动作 %s 失败: %w", event, sub.Plugin, sub.Action, err)
			}
			slog.Warn("lifecycle subscriber failed", "sessionId", sessionID, "event", event, "plugin", sub.Plugin, "action", sub.Action, "err", err)
		}
	}
	return nil
}

// EventIMReply 模型把一条唤醒出站交给宿主的事件名。投递是 wake.reply，不是插件动作。
const EventIMReply = "im.reply"

func wakeString(payload map[string]any, keys ...string) string {
	for _, key := range keys {
		value, ok := payload[key]
		if !ok || value == nil {
			continue
		}
		text := strings.TrimSpace(fmt.Sprint(value))
		if text != "" && text != "<nil>" {
			return text
		}
	}
	return ""
}

func wakeReplyData(payload map[string]any) (map[string]any, error) {
	if payload == nil {
		payload = map[string]any{}
	}
	text := wakeString(payload, "text", "message")
	filePath := wakeString(payload, "absPath", "path")
	if text == "" && filePath == "" {
		return nil, errors.New("text required")
	}
	peer := wakeString(payload, "peer", "account", "user", "group")
	if peer == "" {
		return nil, errors.New("peer required")
	}
	chatType := strings.ToLower(wakeString(payload, "chatType", "chat_type"))
	if chatType != "group" {
		chatType = "single"
	}
	out := map[string]any{"peer": peer, "chatType": chatType}
	if text != "" {
		out["text"] = text
	}
	if filePath == "" {
		return out, nil
	}
	kind := strings.ToLower(wakeString(payload, "kind", "type"))
	if kind != "image" && kind != "video" && kind != "file" {
		kind = "file"
	}
	out["kind"] = kind
	out["absPath"] = filePath
	if path := wakeString(payload, "path"); path != "" {
		out["path"] = path
	}
	for _, key := range []string{"name", "mime", "title"} {
		if value := wakeString(payload, key); value != "" {
			out[key] = value
		}
	}
	return out, nil
}

// reviewWakeText 唤醒出站发出前把正文交给订阅者改写（回复把关插件订阅 wake.reply.before）：
// 请求模式取第一个订阅者，它返回的 text 成为发出正文；没有订阅者时正文原样发出，订阅者报错则整条不发。
func (m *Manager) reviewWakeText(ctx context.Context, sessionID string, payload map[string]any) (map[string]any, error) {
	text := strings.TrimSpace(wakeString(payload, "text", "message"))
	if text == "" {
		return payload, nil
	}
	reviewPayload := map[string]any{
		"sessionId": sessionID,
		"text":      text,
	}
	if kind := wakeString(payload, "kind", "type"); kind != "" {
		reviewPayload["kind"] = kind
	}
	if title := wakeString(payload, "title", "name"); title != "" {
		reviewPayload["title"] = title
	}
	out, err := m.toolEventEmitter(sessionID)(ctx, kernel.EventWakeReplyBefore, reviewPayload, kernel.EventRequest)
	if err != nil {
		return nil, err
	}
	if out.NoSubscriber {
		return payload, nil
	}
	revised := strings.TrimSpace(stringValue(out.Result["text"], ""))
	if revised == "" {
		return nil, errors.New("wake reply review returned empty text")
	}
	payload["text"] = revised
	return payload, nil
}

// fireReplySent 一条用户可见消息送达后广播 reply.sent 给本会话订阅插件。
// 异步投递：订阅者执行慢只拖它自己的 goroutine，不挡发送方收口。
func (m *Manager) fireReplySent(sessionID, owner string, data map[string]any) {
	kind := stringValue(data["kind"], "")
	if kind == "" && strings.TrimSpace(stringValue(data["text"], "")) != "" {
		kind = tools.ReplyKindText
	}
	payload := map[string]any{
		"sessionId": sessionID,
		"kind":      kind,
	}
	if text := strings.TrimSpace(stringValue(data["text"], "")); text != "" {
		payload["text"] = text
	}
	if title := strings.TrimSpace(stringValue(data["title"], "")); title != "" {
		payload["title"] = title
	}
	go func() {
		_ = m.runLifecycle(context.Background(), owner, sessionID, kernel.EventReplySent, payload, false)
	}()
}

// pushWakeReply 把唤醒出站推到该会话的 listen。唤醒绑定各自发送，通道绑定不收这条。
func (m *Manager) pushWakeReply(ctx context.Context, sessionID string, payload map[string]any) (app.EventResult, error) {
	payload, err := m.resolveWakeMedia(ctx, sessionID, payload)
	if err != nil {
		return app.EventResult{}, err
	}
	payload, err = m.reviewWakeText(ctx, sessionID, payload)
	if err != nil {
		return app.EventResult{}, err
	}
	data, err := wakeReplyData(payload)
	if err != nil {
		return app.EventResult{}, err
	}
	sess, ok := m.sessionInfo(sessionID)
	if !ok {
		return app.EventResult{}, errors.New("session is not attached")
	}
	if err := m.pushEnvelope(sessionID, wsx.NewRunnerEvent(sessionID, sess.UserID, TypeWakeReply, data)); err != nil {
		return app.EventResult{}, err
	}
	m.fireReplySent(sessionID, sess.UserID, data)
	return app.EventResult{Result: data, Delivered: 1}, nil
}

// resolveWakeMedia 把唤醒出站里的工作区路径解成 listen 能打开的附件字段。
func (m *Manager) resolveWakeMedia(ctx context.Context, sessionID string, payload map[string]any) (map[string]any, error) {
	if payload == nil {
		return map[string]any{}, nil
	}
	raw := wakeString(payload, "path", "absPath")
	if raw == "" {
		return payload, nil
	}
	sess, ok := m.sessionInfo(sessionID)
	if !ok {
		return nil, errors.New("session is not attached")
	}
	tc, err := m.hostToolContext(ctx, sessionID, sess)
	if err != nil {
		return nil, err
	}
	kind := strings.ToLower(wakeString(payload, "kind", "type"))
	if kind != "image" && kind != "video" && kind != "file" {
		kind = "file"
	}
	media, fail := tools.ResolveReplyMedia(tc, raw, wakeString(payload, "title", "name"), kind)
	if fail.IsError {
		return nil, errors.New(fail.Content)
	}
	out := make(map[string]any, len(payload)+len(media))
	for key, value := range payload {
		out[key] = value
	}
	for key, value := range media {
		out[key] = value
	}
	return out, nil
}

// deliverNotify 后台执行一个通知订阅者。失败时推 event.failed 给会话页面。
func (m *Manager) deliverNotify(tc *tools.Context, sessionID string, req app.EventRequest, sub kernel.Subscriber) {
	_, err := tools.InvokeAction(context.Background(), tc, sub.Plugin, sub.Action, req.Payload)
	if err == nil {
		return
	}
	slog.Warn("event notify failed", "sessionId", sessionID, "event", req.Event, "plugin", sub.Plugin, "action", sub.Action, "err", err)
	data := map[string]any{"event": req.Event, "plugin": sub.Plugin, "action": sub.Action, "error": err.Error()}
	if perr := m.pushEnvelope(sessionID, wsx.NewRunnerEvent(sessionID, tc.UserID, EventFailed, data)); perr != nil {
		slog.Warn("event.failed push failed", "sessionId", sessionID, "event", req.Event, "err", perr)
	}
}

// EventFailed 通知模式下订阅者执行失败时推给会话页面的信封类型：data 为 {event, plugin, action, error}。
const EventFailed = "event.failed"

func pickSubscriber(subs []kernel.Subscriber, plugin, action string) []kernel.Subscriber {
	for _, sub := range subs {
		if sub.Plugin == plugin && sub.Action == action {
			return []kernel.Subscriber{sub}
		}
	}
	return nil
}
