package runtimepkg

import (
	"context"
	"net/http"
	"strings"

	"autoai/agent/internal/access"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/desktop"
	"autoai/agent/internal/kernel"
	"autoai/agent/internal/plugingit"
)

// workspaceProvisioner 注册 GitLab 插件供给（desktop.Manager.SetProvisioner）。
type workspaceProvisioner interface {
	SetProvisioner(fn func(ctx context.Context, userID string, d desktop.Desktop) error)
}

// Module 承载插件 HTTP 接口、动作执行与平台 MCP；插件一律经内核解析。
type Module struct {
	app.BaseModule
	ctx     *app.AppContext
	kernel  *kernel.Kernel
	git     *plugingit.Service
	desktop desktopEnsurer
	uiKey   []byte
	// terminalEvents 按终端投递的事件：每（插件, 终端）串行队列与最近调用记录。
	terminalEvents *terminalEvents
}

// NewModule 构造 runtime 模块：desk 为工作空间管理器，git 为插件商店服务，k 为插件内核。
func NewModule(desk desktopEnsurer, git *plugingit.Service, k *kernel.Kernel) *Module {
	return &Module{
		BaseModule:     app.BaseModule{ModuleName: "runtimepkg"},
		desktop:        desk,
		git:            git,
		kernel:         k,
		terminalEvents: newTerminalEvents(),
	}
}

func (m *Module) Init(ctx *app.AppContext) error {
	m.ctx = ctx
	if p, ok := m.desktop.(workspaceProvisioner); ok && m.git.Enabled() {
		p.SetProvisioner(m.git.Provision)
	}
	return nil
}

func (m *Module) Start(context.Context) error { return nil }

func (m *Module) RegisterRoutes(mux *http.ServeMux) error {
	user := access.Kinds(access.Web, access.Runner)
	access.Handle(m.ctx, mux, "/api/plugins/", user, m.handlePluginsPrefix)
	access.Handle(m.ctx, mux, "/api/user/env/", user, m.handleUserEnv)
	// 会话工作区文件 API（Host 能力桥）。
	access.Handle(m.ctx, mux, "/api/workspace/cwd/entries", user, m.handleWorkspaceCwdEntries)
	access.Handle(m.ctx, mux, "/api/workspace/cwd/file", user, m.handleWorkspaceCwdFile)
	access.Handle(m.ctx, mux, "/api/workspace/cwd/mkdir", user, m.handleWorkspaceCwdMkdir)
	access.Handle(m.ctx, mux, "/api/workspace/cwd/upload", user, m.handleWorkspaceCwdUpload)
	access.Handle(m.ctx, mux, "/api/workspace/cwd/search", user, m.handleWorkspaceCwdSearch)
	access.Handle(m.ctx, mux, "/api/plugins/installed", user, m.handleInstalled)
	access.Handle(m.ctx, mux, "/api/plugins/store", user, m.handleStore)
	access.Handle(m.ctx, mux, "/api/plugins/contributions", user, m.handleContributions)
	access.Handle(m.ctx, mux, "/api/plugins/me", user, m.handlePluginMe)
	access.Handle(m.ctx, mux, "/api/plugins/local", user, m.handlePluginLocal)
	access.Handle(m.ctx, mux, "/api/plugins/merge-requests", user, m.handlePluginMergeRequestsPaged)
	access.Handle(m.ctx, mux, "/api/plugins/merge-requests/merge", user, m.handlePluginMRMerge)
	access.Handle(m.ctx, mux, "/api/plugins/merge-requests/close", user, m.handlePluginMRClose)
	access.Handle(m.ctx, mux, "/api/plugins/archive", user, m.handlePluginArchive)
	access.Handle(m.ctx, mux, "/api/plugins/is-maintainer", user, m.handlePluginIsMaintainer)
	access.Handle(m.ctx, mux, "/api/help/docs", user, m.handleHelpDocs)
	access.Handle(m.ctx, mux, "/api/feedback", user, m.handleFeedback)
	runner := access.Kinds(access.Runner)
	access.Handle(m.ctx, mux, app.HostMCPPath, runner, func(w http.ResponseWriter, r *http.Request) {
		m.handleHostMCP(w, r, app.PlatformMCPHost)
	})
	access.Handle(m.ctx, mux, app.ComputerMCPPath, access.Kinds(access.Web, access.Runner), func(w http.ResponseWriter, r *http.Request) {
		m.handleHostMCP(w, r, app.PlatformMCPComputer)
	})
	access.Handle(m.ctx, mux, app.SessionMCPPath, runner, func(w http.ResponseWriter, r *http.Request) {
		m.handleHostMCP(w, r, app.PlatformMCPSession)
	})
	access.Handle(m.ctx, mux, ModelCompletePath, runner, m.handleModelComplete)
	return nil
}

// handlePluginsPrefix /api/plugins/{name}/view|icon|create|install|update 与 DELETE /api/plugins/{name}。
func (m *Module) handlePluginsPrefix(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch {
	case strings.HasSuffix(path, "/view"):
		m.handlePluginView(w, r)
	case strings.HasSuffix(path, "/icon"):
		m.handlePluginIcon(w, r)
	case strings.HasSuffix(path, "/create"):
		m.handlePluginCreate(w, r)
	case strings.HasSuffix(path, "/install"):
		m.handlePluginInstall(w, r, "/install")
	case strings.HasSuffix(path, "/update"):
		m.handlePluginInstall(w, r, "/update")
	case strings.HasSuffix(path, "/merge-request"):
		m.handlePluginSubmitMR(w, r)
	case strings.HasSuffix(path, "/terminal-calls"):
		m.handleTerminalCalls(w, r)
	case strings.Contains(path, "/terminal-events/"):
		m.handleTerminalEventReplay(w, r)
	case r.Method == http.MethodDelete && strings.Count(strings.TrimPrefix(path, "/api/plugins/"), "/") == 0:
		m.handlePluginUninstall(w, r)
	default:
		http.NotFound(w, r)
	}
}

// requireUser 网页用户或 runner（以会话主人身份）调用本模块用户级 API。
func (m *Module) requireUser(w http.ResponseWriter, r *http.Request) (string, bool) {
	p, ok := access.Require(m.ctx, w, r, access.Web, access.Runner)
	return p.UserID, ok
}
