package desktop

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"autoai/agent/internal/auth"
	"autoai/agent/internal/common/httpx"
)

// handleTerminals GET 列出；POST 新建（当前仅支持平台云桌面）。
func (m *Module) handleTerminals(w http.ResponseWriter, r *http.Request) {
	userID, err := auth.ResolveWebUser(r)
	if err != nil || strings.TrimSpace(userID) == "" {
		httpx.Error(w, http.StatusUnauthorized, errors.New("unauthorized"))
		return
	}
	switch r.Method {
	case http.MethodGet:
		botID, scoped, ok := m.ownedBotID(w, r, userID)
		if !ok {
			return
		}
		if scoped {
			items, err := m.listBotTerminalMaps(userID, botID)
			if err != nil {
				httpx.Error(w, http.StatusInternalServerError, err)
				return
			}
			httpx.Success(w, map[string]any{"terminals": items, "seeding": false})
			return
		}
		seeding := m.seedPlatformDesktop(userID)
		items, err := m.listTerminalMaps(userID)
		if err != nil {
			httpx.Error(w, http.StatusInternalServerError, err)
			return
		}
		httpx.Success(w, map[string]any{"terminals": items, "seeding": seeding})
	case http.MethodPost:
		m.handleCreateTerminal(w, r, userID)
	default:
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
	}
}

// handleCreateTerminal 新建工作环境；body.provisionedBy=platform 时创建平台云桌面。
// body.flavor：当前仅 ubuntu。
func (m *Module) handleCreateTerminal(w http.ResponseWriter, r *http.Request, userID string) {
	if !cloudDesktopEnabled() {
		httpx.Error(w, http.StatusForbidden, errors.New("平台云桌面已关闭；请在目标机器上使用「添加本机」执行 runtime 安装命令"))
		return
	}
	if m.mgr == nil {
		httpx.Error(w, http.StatusInternalServerError, errors.New("runtime manager is required"))
		return
	}
	var body struct {
		ProvisionedBy string `json:"provisionedBy"`
		Flavor        string `json:"flavor"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(body.ProvisionedBy) != TerminalProvisionedByPlatform {
		httpx.Error(w, http.StatusBadRequest, errors.New("provisionedBy must be platform"))
		return
	}
	flavor := strings.TrimSpace(body.Flavor)
	if flavor == "" {
		flavor = PlatformFlavorUbuntu
	}
	if !ValidPlatformFlavor(flavor) {
		httpx.Error(w, http.StatusBadRequest, errors.New("flavor must be ubuntu"))
		return
	}
	flavor = NormalizePlatformFlavor(flavor)
	botID, scoped, botOK := m.ownedBotID(w, r, userID)
	if !botOK {
		return
	}
	if scoped {
		starter, ok := m.ensure.(BotPlatformDesktopStarter)
		if !ok || starter == nil {
			httpx.Error(w, http.StatusNotImplemented, errors.New("platform desktop unavailable"))
			return
		}
		start := func(ctx context.Context, uid string) (string, error) {
			return starter.EnsureBotPlatformDesktop(ctx, uid, botID, flavor)
		}
		view, err := m.mgr.CreateBotPlatformTerminal(r.Context(), userID, botID, flavor, start)
		if err != nil {
			status := http.StatusBadGateway
			if errors.Is(err, ErrPlatformDesktopExists) {
				status = http.StatusConflict
			}
			httpx.Error(w, status, err)
			return
		}
		if d, readyErr := m.ensure.Ensure(r.Context(), userID, view.ID); readyErr == nil {
			m.ensure.Release(userID, d.DeviceID())
		}
		httpx.Success(w, map[string]any{"terminal": terminalToMap(view)})
		return
	}
	starter, ok := m.ensure.(PlatformDesktopStarter)
	if !ok || starter == nil {
		httpx.Error(w, http.StatusNotImplemented, errors.New("platform desktop unavailable"))
		return
	}
	start := func(ctx context.Context, uid string) (string, error) {
		return starter.EnsurePlatformDesktop(ctx, uid, flavor)
	}
	view, err := m.mgr.CreatePlatformTerminal(r.Context(), userID, flavor, start)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, ErrPlatformDesktopExists) {
			status = http.StatusConflict
		}
		httpx.Error(w, status, err)
		return
	}
	if d, readyErr := m.ensure.Ensure(r.Context(), userID, view.ID); readyErr == nil {
		m.ensure.Release(userID, d.DeviceID())
	}
	httpx.Success(w, map[string]any{"terminal": terminalToMap(view)})
}

// OnUserReady 登录完成：新用户记下待初始化并后台创建云桌面。
func (m *Module) OnUserReady(userID string, created bool) {
	if m == nil || m.mgr == nil || !cloudDesktopEnabled() {
		return
	}
	if created {
		_ = m.mgr.MarkDesktopSeedPending(userID)
	}
	m.seedPlatformDesktop(userID)
}

func (m *Module) seedPlatformDesktop(userID string) bool {
	if m == nil || m.mgr == nil || !cloudDesktopEnabled() {
		return false
	}
	starter, ok := m.ensure.(PlatformDesktopStarter)
	if !ok || starter == nil {
		return false
	}
	start := func(ctx context.Context, uid string) (string, error) {
		return starter.EnsurePlatformDesktop(ctx, uid, PlatformFlavorUbuntu)
	}
	return m.mgr.SeedPlatformDesktop(userID, start)
}

// handleTerminalByID PATCH 改名 / DELETE 解绑。
func (m *Module) handleTerminalByID(w http.ResponseWriter, r *http.Request) {
	userID, err := auth.ResolveWebUser(r)
	if err != nil || strings.TrimSpace(userID) == "" {
		httpx.Error(w, http.StatusUnauthorized, errors.New("unauthorized"))
		return
	}
	if m.mgr == nil {
		httpx.Error(w, http.StatusInternalServerError, errors.New("runtime manager is required"))
		return
	}
	rest := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/runtime/terminals/"))
	rest = strings.Trim(rest, "/")
	id, actionPath, _ := strings.Cut(rest, "/")
	if id == "" || strings.Contains(id, "/") {
		httpx.Error(w, http.StatusBadRequest, errors.New("terminal id is required"))
		return
	}
	botID, scoped, botOK := m.ownedBotID(w, r, userID)
	if !botOK {
		return
	}
	if scoped && !m.mgr.BotOwnsTerminal(userID, botID, id) {
		httpx.Error(w, http.StatusNotFound, errTerminalNotFound)
		return
	}
	if actionPath == "update" {
		if r.Method != http.MethodPost {
			httpx.Error(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
			return
		}
		if err := m.mgr.PushRuntimeSelfUpdate(userID, id); err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, errTerminalNotFound) {
				status = http.StatusNotFound
			}
			if errors.Is(err, ErrDeviceOffline) {
				status = http.StatusConflict
			}
			httpx.Error(w, status, err)
			return
		}
		httpx.Success(w, map[string]any{"ok": true})
		return
	}
	if actionPath != "" {
		httpx.Error(w, http.StatusNotFound, errors.New("not found"))
		return
	}
	switch r.Method {
	case http.MethodPatch:
		var body struct {
			DisplayName string `json:"displayName"`
		}
		if err := httpx.DecodeJSON(r, &body); err != nil {
			httpx.Error(w, http.StatusBadRequest, err)
			return
		}
		view, err := m.mgr.RenameTerminal(userID, id, body.DisplayName)
		if err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, errTerminalNotFound) {
				status = http.StatusNotFound
			}
			httpx.Error(w, status, err)
			return
		}
		httpx.Success(w, map[string]any{"terminal": terminalToMap(view)})
	case http.MethodDelete:
		if err := m.mgr.UnbindUserTerminal(userID, id); err != nil {
			status := http.StatusBadRequest
			if errors.Is(err, errTerminalNotFound) {
				status = http.StatusNotFound
			}
			if errors.Is(err, errTerminalNotUnbindable) {
				status = http.StatusForbidden
			}
			httpx.Error(w, status, err)
			return
		}
		httpx.Success(w, map[string]any{"ok": true})
	default:
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
	}
}

// ownedBotID 解析 ?bot= 并校验助手属于当前用户。
// 缺省时 scoped=false，保持旧的无助手作用域接口兼容。
func (m *Module) ownedBotID(w http.ResponseWriter, r *http.Request, userID string) (botID string, scoped, ok bool) {
	botID = strings.TrimSpace(r.URL.Query().Get("bot"))
	if botID == "" {
		return "", false, true
	}
	if m.ctx == nil || m.ctx.Store == nil {
		httpx.Error(w, http.StatusInternalServerError, errors.New("store unavailable"))
		return "", true, false
	}
	b, err := m.ctx.Store.GetBot(r.Context(), userID, botID)
	if err != nil || strings.TrimSpace(b.ID) == "" {
		httpx.Error(w, http.StatusNotFound, errors.New("助手不存在"))
		return "", true, false
	}
	return strings.TrimSpace(b.ID), true, true
}

// listBotTerminalMaps 把指定助手的终端视图收成 JSON map 列表。
func (m *Module) listBotTerminalMaps(userID, botID string) ([]map[string]any, error) {
	if m.mgr == nil {
		return nil, errors.New("runtime manager is required")
	}
	views, err := m.mgr.ListBotTerminals(userID, botID)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(views))
	for _, view := range views {
		items = append(items, terminalToMap(view))
	}
	return items, nil
}

// listTerminalMaps 把终端视图收成 JSON map 列表。
func (m *Module) listTerminalMaps(userID string) ([]map[string]any, error) {
	if m.mgr == nil {
		return nil, errors.New("runtime manager is required")
	}
	views, err := m.mgr.ListTerminals(userID)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(views))
	for _, view := range views {
		items = append(items, terminalToMap(view))
	}
	return items, nil
}

func terminalToMap(view TerminalView) map[string]any {
	out := map[string]any{
		"id":             view.ID,
		"kind":           view.Kind,
		"displayName":    view.DisplayName,
		"label":          view.Label,
		"hostname":       view.Hostname,
		"os":             view.OS,
		"provisionedBy":  view.ProvisionedBy,
		"platformFlavor": view.PlatformFlavor,
		"lastSeen":       view.LastSeen,
		"online":         view.Online,
		"workspaceOk":    view.WorkspaceOk,
	}
	if len(view.Capabilities) > 0 {
		out["capabilities"] = view.Capabilities
	}
	if view.Version != "" {
		out["version"] = view.Version
	}
	if view.LatestVersion != "" {
		out["latestVersion"] = view.LatestVersion
	}
	if view.UpdateAvailable {
		out["updateAvailable"] = true
	}
	return out
}
