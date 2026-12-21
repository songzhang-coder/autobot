package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/features"
	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/common/store"
)

func (m *Module) store() *store.Store {
	if m == nil || m.ctx == nil {
		return nil
	}
	return m.ctx.Store
}

// UserReadyFunc 浏览器登录完成后的回调（created 表示刚写入 users 行）。
type UserReadyFunc func(userID string, created bool)

// Module 承载网页登录、SSO / OAuth 与桌面授权 API。
type Module struct {
	app.BaseModule
	ctx         *app.AppContext
	onUserReady UserReadyFunc
}

// SetOnUserReady 注册登录完成回调（新用户初始化云桌面）。
func (m *Module) SetOnUserReady(fn UserReadyFunc) {
	if m == nil {
		return
	}
	m.onUserReady = fn
}

const localDevSessionToken = "local-dev"

// ensureLocalDevSession 幂等确保本机开发会话存在（30 天有效）。
// WS_LOCAL_LOGIN=1 时由启动初始化与 /api/auth/local/login 共用：登出会删除该行，
// 再次本机登录时在这里重建，避免必须重启网关才能重新登录。
func ensureLocalDevSession(st *store.Store) error {
	if st == nil {
		return fmt.Errorf("local dev web session store is unavailable")
	}
	rec := store.WebSessionRecord{
		Token:     localDevSessionToken,
		UserID:    "local",
		Provider:  "local",
		ExpiresAt: time.Now().Add(30 * 24 * time.Hour),
	}
	return st.UpsertWebSession(context.Background(), rec)
}

// LocalLoginEnabled 返回本机免登模式（WS_LOCAL_LOGIN=1）当前是否启用。
// 只读取运行态布尔，不暴露其它配置；供 /api/auth/me、登录页与登录入口共用。
func LocalLoginEnabled() bool {
	return strings.TrimSpace(os.Getenv("WS_LOCAL_LOGIN")) == "1"
}

// NewModule 创建鉴权领域模块。
func NewModule() *Module {
	return &Module{BaseModule: app.BaseModule{ModuleName: "auth"}}
}

// Init 保存依赖并接入登录态持久化。
// WS_LOCAL_LOGIN=1 时自动确保 local-dev 开发会话存在（幂等，仅本机开发用）。
func (m *Module) Init(ctx *app.AppContext) error {
	m.ctx = ctx
	if ctx == nil {
		return nil
	}
	ConfigureWebSessionStore(ctx.Store)
	if !LocalLoginEnabled() {
		return nil
	}
	if ctx.Store == nil {
		return fmt.Errorf("WS_LOCAL_LOGIN=1 but store is unavailable")
	}
	if err := ensureLocalDevSession(ctx.Store); err != nil {
		return fmt.Errorf("ensure local dev web session: %w", err)
	}
	if ctx.Logger != nil {
		ctx.Logger.Warn("WS_LOCAL_LOGIN 已启用：仅限本机开发，勿用于生产")
	}
	return nil
}

// RegisterRoutes 注册登录与会话 API。
func (m *Module) RegisterRoutes(mux *http.ServeMux) error {
	mux.HandleFunc("/api/auth/providers", m.handleProviders)
	mux.HandleFunc("/api/auth/sso/start", m.handleSSOStart)
	mux.HandleFunc("/api/auth/sso/callback", m.handleSSOCallback)
	mux.HandleFunc("/api/auth/google/start", m.handleGoogleStart)
	mux.HandleFunc("/api/auth/google/callback", m.handleGoogleCallback)
	mux.HandleFunc("/api/auth/login", m.handleWebLogin)
	mux.HandleFunc("/api/auth/me", m.handleWebMe)
	mux.HandleFunc("/api/auth/logout", m.handleWebLogout)
	mux.HandleFunc("/api/auth/desktop/start", m.handleDesktopStart)
	mux.HandleFunc("/api/auth/desktop/poll", m.handleDesktopPoll)
	mux.HandleFunc("/api/auth/desktop/verify", m.handleDesktopVerify)
	mux.HandleFunc("/api/auth/desktop/approve", m.handleDesktopApprove)
	mux.HandleFunc("/api/auth/local/login", m.handleLocalLogin)
	return nil
}

// handleLocalLogin 本机自测入口：WS_LOCAL_LOGIN=1 时用已有 web_sessions token 种 Cookie。
func (m *Module) handleLocalLogin(w http.ResponseWriter, r *http.Request) {
	if !LocalLoginEnabled() {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	if token == "" {
		token = strings.TrimSpace(r.FormValue("token"))
	}
	if token == "" {
		token = localDevSessionToken
	}
	// 本机开发会话可能在登出时被删除或已过期；登录时幂等重建，仍以 WS_LOCAL_LOGIN=1 为前提。
	if token == localDevSessionToken {
		if err := ensureLocalDevSession(m.store()); err != nil {
			httpx.Error(w, http.StatusInternalServerError, errors.New("无法创建本机开发会话"))
			return
		}
	}
	userID, ok := ResolveWebSession(token)
	if !ok || userID == "" {
		httpx.Error(w, http.StatusUnauthorized, errors.New("token 无效或已过期"))
		return
	}
	SetWsAuthCookie(w, token)
	next := strings.TrimSpace(r.URL.Query().Get("redirect"))
	if !isSafeAppReturnPath(next) {
		next = "/"
	}
	http.Redirect(w, r, next, http.StatusFound)
}

func (m *Module) handleProviders(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodGet) {
		return
	}
	providers := []map[string]any{}
	if ssoConfigured() {
		providers = append(providers, map[string]any{"id": ProviderSSO, "label": "企业 SSO"})
	}
	if googleConfigured() {
		providers = append(providers, map[string]any{"id": ProviderGoogle, "label": "Google 账号"})
	}
	// 本机开发登录：WS_LOCAL_LOGIN=1 时登录页给出 /api/auth/local/login 入口。
	if LocalLoginEnabled() {
		providers = append(providers, map[string]any{"id": "local", "label": "本地登录"})
	}
	httpx.Success(w, map[string]any{"providers": providers})
}

func (m *Module) handleWebMe(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodGet) {
		return
	}
	cookie, err := r.Cookie(wsAuthCookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		httpx.Error(w, http.StatusUnauthorized, errors.New("未登录"))
		return
	}
	userID, provider, ok := ResolveWebSessionMeta(strings.TrimSpace(cookie.Value))
	if !ok {
		ClearWsAuthCookie(w)
		httpx.Error(w, http.StatusUnauthorized, errors.New("未登录"))
		return
	}
	profile, _ := GetUser(r.Context(), m.store(), userID)
	// localLogin 仅表示本机免登模式（WS_LOCAL_LOGIN=1）是否开启，用于前端展示安全提示；不返回其它配置。
	httpx.Success(w, map[string]any{
		"user":                UserAPIMap(userID, provider, profile),
		"localLogin":          LocalLoginEnabled(),
		"cloudDesktopEnabled": features.CloudDesktopEnabled(),
	})
}

func (m *Module) handleWebLogout(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodPost) {
		return
	}
	if cookie, err := r.Cookie(wsAuthCookieName); err == nil {
		DestroyWebSession(cookie.Value)
	}
	ClearWsAuthCookie(w)
	httpx.NoContent(w)
}

func (m *Module) handleDesktopStart(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodPost) {
		return
	}
	deviceID := StartDesktopLogin()
	httpx.Success(w, map[string]any{
		"deviceId":  deviceID,
		"verifyUrl": PublicOrigin(r) + "/api/auth/desktop/verify?device=" + url.QueryEscape(deviceID),
	})
}

// handleDesktopVerify 是桌面端打开的授权入口。
// 浏览器已有网页会话时立刻绑码并写出完成页；未登录则送到 /login 让用户选账号。
// 完成页只尝试 iframe 唤起，登录完成靠桌面 poll，不依赖用户点击。
func (m *Module) handleDesktopVerify(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodGet) {
		return
	}
	deviceID := strings.TrimSpace(r.URL.Query().Get("device"))
	if deviceID == "" {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	user, err := ResolveWebUser(r)
	cookie, cookieErr := r.Cookie(wsAuthCookieName)
	if err == nil && cookieErr == nil && strings.TrimSpace(cookie.Value) != "" {
		if CompleteDesktopLogin(deviceID, cookie.Value, user) || DesktopLoginApproved(deviceID) {
			writeDesktopAuthReturn(w, deviceID)
			return
		}
	}
	http.Redirect(w, r, "/login?device="+url.QueryEscape(deviceID)+"&via=verify", http.StatusFound)
}

func (m *Module) handleDesktopPoll(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodGet) {
		return
	}
	deviceID := strings.TrimSpace(r.URL.Query().Get("deviceId"))
	token, user, ready, expired, done := PollDesktopLogin(deviceID)
	if expired {
		httpx.Error(w, http.StatusGone, errors.New("授权已过期，请重试"))
		return
	}
	if done {
		httpx.Success(w, map[string]any{"status": "done"})
		return
	}
	if !ready {
		httpx.Success(w, map[string]any{"status": "pending"})
		return
	}
	httpx.Success(w, map[string]any{"status": "ready", "token": token, "user": user})
}

func (m *Module) handleDesktopApprove(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodPost) {
		return
	}
	user, ok := RequireWebUser(w, r)
	if !ok {
		return
	}
	var body struct {
		DeviceID string `json:"deviceId"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	cookie, err := r.Cookie(wsAuthCookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		httpx.Error(w, http.StatusUnauthorized, errors.New("未登录"))
		return
	}
	if !CompleteDesktopLogin(body.DeviceID, cookie.Value, user) && !DesktopLoginApproved(body.DeviceID) {
		httpx.Error(w, http.StatusBadRequest, errors.New("授权码无效或已过期"))
		return
	}
	profile, _ := GetUser(r.Context(), m.store(), user)
	_, provider, _ := ResolveWebSessionMeta(cookie.Value)
	httpx.Success(w, map[string]any{"user": UserAPIMap(user, provider, profile)})
}

func (m *Module) handleWebLogin(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodPost) {
		return
	}
	httpx.Error(w, http.StatusGone, errors.New("请使用企业 SSO 或 Google 账号登录"))
}
