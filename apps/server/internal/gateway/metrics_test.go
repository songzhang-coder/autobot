package gateway

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/config"
)

// stubMetricsModule 是最小 metricsProvider 模块，用来验证网关拼接与暴露行为。
type stubMetricsModule struct {
	text string
}

func (stubMetricsModule) Name() string                        { return "stub" }
func (stubMetricsModule) Init(*app.AppContext) error          { return nil }
func (stubMetricsModule) RegisterRoutes(*http.ServeMux) error { return nil }
func (stubMetricsModule) Start(context.Context) error         { return nil }
func (stubMetricsModule) Stop(context.Context) error          { return nil }
func (stubMetricsModule) Health(context.Context) app.ModuleHealth {
	return app.ModuleHealth{Name: "stub", OK: true}
}
func (m stubMetricsModule) MetricsText(context.Context) string { return m.text }

func newMetricsTestServer(token string, modules ...app.AppModule) *Server {
	s := &Server{
		ctx:     &app.AppContext{Config: config.Config{MetricsToken: token}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))},
		modules: modules,
		mux:     http.NewServeMux(),
	}
	s.registerMetrics()
	return s
}

func metricsRequest(s *Server, method, path, auth string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, req)
	return rec
}

// TestMetricsRouteDefaultOff 校验未配置 WS_METRICS_TOKEN 时主网关不注册 /metrics（404）。
func TestMetricsRouteDefaultOff(t *testing.T) {
	s := newMetricsTestServer("", stubMetricsModule{text: "autobot_v2_node_connections{platform=\"linux-x64\"} 1\n"})
	// 默认关：主网关 404；独立 listener 也不启动 /metrics。
	if rec := metricsRequest(s, http.MethodGet, "/metrics", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("默认关 /metrics status = %d, want 404 body=%q", rec.Code, rec.Body.String())
	}
	if s.metricsToken != "" {
		t.Fatal("默认关时 metricsToken 应为空")
	}
	// 主 mux 里不应有 /metrics 路由（未显式开启）。
	if _, pattern := s.mux.Handler(httptest.NewRequest(http.MethodGet, "/metrics", nil)); pattern == "/metrics" {
		t.Fatal("/metrics 默认不应注册到主 mux")
	}
}

// TestMetricsRouteRequiresBearer 校验配置 token 后 401/200 与 Content-Type。
func TestMetricsRouteRequiresBearer(t *testing.T) {
	const token = "m5-metrics-token"
	body := "autobot_v2_node_connections{platform=\"linux-x64\"} 1\n"
	s := newMetricsTestServer(token, stubMetricsModule{text: body})

	// 无 Authorization → 401 + WWW-Authenticate。
	rec := metricsRequest(s, http.MethodGet, "/metrics", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no auth status = %d, want 401", rec.Code)
	}
	if got := rec.Header().Get("WWW-Authenticate"); !strings.Contains(got, "Bearer") {
		t.Fatalf("WWW-Authenticate = %q, want Bearer", got)
	}
	// 错误 token → 401。
	if rec := metricsRequest(s, http.MethodGet, "/metrics", "Bearer wrong"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token status = %d, want 401", rec.Code)
	}
	// Basic 方案 → 401（只接受 Bearer）。
	if rec := metricsRequest(s, http.MethodGet, "/metrics", "Basic "+token); rec.Code != http.StatusUnauthorized {
		t.Fatalf("basic auth status = %d, want 401", rec.Code)
	}
	// 正确 token → 200 + Prometheus Content-Type + no-store。
	rec = metricsRequest(s, http.MethodGet, "/metrics", "Bearer "+token)
	if rec.Code != http.StatusOK {
		t.Fatalf("authorized status = %d, want 200 body=%q", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/plain") || !strings.Contains(ct, "version=0.0.4") {
		t.Fatalf("content-type = %q, want text/plain; version=0.0.4", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("cache-control = %q, want no-store", cc)
	}
	if got := rec.Body.String(); got != body {
		t.Fatalf("body = %q, want %q", got, body)
	}
	// 大小写不敏感 scheme。
	if rec := metricsRequest(s, http.MethodGet, "/metrics", "bearer "+token); rec.Code != http.StatusOK {
		t.Fatalf("lowercase bearer status = %d, want 200", rec.Code)
	}
}

// TestMetricsRouteMethodAndHead 校验只允许 GET/HEAD，HEAD 无 body。
func TestMetricsRouteMethodAndHead(t *testing.T) {
	s := newMetricsTestServer("tok", stubMetricsModule{text: "x 1\n"})
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		rec := metricsRequest(s, method, "/metrics", "Bearer tok")
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s /metrics status = %d, want 405", method, rec.Code)
		}
		if allow := rec.Header().Get("Allow"); allow != "GET, HEAD" {
			t.Fatalf("%s Allow = %q, want \"GET, HEAD\"", method, allow)
		}
	}
	rec := metricsRequest(s, http.MethodHead, "/metrics", "Bearer tok")
	if rec.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", rec.Code)
	}
	if rec.Body.Len() != 0 {
		t.Fatalf("HEAD body = %q, want empty", rec.Body.String())
	}
}

// TestMetricsMuxServesStandaloneListener 校验独立 listener 路由（WS_METRICS_ADDR）自成一体的 /metrics。
func TestMetricsMuxServesStandaloneListener(t *testing.T) {
	s := newMetricsTestServer("", stubMetricsModule{text: "autobot_v2_node_outbox_pending{status=\"pending\"} 2\n"})
	mux := s.metricsMux()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("standalone /metrics status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "autobot_v2_node_outbox_pending") {
		t.Fatalf("standalone body = %q", rec.Body.String())
	}
	// 未注册的路径 404（不泄漏主站路由）。
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/auth/me", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("standalone /api/auth/me status = %d, want 404", rec.Code)
	}
}

// TestMetricsListenerAllowed 校验独立 listener 的暴露口径：回环免 token，非回环必须配 token。
func TestMetricsListenerAllowed(t *testing.T) {
	cases := []struct {
		addr, token string
		want        bool
	}{
		{"127.0.0.1:18090", "", true},
		{"localhost:18090", "", true},
		{"[::1]:18090", "", true},
		{"0.0.0.0:18090", "", false},
		{"192.168.1.10:18090", "", false},
		{"0.0.0.0:18090", "tok", true},
		{"192.168.1.10:18090", "tok", true},
		{"not-an-addr", "", false},
		{"not-an-addr", "tok", true},
		{"", "", false},
	}
	for _, c := range cases {
		if got := metricsListenerAllowed(c.addr, c.token); got != c.want {
			t.Fatalf("metricsListenerAllowed(%q,%q) = %v, want %v", c.addr, c.token, got, c.want)
		}
	}
}

// TestSkipStaticCoversMetrics 校验 /metrics 不会被 SPA 回退吞掉（否则会返回 index.html）。
func TestSkipStaticCoversMetrics(t *testing.T) {
	if !skipStaticForPath("/metrics") {
		t.Fatal("skipStaticForPath(/metrics) = false, want true")
	}
	if skipStaticForPath("/metrics-extra") {
		t.Fatal("skipStaticForPath(/metrics-extra) = true, want false")
	}
	if !skipStaticForPath("/api/metrics") {
		t.Fatal("skipStaticForPath(/api/metrics) = false, want true")
	}
}
