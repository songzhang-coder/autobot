package linuxhost

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWorkerInstallFailureText(t *testing.T) {
	cases := []struct {
		kind string
		want string
	}{
		{"token_missing", "缺少加入令牌"},
		{"token_expired", "加入令牌已过期"},
		{"token_invalid", "加入令牌无效"},
		{"unavailable", "机群服务尚未就绪"},
		{"other", "生成安装脚本失败"},
	}
	for _, c := range cases {
		got := WorkerInstallFailureText(c.kind)
		if !strings.Contains(got, c.want) {
			t.Fatalf("WorkerInstallFailureText(%q)=%q want contains %q", c.kind, got, c.want)
		}
		if !strings.Contains(got, "请") {
			t.Fatalf("WorkerInstallFailureText(%q)=%q want next-step 请", c.kind, got)
		}
		for _, en := range []string{"token required", "unavailable", "invalid join token", "expired"} {
			if strings.Contains(strings.ToLower(got), en) {
				t.Fatalf("WorkerInstallFailureText(%q)=%q leaks English %q", c.kind, got, en)
			}
		}
	}
}

func TestWorkerInstallSHFailureResponsesAreChinese(t *testing.T) {
	originFn := func() string { return "http://gw.example:18080" }

	t.Run("missing token", func(t *testing.T) {
		h := &Host{}
		rec := httptest.NewRecorder()
		h.handleWorkerInstallSH(originFn).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/desk/worker/install.sh", nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code=%d want 400", rec.Code)
		}
		if got := rec.Body.String(); !strings.Contains(got, "缺少加入令牌") || !strings.Contains(got, "添加本机") {
			t.Fatalf("body=%q want 缺少加入令牌 + 添加本机", got)
		}
	})

	t.Run("node store unavailable", func(t *testing.T) {
		h := &Host{}
		rec := httptest.NewRecorder()
		h.handleWorkerInstallSH(originFn).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/desk/worker/install.sh?token=abc", nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("code=%d want 503", rec.Code)
		}
		if got := rec.Body.String(); !strings.Contains(got, "机群服务尚未就绪") || !strings.Contains(got, "请") {
			t.Fatalf("body=%q want 机群服务尚未就绪 + 下一步", got)
		}
	})

	store, err := NewNodeStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewNodeStore: %v", err)
	}
	h := &Host{nodes: store}

	t.Run("invalid token", func(t *testing.T) {
		rec := httptest.NewRecorder()
		h.handleWorkerInstallSH(originFn).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/desk/worker/install.sh?token=nope", nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("code=%d want 401", rec.Code)
		}
		if got := rec.Body.String(); !strings.Contains(got, "加入令牌无效") || !strings.Contains(got, "重新生成") {
			t.Fatalf("body=%q want 加入令牌无效 + 重新生成", got)
		}
	})

	t.Run("expired token", func(t *testing.T) {
		jt, err := store.IssueJoinToken("site-a")
		if err != nil {
			t.Fatalf("IssueJoinToken: %v", err)
		}
		store.mu.Lock()
		store.joins[jt.Token].ExpiresAt = time.Now().Add(-time.Minute)
		store.mu.Unlock()
		rec := httptest.NewRecorder()
		h.handleWorkerInstallSH(originFn).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/desk/worker/install.sh?token="+jt.Token, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("code=%d want 401", rec.Code)
		}
		if got := rec.Body.String(); !strings.Contains(got, "加入令牌已过期") || !strings.Contains(got, "重新生成") {
			t.Fatalf("body=%q want 加入令牌已过期 + 重新生成", got)
		}
	})

	t.Run("valid token still returns script", func(t *testing.T) {
		jt, err := store.IssueJoinToken("site-b")
		if err != nil {
			t.Fatalf("IssueJoinToken: %v", err)
		}
		rec := httptest.NewRecorder()
		h.handleWorkerInstallSH(originFn).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/desk/worker/install.sh?token="+jt.Token, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("code=%d want 200 body=%q", rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		if !strings.HasPrefix(body, "#!/usr/bin/env bash") || !strings.Contains(body, jt.Token) || !strings.Contains(body, "http://gw.example:18080") {
			t.Fatalf("script body missing shebang/origin/token: %.120q", body)
		}
	})
}
