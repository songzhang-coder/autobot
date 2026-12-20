package agentloop

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"autoai/agent/internal/agentloop/llm"
	"autoai/agent/internal/agentloop/stream"
	"autoai/agent/internal/agentloop/tools"
	"autoai/agent/internal/kernel"
	"github.com/google/uuid"
)

// TurnOptions 一轮开口的可选参数。
type TurnOptions struct {
	// Beat 调度轮标记（wake / intro / resume）。resume 且正文为空时仍写一条用户消息，供界面标成恢复。
	Beat string
}

// RunTurn 执行一轮用户 prompt。panic 在 turn 边界 recover。
// images 为用户附图（粘贴/上传），会挂进本轮用户消息供 vision 模型读取。
func (s *Session) RunTurn(ctx context.Context, text string, sink Sink, images ...ImageBlob) error {
	return s.RunTurnOpts(ctx, text, TurnOptions{}, sink, images...)
}

// RunTurnOpts 同 RunTurn，可带 Beat 等回合参数。
func (s *Session) RunTurnOpts(ctx context.Context, text string, opts TurnOptions, sink Sink, images ...ImageBlob) (err error) {
	defer func() {
		if rec := recover(); rec != nil {
			err = errors.New("agentloop panic")
			s.finishFailedTurn("model_error", "internal panic")
		}
	}()
	if s == nil {
		return errors.New("session is nil")
	}
	if !s.Alive() {
		return errors.New("session is closed")
	}
	turnCtx, cancel := context.WithCancel(ctx)
	s.setCancel(cancel)
	defer func() {
		cancel()
		s.setCancel(nil)
	}()

	s.sink = sink
	s.turnID = uuid.NewString()
	s.assistantOpen = false
	s.assistantIdx = -1

	// Open 时可能已无 sink 压过内存；此处有 sink，超限再压一次以落 checkpoint。
	// 压缩在用户条落库之前，避免把刚写上的这句收进摘要。
	s.ensureCompactBudget(turnCtx)

	text = strings.TrimSpace(text)
	switch commandName(text) {
	case "clear":
		s.messages = nil
		s.readFiles.Clear()
		_ = s.emitCheckpoint()
		_ = s.emit("session.snapshot", "snapshot", map[string]any{"sessionId": s.sessionID})
		_ = s.emitProgress("idle", "", "")
		_ = s.emitTerminal("resolved", "", "Conversation cleared.")
		return nil
	case "compact":
		_, args, _ := parseCommand(text)
		if err := s.applyCompactCycle(turnCtx, compactOpts{force: true, custom: args}); err != nil {
			s.finishFailedTurn("compact", err.Error())
			return err
		}
		text = ""
	default:
		if skill, args, ok := resolveSkill(text, s.config().skillNames); ok {
			loaded, loadErr := s.loadSkill(turnCtx, skill)
			if loadErr != nil {
				slog.Error("agentloop skill load", "sessionId", s.sessionID, "skill", skill, "err", loadErr)
				msg := "failed to load skill " + skill + ": " + loadErr.Error()
				s.finishFailedTurn("skill_load", msg)
				return loadErr
			}
			if err := s.emitUserText(slashCommandMetadata(skill, args)); err != nil {
				return err
			}
			prompt := tools.FormatSkillPrompt(loaded, args)
			// 完整技能正文进模型、界面不展示；斜杠命令卡片已表达加载了哪条技能。
			if err := s.emitMetaUserText(prompt); err != nil {
				return err
			}
			// 记住注进上下文的那一份（含目录清单），压缩后恢复才不会退化成「只有 SKILL.md」。
			s.rememberSkill(loaded.Name, loaded.Path, prompt)
			text = ""
		}
	}
	images = s.mergeUserImages(turnCtx, text, images)
	// resume 空正文也写一条调度 user（供 UI「恢复」标识）；进模型时由 messagesToLLM 丢掉空 user。
	emitUser := text != "" || len(images) > 0 || strings.TrimSpace(opts.Beat) == "resume"
	if emitUser {
		if err := s.emitUserText(text, images...); err != nil {
			return err
		}
	} else if err := s.persistSealedToolResults(sealedToolResultMsg); err != nil {
		return err
	}
	// 用户条已经推给页面后再发快照。快照落库放在回显前面会多一次写入。
	// 附着完成由通道发 session.ready；turn 内再发一次会被客户端当成「可发送 pending」，
	// 已发出的首条 prompt 会被再打一遍。
	_ = s.emit("session.snapshot", "snapshot", map[string]any{"sessionId": s.sessionID})
	s.startTitle()

	s.takeEndTurnAfterTools()
	s.mu.Lock()
	s.textReplies = 0
	s.mu.Unlock()
	status, reason, resultText, runErr := s.runLoop(turnCtx)
	s.clearSteers()
	if errors.Is(runErr, context.Canceled) {
		// 对齐 TS wsSessionWorker：用户中断是 cancelled，不是 interrupted/failed。
		status = "cancelled"
		reason = ""
		resultText = firstNonEmpty(resultText, assistantFinalText(s.messages))
	} else if runErr != nil && reason == "" {
		reason = "model_error"
		if status == "" {
			status = "failed"
		}
	}
	if status == "" {
		status = "failed"
	}
	if status == "failed" {
		s.finishFailedTurn(reason, resultText)
	} else {
		_ = s.emitProgress("idle", "", "")
		_ = s.emitTerminal(status, reason, resultText)
	}
	if errors.Is(runErr, context.Canceled) {
		return context.Canceled
	}
	return runErr
}

func (s *Session) takeIndex() int {
	idx := s.nextIndex
	s.nextIndex++
	return idx
}

func (s *Session) emitUserText(text string, images ...ImageBlob) error {
	// 用户改口 / 新 prompt 到来前，先给上一轮未完成的 tool_use 补错误结果并落库，
	// 避免「assistant tool_calls → 下一条直接是 user 文本」写进历史。
	if err := s.persistSealedToolResults(sealedToolResultMsg); err != nil {
		return err
	}
	user := newUserMessage(text, images)
	s.messages = append(s.messages, user)
	// 用户附图只进模型上下文，不经 conversation.delta 回推浏览器（避免兆级 base64）。
	return s.emitDelta("message_added", "normal", s.takeIndex(), envelopeWithoutImages(user))
}

// persistSealedToolResults 找出悬空 tool_use，插入错误 tool_result，并写成 conversation.delta。
func (s *Session) persistSealedToolResults(reason string) error {
	oldUUID := map[string]struct{}{}
	for _, m := range s.messages {
		if m.UUID != "" {
			oldUUID[m.UUID] = struct{}{}
		}
	}
	sealed := sealMissingToolResults(s.messages, reason)
	if len(sealed) == len(s.messages) {
		return nil
	}
	s.messages = sealed
	for _, m := range sealed {
		if m.UUID == "" {
			continue
		}
		if _, ok := oldUUID[m.UUID]; ok {
			continue
		}
		if err := s.emitDelta("message_added", "tool_result", s.takeIndex(), m.envelopeMap()); err != nil {
			return err
		}
	}
	return nil
}

// emitMetaUserText 写一条进模型、不展示的用户消息（isMeta），随 delta 落库，冷启动时一并恢复。
func (s *Session) emitMetaUserText(text string) error {
	msg := newUserTextMessage(text)
	msg.IsMeta = true
	s.messages = append(s.messages, msg)
	return s.emitDelta("message_added", "normal", s.takeIndex(), msg.envelopeMap())
}

func (s *Session) emitVisibleError(text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	msg := newSystemMessage(text)
	s.messages = append(s.messages, msg)
	env := msg.envelopeMap()
	env["subtype"] = "error"
	return s.emitDelta("message_added", "normal", s.takeIndex(), env)
}

func (s *Session) finishFailedTurn(reason, resultText string) {
	msg := failedReasonText(reason, resultText)
	_ = s.emitVisibleError(msg)
	_ = s.emitProgress("idle", "", "")
	_ = s.emitTerminal("failed", reason, msg)
}

func (s *Session) runLoop(ctx context.Context) (status, reason, resultText string, err error) {
	// 本回合每次模型回复计 1 轮；满 MaxPromptTurns 先 compact 再续跑。
	recovery := 0
	reactive := false
	turns := 0
	ranTools := false
	for {
		if err := ctx.Err(); err != nil {
			s.flushTimingSegment(0, 0)
			return "cancelled", "", assistantFinalText(s.messages), err
		}
		if err := s.drainSteers(); err != nil {
			return "failed", "model_error", err.Error(), err
		}
		s.applyCompactCycle(ctx, compactOpts{isAuto: true})
		s.softTrimBeforeModel()

		_ = s.emitProgress("calling_model", "", "")
		apiStart := time.Now()
		s.beginTiming("api")
		assistant, toolCalls, usage, stop, streamErr := s.streamAssistant(ctx)
		s.addUsage(usage)
		s.addDurationMs(int(time.Since(apiStart).Milliseconds()), 0)
		if streamErr != nil {
			if errors.Is(streamErr, context.Canceled) {
				s.failOpenTools(toolCalls, "cancelled")
				return "cancelled", "", assistantFinalText(s.messages), streamErr
			}
			if errors.Is(streamErr, llm.ErrPromptTooLong) && !reactive {
				reactive = true
				_ = s.applyCompactCycle(ctx, compactOpts{force: true, isAuto: true})
				continue
			}
			if errors.Is(streamErr, llm.ErrPromptTooLong) {
				return "failed", "prompt_too_long", streamErr.Error(), streamErr
			}
			if errors.Is(streamErr, llm.ErrRateLimited) {
				return "failed", "rate_limited", streamErr.Error(), streamErr
			}
			return "failed", "model_error", streamErr.Error(), streamErr
		}
		turns++
		if len(toolCalls) == 0 {
			if isMaxTokensStop(stop) && recovery < tools.MaxOutputTokenRecovery {
				recovery++
				if s.outputTokenCap < tools.EscalatedMaxTokens {
					s.outputTokenCap = tools.EscalatedMaxTokens
				}
				if err := s.emitMetaUserText(tools.MaxTokensResumeMsg); err != nil {
					return "failed", "model_error", err.Error(), err
				}
				continue
			}
			// 收口前若已有纠正，注入后继续同回合，不另开 turn。
			if s.hasPendingSteers() {
				continue
			}
			text := firstNonEmpty(strings.TrimSpace(assistant.text()), assistantFinalText(s.messages))
			if text != "" {
				return "resolved", "", text, nil
			}
			// 本回合已跑过工具（如 Emit session.sleep）后模型不再出字：按岗位成功收口。
			if ranTools {
				return "resolved", "", "", nil
			}
			return "failed", "empty_output", "", nil
		}
		toolStart := time.Now()
		s.beginTiming("tool")
		if err := s.runToolCalls(ctx, toolCalls); err != nil {
			s.addDurationMs(0, int(time.Since(toolStart).Milliseconds()))
			if errors.Is(err, errSteerInterrupted) {
				ranTools = true
				continue
			}
			if errors.Is(err, context.Canceled) {
				s.failOpenTools(toolCalls, "cancelled")
				return "cancelled", "", assistantFinalText(s.messages), err
			}
			return "failed", "aborted_tools", err.Error(), err
		}
		ranTools = true
		s.addDurationMs(0, int(time.Since(toolStart).Milliseconds()))
		if s.takeEndTurnAfterTools() {
			return "resolved", "", firstNonEmpty(assistantFinalText(s.messages), awaitingAnswerText), nil
		}
		if turns < kernel.MaxPromptTurns {
			continue
		}
		_ = s.emitProgress("compacting", "", "")
		if err := s.ForceCompact(ctx); err != nil {
			return "failed", "max_turns", err.Error(), err
		}
		turns = 0
	}
}

func (s *Session) hasPendingSteers() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.steerPending) > 0
}

// awaitingAnswerText 是提问后本轮结束、等待用户作答时的终态文本。
const awaitingAnswerText = "已向用户提问，等待作答。"

type pendingTool struct {
	id        string
	name      string
	input     map[string]any
	startedAt time.Time
}

func (s *Session) streamAssistant(ctx context.Context) (Message, []pendingTool, llm.Usage, string, error) {
	maxTok := s.outputTokenCap
	if maxTok <= 0 {
		maxTok = llm.DefaultMaxTokens
	}
	cfg := s.config()
	req := llm.StreamRequest{
		Model:     cfg.model,
		System:    cfg.systemPrompt,
		Messages:  s.toLLMMessages(),
		Tools:     cfg.llmTools(),
		MaxTokens: maxTok,
	}
	ch, err := cfg.streamer.Stream(ctx, req)
	if err != nil {
		return Message{}, nil, llm.Usage{}, "", err
	}

	s.assistantOpen = false
	s.assistantIdx = -1
	roundID := uuid.NewString()

	flushAssistant := func(thinking, text string, commit bool) error {
		msg := newAssistantMessage(nil)
		msg.RoundID = roundID
		if thinking != "" {
			msg.Message.Content = append(msg.Message.Content, Block{Type: "thinking", Text: thinking})
		}
		if text != "" {
			msg.Message.Content = append(msg.Message.Content, Block{Type: "text", Text: text})
		}
		if len(msg.Message.Content) == 0 {
			return nil
		}
		idx := s.assistantIdx
		if !s.assistantOpen {
			idx = s.takeIndex()
			s.assistantIdx = idx
			s.assistantOpen = true
			s.messages = append(s.messages, msg)
			if commit {
				return s.emitItemCompleted(idx, "normal", msg.envelopeMap())
			}
			return s.emitDelta("message_added", "normal", idx, msg.envelopeMap())
		}
		if idx >= 0 && len(s.messages) > 0 {
			s.messages[len(s.messages)-1] = msg
		}
		if commit {
			return s.emitItemCompleted(idx, "normal", msg.envelopeMap())
		}
		return s.emitDelta("message_updated", "normal", idx, msg.envelopeMap())
	}

	res, err := stream.Run(ctx, ch, stream.Hooks{
		Thinking:  func() { _ = s.emitProgress("thinking", "", "") },
		TextStart: func() { _ = s.emitProgress("streaming", "", "") },
		Text:      func(full string) error { return flushAssistant("", full, false) },
	})
	calls := make([]pendingTool, 0, len(res.Tools))
	for _, tc := range res.Tools {
		calls = append(calls, pendingTool{id: tc.ID, name: tc.Name, input: tc.Input})
	}
	if err != nil {
		if s.assistantOpen {
			_ = flushAssistant(res.Thinking, res.Text, true)
			s.assistantOpen = false
			s.assistantIdx = -1
		}
		return Message{}, calls, res.Usage, res.Stop, err
	}
	if res.Text != "" || res.Thinking != "" || s.assistantOpen {
		_ = flushAssistant(res.Thinking, res.Text, true)
	}
	s.assistantOpen = false
	s.assistantIdx = -1

	// 把 tool_use 作为独立 assistant 消息发出（前端 tool_call stage）。
	for i := range calls {
		started := time.Now()
		calls[i].startedAt = started
		pt := calls[i]
		msg := newAssistantMessage([]Block{{
			Type:      "tool_use",
			ID:        pt.id,
			Name:      pt.name,
			Input:     pt.input,
			StartedAt: started.UTC().Format(time.RFC3339Nano),
		}})
		msg.RoundID = roundID
		s.messages = append(s.messages, msg)
		_ = s.emitDelta("message_added", "tool_call", s.takeIndex(), msg.envelopeMap())
	}

	assistant := newAssistantMessage(nil)
	if res.Thinking != "" {
		assistant.Message.Content = append(assistant.Message.Content, Block{Type: "thinking", Text: res.Thinking})
	}
	if res.Text != "" {
		assistant.Message.Content = append(assistant.Message.Content, Block{Type: "text", Text: res.Text})
	}
	for _, pt := range calls {
		assistant.Message.Content = append(assistant.Message.Content, Block{
			Type:      "tool_use",
			ID:        pt.id,
			Name:      pt.name,
			Input:     pt.input,
			StartedAt: pt.startedAt.UTC().Format(time.RFC3339Nano),
		})
	}
	return assistant, calls, res.Usage, res.Stop, nil
}

func (s *Session) runToolCalls(ctx context.Context, calls []pendingTool) error {
	toolCalls := make([]tools.Call, 0, len(calls))
	for _, c := range calls {
		toolCalls = append(toolCalls, tools.Call{ID: c.id, Name: c.name, Input: c.input})
	}
	tc := s.toolContext()
	if len(toolCalls) > 0 {
		_ = s.emitProgress("executing_tools", "", toolCalls[0].Name)
	}
	toolCtx, cancelTools := context.WithCancel(ctx)
	s.setToolCancel(cancelTools)
	defer func() {
		cancelTools()
		s.clearToolCancel()
	}()
	// Steer 已在 stream 阶段入队时，开跑前就取消本批，立刻带纠正续模型。
	if s.hasPendingSteers() {
		cancelTools()
	}
	outcomes := tools.Orchestrate(toolCtx, s.config().tools, toolCalls, tc)
	byID := map[string]tools.Outcome{}
	for _, o := range outcomes {
		byID[o.Call.ID] = o
	}
	for _, call := range calls {
		o, ok := byID[call.id]
		if !ok {
			s.appendToolResult(call, tools.Result{Content: "tool did not run", IsError: true})
			continue
		}
		s.appendToolResult(call, o.Result)
		if call.name == "Skill" && !o.Result.IsError {
			name := ""
			if call.input != nil {
				if v, _ := call.input["skill"].(string); strings.TrimSpace(v) != "" {
					name = strings.TrimSpace(v)
				}
			}
			if name != "" {
				if loaded, err := s.loadSkill(ctx, name); err == nil {
					s.rememberSkill(loaded.Name, loaded.Path, tools.FormatSkillPrompt(loaded, ""))
				}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.hasPendingSteers() && toolCtx.Err() != nil {
		return errSteerInterrupted
	}
	return nil
}

func (s *Session) appendToolResult(call pendingTool, result tools.Result) {
	content := result.Content
	if !result.IsError {
		content = tools.PersistIfLarge(context.Background(), s.desktop, call.name, call.id, content)
	}
	durationMs := 0
	if !call.startedAt.IsZero() {
		durationMs = int(time.Since(call.startedAt).Milliseconds())
		if durationMs < 0 {
			durationMs = 0
		}
	}
	msg := newToolResultMessage(call.id, content, result.IsError, result.Images, durationMs)
	s.messages = append(s.messages, msg)
	idx := s.takeIndex()
	_ = s.emitDelta("message_added", "tool_result", idx, msg.envelopeMap())
}

func (s *Session) failOpenTools(calls []pendingTool, msg string) {
	have := map[string]struct{}{}
	for _, m := range s.messages {
		for _, b := range m.Message.Content {
			if b.Type == "tool_result" && b.ToolUseID != "" {
				have[b.ToolUseID] = struct{}{}
			}
		}
	}
	for _, c := range calls {
		if _, ok := have[c.id]; ok {
			continue
		}
		s.appendToolResult(c, tools.Result{Content: msg, IsError: true})
	}
}

func (s *Session) addUsage(u llm.Usage) {
	cur := normalizeSessionUsageMap(s.sessionUsage)
	in := intFromUsage(cur["inputTokens"]) + u.InputTokens
	out := intFromUsage(cur["outputTokens"]) + u.OutputTokens
	cacheRead := intFromUsage(cur["cacheReadTokens"]) + u.CacheReadTokens
	cacheCreation := intFromUsage(cur["cacheCreationTokens"]) + u.CacheCreationTokens
	cur["inputTokens"] = in
	cur["outputTokens"] = out
	cur["cacheReadTokens"] = cacheRead
	cur["cacheCreationTokens"] = cacheCreation
	cur["totalTokens"] = in + out + cacheRead + cacheCreation
	s.sessionUsage = cur
	if u.InputTokens > 0 {
		s.lastAPIInputTokens = u.InputTokens
		s.lastContextUsage = s.buildContextUsageSnapshot(u.InputTokens)
	}
}

// beginTiming 标记当前 loop 片段起点（api / tool）。
func (s *Session) beginTiming(kind string) {
	if s == nil {
		return
	}
	s.timingStartedAt = time.Now()
	s.timingKind = kind
}

// addDurationMs 按本次 loop 片段累加耗时：apiMs 计入 API，toolMs 计入 tool，二者都进 active。
func (s *Session) addDurationMs(apiMs, toolMs int) {
	if s == nil {
		return
	}
	if apiMs < 0 {
		apiMs = 0
	}
	if toolMs < 0 {
		toolMs = 0
	}
	s.timingStartedAt = time.Time{}
	s.timingKind = ""
	if apiMs == 0 && toolMs == 0 {
		return
	}
	cur := normalizeSessionUsageMap(s.sessionUsage)
	cur["apiDurationMs"] = intFromUsage(cur["apiDurationMs"]) + apiMs
	cur["toolDurationMs"] = intFromUsage(cur["toolDurationMs"]) + toolMs
	cur["activeDurationMs"] = intFromUsage(cur["activeDurationMs"]) + apiMs + toolMs
	s.sessionUsage = cur
}

// flushTimingSegment 中断路径：把未结算片段按当前 timingKind 落账。
func (s *Session) flushTimingSegment(apiMs, toolMs int) {
	if s == nil || s.timingStartedAt.IsZero() {
		return
	}
	live := int(time.Since(s.timingStartedAt).Milliseconds())
	if live < 0 {
		live = 0
	}
	if apiMs == 0 && toolMs == 0 {
		if s.timingKind == "tool" {
			toolMs = live
		} else {
			apiMs = live
		}
	}
	s.addDurationMs(apiMs, toolMs)
}
