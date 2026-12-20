package session

import (
	"testing"
	"time"
)

// P69-B：session_view.go 拆分后的纯函数回归（工作空间胶囊与时间解析）。
func TestAttachWorkspaceCapsulePicksLabel(t *testing.T) {
	item := map[string]any{}
	attachWorkspaceCapsule(item, map[string]string{"WS_WORKSPACE_DEVICE": "docker"})
	if item["workspaceLabel"] != "Linux" || item["workspaceDevice"] != "docker" {
		t.Fatalf("docker fallback = %v / %v", item["workspaceLabel"], item["workspaceDevice"])
	}
	attachWorkspaceCapsule(item, map[string]string{
		"WS_WORKSPACE_DEVICE":       "rt-abc",
		"WS_WORKSPACE_DEVICE_LABEL": "云桌面 A",
	})
	if item["workspaceLabel"] != "云桌面 A" || item["workspaceDevice"] != "rt-abc" {
		t.Fatalf("explicit label = %v / %v", item["workspaceLabel"], item["workspaceDevice"])
	}
	attachWorkspaceCapsule(nil, nil) // 不 panic
}

func TestParseSessionTimeMillisFormats(t *testing.T) {
	if got := parseSessionTimeMillis("  "); got != nil {
		t.Fatalf("blank = %v, want nil", *got)
	}
	if got := parseSessionTimeMillis("not-a-time"); got != nil {
		t.Fatalf("garbage = %v, want nil", *got)
	}
	raw := "2026-12-21T01:02:03Z"
	got := parseSessionTimeMillis(raw)
	want := time.Date(2026, 12, 21, 1, 2, 3, 0, time.UTC).UnixMilli()
	if got == nil || *got != want {
		t.Fatalf("rfc3339 = %v, want %d", got, want)
	}
}

func TestIsSessionTurnRunningWithoutRuntime(t *testing.T) {
	m := &Module{}
	if m.isSessionTurnRunning("s1") {
		t.Fatal("nil runtime must report not running")
	}
}
