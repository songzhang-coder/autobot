package desktop

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"autoai/agent/internal/auth"
)

// P78-K1：正式环境不再提供平台云桌面，WS_CLOUD_DESKTOP=0 关闭；
// 未设置时保持开启兼容旧部署。
func TestCloudDesktopEnabledSwitch(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{"", true},
		{"1", true},
		{"true", true},
		{"0", false},
		{" 0 ", false},
	} {
		t.Setenv("WS_CLOUD_DESKTOP", tc.value)
		if got := cloudDesktopEnabled(); got != tc.want {
			t.Fatalf("WS_CLOUD_DESKTOP=%q -> %v, want %v", tc.value, got, tc.want)
		}
	}
}

func TestOnUserReadySkipsSeedWhenCloudDesktopDisabled(t *testing.T) {
	t.Setenv("WS_CLOUD_DESKTOP", "0")
	m := &Module{mgr: NewManager(t.TempDir())}
	m.OnUserReady("u-cloud-off", true)
	if m.seedPlatformDesktop("u-cloud-off") {
		t.Fatal("seedPlatformDesktop must be false when cloud desktop is disabled")
	}
	if _, ok, err := m.mgr.FindPlatformTerminal("u-cloud-off"); err != nil || ok {
		t.Fatalf("platform terminal must not be seeded: ok=%v err=%v", ok, err)
	}
}

func TestHandleCreateCloudTerminalForbiddenWhenDisabled(t *testing.T) {
	t.Setenv("WS_CLOUD_DESKTOP", "0")
	m := &Module{mgr: NewManager(t.TempDir())}
	req := httptest.NewRequest(http.MethodPost, "/api/runtime/terminals",
		strings.NewReader(`{"provisionedBy":"platform","flavor":"ubuntu"}`))
	req.AddCookie(&http.Cookie{Name: "ws_auth", Value: auth.CreateWebSessionWithProvider("u-cloud-403", "")})
	rr := httptest.NewRecorder()
	m.handleCreateTerminal(rr, req, "u-cloud-403")
	if rr.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (body=%s)", rr.Code, rr.Body.String())
	}
	body := rr.Body.String()
	for _, want := range []string{"平台云桌面已关闭", "添加本机", "安装命令"} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %q: %s", want, body)
		}
	}
}
