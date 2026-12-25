package channel

import (
	"context"
	"strconv"
	"testing"
	"time"

	agentlooptools "autoai/agent/internal/agentloop/tools"
	"autoai/agent/internal/common/config"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/kernel"
	"autoai/agent/internal/runner"
	"autoai/agent/internal/testdb"
)

// stubModelBackend 只记录 Close 原因，用来断言模型切换时旧协议后端被关掉。
type stubModelBackend struct {
	proto  string
	closed string
}

func (b *stubModelBackend) Protocol() string { return b.proto }
func (b *stubModelBackend) Alive() bool      { return b.closed == "" }
func (b *stubModelBackend) Close(reason string) {
	if b.closed == "" {
		b.closed = reason
	}
}
func (b *stubModelBackend) RunPrompt(context.Context, promptRun) error { return nil }
func (b *stubModelBackend) AbortHard()                                 {}
func (b *stubModelBackend) release(string)                             {}
func (b *stubModelBackend) NotifyCancel()                              {}
func (b *stubModelBackend) ReplayPermissions(func(runner.Event) error) {}
func (b *stubModelBackend) RespondPermission(map[string]any) error     { return nil }
func (b *stubModelBackend) EndTurnAwaitingUser() bool                  { return false }
func (b *stubModelBackend) HostToolContext(func(agentlooptools.PluginCallEvent)) (*agentlooptools.Context, bool) {
	return nil, false
}
func (b *stubModelBackend) SetSessionMode(context.Context, string) error { return nil }
func (b *stubModelBackend) Steer(string) error                           { return nil }

func modelSwitchFixture(t *testing.T, proto string, backendProto string) (*Manager, *stubModelBackend, string, string) {
	t.Helper()
	st := store.NewFromDB(testdb.OpenDB(t))
	m := NewManager(st, config.Config{})
	m.kernel = kernel.New(nil, nil, nil, config.Model{})
	ctx := context.Background()
	user := "model-switch"
	bot, err := st.InsertBot(ctx, user, "助手")
	if err != nil {
		t.Fatal(err)
	}
	sid := "sess-model-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if err := st.EnsureSessionOverrideEnv(ctx, user, sid); err != nil {
		t.Fatal(err)
	}
	if _, err := st.BindBotSession(ctx, user, bot.ID, sid); err != nil {
		t.Fatal(err)
	}
	if proto != "" {
		if err := st.UpsertSessionOverrideEnv(ctx, user, sid, map[string]string{kernel.KeyModelProtocol: proto}); err != nil {
			t.Fatal(err)
		}
	}
	be := &stubModelBackend{proto: backendProto}
	m.mu.Lock()
	if m.backends == nil {
		m.backends = map[string]sessionBackend{}
	}
	m.backends[sid] = be
	m.mu.Unlock()
	return m, be, user, sid
}

func TestCloseSessionBackendIfModelMismatchKeepsMatchingLoop(t *testing.T) {
	m, be, user, sid := modelSwitchFixture(t, "openai", backendProtocolLoop)
	m.closeSessionBackendIfModelMismatch(context.Background(), user, sid)
	if be.closed != "" {
		t.Fatalf("matching loop backend closed: %q", be.closed)
	}
}

func TestCloseSessionBackendIfModelMismatchClosesCursorAfterModelSwitch(t *testing.T) {
	m, be, user, sid := modelSwitchFixture(t, "openai", backendProtocolCursor)
	m.closeSessionBackendIfModelMismatch(context.Background(), user, sid)
	if be.closed != "model_switch" {
		t.Fatalf("cursor backend should close on model switch, closed=%q", be.closed)
	}
}

func TestKickBotRuntimeSyncClosesMismatchedBackendWithoutLoop(t *testing.T) {
	m, be, user, sid := modelSwitchFixture(t, "cursor", backendProtocolLoop)
	m.kickBotRuntimeSync(user, sid, false, map[string]string{kernel.KeyModelProtocol: "openai"})
	if be.closed != "model_switch" {
		t.Fatalf("loop backend should close when protocol switches to openai, closed=%q", be.closed)
	}
}

func TestBotNextParkSkipsPausedBot(t *testing.T) {
	st := store.NewFromDB(testdb.OpenDB(t))
	m := NewManager(st, config.Config{})
	ctx := context.Background()
	user := "park-paused"
	bot, err := st.InsertBot(ctx, user, "助手")
	if err != nil {
		t.Fatal(err)
	}
	sid := "sess-park-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if err := st.EnsureSessionOverrideEnv(ctx, user, sid); err != nil {
		t.Fatal(err)
	}
	if _, err := st.BindBotSession(ctx, user, bot.ID, sid); err != nil {
		t.Fatal(err)
	}
	wake := time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
	if _, err := st.SetBotWakeAt(ctx, user, bot.ID, wake); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetBotStatus(ctx, user, bot.ID, store.BotStatusPaused); err != nil {
		t.Fatal(err)
	}
	until, beat := m.botNextPark(ctx, user, sid)
	if !until.IsZero() || beat != "" {
		t.Fatalf("paused bot must not park on wake clock: until=%v beat=%q", until, beat)
	}
}
