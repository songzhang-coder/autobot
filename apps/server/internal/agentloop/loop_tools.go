package agentloop

import (
	"context"
	"strings"
	"time"

	"autoai/agent/internal/agentloop/tools"
)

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
