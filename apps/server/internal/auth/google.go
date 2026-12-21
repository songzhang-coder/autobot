package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"autoai/agent/internal/common/httpx"
)

const (
	googleAuthURL  = "https://accounts.google.com/o/oauth2/v2/auth"
	googleTokenURL = "https://oauth2.googleapis.com/token"
	googleUserURL  = "https://www.googleapis.com/oauth2/v3/userinfo"
)

func googleClientID() string {
	return strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_ID"))
}

func googleClientSecret() string {
	return strings.TrimSpace(os.Getenv("GOOGLE_CLIENT_SECRET"))
}

func googleRedirectURL(r *http.Request) string {
	if raw := strings.TrimSpace(os.Getenv("GOOGLE_REDIRECT_URL")); raw != "" {
		return raw
	}
	return PublicOrigin(r) + "/api/auth/google/callback"
}

func googleConfigured() bool {
	return googleClientID() != "" && googleClientSecret() != ""
}

// googleEmailAllowed 校验 Google 账号是否在允许范围内：
// GOOGLE_ALLOWED_DOMAINS（逗号分隔域名，忽略大小写与 @ 前缀）与
// GOOGLE_ALLOWED_EMAILS（逗号分隔完整邮箱，忽略大小写）任一命中即放行；
// 两项都为空时不限制，保持兼容。
func googleEmailAllowed(email string) bool {
	email = strings.ToLower(strings.TrimSpace(email))
	domains := splitEnvList(os.Getenv("GOOGLE_ALLOWED_DOMAINS"))
	emails := splitEnvList(os.Getenv("GOOGLE_ALLOWED_EMAILS"))
	if len(domains) == 0 && len(emails) == 0 {
		return true
	}
	if email == "" {
		return false
	}
	for _, allowed := range emails {
		if email == allowed {
			return true
		}
	}
	at := strings.LastIndex(email, "@")
	if at < 0 || at == len(email)-1 {
		return false
	}
	domain := email[at+1:]
	for _, allowed := range domains {
		if domain == strings.TrimPrefix(allowed, "@") {
			return true
		}
	}
	return false
}

func splitEnvList(raw string) []string {
	var out []string
	for _, item := range strings.Split(raw, ",") {
		item = strings.ToLower(strings.TrimSpace(item))
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}

// writeGoogleAccessDenied 返回 403 中文页：账号不在白名单内，不建号、不发会话。
func writeGoogleAccessDenied(w http.ResponseWriter, email string) {
	email = strings.TrimSpace(email)
	htmlBody := `<!DOCTYPE html>
<html lang="zh-CN">
<head><meta charset="utf-8"><title>无权访问</title></head>
<body>
<h1>无权访问 autobot</h1>
<p>Google 账号 ` + html.EscapeString(email) + ` 不在允许登录的范围内，本次未创建账号或会话。</p>
<p>如需访问，请联系管理员把该邮箱或所属域名加入 GOOGLE_ALLOWED_EMAILS / GOOGLE_ALLOWED_DOMAINS 后重试。</p>
</body>
</html>`
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusForbidden)
	_, _ = fmt.Fprint(w, htmlBody)
}

func generatePKCE() (verifier, challenge string) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		b = []byte(time.Now().Format(time.RFC3339Nano))
	}
	verifier = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge
}

func (m *Module) handleGoogleStart(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodGet) {
		return
	}
	if !googleConfigured() {
		httpx.Error(w, http.StatusServiceUnavailable, errors.New("未配置 Google 登录"))
		return
	}
	verifier, challenge := generatePKCE()
	state := putOAuthState(oauthState{
		Provider:     ProviderGoogle,
		Redirect:     strings.TrimSpace(r.URL.Query().Get("redirect")),
		DeviceID:     strings.TrimSpace(r.URL.Query().Get("device")),
		CodeVerifier: verifier,
	})
	setOAuthStateCookie(w, state)
	q := url.Values{}
	q.Set("client_id", googleClientID())
	q.Set("redirect_uri", googleRedirectURL(r))
	q.Set("response_type", "code")
	q.Set("scope", "openid email profile")
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("prompt", "select_account")
	http.Redirect(w, r, googleAuthURL+"?"+q.Encode(), http.StatusFound)
}

func (m *Module) handleGoogleCallback(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodGet) {
		return
	}
	if errMsg := strings.TrimSpace(r.URL.Query().Get("error")); errMsg != "" {
		redirectLoginError(w, r, "Google 登录已取消", "")
		return
	}
	stateToken := firstNonEmpty(r.URL.Query().Get("state"), readOAuthStateCookie(r))
	item, ok := takeOAuthState(stateToken)
	clearOAuthStateCookie(w)
	if !ok || item.Provider != ProviderGoogle {
		redirectLoginError(w, r, "登录状态已过期，请重试", "")
		return
	}
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	if code == "" {
		redirectLoginError(w, r, "Google 未返回授权码", item.DeviceID)
		return
	}
	accessToken, err := exchangeGoogleCode(r, code, item.CodeVerifier)
	if err != nil {
		redirectLoginError(w, r, "Google 换票失败", item.DeviceID)
		return
	}
	profile, err := fetchGoogleUser(r, accessToken)
	if err != nil {
		redirectLoginError(w, r, "读取 Google 账号失败", item.DeviceID)
		return
	}
	if !googleEmailAllowed(profile.Email) {
		writeGoogleAccessDenied(w, profile.Email)
		return
	}
	user, created, err := UpsertIdentity(r.Context(), m.store(), ProviderGoogle, profile.Sub, profile.Email, profile.Name, profile.Picture)
	if err != nil {
		redirectLoginError(w, r, err.Error(), item.DeviceID)
		return
	}
	m.finishBrowserLogin(w, r, user, created, item.DeviceID, item.Redirect)
}

type googleUserInfo struct {
	Sub     string `json:"sub"`
	Email   string `json:"email"`
	Name    string `json:"name"`
	Picture string `json:"picture"`
}

func exchangeGoogleCode(r *http.Request, code, verifier string) (string, error) {
	form := url.Values{}
	form.Set("code", code)
	form.Set("client_id", googleClientID())
	form.Set("client_secret", googleClientSecret())
	form.Set("redirect_uri", googleRedirectURL(r))
	form.Set("grant_type", "authorization_code")
	if verifier != "" {
		form.Set("code_verifier", verifier)
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, googleTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("content-type", "application/x-www-form-urlencoded")
	client := &http.Client{Timeout: 15 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", errors.New("google token exchange failed")
	}
	var body struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
		return "", err
	}
	if strings.TrimSpace(body.AccessToken) == "" {
		return "", errors.New("google token missing")
	}
	return body.AccessToken, nil
}

func fetchGoogleUser(r *http.Request, accessToken string) (googleUserInfo, error) {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, googleUserURL, nil)
	if err != nil {
		return googleUserInfo{}, err
	}
	req.Header.Set("authorization", "Bearer "+accessToken)
	client := &http.Client{Timeout: 15 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		return googleUserInfo{}, err
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return googleUserInfo{}, errors.New("google userinfo failed")
	}
	var profile googleUserInfo
	if err := json.NewDecoder(res.Body).Decode(&profile); err != nil {
		return googleUserInfo{}, err
	}
	if strings.TrimSpace(profile.Sub) == "" {
		return googleUserInfo{}, errors.New("google subject missing")
	}
	return profile, nil
}
