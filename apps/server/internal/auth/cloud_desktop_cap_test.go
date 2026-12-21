package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// P78-K1：/api/auth/me 暴露 cloudDesktopEnabled 能力位，前端据此隐藏「新建 Ubuntu 云桌面」。
func TestWebMeExposesCloudDesktopEnabled(t *testing.T) {
	m := NewModule()
	for _, tc := range []struct {
		value string
		want  bool
	}{
		{"", true},
		{"0", false},
		{"1", true},
	} {
		t.Setenv("WS_CLOUD_DESKTOP", tc.value)
		req := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
		req.AddCookie(&http.Cookie{Name: "ws_auth", Value: CreateWebSessionWithProvider("u-cap", "local")})
		rr := httptest.NewRecorder()
		m.handleWebMe(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rr.Code, rr.Body.String())
		}
		var env struct {
			Data struct {
				CloudDesktopEnabled bool `json:"cloudDesktopEnabled"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		if env.Data.CloudDesktopEnabled != tc.want {
			t.Fatalf("WS_CLOUD_DESKTOP=%q cloudDesktopEnabled=%v want %v body=%s",
				tc.value, env.Data.CloudDesktopEnabled, tc.want, rr.Body.String())
		}
	}
}
