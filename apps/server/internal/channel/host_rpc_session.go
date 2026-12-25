package channel

// 会话操作与推送：session/list/wake 工具适配、长任务创建、通道/插件推送。
// 从 host_rpc.go 拆出（P35-B），主机工具调用与环境解析仍在 host_rpc.go。

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"

	"autoai/agent/internal/agentloop/tools"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/common/wsx"
	"autoai/agent/internal/kernel"

	"github.com/google/uuid"
)

// sessionOps 把 Store / AttachSession 接到 session MCP 工具。callerSessionID 是本尊时，创建的长任务挂到该助手下。
func (m *Manager) sessionOps(callerSessionID string) tools.SessionOps {
	return tools.SessionOps{
		List: func(ctx context.Context, userID string, p tools.SessionListParams) ([]map[string]any, error) {
			rows, assistantID, err := m.listSessionOpRows(ctx, userID, callerSessionID, p)
			if err != nil {
				return nil, err
			}
			ids := make([]string, 0, len(rows))
			for _, row := range rows {
				ids = append(ids, row.SessionID)
			}
			envs, err := m.store.ListSessionOverrideEnvsBatch(ctx, ids)
			if err != nil {
				return nil, err
			}
			out := make([]map[string]any, 0, len(rows))
			for _, row := range rows {
				item := sessionSummaryItem(row, m.IsSessionTurnRunning(row.SessionID), envs[row.SessionID])
				if assistantID != "" && row.SessionID == assistantID {
					item["assistant"] = true
				}
				out = append(out, item)
			}
			return out, nil
		},
		Create: func(ctx context.Context, userID string, p tools.SessionCreateParams) (map[string]any, error) {
			if _, err := m.store.GetBotBySession(ctx, userID, callerSessionID); err == nil {
				return m.createWorkerSession(ctx, userID, callerSessionID, p.SessionID)
			} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			return m.createPlainSession(ctx, userID, p)
		},
		View: func(ctx context.Context, userID string, p tools.SessionViewParams) (map[string]any, error) {
			owner, err := m.store.ResolveSessionOwnerUser(ctx, p.SessionID)
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return nil, err
				}
				return nil, err
			}
			if owner != userID {
				return nil, sql.ErrNoRows
			}
			page, err := store.NewSessionHistory(m.store).LoadCompactedReplayPage(ctx, userID, p.SessionID, store.CompactedReplayPageOptions{
				Limit:  p.Limit,
				Before: p.Before,
				After:  p.After,
			})
			if err != nil {
				return nil, err
			}
			messages := page.Messages
			if messages == nil {
				messages = []map[string]any{}
			}
			out := map[string]any{
				"sessionId":    p.SessionID,
				"items":        messages,
				"messages":     messages,
				"messageCount": page.MessageCount,
				"hasMore":      page.HasMore,
				"nextBefore":   page.NextBefore,
				"nextAfter":    page.NextAfter,
				"compact":      true,
			}
			if cu, err := m.store.GetSessionContextUsage(ctx, p.SessionID); err == nil && cu != nil {
				out["contextUsage"] = cu
			} else if page.ContextUsage != nil {
				out["contextUsage"] = page.ContextUsage
			}
			out["operatedFiles"] = m.ListSessionFilePaths(ctx, userID, p.SessionID)
			return out, nil
		},
		Prompt: func(ctx context.Context, userID string, p tools.SessionPromptParams) (map[string]any, error) {
			if p.Wait {
				return m.enqueueSessionIngressWait(ctx, userID, p)
			}
			return m.enqueueSessionIngress(ctx, userID, p, "")
		},
		Wake: func(ctx context.Context, userID string, p tools.SessionPromptParams) (map[string]any, error) {
			return m.enqueueSessionIngress(ctx, userID, p, "wake")
		},
		Append: func(ctx context.Context, userID string, p tools.SessionPromptParams) (map[string]any, error) {
			return m.appendSessionWake(ctx, userID, p)
		},
	}
}

// enqueueSessionIngress 与 WS prompt/wake 同语义：空 Beat 开口可 Steer。
// 本尊的 wake 走急件块；工人会话直接入队。
func (m *Manager) enqueueSessionIngress(ctx context.Context, userID string, p tools.SessionPromptParams, beat string) (map[string]any, error) {
	sessionID := strings.TrimSpace(p.SessionID)
	text := strings.TrimSpace(p.Text)
	if sessionID == "" {
		return nil, errors.New("sessionId is required")
	}
	if text == "" {
		return nil, errors.New("text is required")
	}
	owner, err := m.store.ResolveSessionOwnerUser(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if owner != userID {
		return nil, sql.ErrNoRows
	}
	beat = strings.TrimSpace(beat)
	if beat == "wake" && m.sessionIsAssistant(userID, sessionID) {
		return m.wakeAssistantSession(ctx, userID, sessionID, text)
	}
	return m.openScheduledTurn(ctx, userID, sessionID, text, beat)
}

// enqueueSessionIngressWait 开口后停在原地等目标会话本轮收口，把本轮最终回答作为 result 返回。
// 先登记等待再入队；轮结束时按登记顺序把回合终态带出的最终回答交给等待者。
// 等待期间调用方 ctx 取消就摘掉登记返回，目标会话照常跑完，回合结束后正常回报本尊。
func (m *Manager) enqueueSessionIngressWait(ctx context.Context, userID string, p tools.SessionPromptParams) (map[string]any, error) {
	sessionID := NormalizeSessionID(p.SessionID)
	text := strings.TrimSpace(p.Text)
	if sessionID == "" {
		return nil, errors.New("sessionId is required")
	}
	if text == "" {
		return nil, errors.New("text is required")
	}
	owner, err := m.store.ResolveSessionOwnerUser(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if owner != userID {
		return nil, sql.ErrNoRows
	}
	waiter := m.registerPromptWaiter(sessionID)
	out, err := m.openScheduledTurn(ctx, userID, sessionID, text, "")
	if err != nil {
		m.cancelPromptWaiter(sessionID, waiter)
		return nil, err
	}
	select {
	case res := <-waiter.ch:
		if strings.TrimSpace(res.Err) != "" {
			return nil, errors.New(res.Err)
		}
		out["result"] = res.Text
		return out, nil
	case <-ctx.Done():
		m.cancelPromptWaiter(sessionID, waiter)
		return nil, ctx.Err()
	}
}

// wakeAssistantSession 本尊的 Wake：先写入急件块。忙则留块等当前轮结束；空闲则清闹钟再开轮。
func (m *Manager) wakeAssistantSession(ctx context.Context, userID, sessionID, text string) (map[string]any, error) {
	if m.life == nil {
		return nil, errors.New("assistant life unavailable")
	}
	if err := m.life.AppendWake(ctx, userID, sessionID, "session", text); err != nil {
		return nil, err
	}
	if m.sessionHasActivePromptJob(sessionID) {
		m.pushBotWakeChanged(ctx, userID, sessionID)
		return map[string]any{"sessionId": sessionID, "appended": true}, nil
	}
	if err := m.disarmAssistantAlarm(ctx, userID, sessionID); err != nil {
		return nil, err
	}
	out, err := m.openScheduledTurn(ctx, userID, sessionID, text, "wake")
	if err != nil || scheduledRunID(out) == "" {
		if wakeErr := m.life.AppendWake(ctx, userID, sessionID, "session", text); wakeErr != nil && err == nil {
			err = wakeErr
		}
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (m *Manager) createWorkerSession(ctx context.Context, userID, assistantSessionID, taskID string) (map[string]any, error) {
	if m.life == nil {
		return nil, errors.New("long task unavailable")
	}
	sessionID, err := m.life.OpenWorker(ctx, userID, assistantSessionID, taskID)
	if err != nil {
		return nil, err
	}
	botID, err := m.store.SessionBotID(ctx, userID, sessionID)
	if err != nil {
		return nil, err
	}
	return sessionOpItem(ctx, m.store, userID, sessionID, botID), nil
}

func (m *Manager) createPlainSession(ctx context.Context, userID string, p tools.SessionCreateParams) (map[string]any, error) {
	result, err := m.AttachSession(ctx, app.SessionAttachRequest{
		UserID:    userID,
		SessionID: p.SessionID,
		Mode:      app.SessionAttachRecord,
		Env:       kernel.SessionTagPatch(p.Keepalive),
	})
	if err != nil {
		return nil, err
	}
	return sessionOpItem(ctx, m.store, result.UserID, result.SessionID, ""), nil
}

func sessionOpItem(ctx context.Context, st *store.Store, userID, sessionID, botID string) map[string]any {
	item := map[string]any{"sessionId": sessionID, "userId": userID, "botId": botID}
	if st == nil {
		return item
	}
	if env, err := st.GetSessionOverrideEnv(ctx, userID, sessionID); err == nil {
		for k, v := range kernel.SessionTagFields(env) {
			item[k] = v
		}
	}
	return item
}

// disarmAssistantAlarm 清掉共享闹钟，保留唤醒词块。没有绑定的助手时直接返回。
func (m *Manager) disarmAssistantAlarm(ctx context.Context, userID, sessionID string) error {
	b, err := m.store.GetBotBySession(ctx, userID, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = m.store.SetBotWakeAt(ctx, userID, b.ID, "")
	return err
}

func (m *Manager) openScheduledTurn(ctx context.Context, userID, sessionID, text, beat string) (map[string]any, error) {
	runID, err := m.EnqueuePrompt(ctx, app.PromptEnqueueRequest{
		UserID:      userID,
		SessionID:   sessionID,
		ChannelType: "scheduled",
		EventID:     uuid.NewString(),
		Text:        text,
		Beat:        beat,
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"sessionId": sessionID, "runId": runID}, nil
}

// appendSessionWake 与 WS type=append 同语义：只追加本通道下次醒来块。
func (m *Manager) appendSessionWake(ctx context.Context, userID string, p tools.SessionPromptParams) (map[string]any, error) {
	sessionID := strings.TrimSpace(p.SessionID)
	text := strings.TrimSpace(p.Text)
	if sessionID == "" {
		return nil, errors.New("sessionId is required")
	}
	if text == "" {
		return nil, errors.New("text is required")
	}
	owner, err := m.store.ResolveSessionOwnerUser(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if owner != userID {
		return nil, sql.ErrNoRows
	}
	if m.life == nil {
		return nil, errors.New("assistant life unavailable")
	}
	if err := m.life.AppendWake(ctx, userID, sessionID, "session", text); err != nil {
		return nil, err
	}
	m.pushBotWakeChanged(ctx, userID, sessionID)
	return map[string]any{"sessionId": sessionID, "appended": true}, nil
}

// listSessionOpRows 本尊调用时列名下长任务。长任务调用时列本尊和其它长任务，本尊行带 assistant。
func (m *Manager) listSessionOpRows(ctx context.Context, userID, callerSessionID string, p tools.SessionListParams) ([]store.SessionSummaryRecord, string, error) {
	if bot, err := m.store.GetBotBySession(ctx, userID, callerSessionID); err == nil {
		rows, err := m.store.ListBotWorkSessions(ctx, userID, bot.ID, bot.SessionID)
		if err != nil {
			return nil, "", err
		}
		return pageSessionRows(rows, p.Limit, p.Offset), bot.SessionID, nil
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, "", err
	}
	botID, err := m.store.SessionBotID(ctx, userID, callerSessionID)
	if err != nil {
		return nil, "", err
	}
	if botID != "" {
		bot, err := m.store.GetBot(ctx, userID, botID)
		if err != nil {
			return nil, "", err
		}
		rows, err := m.store.ListBotWorkSessions(ctx, userID, bot.ID, callerSessionID)
		if err != nil {
			return nil, "", err
		}
		return pageSessionRows(rows, p.Limit, p.Offset), bot.SessionID, nil
	}
	rows, err := m.store.QuerySessionSummaries(ctx, userID, store.SessionListQuery{
		Limit:  p.Limit,
		Offset: p.Offset,
	})
	return rows, "", err
}

// pushPluginCall 把插件工具调用阶段推给会话页面：start/result 进历史（页签重开后可回看），progress 只走实时。
// pluginCallPayload 把插件调用事件收成推送用的信封类型与载荷（纯函数，便于单测）。
func pluginCallPayload(ev tools.PluginCallEvent) (string, map[string]any) {
	data := map[string]any{
		"callId": ev.CallID,
		"plugin": ev.Plugin,
		"action": ev.Action,
		"view":   ev.View,
		"phase":  ev.Phase,
	}
	if ev.ToolUseID != "" {
		data["toolUseId"] = ev.ToolUseID
	}
	if ev.Input != nil {
		data["input"] = ev.Input
	}
	if ev.Chunk != "" {
		data["chunk"] = ev.Chunk
	}
	if ev.Output != nil {
		data["output"] = ev.Output
	}
	if ev.Error != "" {
		data["error"] = ev.Error
	}
	if toolType := strings.TrimSpace(ev.ToolType); toolType != "" {
		data["toolType"] = toolType
	}
	typ := "plugin.call"
	if ev.Phase == tools.PluginCallProgress {
		typ = "plugin.call.progress"
	}
	return typ, data
}

func (m *Manager) pushPluginCall(sessionID, owner string, ev tools.PluginCallEvent) {
	typ, data := pluginCallPayload(ev)
	if err := m.pushEnvelope(sessionID, wsx.NewRunnerEvent(sessionID, owner, typ, data)); err != nil {
		slog.Warn("plugin call push failed", "sessionId", sessionID, "plugin", ev.Plugin, "action", ev.Action, "phase", ev.Phase, "err", err)
	}
}

// pushChannelIngress 入站预览：忙时 Steer 尚未写成 item.completed 时，IM 先出用户气泡（只推不落）。
func (m *Manager) pushChannelIngress(sessionID, owner, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	if err := m.pushEnvelope(sessionID, wsx.NewRunnerEvent(sessionID, owner, TypeChannelIngress, map[string]any{
		"text": text,
	})); err != nil {
		slog.Warn("channel ingress push failed", "sessionId", sessionID, "err", err)
	}
}

// pushBotWakeChanged append 写入块表后推下次醒来快照，面板与闹钟入口即时刷新。
func (m *Manager) pushBotWakeChanged(ctx context.Context, owner, sessionID string) {
	owner, sessionID = strings.TrimSpace(owner), NormalizeSessionID(sessionID)
	if owner == "" || sessionID == "" || m.store == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	b, err := m.store.GetBotBySession(ctx, owner, sessionID)
	if err != nil {
		return
	}
	if err := m.pushEnvelope(sessionID, wsx.NewRunnerEvent(sessionID, owner, TypeBotWakeChanged, map[string]any{
		"id":         b.ID,
		"sessionId":  b.SessionID,
		"nextWakeAt": b.NextWakeAt,
		"wakeText":   store.BotWakeFocus(b.WakeText),
		"wakeBlocks": store.ParseWakeBlocks(b.WakeText),
		"wakeCron":   store.ParseWakeCron(b.WakeCron),
	})); err != nil {
		slog.Warn("bot wake changed push failed", "sessionId", sessionID, "err", err)
	}
}

// pushChannelReply 把 Reply 工具的一条用户可见消息推给通道 listen（落库 + WS）。
func (m *Manager) pushChannelReply(sessionID, owner string, data map[string]any) {
	if data == nil {
		data = map[string]any{}
	}
	if err := m.pushEnvelope(sessionID, wsx.NewRunnerEvent(sessionID, owner, TypeChannelReply, data)); err != nil {
		slog.Warn("channel reply push failed", "sessionId", sessionID, "kind", data["kind"], "err", err)
	} else if channelReplyDelivers(data) {
		m.markChannelReplyOK(sessionID)
		m.fireReplySent(sessionID, owner, data)
	}
	// 语音交接中：仅当本 Reply 属于交接 run 时口述回 Omni。
	if m.voiceHub != nil {
		kind, _ := data["kind"].(string)
		text, _ := data["text"].(string)
		if strings.EqualFold(strings.TrimSpace(kind), "text") && strings.TrimSpace(text) != "" {
			m.voiceHub.SpeakHandoffReply(sessionID, text, m.activePromptRunID(sessionID))
		}
	}
}

func (m *Manager) markChannelReplyOK(sessionID string) {
	if m == nil {
		return
	}
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.turnState(sessionID).ChannelReplyOK = true
}
