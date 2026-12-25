package bots

import (
	"context"
	"testing"
	"time"

	"autoai/agent/internal/common/app"
)

type promptStub struct {
	prompt  []app.PromptEnqueueRequest
	compact []compactCall
}

func (p *promptStub) AttachSession(context.Context, app.SessionAttachRequest) (app.SessionAttachResult, error) {
	return app.SessionAttachResult{}, nil
}
func (p *promptStub) HandleSessionMessage(context.Context, string, string, []byte) error {
	return nil
}
func (p *promptStub) EnqueuePrompt(_ context.Context, req app.PromptEnqueueRequest) (string, error) {
	p.prompt = append(p.prompt, req)
	return "q1", nil
}
func (p *promptStub) StartRunningBot(context.Context, string, string) error { return nil }
func (p *promptStub) StopBotServe(string)                                   {}

func (p *promptStub) DetachSession(context.Context, string) error { return nil }
func (p *promptStub) RegisterChannelConnection(context.Context, app.ChannelConnectionRequest) (string, error) {
	return "", nil
}
func (p *promptStub) UnregisterChannelConnection(context.Context, string) error { return nil }
func (p *promptStub) FocusChannelSession(string, string)                        {}
func (p *promptStub) ListenChannelSession(string, string)                       {}
func (p *promptStub) UnlistenChannelSession(string, string)                     {}
func (p *promptStub) IsSessionTurnRunning(string) bool                          { return false }
func (p *promptStub) SessionTurnRuntimeSnapshot(string) (bool, string, string, string, time.Time) {
	return false, "", "", "", time.Time{}
}
func (p *promptStub) SessionContext(string) (app.SessionAttachResult, bool) {
	return app.SessionAttachResult{}, false
}
func (p *promptStub) NotifyBrowserSessionMeta(string, map[string]any)       {}
func (p *promptStub) BroadcastEnvChanged(string, string, map[string]string) {}
func (p *promptStub) BroadcastUserEvent(string, string, map[string]any)     {}
func (p *promptStub) ListHostTools(context.Context, string, app.PlatformMCP) ([]app.HostToolInfo, error) {
	return nil, nil
}
func (p *promptStub) CallHostTool(context.Context, string, app.PlatformMCP, string, map[string]any) (app.HostToolCallResult, error) {
	return app.HostToolCallResult{}, nil
}
func (p *promptStub) EmitEvent(context.Context, string, app.EventRequest) (app.EventResult, error) {
	return app.EventResult{}, nil
}
func (p *promptStub) RecallUserMessage(context.Context, string, string, int) error {
	return nil
}

type compactCall struct {
	user      string
	sessionID string
	used      int
}

func (p *promptStub) CompressSessionContext(_ context.Context, user, sessionID string, used int) error {
	p.compact = append(p.compact, compactCall{user: user, sessionID: sessionID, used: used})
	return nil
}

var _ app.RuntimeManager = (*promptStub)(nil)

func TestStartIntroTurn(t *testing.T) {
	rt := &promptStub{}
	m := NewModule()
	m.ctx = &app.AppContext{Runtime: rt}
	m.startIntroTurn(context.Background(), "u1", "sess-1")
	if len(rt.prompt) != 1 {
		t.Fatalf("prompt count=%d", len(rt.prompt))
	}
	got := rt.prompt[0]
	if got.UserID != "u1" || got.SessionID != "sess-1" || got.ChannelType != introChannel || got.Text != introPrompt || got.Beat != "intro" {
		t.Fatalf("prompt=%+v", got)
	}
}
