package agentloop

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"autoai/agent/internal/agentloop/llm"
	"autoai/agent/internal/agentloop/tools"
	"autoai/agent/internal/kernel"
)

const (
	defaultBudgetChars         = 50000
	modelContextWindowDefault  = kernel.DefaultModelContextWindow
	maxOutputTokensForSummary  = 20_000
	compactMaxOutputTokens     = 20_000
	autoCompactBufferTokens    = 13_000
	botSoftTrimRatio           = 0.65
	maxConsecutiveCompactFails = 3
	maxPTLRetries              = 3
	ptlRetryMarker             = "[earlier conversation truncated for compaction retry]"
	clearedToolResultMsg       = "[Old tool result content cleared]"
	truncatedToolResultSuffix  = "\n...[truncated tool result]"
	skillTruncationMarker      = "\n\n[... skill content truncated for compaction; use Read on the skill path if you need the full text]"
	errNotEnoughMessages       = "Not enough messages to compact."
)

type compactOpts struct {
	force  bool
	isAuto bool
	custom string
}

type invokedSkill struct {
	Name    string
	Path    string
	Content string
}

func (s *Session) applyCompactCycle(ctx context.Context, opt compactOpts) (err error) {
	compacted := false
	if s == nil {
		return nil
	}
	// 计数式 microcompact 只在上下文确有空压时执行（force / 到达自动压缩阈值）。
	// 逐轮清空历史 tool_result 会让长任务丢掉证据链，其余情况交给 autocompact 兜底。
	if !opt.force && !s.shouldAutoCompact() {
		return nil
	}
	cleared, changed := microcompact(s.messages)
	if changed {
		s.messages = cleared
		s.forgetClearedReads(s.messages)
		// 压缩没跑或失败时，清理结果也要落库，冷启动才与内存一致。
		defer func() {
			if !compacted {
				_ = s.emitCheckpoint()
			}
		}()
	}
	if !opt.force && s.compactFailures >= maxConsecutiveCompactFails {
		return nil
	}
	if len(s.messages) == 0 {
		if opt.force {
			return fmt.Errorf("%s", errNotEnoughMessages)
		}
		return nil
	}
	_ = s.emitProgress("compacting", "", "")
	out, err := s.compactConversation(ctx, opt)
	if err != nil {
		if !opt.force {
			s.compactFailures++
		}
		return err
	}
	s.compactFailures = 0
	s.lastAPIInputTokens = 0
	s.lastContextUsage = ZeroContextUsage(s.contextRawMaxTokens())
	s.messages = out
	compacted = true
	return s.emitCheckpoint()
}

func (s *Session) shouldAutoCompact() bool {
	if envTruthy(s.config().env, "DISABLE_COMPACT") || envTruthy(s.config().env, "DISABLE_AUTO_COMPACT") {
		return false
	}
	tokens := s.tokenCountWithEstimation(s.budgetedMessages())
	return tokens >= s.autoCompactThreshold()
}

func (s *Session) configuredContextWindow() int {
	win := modelContextWindowDefault
	// AGENTLOOP_CONTEXT_WINDOW 按实际模型窗口设。
	if v := envInt(s.config().env, "AGENTLOOP_CONTEXT_WINDOW"); v > 0 {
		win = v
	}
	return win
}

func (s *Session) contextWindow() int {
	win := s.configuredContextWindow()
	reserved := compactMaxOutputTokens
	if s.outputTokenCap > 0 && s.outputTokenCap < reserved {
		reserved = s.outputTokenCap
	}
	if reserved > maxOutputTokensForSummary {
		reserved = maxOutputTokensForSummary
	}
	return win - reserved
}

// autoCompactCeiling 自动压缩天花板：由会话策略 + 模型窗决定（策略由宿主注入）。
func (s *Session) autoCompactCeiling() int {
	model := s.contextWindow()
	if model <= 0 {
		model = modelContextWindowDefault
	}
	policy := kernel.CompactNormal
	if s != nil {
		policy = s.compactPolicy
	}
	return kernel.CompactAutoCeiling(policy, model)
}

func (s *Session) autoCompactBufferTokens() int {
	if s == nil {
		return autoCompactBufferTokens
	}
	return kernel.AutoCompactBufferTokens(s.CompactPolicy())
}

func (s *Session) autoCompactThreshold() int {
	ceiling := s.autoCompactCeiling()
	th := ceiling - s.autoCompactBufferTokens()
	if th < 1 {
		return ceiling
	}
	return th
}

func (s *Session) toolResultBudgetChars() int {
	if s == nil {
		return defaultBudgetChars
	}
	return kernel.ToolResultBudgetChars(s.CompactPolicy())
}

func (s *Session) budgetedMessages() []Message {
	if s == nil {
		return nil
	}
	return applyToolResultBudget(s.messages, s.toolResultBudgetChars())
}

// softTrimBeforeModel 助手本尊在自动压缩阈值以下、但已进入 soft band 时只清旧工具结果（不跑摘要 LLM）。
func (s *Session) softTrimBeforeModel() {
	if s == nil || s.CompactPolicy() != kernel.CompactBot {
		return
	}
	if s.shouldAutoCompact() {
		return
	}
	th := s.autoCompactThreshold()
	if th < 1 {
		return
	}
	softFloor := int(float64(th) * botSoftTrimRatio)
	if softFloor < 1 {
		softFloor = 1
	}
	if s.tokenCountWithEstimation(s.budgetedMessages()) < softFloor {
		return
	}
	cleared, changed := microcompactWith(s.messages, tools.BotMicrocompactTrigger, tools.BotMicrocompactKeepRecent)
	if !changed {
		return
	}
	s.messages = cleared
	s.forgetClearedReads(s.messages)
	_ = s.emitCheckpoint()
}

// ensureCompactBudget 占用超过自动压缩阈值时强制压缩（Loop 能力）。
// 摘要仍超限：砍头；再超限：只留续接说明并把 fromIndex 推到末尾（与 Cursor 压缩产物同口径）。
func (s *Session) ensureCompactBudget(ctx context.Context) {
	if s == nil || !s.shouldAutoCompact() {
		return
	}
	if err := s.ForceCompact(ctx); err == nil {
		return
	}
	s.messages = shrinkMessagesForCompact(s.budgetedMessages(), s.autoCompactThreshold())
	if estimateMessageTokens(s.messages) > s.autoCompactThreshold() {
		s.messages = []Message{newUserTextMessage(kernel.CompactFallbackNoteFor(s.CompactPolicy()))}
	}
	s.lastAPIInputTokens = 0
	s.lastContextUsage = ZeroContextUsage(s.contextRawMaxTokens())
	_ = s.emitCheckpoint()
}

// ClampToCompactCeiling 占用仍超自动压缩门闩时硬砍；wake 路径在 ForceCompactHard 里调用。
func (s *Session) ClampToCompactCeiling() {
	if s == nil {
		return
	}
	budget := s.autoCompactThreshold()
	if estimateMessageTokens(s.messages) <= budget {
		return
	}
	s.messages = shrinkMessagesForCompact(s.budgetedMessages(), budget)
	if estimateMessageTokens(s.messages) > budget {
		s.messages = []Message{newUserTextMessage(kernel.CompactFallbackNoteFor(s.CompactPolicy()))}
	}
	s.lastAPIInputTokens = 0
	s.lastContextUsage = ZeroContextUsage(s.contextRawMaxTokens())
	_ = s.emitCheckpoint()
}

func (s *Session) tokenCountWithEstimation(messages []Message) int {
	est := estimateMessageTokens(messages)
	if s != nil && s.lastAPIInputTokens > est {
		return s.lastAPIInputTokens
	}
	return est
}

func estimateMessageTokens(messages []Message) int {
	n := 0
	for _, m := range messages {
		for _, b := range m.Message.Content {
			n += roughTokenCount(b.Text)
			n += roughTokenCount(contentString(b.Content))
			n += roughTokenCount(b.Name)
		}
	}
	return int(math.Ceil(float64(n) * 4 / 3))
}

func roughTokenCount(s string) int {
	if s == "" {
		return 0
	}
	return (utf8.RuneCountInString(s) + 3) / 4
}

func (s *Session) compactConversation(ctx context.Context, opt compactOpts) ([]Message, error) {
	messages := s.messages
	toSummarize := applyToolResultBudget(messages, s.toolResultBudgetChars())
	// 摘要请求本身也占窗口：先按估算裁到阈值内，再调模型。
	toSummarize = shrinkMessagesForCompact(toSummarize, s.autoCompactThreshold())
	policy := s.CompactPolicy()
	custom := opt.custom
	if policy == kernel.CompactBot {
		custom = kernel.MergeCompactCustom(custom, s.readDutyLedger(ctx))
	}
	var summary string
	for attempt := 0; ; attempt++ {
		text, err := s.streamCompactSummary(ctx, toSummarize, policy, custom)
		if err == nil && strings.TrimSpace(text) != "" {
			summary = text
			break
		}
		if err != nil && !isPromptTooLong(err) {
			return nil, err
		}
		if attempt >= maxPTLRetries {
			return nil, fmt.Errorf("prompt_too_long")
		}
		next := truncateHeadForPTLRetry(toSummarize)
		if next == nil {
			return nil, fmt.Errorf("prompt_too_long")
		}
		toSummarize = next
	}
	if policy == kernel.CompactBot {
		s.persistDutyLedger(ctx, summary)
		_ = s.updateConfig(func(c *runtimeConfig) error {
			s.refreshBotMemory(c)
			return nil
		})
	}
	snap := s.readFiles.Snapshot()
	s.readFiles.Clear()
	boundary := newSystemMessage("Conversation compacted")
	summaryMsg := newUserTextMessage(getCompactUserSummaryMessage(policy, summary, opt.isAuto))
	restored := restorePostCompact(ctx, s.desktop, snap, messages)
	skillMsg, kept := s.restoreInvokedSkills()
	s.invokedSkills = kept
	out := []Message{boundary, summaryMsg}
	out = append(out, restored...)
	out = append(out, skillMsg...)
	if s.desktop != nil {
		for _, f := range snap {
			raw, info, err := s.desktop.Read(ctx, f.Path)
			if err != nil || info.IsDir {
				continue
			}
			text := string(raw)
			lines := strings.Split(text, "\n")
			partial := len(lines) > 2000
			if partial {
				text = strings.Join(lines[:2000], "\n")
			}
			s.readFiles.RememberRead(f.Path, info.ModTime, 1, 2000, text, partial)
		}
	}
	return out, nil
}

func isPromptTooLong(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, llm.ErrPromptTooLong) {
		return true
	}
	lower := strings.ToLower(err.Error())
	if strings.Contains(lower, "prompt_too_long") || strings.Contains(lower, "context_length") {
		return true
	}
	if strings.Contains(lower, "context window") && strings.Contains(lower, "exceed") {
		return true
	}
	if strings.Contains(lower, "exceed") && strings.Contains(lower, "max length") {
		return true
	}
	return strings.Contains(lower, "prompt exceeds")
}

// shrinkMessagesForCompact 按粗估把待摘要消息裁到 tokenBudget 以内，避免摘要请求一上来就超窗。
// ACP 灌库常见大量无 RoundID 的 user/tool_result：按 round 砍不动时改按条数砍头。
func shrinkMessagesForCompact(messages []Message, tokenBudget int) []Message {
	if tokenBudget <= 0 || len(messages) == 0 {
		return messages
	}
	out := messages
	for estimateMessageTokens(out) > tokenBudget {
		next := truncateHeadForPTLRetry(out)
		if next != nil {
			out = next
			continue
		}
		if len(out) < 2 {
			return out
		}
		drop := len(out) / 5
		if drop < 1 {
			drop = 1
		}
		if drop >= len(out) {
			drop = len(out) - 1
		}
		out = out[drop:]
	}
	return out
}

func (s *Session) streamCompactSummary(ctx context.Context, messages []Message, policy kernel.CompactPolicy, custom string) (string, error) {
	cfg := s.config()
	if cfg.streamer == nil {
		return "", fmt.Errorf("compact streamer is nil")
	}
	llmMsgs := messagesToLLM(messages)
	llmMsgs = append(llmMsgs, llm.Message{
		Role:    "user",
		Content: []llm.Block{{Type: "text", Text: getCompactPrompt(policy, custom)}},
	})
	req := llm.StreamRequest{
		Model:     cfg.model,
		Messages:  llmMsgs,
		MaxTokens: compactMaxOutputTokens,
	}
	ch, err := cfg.streamer.Stream(ctx, req)
	if err != nil {
		return "", err
	}
	var text strings.Builder
	for ev := range ch {
		if ev.Kind == "error" && ev.Err != nil {
			return "", ev.Err
		}
		if ev.Kind == "text_delta" {
			text.WriteString(ev.Text)
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return strings.TrimSpace(text.String()), nil
}
