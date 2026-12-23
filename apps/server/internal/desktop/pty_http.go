package desktop

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"autoai/agent/internal/access"
	"autoai/agent/internal/auth"
	"autoai/agent/internal/common/httpx"

	"github.com/gorilla/websocket"
)

// registerPtyRoutes 注册工作空间 PTY 创建与附着。
func (m *Module) registerPtyRoutes(mux *http.ServeMux) {
	access.Handle(m.ctx, mux, "/api/runtime/pty", access.Kinds(access.Web), m.handlePtyCreate)
	access.Handle(m.ctx, mux, "/api/runtime/pty/", access.Kinds(access.Web), m.handlePtyItem)
	access.Handle(m.ctx, mux, "/ws/runtime/pty", access.Kinds(access.Web), m.handlePtyWS)
}

type ptyCreateBody struct {
	Argv     []string          `json:"argv"`
	Env      map[string]string `json:"env"`
	Cwd      string            `json:"cwd"`
	Cols     int               `json:"cols"`
	Rows     int               `json:"rows"`
	DeviceID string            `json:"deviceId"`
}

// handlePtyCreate 在会话工作空间设备上起 PTY。
// 设备离线是正常状态：回 200 且 online=false（无 id），由插件画离线提示；其余失败才按错误返回。
func (m *Module) handlePtyCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New(PTYFailureText("method")))
		return
	}
	userID, err := auth.ResolveWebUser(r)
	if err != nil || strings.TrimSpace(userID) == "" {
		httpx.Error(w, http.StatusUnauthorized, errors.New(PTYFailureText("unauthorized")))
		return
	}
	if m.mgr == nil || m.mgr.Pty() == nil {
		httpx.Error(w, http.StatusInternalServerError, errors.New(PTYFailureText("no_runtime")))
		return
	}
	var body ptyCreateBody
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	deviceID := strings.TrimSpace(body.DeviceID)
	if deviceID == "" {
		deviceID = strings.TrimSpace(r.URL.Query().Get("deviceId"))
	}
	sess, err := m.mgr.Pty().Create(r.Context(), userID, deviceID, PtyReq{
		Argv: body.Argv,
		Env:  body.Env,
		Cwd:  body.Cwd,
		Cols: body.Cols,
		Rows: body.Rows,
	})
	if errors.Is(err, ErrDeviceOffline) {
		httpx.Success(w, map[string]any{
			"deviceId": deviceID,
			"online":   false,
			"message":  err.Error(),
		})
		return
	}
	if err != nil {
		httpx.Error(w, http.StatusBadGateway, err)
		return
	}
	httpx.Success(w, map[string]any{
		"id":       sess.ID,
		"deviceId": sess.DeviceID,
		"online":   true,
	})
}

func (m *Module) handlePtyItem(w http.ResponseWriter, r *http.Request) {
	userID, err := auth.ResolveWebUser(r)
	if err != nil || strings.TrimSpace(userID) == "" {
		httpx.Error(w, http.StatusUnauthorized, errors.New(PTYFailureText("unauthorized")))
		return
	}
	if m.mgr == nil || m.mgr.Pty() == nil {
		httpx.Error(w, http.StatusInternalServerError, errors.New(PTYFailureText("no_runtime")))
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/api/runtime/pty/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		httpx.Error(w, http.StatusNotFound, errors.New(PTYFailureText("not_found")))
		return
	}
	id := parts[0]
	if len(parts) == 2 && parts[1] == "resize" && r.Method == http.MethodPost {
		var body struct {
			Cols int `json:"cols"`
			Rows int `json:"rows"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		sess := m.mgr.Pty().Get(id)
		if sess == nil || sess.UserID != userID {
			httpx.Error(w, http.StatusNotFound, errors.New(PTYFailureText("not_found")))
			return
		}
		sess.Resize(body.Cols, body.Rows)
		httpx.Success(w, map[string]any{"ok": true})
		return
	}
	if r.Method == http.MethodDelete || (r.Method == http.MethodPost && len(parts) == 2 && parts[1] == "close") {
		if err := m.mgr.Pty().Close(id, userID); err != nil {
			httpx.Error(w, http.StatusForbidden, err)
			return
		}
		httpx.Success(w, map[string]any{"ok": true})
		return
	}
	httpx.Error(w, http.StatusMethodNotAllowed, errors.New(PTYFailureText("method")))
}

func (m *Module) handlePtyWS(w http.ResponseWriter, r *http.Request) {
	if m.mgr == nil || m.mgr.Pty() == nil {
		http.Error(w, PTYFailureText("ws_no_runtime"), http.StatusInternalServerError)
		return
	}
	userID, err := auth.ResolveWebUser(r)
	if err != nil || strings.TrimSpace(userID) == "" {
		http.Error(w, PTYFailureText("ws_unauthorized"), http.StatusUnauthorized)
		return
	}
	id := strings.TrimSpace(r.URL.Query().Get("id"))
	sess := m.mgr.Pty().Get(id)
	if sess == nil || sess.UserID != userID {
		http.Error(w, PTYFailureText("ws_not_found"), http.StatusNotFound)
		return
	}
	upgrader := websocket.Upgrader{CheckOrigin: access.SameOrigin}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	_ = sess.Attach(conn)
}
