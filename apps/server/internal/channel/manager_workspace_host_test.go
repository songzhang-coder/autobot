package channel

import (
	"context"
	"strings"
	"testing"
)

// P72-B：Manager 的工作环境/终端转发方法拆分到 manager_workspace_host.go 后，
// nil 接收者与未装配宿主时的行为必须保持稳定（不 panic、错误文案不变）。
func TestManagerWorkspaceHostNilSafety(t *testing.T) {
	var m *Manager
	if got := m.DesktopManager(); got != nil {
		t.Fatalf("DesktopManager on nil manager = %v, want nil", got)
	}
	if got := m.LinuxHost(); got != nil {
		t.Fatalf("LinuxHost on nil manager = %v, want nil", got)
	}
	if got := m.OnlineTerminals("alice"); got != nil {
		t.Fatalf("OnlineTerminals on nil manager = %v, want nil", got)
	}
	if got := m.TerminalLabel("alice", "  dev-1  "); got != "dev-1" {
		t.Fatalf("TerminalLabel on nil manager = %q, want dev-1", got)
	}
	if port, err := m.AllocateBotPublishPort(context.Background(), "alice", "bot-1"); err != nil || port != 0 {
		t.Fatalf("AllocateBotPublishPort = (%d, %v), want (0, nil)", port, err)
	}
	m.ReleaseWorkspace("alice", "dev-1")
	m.Release("alice", "dev-1")
	m.SetProvisioner(nil)
}

func TestManagerWorkspaceHostMissingRuntimeErrors(t *testing.T) {
	var m *Manager
	if _, err := m.EnsureWorkspace(context.Background(), "alice", "dev-1"); err == nil || !strings.Contains(err.Error(), "runtime manager is required") {
		t.Fatalf("EnsureWorkspace err = %v, want runtime manager is required", err)
	}
	if _, err := m.Ensure(context.Background(), "alice", "dev-1"); err == nil || !strings.Contains(err.Error(), "runtime manager is required") {
		t.Fatalf("Ensure err = %v, want runtime manager is required", err)
	}
	if _, err := m.EnsureDevice(context.Background(), "alice", "dev-1"); err == nil || !strings.Contains(err.Error(), "runtime manager is required") {
		t.Fatalf("EnsureDevice err = %v, want runtime manager is required", err)
	}
	if _, err := m.EnsurePlatformDesktop(context.Background(), "alice", ""); err == nil || !strings.Contains(err.Error(), "linux host unavailable") {
		t.Fatalf("EnsurePlatformDesktop err = %v, want linux host unavailable", err)
	}
}

func TestManagerTerminalLabelTrimmedDeviceFallback(t *testing.T) {
	m := &Manager{}
	if got := m.TerminalLabel("alice", " dev-2 "); got != "dev-2" {
		t.Fatalf("TerminalLabel = %q, want dev-2", got)
	}
	if got := m.OnlineTerminals("alice"); got != nil {
		t.Fatalf("OnlineTerminals without desktop = %v, want nil", got)
	}
}
