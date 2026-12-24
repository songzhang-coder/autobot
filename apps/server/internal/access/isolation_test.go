package access_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"autoai/agent/internal/auth"
	"autoai/agent/internal/channel"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/config"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/desktop"
	"autoai/agent/internal/kernel"
	"autoai/agent/internal/runtimepkg"
	"autoai/agent/internal/session"
	"autoai/agent/internal/testdb"
)

// runtimeStub 只实现鉴权用到的会话上下文；其它方法在越权请求被拦下前不应被调用。
type runtimeStub struct {
	app.RuntimeManager
	runnerSession string
}

func (r runtimeStub) ChannelAdapterPlugin(string) (string, bool) { return "", false }

func (r runtimeStub) SessionContext(sessionID string) (app.SessionAttachResult, bool) {
	if sessionID != r.runnerSession {
		return app.SessionAttachResult{}, false
	}
	return app.SessionAttachResult{SessionID: sessionID, UserID: "iso-alice"}, true
}

// cloudTerminal 测试用：每个用户一台默认 Linux 工作环境终端。
type cloudTerminal struct{}

func (cloudTerminal) TerminalPlace(_, _ string) (desktop.TerminalPlace, error) {
	return desktop.TerminalPlace{OS: "linux", WorkspaceRoot: "/home/autoai"}, nil
}

// TestCrossUserSessionIsolation 用户 B（或绑定其它会话的 runner）访问用户 A 的会话，所有会话作用域接口一律 404。
func TestCrossUserSessionIsolation(t *testing.T) {
	st := store.NewFromDB(testdb.OpenDB(t))
	ctx := context.Background()
	const aliceSession = "iso-alice-session"
	const aliceOther = "iso-alice-other"
	for _, sid := range []string{aliceSession, aliceOther} {
		if err := st.EnsureSessionOverrideEnv(ctx, "iso-alice", sid); err != nil {
			t.Fatal(err)
		}
	}
	appCtx := &app.AppContext{Store: st, Runtime: runtimeStub{runnerSession: aliceOther}}
	k := kernel.New(st, st, cloudTerminal{}, config.Model{})
	mux := http.NewServeMux()
	for _, m := range []app.AppModule{session.NewModule(k), runtimepkg.NewModule(nil, nil, k), channel.NewIngressModule(k)} {
		if err := m.Init(appCtx); err != nil {
			t.Fatal(err)
		}
		if err := m.RegisterRoutes(mux); err != nil {
			t.Fatal(err)
		}
	}
	bob := &http.Cookie{Name: "ws_auth", Value: auth.CreateWebSessionWithProvider("iso-bob", "")}
	alice := &http.Cookie{Name: "ws_auth", Value: auth.CreateWebSessionWithProvider("iso-alice", "")}
	q := "sessionId=" + aliceSession

	type call struct{ method, path, body string }
	calls := []call{
		{http.MethodGet, "/api/sessions/overrides?" + q, ""},
		{http.MethodPut, "/api/sessions/overrides?" + q, `{"env":{"WS_PERMISSION_MODE":"plan"}}`},
		{http.MethodDelete, "/api/sessions/overrides?" + q, ""},
		{http.MethodDelete, "/api/sessions?" + q, ""},
		{http.MethodGet, "/api/sessions/replay?" + q, ""},
		{http.MethodGet, "/api/sessions/context?" + q, ""},
		{http.MethodGet, "/api/sessions/plugin-calls?plugin=files&" + q, ""},
		{http.MethodPost, "/api/sessions/events?" + q, `{"event":"file.open","mode":"request","payload":{"file":"a.txt"}}`},
		{http.MethodPost, "/api/session/blobs?" + q, ""},
		{http.MethodGet, "/api/session/blobs/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa?" + q, ""},
		{http.MethodGet, "/api/workspace/cwd/entries?" + q, ""},
		{http.MethodGet, "/api/workspace/cwd/file?path=a.txt&" + q, ""},
		{http.MethodPost, "/api/plugins/session-field/onchange", `{"plugin":"git","fieldId":"repo","sessionId":"` + aliceSession + `"}`},
		{http.MethodPost, "/api/channel/ingress", `{"channel":"demo","text":"hi","sessionId":"` + aliceSession + `"}`},
	}
	serve := func(c call, auth func(*http.Request)) *httptest.ResponseRecorder {
		req := httptest.NewRequest(c.method, c.path, strings.NewReader(c.body))
		auth(req)
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		return rr
	}
	for _, c := range calls {
		if rr := serve(c, func(r *http.Request) { r.AddCookie(bob) }); rr.Code != http.StatusNotFound {
			t.Errorf("web user B %s %s: status=%d body=%s", c.method, c.path, rr.Code, rr.Body.String())
		}
		if rr := serve(c, func(r *http.Request) {
			r.Header.Set("X-AutoAI-Session-Id", aliceOther)
		}); rr.Code != http.StatusNotFound && rr.Code != http.StatusForbidden {
			t.Errorf("runner of another session %s %s: status=%d body=%s", c.method, c.path, rr.Code, rr.Body.String())
		}
	}
	if rr := serve(calls[0], func(r *http.Request) { r.AddCookie(alice) }); rr.Code != http.StatusOK {
		t.Fatalf("owner read overrides: status=%d body=%s", rr.Code, rr.Body.String())
	}
}
