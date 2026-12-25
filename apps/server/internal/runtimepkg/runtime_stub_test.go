package runtimepkg

import (
	"context"
	"strings"
	"time"

	"autoai/agent/internal/common/app"
)

type hostToolCall struct {
	SessionID string
	Name      string
	Input     map[string]any
}

type runtimeStub struct {
	sessionID string
	userID    string
	prompt    []app.PromptEnqueueRequest
	hostTools []app.HostToolInfo
	hostCalls []hostToolCall
	hostCall  func(sessionID, name string, input map[string]any) (app.HostToolCallResult, error)
}

func (s *runtimeStub) AttachSession(ctx context.Context, req app.SessionAttachRequest) (app.SessionAttachResult, error) {
	return app.SessionAttachResult{SessionID: req.SessionID, UserID: req.UserID}, nil
}
func (s *runtimeStub) HandleSessionMessage(context.Context, string, string, []byte) error {
	return nil
}
func (s *runtimeStub) EnqueuePrompt(ctx context.Context, req app.PromptEnqueueRequest) (string, error) {
	s.prompt = append(s.prompt, req)
	return "q1", nil
}
func (s *runtimeStub) StartRunningBot(context.Context, string, string) error { return nil }
func (s *runtimeStub) StopBotServe(string)                                   {}
func (s *runtimeStub) DetachSession(context.Context, string) error           { return nil }
func (s *runtimeStub) RegisterChannelConnection(context.Context, app.ChannelConnectionRequest) (string, error) {
	return "", nil
}
func (s *runtimeStub) UnregisterChannelConnection(context.Context, string) error { return nil }
func (s *runtimeStub) FocusChannelSession(string, string)                        {}
func (s *runtimeStub) ListenChannelSession(string, string)                       {}
func (s *runtimeStub) UnlistenChannelSession(string, string)                     {}
func (s *runtimeStub) IsSessionTurnRunning(string) bool                          { return false }
func (s *runtimeStub) SessionTurnRuntimeSnapshot(string) (bool, string, string, string, time.Time) {
	return false, "", "", "", time.Time{}
}
func (s *runtimeStub) SessionContext(sessionID string) (app.SessionAttachResult, bool) {
	if strings.TrimSpace(s.userID) == "" || strings.TrimSpace(s.sessionID) == "" {
		return app.SessionAttachResult{}, false
	}
	if strings.TrimSpace(sessionID) != s.sessionID {
		return app.SessionAttachResult{}, false
	}
	return app.SessionAttachResult{SessionID: s.sessionID, UserID: s.userID}, true
}
func (s *runtimeStub) NotifySessionReloadOverrides(context.Context, string)  {}
func (s *runtimeStub) NotifyBrowserSessionMeta(string, map[string]any)       {}
func (s *runtimeStub) BroadcastEnvChanged(string, string, map[string]string) {}
func (s *runtimeStub) BroadcastUserEvent(string, string, map[string]any)     {}
func (s *runtimeStub) ListHostTools(context.Context, string, app.PlatformMCP) ([]app.HostToolInfo, error) {
	return s.hostTools, nil
}
func (s *runtimeStub) CallHostTool(_ context.Context, sessionID string, _ app.PlatformMCP, name string, input map[string]any) (app.HostToolCallResult, error) {
	s.hostCalls = append(s.hostCalls, hostToolCall{SessionID: sessionID, Name: name, Input: input})
	if s.hostCall != nil {
		return s.hostCall(sessionID, name, input)
	}
	return app.HostToolCallResult{Content: "{}"}, nil
}

func (s *runtimeStub) EmitEvent(context.Context, string, app.EventRequest) (app.EventResult, error) {
	return app.EventResult{}, nil
}

func (s *runtimeStub) RecallUserMessage(context.Context, string, string, int) error { return nil }

func (s *runtimeStub) CompressSessionContext(context.Context, string, string, int) error {
	return nil
}
