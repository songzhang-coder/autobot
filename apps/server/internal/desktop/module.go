package desktop

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"autoai/agent/internal/access"
	"autoai/agent/internal/auth"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/httpx"

	"github.com/gorilla/websocket"
)

// WorkspaceEnsurer 装配层提供的 Ensure（可先拉起内置宿主）。
type WorkspaceEnsurer interface {
	Ensure(ctx context.Context, userID, deviceID string) (Desktop, error)
	Release(userID, deviceID string)
}

// DeviceEnsurer 取得在线设备句柄，不做工作区插件供给（远控 / Computer*）。
type DeviceEnsurer interface {
	EnsureDevice(ctx context.Context, userID, deviceID string) (Desktop, error)
}

// PlatformDesktopStarter 拉起平台云桌面（由 channel + linuxhost 实现）。
type PlatformDesktopStarter interface {
	EnsurePlatformDesktop(ctx context.Context, userID, flavor string) (deviceID string, err error)
}

// FleetRegistrar 云桌机群路由注册（linuxhost.Host 实现）。
type FleetRegistrar interface {
	RegisterFleetRoutes(appCtx *app.AppContext, mux *http.ServeMux)
}

// Module 注册工作空间 HTTP/WS 面。
type Module struct {
	app.BaseModule
	ctx    *app.AppContext
	mgr    *Manager
	ensure WorkspaceEnsurer
	fleet  FleetRegistrar
	live   LiveController
	// buildVersion 是当前网关的构建版本（main 注入），用于提示 runtime 制品与网关版本不一致。
	buildVersion string
}

// SetBuildVersion 注入网关构建版本（空值/占位值忽略）；`/api/runtime/version` 会带回 gatewayVersion。
// CI 发布的 server 资产未注入 -X main.version，读到的会是 "dev" 一类占位值，不能当作网关版本，
// 否则前端会对所有正式部署误报「runtime 制品与网关版本不一致」。
func (m *Module) SetBuildVersion(v string) {
	if m == nil {
		return
	}
	m.buildVersion = normalizeBuildVersion(v)
}

// normalizeBuildVersion 去空白、去 v/V 前缀；占位值（dev/unknown/0.0.0-dev 等）返回空串。
func normalizeBuildVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(strings.TrimPrefix(v, "v"), "V")
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "dev", "unknown", "0.0.0-dev", "0.0.0":
		return ""
	}
	return v
}

// NewModule 构造 runtime HTTP 模块；ensurer 为 nil 时直接用 mgr.Ensure（单测）。
func NewModule(mgr *Manager, ensurer WorkspaceEnsurer) *Module {
	if ensurer == nil {
		ensurer = mgr
	}
	return &Module{BaseModule: app.BaseModule{ModuleName: "runtime"}, mgr: mgr, ensure: ensurer}
}

// SetFleetHost 注入云桌机群路由（多节点 Worker）。
func (m *Module) SetFleetHost(h FleetRegistrar) {
	if m != nil {
		m.fleet = h
	}
}

func (m *Module) ensureOnline(ctx context.Context, userID, deviceID string) (Desktop, error) {
	if d, ok := m.ensure.(DeviceEnsurer); ok {
		return d.EnsureDevice(ctx, userID, deviceID)
	}
	if m.mgr != nil {
		return m.mgr.Ensure(ctx, userID, deviceID)
	}
	return m.ensure.Ensure(ctx, userID, deviceID)
}

func (m *Module) Init(ctx *app.AppContext) error {
	m.ctx = ctx
	return nil
}

func (m *Module) RegisterRoutes(mux *http.ServeMux) error {
	access.Handle(m.ctx, mux, "/api/runtime/terminals", access.Kinds(access.Web), m.handleTerminals)
	access.Handle(m.ctx, mux, "/api/runtime/terminals/", access.Kinds(access.Web), m.handleTerminalByID)
	access.Handle(m.ctx, mux, "/api/runtime/workspace", access.Kinds(access.Web), m.handleWorkspace)
	access.Handle(m.ctx, mux, "/api/runtime/desktop/ensure", access.Kinds(access.Web), m.handleDesktopEnsure)
	access.Handle(m.ctx, mux, "/api/runtime/desktop/status", access.Kinds(access.Web), m.handleDesktopStatus)
	access.Handle(m.ctx, mux, "/api/sessions/voice/loopback", access.Kinds(access.Web, access.Runner), m.handleVoiceLoopback)
	access.Handle(m.ctx, mux, "/api/sessions/live", access.Kinds(access.Web, access.Runner), m.handleLive)
	access.Handle(m.ctx, mux, "/api/runtime/rc/ice", access.Kinds(access.Web), m.handleRCIce)
	access.Handle(m.ctx, mux, "/ws/rc", access.Kinds(access.Web), m.handleRCViewer)
	m.registerUserDeviceRoutes(mux)
	m.registerPtyRoutes(mux)
	if m.fleet != nil {
		m.fleet.RegisterFleetRoutes(m.ctx, mux)
	}
	return nil
}

// parseDeviceID 从 query / JSON 体读取 deviceId；空则失败。
func parseDeviceID(r *http.Request, bodyDeviceID string) (string, error) {
	ref := strings.TrimSpace(bodyDeviceID)
	if ref == "" {
		ref = strings.TrimSpace(r.URL.Query().Get("deviceId"))
	}
	if ref == "" {
		return "", errNoWorkspaceDevice
	}
	return ref, nil
}

// handleTerminals GET 列出；POST 新建（当前仅支持平台云桌面）。
func (m *Module) handleTerminals(w http.ResponseWriter, r *http.Request) {
	userID, err := auth.ResolveWebUser(r)
	if err != nil || strings.TrimSpace(userID) == "" {
		httpx.Error(w, http.StatusUnauthorized, errors.New("unauthorized"))
		return
	}
	switch r.Method {
	case http.MethodGet:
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
	if m == nil || m.mgr == nil {
		return
	}
	if created {
		_ = m.mgr.MarkDesktopSeedPending(userID)
	}
	m.seedPlatformDesktop(userID)
}

func (m *Module) seedPlatformDesktop(userID string) bool {
	if m == nil || m.mgr == nil {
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

// handleWorkspace Ensure 工作空间并回画面入口信息。
// 设备离线是正常状态：回 200 且 online=false，由插件画离线卡片；其余失败才按错误返回。
func (m *Module) handleWorkspace(w http.ResponseWriter, r *http.Request) {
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
		DeviceID string `json:"deviceId"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	deviceID, err := parseDeviceID(r, body.DeviceID)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	desk, err := m.ensureOnline(r.Context(), userID, deviceID)
	if errors.Is(err, ErrDeviceOffline) {
		httpx.Success(w, map[string]any{
			"userId":   userID,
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
	resolved := desk.Target().Ref
	defer m.ensure.Release(userID, resolved)
	info, ok := m.mgr.Devices().Get(desk.DeviceID())
	if !ok {
		httpx.Error(w, http.StatusBadGateway, ErrDeviceOffline)
		return
	}
	// protocol / rc2 只认设备登记 caps。
	caps := append([]string(nil), info.Capabilities...)
	out := map[string]any{
		"userId":       userID,
		"deviceId":     resolved,
		"online":       true,
		"kind":         "client",
		"os":           info.OS,
		"capabilities": caps,
	}
	if HasCapability(caps, RCProtocol) {
		out["protocol"] = RCProtocol
	} else {
		out["protocol"] = ""
		out["message"] = rcUnavailableMessage(info.OS)
	}
	httpx.Success(w, out)
}

// handleDesktopEnsure POST 在指定工作环境按需拉起/复用虚拟桌面，成功后 caps 含 rc2。
func (m *Module) handleDesktopEnsure(w http.ResponseWriter, r *http.Request) {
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
		DeviceID string `json:"deviceId"`
		Force    bool   `json:"force"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	deviceID, err := parseDeviceID(r, body.DeviceID)
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	desk, err := m.ensure.Ensure(r.Context(), userID, deviceID)
	if err != nil {
		httpx.Error(w, http.StatusBadGateway, err)
		return
	}
	defer m.ensure.Release(userID, desk.Target().Ref)
	var out DesktopEnsureResult
	if body.Force {
		out, err = desk.EnsureDesktopForce(r.Context())
	} else {
		out, err = desk.EnsureDesktop(r.Context())
	}
	if err != nil {
		httpx.Error(w, http.StatusBadGateway, err)
		return
	}
	httpx.Success(w, desktopEnsureToMap(desk.DeviceID(), out))
}

// handleDesktopStatus GET 查询工作环境桌面状态。
func (m *Module) handleDesktopStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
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
	deviceID, err := parseDeviceID(r, "")
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	desk, err := m.ensure.Ensure(r.Context(), userID, deviceID)
	if err != nil {
		httpx.Error(w, http.StatusBadGateway, err)
		return
	}
	defer m.ensure.Release(userID, desk.Target().Ref)
	out, err := desk.DesktopStatus(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusBadGateway, err)
		return
	}
	httpx.Success(w, desktopEnsureToMap(desk.DeviceID(), out))
}

func desktopEnsureToMap(deviceID string, out DesktopEnsureResult) map[string]any {
	return map[string]any{
		"deviceId": deviceID,
		"display":  out.Display,
		"rc2":      out.RC2,
		"owned":    out.Owned,
		"message":  out.Message,
	}
}

// handleRCViewer 浏览器远控数据通道：校验设备归属与能力后交给远控中继，阻塞到会话结束。
func (m *Module) handleRCViewer(w http.ResponseWriter, r *http.Request) {
	userID, err := auth.ResolveWebUser(r)
	if err != nil || strings.TrimSpace(userID) == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if m.mgr == nil || m.mgr.Devices() == nil {
		http.Error(w, "runtime manager missing", http.StatusInternalServerError)
		return
	}
	deviceID, err := parseDeviceID(r, "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	desk, err := m.ensureOnline(r.Context(), userID, deviceID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer m.ensure.Release(userID, desk.Target().Ref)
	target := desk.DeviceID()
	info, ok := m.mgr.Devices().Get(target)
	if !ok || info.UserID != userID {
		http.Error(w, "设备未在线", http.StatusBadGateway)
		return
	}
	if !HasCapability(info.Capabilities, RCProtocol) {
		http.Error(w, rcUnavailableMessage(info.OS), http.StatusConflict)
		return
	}
	upgrader := websocket.Upgrader{CheckOrigin: access.SameOrigin}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	m.mgr.Devices().ServeRCViewer(conn, userID, target)
}
