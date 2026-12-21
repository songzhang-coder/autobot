package agentloop

// 本文件承载会话的 turn 控制：Steer 纠正注入、工具波次取消、turn 结束标记与 cancel 登记。
// 从 session.go 拆出，方法集与导出符号保持不变。

import (
	"context"
	"errors"
	"strings"
)

// ErrSteerInactive 当前没有活跃 turn，纠正无法注入。
var ErrSteerInactive = errors.New("no active turn to steer")

// errSteerInterrupted 工具波次被 Steer 打断，主循环应注入纠正后继续，不当 cancelled。
var errSteerInterrupted = errors.New("steer interrupted tools")

// TurnActive 是否正在 RunTurn（cancel 已登记）。
func (s *Session) TurnActive() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && s.cancelTurn != nil
}

// Steer 把纠正追加进当前 turn；若正在跑工具则取消本批工具波，立刻续模型（对齐 Cursor）。
// 无活跃 turn 时返回 ErrSteerInactive。
func (s *Session) Steer(text string) error {
	if s == nil {
		return ErrSteerInactive
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("steer text is required")
	}
	s.mu.Lock()
	if s.closed || s.cancelTurn == nil {
		s.mu.Unlock()
		return ErrSteerInactive
	}
	s.steerPending = append(s.steerPending, text)
	cancelTools := s.toolCancel
	s.mu.Unlock()
	if cancelTools != nil {
		cancelTools()
	}
	return nil
}

func (s *Session) setToolCancel(fn context.CancelFunc) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.toolCancel = fn
	s.mu.Unlock()
}

func (s *Session) clearToolCancel() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.toolCancel = nil
	s.mu.Unlock()
}

func (s *Session) clearSteers() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.steerPending = nil
	s.mu.Unlock()
}

func (s *Session) takeSteers() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.steerPending) == 0 {
		return nil
	}
	out := s.steerPending
	s.steerPending = nil
	return out
}

// drainSteers 把已接受的纠正写成可见用户消息，供下一轮模型调用带上。
func (s *Session) drainSteers() error {
	for _, text := range s.takeSteers() {
		if err := s.emitUserText(text); err != nil {
			return err
		}
	}
	return nil
}

// EndTurnAfterTools 让本轮在当前这批工具结果写入后结束：提问表单超时或被新消息取代时由网关调用。
func (s *Session) EndTurnAfterTools() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.endTurnAfterTools = true
	s.mu.Unlock()
}

func (s *Session) takeEndTurnAfterTools() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	end := s.endTurnAfterTools
	s.endTurnAfterTools = false
	return end
}

func (s *Session) setCancel(fn context.CancelFunc) {
	s.mu.Lock()
	s.cancelTurn = fn
	s.mu.Unlock()
}
