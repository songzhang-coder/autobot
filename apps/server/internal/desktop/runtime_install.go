package desktop

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"autoai/agent/internal/access"
	"autoai/agent/internal/auth"
	"autoai/agent/internal/common/httpx"
)

// registerUserDeviceRoutes 用户自建 runtime 设备与安装/下载面。
func (m *Module) registerUserDeviceRoutes(mux *http.ServeMux) {
	access.Handle(m.ctx, mux, "/api/runtime/devices", access.Kinds(access.Web), m.handleUserDevices)
	access.Handle(m.ctx, mux, "/api/runtime/devices/", access.Kinds(access.Web), m.handleUserDeviceByID)
	access.Handle(m.ctx, mux, "/api/runtime/devices/ssh", access.Kinds(access.Web), m.handleUserDeviceSSH)
	access.HandlePublic(mux, "/api/runtime/install.sh", m.handleInstallSH)
	access.HandlePublic(mux, "/api/runtime/install.ps1", m.handleInstallPS1)
	access.HandlePublic(mux, "/api/runtime/download", m.handleRuntimeDownload)
	access.HandlePublic(mux, "/api/runtime/version", m.handleRuntimeVersion)
}

// handleUserDevices GET 列表 / POST 创建本机设备并返回安装命令。
func (m *Module) handleUserDevices(w http.ResponseWriter, r *http.Request) {
	userID, err := auth.ResolveWebUser(r)
	if err != nil || strings.TrimSpace(userID) == "" {
		httpx.Error(w, http.StatusUnauthorized, errors.New("unauthorized"))
		return
	}
	if m.mgr == nil {
		httpx.Error(w, http.StatusInternalServerError, errors.New("runtime manager is required"))
		return
	}
	switch r.Method {
	case http.MethodGet:
		rows, err := m.mgr.ListUserDevices(userID)
		if err != nil {
			httpx.Error(w, http.StatusInternalServerError, err)
			return
		}
		items := make([]map[string]any, 0, len(rows))
		for _, row := range rows {
			items = append(items, userDevicePublicMap(userID, row, auth.PublicOrigin(r), false))
		}
		httpx.Success(w, map[string]any{"devices": items})
	case http.MethodPost:
		botID, scoped, botOK := m.ownedBotID(w, r, userID)
		if !botOK {
			return
		}
		var body struct {
			Label  string `json:"label"`
			OSHint string `json:"osHint"`
		}
		if err := httpx.DecodeJSON(r, &body); err != nil {
			httpx.Error(w, http.StatusBadRequest, err)
			return
		}
		var rec UserDeviceRecord
		var err error
		if scoped {
			rec, err = m.mgr.CreateUserDeviceForBot(userID, botID, body.Label, body.OSHint)
		} else {
			rec, err = m.mgr.CreateUserDevice(userID, body.Label, body.OSHint)
		}
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, err)
			return
		}
		httpx.Success(w, userDevicePublicMap(userID, rec, auth.PublicOrigin(r), true))
	default:
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
	}
}

// handleUserDeviceSSH POST 添加 SSH 主机：签发设备并返回安装命令（用户在目标机自行执行，不代存密钥）。
func (m *Module) handleUserDeviceSSH(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	userID, err := auth.ResolveWebUser(r)
	if err != nil || strings.TrimSpace(userID) == "" {
		httpx.Error(w, http.StatusUnauthorized, errors.New("unauthorized"))
		return
	}
	if m.mgr == nil {
		httpx.Error(w, http.StatusInternalServerError, errors.New("runtime manager is required"))
		return
	}
	var body struct {
		Label  string `json:"label"`
		OSHint string `json:"osHint"`
		Host   string `json:"host"`
		Port   int    `json:"port"`
		User   string `json:"user"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	botID, scoped, botOK := m.ownedBotID(w, r, userID)
	if !botOK {
		return
	}
	var rec UserDeviceRecord
	if scoped {
		rec, err = m.mgr.CreateUserDeviceSSHForBot(userID, botID, body.Label, body.OSHint, body.Host, body.Port, body.User)
	} else {
		rec, err = m.mgr.CreateUserDeviceSSH(userID, body.Label, body.OSHint, body.Host, body.Port, body.User)
	}
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.Success(w, userDevicePublicMap(userID, rec, auth.PublicOrigin(r), true))
}

// handleUserDeviceByID DELETE 吊销；POST .../provision 重新下发安装命令（不代跑 SSH）。
func (m *Module) handleUserDeviceByID(w http.ResponseWriter, r *http.Request) {
	userID, err := auth.ResolveWebUser(r)
	if err != nil || strings.TrimSpace(userID) == "" {
		httpx.Error(w, http.StatusUnauthorized, errors.New("unauthorized"))
		return
	}
	if m.mgr == nil {
		httpx.Error(w, http.StatusInternalServerError, errors.New("runtime manager is required"))
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/runtime/devices/"), "/")
	if rest == "" || rest == "ssh" {
		httpx.Error(w, http.StatusNotFound, errors.New("not found"))
		return
	}
	parts := strings.Split(rest, "/")
	deviceID := parts[0]
	if len(parts) == 2 && parts[1] == "provision" && r.Method == http.MethodPost {
		rec, err := m.mgr.GetUserDevice(userID, deviceID)
		if err != nil {
			status := http.StatusNotFound
			if !errors.Is(err, errUserDeviceNotFound) {
				status = http.StatusBadRequest
			}
			httpx.Error(w, status, err)
			return
		}
		httpx.Success(w, userDevicePublicMap(userID, rec, auth.PublicOrigin(r), true))
		return
	}
	if len(parts) != 1 || r.Method != http.MethodDelete {
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
		return
	}
	if err := m.mgr.DeleteUserDevice(userID, deviceID); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errUserDeviceNotFound) {
			status = http.StatusNotFound
		}
		httpx.Error(w, status, err)
		return
	}
	httpx.Success(w, map[string]any{"ok": true})
}

func userDevicePublicMap(userID string, rec UserDeviceRecord, origin string, includeToken bool) map[string]any {
	cmds := InstallCommands(origin, userID, rec.Token)
	out := map[string]any{
		"label":       rec.Label,
		"osHint":      rec.OSHint,
		"createdAt":   rec.CreatedAt.UTC().Format("2006-01-02T15:04:05Z"),
		"installCmd":  InstallCommand(origin, userID, rec.Token, rec.OSHint),
		"installCmds": cmds,
		"hasSSH":      rec.SSHHost != "",
		"sshHost":     rec.SSHHost,
		"sshPort":     rec.SSHPort,
		"sshUser":     rec.SSHUser,
	}
	if id := strings.TrimSpace(rec.DeviceID); id != "" && !IsEnrollDeviceID(id) {
		out["deviceId"] = id
	}
	if includeToken {
		out["token"] = rec.Token
	}
	return out
}

// resolveInstallPeer 用 query token+userId 定位设备；安装脚本公开，凭令牌自证。
func (m *Module) resolveInstallPeer(r *http.Request) (userID string, rec UserDeviceRecord, err error) {
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	if token == "" {
		return "", UserDeviceRecord{}, errors.New("token is required")
	}
	if m.mgr == nil || m.mgr.userDevices == nil {
		return "", UserDeviceRecord{}, errors.New("runtime manager unavailable")
	}
	// 安装脚本不带 Cookie；扫用户目录成本高，要求 query 带 userId（页面生成的命令会带上）。
	userID = strings.TrimSpace(r.URL.Query().Get("userId"))
	if userID == "" {
		return "", UserDeviceRecord{}, errors.New("userId is required")
	}
	rec, err = m.mgr.GetUserDeviceByToken(userID, token)
	if err != nil {
		return "", UserDeviceRecord{}, err
	}
	return userID, rec, nil
}

func (m *Module) handleInstallSH(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	userID, rec, err := m.resolveInstallPeer(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	origin := auth.PublicOrigin(r)
	wsURL := runtimeWSURL(origin, userID)
	script := renderInstallSH(origin, wsURL, rec.Token)
	w.Header().Set("Content-Type", "text/x-shellscript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, script)
}

func (m *Module) handleInstallPS1(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	userID, rec, err := m.resolveInstallPeer(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	origin := auth.PublicOrigin(r)
	wsURL := runtimeWSURL(origin, userID)
	script := renderInstallPS1(origin, wsURL, rec.Token)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, script)
}

func (m *Module) handleRuntimeDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// 下载可用令牌或登录 Cookie；令牌路径便于 install 脚本拉取。
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	if token != "" {
		if _, _, err := m.resolveInstallPeer(r); err != nil {
			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
	} else {
		if _, err := auth.ResolveWebUser(r); err != nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}
	osName := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("os")))
	arch := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("arch")))
	path, err := m.mgr.RuntimeArtifactPath(osName, arch)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", "attachment; filename=\"autoai-runtime\"")
	w.Header().Set("Cache-Control", "no-store")
	if man, ok := LoadRuntimeManifest(path); ok {
		if man.Version != "" {
			w.Header().Set("X-AutoAI-Runtime-Version", man.Version)
		}
		if man.SHA256 != "" {
			w.Header().Set("X-AutoAI-Runtime-SHA256", man.SHA256)
		}
	}
	http.ServeFile(w, r, path)
}

// handleRuntimeVersion 返回网关期望的 runtime 版本（优先 sidecar semver；无清单时回落 mtime/size）。
func (m *Module) handleRuntimeVersion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	osName := strings.TrimSpace(r.URL.Query().Get("os"))
	arch := strings.TrimSpace(r.URL.Query().Get("arch"))
	out := map[string]any{"ok": true, "clientKind": "autoai-runtime", "version": ""}
	if m.buildVersion != "" {
		// 前端据此提示「制品落后于网关」，避免升级后继续用旧 runtime 排查半天。
		out["gatewayVersion"] = m.buildVersion
	}
	if m.mgr != nil && osName != "" && arch != "" {
		if path, man, st, err := m.mgr.RuntimeLatestFor(osName, arch); err == nil {
			out["artifact"] = filepath.Base(path)
			out["size"] = st.Size()
			out["mtime"] = st.ModTime().UTC().Format(time.RFC3339)
			if man.Version != "" {
				out["version"] = man.Version
			}
			if man.SHA256 != "" {
				out["sha256"] = man.SHA256
			}
			if man.PublishedAt != "" {
				out["publishedAt"] = man.PublishedAt
			} else if man.Size > 0 {
				out["size"] = man.Size
			}
		}
	}
	// 扁平 JSON（勿套 data）：runtime 自更新按顶层 version/sha256 解析；旧客户端不能先升版再修解析。
	httpx.JSON(w, http.StatusOK, out)
}

func runtimeWSURL(origin, userID string) string {
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	u := strings.Replace(origin, "https://", "wss://", 1)
	u = strings.Replace(u, "http://", "ws://", 1)
	return fmt.Sprintf("%s/ws/device?userId=%s", u, userID)
}
