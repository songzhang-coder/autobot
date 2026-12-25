package tools

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"autoai/agent/internal/desktop"
	"autoai/agent/internal/desktop/desktoptest"
	"autoai/agent/internal/kernel"
)

func TestResolveDesktopDefaultAndSameDevice(t *testing.T) {
	t.Parallel()
	session := &computerStub{Desktop: desktoptest.NewLocalDesktop("u", t.TempDir()), deviceID: "rt-a"}
	tc := &Context{UserID: "u1", Desktop: session}
	desk, release, fail := resolveDesktop(context.Background(), tc, nil, desktop.RCProtocol)
	if fail.IsError {
		t.Fatalf("default: %s", fail.Content)
	}
	release()
	if desk != session {
		t.Fatal("default should reuse session desktop")
	}
	desk, release, fail = resolveDesktop(context.Background(), tc, map[string]any{"deviceId": "rt-a"}, desktop.RCProtocol)
	if fail.IsError {
		t.Fatalf("same device: %s", fail.Content)
	}
	release()
	if desk != session {
		t.Fatal("same deviceId should reuse session desktop")
	}
}

func TestResolveDesktopCrossDeviceEnsureRelease(t *testing.T) {
	t.Parallel()
	session := &computerStub{Desktop: desktoptest.NewLocalDesktop("u", t.TempDir()), deviceID: "rt-a"}
	other := &computerStub{Desktop: desktoptest.NewLocalDesktop("u", t.TempDir()), deviceID: "rt-b"}
	var ensured, released atomic.Int32
	tc := &Context{
		UserID:  "u1",
		Desktop: session,
		DesktopOps: DesktopOps{
			EnsureDesktop: func(_ context.Context, userID, deviceID string) (desktop.Desktop, error) {
				if userID != "u1" || deviceID != "rt-b" {
					t.Fatalf("ensure %s %s", userID, deviceID)
				}
				ensured.Add(1)
				return other, nil
			},
			ReleaseDesktop: func(userID, deviceID string) {
				if userID != "u1" || deviceID != "rt-b" {
					t.Fatalf("release %s %s", userID, deviceID)
				}
				released.Add(1)
			},
		},
	}
	desk, release, fail := resolveDesktop(context.Background(), tc, map[string]any{"deviceId": "rt-b"}, desktop.RCProtocol)
	if fail.IsError {
		t.Fatalf("cross: %s", fail.Content)
	}
	if desk != other {
		t.Fatal("want other desktop")
	}
	release()
	if ensured.Load() != 1 || released.Load() != 1 {
		t.Fatalf("ensured=%d released=%d", ensured.Load(), released.Load())
	}
}

func TestResolveDesktopEnsureWhenSessionDesktopMissing(t *testing.T) {
	t.Parallel()
	other := &computerStub{Desktop: desktoptest.NewLocalDesktop("u", t.TempDir()), deviceID: "rt-b"}
	var ensured atomic.Int32
	tc := &Context{
		UserID: "u1",
		DesktopOps: DesktopOps{
			EnsureDesktop: func(_ context.Context, userID, deviceID string) (desktop.Desktop, error) {
				if userID != "u1" || deviceID != "rt-b" {
					t.Fatalf("ensure %s %s", userID, deviceID)
				}
				ensured.Add(1)
				return other, nil
			},
			ReleaseDesktop: func(string, string) {},
		},
	}
	desk, release, fail := resolveDesktop(context.Background(), tc, map[string]any{"deviceId": "rt-b"}, "cdp")
	if fail.IsError {
		t.Fatalf("ensure without session desktop: %s", fail.Content)
	}
	if desk != other {
		t.Fatal("want ensured desktop")
	}
	release()
	if ensured.Load() != 1 {
		t.Fatalf("ensured=%d", ensured.Load())
	}
}

func TestResolveDesktopUsesEnvWhenSessionDesktopMissing(t *testing.T) {
	t.Parallel()
	other := &computerStub{Desktop: desktoptest.NewLocalDesktop("u", t.TempDir()), deviceID: "rt-env"}
	var ensured atomic.Int32
	tc := &Context{
		UserID: "u1",
		Env:    map[string]string{desktop.EnvWorkspaceDevice: "rt-env"},
		DesktopOps: DesktopOps{
			EnsureDesktop: func(_ context.Context, userID, deviceID string) (desktop.Desktop, error) {
				if userID != "u1" || deviceID != "rt-env" {
					t.Fatalf("ensure %s %s", userID, deviceID)
				}
				ensured.Add(1)
				return other, nil
			},
			ReleaseDesktop: func(string, string) {},
		},
	}
	desk, release, fail := resolveDesktop(context.Background(), tc, nil, "cdp")
	if fail.IsError {
		t.Fatalf("env device: %s", fail.Content)
	}
	if desk != other {
		t.Fatal("want env desktop")
	}
	release()
	if ensured.Load() != 1 {
		t.Fatalf("ensured=%d", ensured.Load())
	}
}

func TestResolveDesktopLacksCap(t *testing.T) {
	t.Parallel()
	session := &computerStub{
		Desktop:  desktoptest.NewLocalDesktop("u", t.TempDir()),
		deviceID: "rt-a",
		caps:     []string{"exec", "fs"},
	}
	tc := &Context{UserID: "u1", Desktop: session}
	_, _, fail := resolveDesktop(context.Background(), tc, nil, desktop.RCProtocol)
	if !fail.IsError || !strings.Contains(fail.Content, "rc2") {
		t.Fatalf("want rc2 error, got %#v", fail)
	}
}

func TestListTerminalsTool(t *testing.T) {
	t.Parallel()
	session := &computerStub{Desktop: desktoptest.NewLocalDesktop("u", t.TempDir()), deviceID: "rt-bound"}
	var gotBot string
	tc := &Context{
		UserID:  "u1",
		Desktop: session,
		Env:     map[string]string{kernel.KeyMemory: kernel.MemoryPath(t.TempDir(), "bot-term")},
		DesktopOps: DesktopOps{
			ListTerminals: func(userID, botID string) ([]TerminalInfo, error) {
				if userID != "u1" {
					t.Fatalf("user=%s", userID)
				}
				gotBot = botID
				return []TerminalInfo{
					{ID: "rt-bound", Label: "bound", Online: true, Capabilities: []string{"exec"}},
					{ID: "rt-mac", Label: "mac", Online: true, Capabilities: []string{"rc2", "cdp"}},
				}, nil
			},
		},
	}
	defer func() {
		if gotBot != "bot-term" {
			t.Fatalf("bot id=%q", gotBot)
		}
	}()
	res := listTerminalsTool{}.Call(context.Background(), nil, tc)
	if res.IsError {
		t.Fatalf("%s", res.Content)
	}
	if !strings.Contains(res.Content, "rt-mac") || !strings.Contains(res.Content, "sessionWorkspaceId") {
		t.Fatalf("content=%s", res.Content)
	}
	if !strings.Contains(res.Content, "rt-bound") {
		t.Fatalf("missing bound id: %s", res.Content)
	}
}

func TestBrowserSessionKey(t *testing.T) {
	t.Parallel()
	if got := browserSessionKey("s1", "rt-a"); got != "s1\x00rt-a" {
		t.Fatalf("got %q", got)
	}
	if got := browserSessionKey("", "rt-a"); got != "_anon\x00rt-a" {
		t.Fatalf("anon=%q", got)
	}
}

func TestComputerListAppsSchemaHasDeviceId(t *testing.T) {
	t.Parallel()
	tool := Find(ComputerTools(), "ComputerListApps")
	schema := tool.InputSchema()
	props, _ := schema["properties"].(map[string]any)
	if props["deviceId"] == nil {
		t.Fatalf("deviceId missing: %#v", schema)
	}
}

func TestResolveDesktopRejectsForeignBotTerminal(t *testing.T) {
	t.Parallel()
	other := &computerStub{Desktop: desktoptest.NewLocalDesktop("u", t.TempDir()), deviceID: "rt-b"}
	var ensured atomic.Int32
	var gotBotID string
	tc := &Context{
		UserID: "u1",
		Env:    map[string]string{kernel.KeyMemory: kernel.MemoryPath(t.TempDir(), "bot-own")},
		DesktopOps: DesktopOps{
			EnsureDesktop: func(context.Context, string, string) (desktop.Desktop, error) {
				ensured.Add(1)
				return other, nil
			},
			ReleaseDesktop: func(string, string) {},
			OwnsTerminal: func(userID, botID, deviceID string) bool {
				gotBotID = botID
				return botID == "bot-own" && deviceID == "rt-b"
			},
		},
	}
	_, _, fail := resolveDesktop(context.Background(), tc, map[string]any{"deviceId": "rt-foreign"}, desktop.RCProtocol)
	if !fail.IsError || !strings.Contains(fail.Content, "不属于当前助手") {
		t.Fatalf("want ownership error, got %#v", fail)
	}
	if ensured.Load() != 0 {
		t.Fatalf("foreign terminal must not be ensured: %d", ensured.Load())
	}
	if gotBotID != "bot-own" {
		t.Fatalf("bot id=%q", gotBotID)
	}
}

func TestResolveDesktopAllowsOwnBotTerminal(t *testing.T) {
	t.Parallel()
	other := &computerStub{Desktop: desktoptest.NewLocalDesktop("u", t.TempDir()), deviceID: "rt-b"}
	var ensured atomic.Int32
	tc := &Context{
		UserID: "u1",
		Env:    map[string]string{kernel.KeyMemory: kernel.MemoryPath(t.TempDir(), "bot-own")},
		DesktopOps: DesktopOps{
			EnsureDesktop: func(_ context.Context, _ string, deviceID string) (desktop.Desktop, error) {
				if deviceID != "rt-b" {
					t.Fatalf("device=%s", deviceID)
				}
				ensured.Add(1)
				return other, nil
			},
			ReleaseDesktop: func(string, string) {},
			OwnsTerminal: func(userID, botID, deviceID string) bool {
				return userID == "u1" && botID == "bot-own" && deviceID == "rt-b"
			},
		},
	}
	desk, release, fail := resolveDesktop(context.Background(), tc, map[string]any{"deviceId": "rt-b"}, desktop.RCProtocol)
	if fail.IsError {
		t.Fatalf("own terminal: %s", fail.Content)
	}
	if desk != other {
		t.Fatal("want own desktop")
	}
	release()
	if ensured.Load() != 1 {
		t.Fatalf("ensured=%d", ensured.Load())
	}
}

func TestResolveDesktopOwnershipSkippedWithoutBot(t *testing.T) {
	t.Parallel()
	other := &computerStub{Desktop: desktoptest.NewLocalDesktop("u", t.TempDir()), deviceID: "rt-b"}
	called := false
	tc := &Context{
		UserID: "u1",
		DesktopOps: DesktopOps{
			EnsureDesktop: func(context.Context, string, string) (desktop.Desktop, error) {
				return other, nil
			},
			ReleaseDesktop: func(string, string) {},
			OwnsTerminal: func(string, string, string) bool {
				called = true
				return false
			},
		},
	}
	_, release, fail := resolveDesktop(context.Background(), tc, map[string]any{"deviceId": "rt-b"}, desktop.RCProtocol)
	if fail.IsError {
		t.Fatalf("plain session: %s", fail.Content)
	}
	release()
	if called {
		t.Fatal("plain session must not check bot ownership")
	}
}
