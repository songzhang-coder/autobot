package session

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"autoai/agent/internal/access"
	"autoai/agent/internal/auth"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/httpx"
	commonstore "autoai/agent/internal/common/store"
	"autoai/agent/internal/kernel"
	"autoai/agent/internal/runner"
)

// Module 承载会话查询、回放、覆盖配置和模型配置 API。
// agent 概念已移除：所有会话归属与鉴权按 owner_user_id 单租户。
// model providers 走环境变量，tools 默认，不再读 agent_configs。
type Module struct {
	app.BaseModule
	ctx    *app.AppContext
	kernel *kernel.Kernel
	blobs  *blobStore
}

// NewModule 创建 session 领域模块；会话环境的读写经插件内核按归属判定。
func NewModule(k *kernel.Kernel) *Module {
	return &Module{BaseModule: app.BaseModule{ModuleName: "session"}, kernel: k, blobs: newBlobStore("")}
}

// Init 保存模块上下文，所有请求都通过上下文访问运行时和存储。
func (m *Module) Init(ctx *app.AppContext) error {
	m.ctx = ctx
	return nil
}

// RegisterRoutes 注册会话及系统配置相关路由。
func (m *Module) RegisterRoutes(mux *http.ServeMux) error {
	access.Handle(m.ctx, mux, "/api/sessions", access.Kinds(access.Web), m.handleSessions)
	access.Handle(m.ctx, mux, "/api/sessions/archive", access.Kinds(access.Web), m.handleSessionArchive)
	access.Handle(m.ctx, mux, "/api/sessions/recall", access.Kinds(access.Web), m.handleRecall)
	access.Handle(m.ctx, mux, "/api/sessions/replay", access.Kinds(access.Web, access.Runner), m.handleReplay)
	access.Handle(m.ctx, mux, "/api/sessions/overrides", access.Kinds(access.Web), m.handleOverrides)
	access.Handle(m.ctx, mux, "/api/sessions/plugin-calls", access.Kinds(access.Web, access.Runner), m.handlePluginCalls)
	access.Handle(m.ctx, mux, "/api/sessions/events", access.Kinds(access.Web, access.Runner), m.handleSessionEvent)
	access.Handle(m.ctx, mux, "/api/sessions/context", access.Kinds(access.Web), m.handleContext)
	access.Handle(m.ctx, mux, "/api/sessions/code-changes", access.Kinds(access.Web), m.handleCodeChanges)
	access.Handle(m.ctx, mux, "/api/session/blobs", access.Kinds(access.Web), m.handleBlobs)
	access.Handle(m.ctx, mux, "/api/session/blobs/", access.Kinds(access.Web, access.Runner), m.handleBlobItem)
	return nil
}

// handleSessions 查询或更新会话列表。
func (m *Module) handleSessions(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodGet, http.MethodPost, http.MethodDelete) {
		return
	}
	user, ok := m.requireWebUser(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		m.listSessions(w, r, user)
	case http.MethodPost:
		m.createSession(w, r, user)
	case http.MethodDelete:
		m.closeSession(w, r)
	}
}

// listSessions 返回历史会话列表（按 owner_user_id 单租户过滤）。
func (m *Module) listSessions(w http.ResponseWriter, r *http.Request, user string) {
	limit, err := intFromQuery(r, "limit")
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	offset, err := intFromQuery(r, "offset")
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	q := commonstore.SessionListQuery{
		Limit:  limit,
		Offset: offset,
	}
	sessions, err := m.ctx.Store.QuerySessionSummaries(r.Context(), user, q)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	ids := make([]string, 0, len(sessions))
	for _, s := range sessions {
		ids = append(ids, s.SessionID)
	}
	envs, err := m.ctx.Store.ListSessionOverrideEnvsBatch(r.Context(), ids)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	items := make([]map[string]any, 0, len(sessions))
	for _, s := range sessions {
		item := m.sessionListItemFromDB(s)
		attachWorkspaceCapsule(item, envs[s.SessionID])
		for k, v := range kernel.SessionTagFields(envs[s.SessionID]) {
			item[k] = v
		}
		items = append(items, item)
	}
	total := len(items)
	httpx.List(w, items, httpx.ListMeta{Total: &total})
}

// createSession 创建一个可由 WebSocket 附着的会话记录。
// 首条提示词建会话时可带 firstPrompt，立刻写入摘要供列表标题兜底。
func (m *Module) createSession(w http.ResponseWriter, r *http.Request, user string) {
	var body struct {
		UserID      string `json:"userId"`
		SessionID   string `json:"sessionId"`
		Keepalive   bool   `json:"keepalive"`
		FirstPrompt string `json:"firstPrompt"`
	}
	_ = httpx.DecodeJSON(r, &body)
	if strings.TrimSpace(body.UserID) != "" && strings.TrimSpace(body.UserID) != user {
		httpx.Error(w, http.StatusForbidden, errors.New("userId 与当前登录用户不一致"))
		return
	}
	body.UserID = user
	result, err := m.ctx.Runtime.AttachSession(r.Context(), app.SessionAttachRequest{
		UserID:    body.UserID,
		SessionID: body.SessionID,
		Mode:      app.SessionAttachRecord,
		Env:       kernel.SessionTagPatch(body.Keepalive),
	})
	if err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if err := m.ctx.Store.EnsureSessionFirstPrompt(r.Context(), result.UserID, result.SessionID, body.FirstPrompt); err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	item := map[string]any{"sessionId": result.SessionID, "userId": result.UserID, "botId": ""}
	if env, err := m.ctx.Store.GetSessionOverrideEnv(r.Context(), result.UserID, result.SessionID); err == nil {
		for k, v := range kernel.SessionTagFields(env) {
			item[k] = v
		}
	}
	httpx.Success(w, item)
}

// closeSession 删除 DB 会话事件并解除运行时附着。
func (m *Module) closeSession(w http.ResponseWriter, r *http.Request) {
	scope, ok := access.RequireSession(m.ctx, w, r, r.URL.Query().Get("sessionId"), access.Web)
	if !ok {
		return
	}
	sessionID := scope.SessionID
	deleted, err := m.ctx.Store.DeleteSessionData(r.Context(), scope.UserID, sessionID)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !deleted {
		httpx.Error(w, http.StatusNotFound, errors.New("session not found"))
		return
	}
	if m.ctx.Config.AgentsRoot != "" {
		runner.ClearCursorACPSessionID(m.ctx.Config.AgentsRoot, sessionID)
	}
	if err := m.ctx.Runtime.DetachSession(r.Context(), sessionID); err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	httpx.NoContent(w)
}

// handleSessionArchive 归档 / 取消归档会话。
//
// 归档只写 sessions.archived_at：事件、标题、覆盖配置全部保留，列表查询过滤掉，
// 与 DELETE /api/sessions 的物理删除区分开（左栏按钮已改为「归档」）。
// POST = 归档，DELETE = 取消归档。
func (m *Module) handleSessionArchive(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodPost, http.MethodDelete) {
		return
	}
	scope, ok := access.RequireSession(m.ctx, w, r, r.URL.Query().Get("sessionId"), access.Web)
	if !ok {
		return
	}
	sessionID, owner := scope.SessionID, scope.UserID
	archived := r.Method != http.MethodDelete
	var changed bool
	var err error
	if archived {
		changed, err = m.ctx.Store.ArchiveSession(r.Context(), owner, sessionID)
	} else {
		changed, err = m.ctx.Store.RestoreSession(r.Context(), owner, sessionID)
	}
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !changed {
		httpx.Error(w, http.StatusNotFound, errors.New("session not found"))
		return
	}
	httpx.Success(w, map[string]any{"sessionId": sessionID, "archived": archived})
}

// handleRecall 撤回用户输入：main run 从 body.index 起的消息移出时间线与模型上下文，正在进行的 turn 一并停下。
// index 为 -1 表示消息仍在本地回显、尚未进入时间线。
func (m *Module) handleRecall(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodPost) {
		return
	}
	scope, ok := access.RequireSession(m.ctx, w, r, r.URL.Query().Get("sessionId"), access.Web)
	if !ok {
		return
	}
	var body struct {
		Index int `json:"index"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if err := m.ctx.Runtime.RecallUserMessage(r.Context(), scope.UserID, scope.SessionID, body.Index); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	httpx.NoContent(w)
}

// handleOverrides 读取或写入会话级环境覆盖配置。
func (m *Module) handleOverrides(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodGet, http.MethodPut, http.MethodPost, http.MethodPatch, http.MethodDelete) {
		return
	}
	scope, ok := access.RequireSession(m.ctx, w, r, r.URL.Query().Get("sessionId"), access.Web)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		m.readOverrides(w, r, scope)
	case http.MethodDelete:
		if err := m.ctx.Store.Exec(r.Context(), `DELETE FROM session_overrides WHERE session_id = $1 AND owner_user_id = $2`, scope.SessionID, scope.UserID); err != nil {
			httpx.Error(w, http.StatusBadRequest, err)
			return
		}
		httpx.NoContent(w)
	default:
		m.writeOverrides(w, r, scope)
	}
}

// sessionWorkspaceFixer 会话绑定终端失效时换成可用云桌面（channel.Manager 实现）。
type sessionWorkspaceFixer interface {
	FixSessionWorkspace(ctx context.Context, userID, sessionID string) error
}

// readOverrides 返回会话环境视图：平台保留键与已安装插件声明的键，插件设置投影与模型键，密钥只以引用出现。
func (m *Module) readOverrides(w http.ResponseWriter, r *http.Request, scope access.Scope) {
	sessionID, owner := scope.SessionID, scope.UserID
	if fixer, ok := m.ctx.Runtime.(sessionWorkspaceFixer); ok && fixer != nil {
		if err := fixer.FixSessionWorkspace(r.Context(), owner, sessionID); err != nil {
			httpx.Error(w, http.StatusBadGateway, err)
			return
		}
	}
	stored, err := m.ctx.Store.GetSessionOverrideEnv(r.Context(), owner, sessionID)
	if err != nil {
		httpx.Error(w, http.StatusNotFound, err)
		return
	}
	b, err := m.kernel.ResolveSession(r.Context(), owner, sessionID, stored)
	if err != nil {
		httpx.Error(w, http.StatusBadGateway, err)
		return
	}
	env, err := m.kernel.SessionEnv(r.Context(), b, stored)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	httpx.Success(w, map[string]any{"sessionId": sessionID, "userId": owner, "env": env})
}

// writeOverrides 合并写入会话环境（空串删除该键）。caller 为发起写入的插件页，空串表示用户经宿主写入；
// 写入按写入后会话终端的解析结果判定归属。终端解析失败时（如客户端离线）只接受用户对平台保留键的写入。
// 写入后广播会话环境视图的变化。
func (m *Module) writeOverrides(w http.ResponseWriter, r *http.Request, scope access.Scope) {
	sessionID, owner := scope.SessionID, scope.UserID
	var body struct {
		Env    map[string]string `json:"env"`
		Caller string            `json:"caller"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if body.Env == nil {
		httpx.Error(w, http.StatusBadRequest, errors.New("env is required"))
		return
	}
	changed, err := m.kernel.WriteSessionEnv(r.Context(), owner, sessionID, body.Caller, body.Env)
	if err != nil {
		httpx.Error(w, sessionEnvWriteStatus(err), err)
		return
	}
	if len(changed) > 0 && m.ctx.Runtime != nil {
		m.ctx.Runtime.BroadcastEnvChanged(sessionID, owner, changed)
	}
	httpx.Success(w, map[string]any{"sessionId": sessionID, "userId": owner})
}

func sessionEnvWriteStatus(err error) int {
	var envErr kernel.ErrEnvWrite
	var notInstalled kernel.ErrPluginNotInstalled
	var terminal kernel.ErrSessionTerminal
	switch {
	case errors.As(err, &envErr), errors.As(err, &notInstalled):
		return http.StatusForbidden
	case errors.As(err, &terminal):
		return http.StatusBadGateway
	default:
		return http.StatusInternalServerError
	}
}

// Start 启动会话模块；prompt 执行由 channel manager 统一队列驱动。
func (m *Module) Start(ctx context.Context) error {
	_ = ctx
	return nil
}

func intFromQuery(r *http.Request, key string) (int, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	if raw == "" {
		return 0, nil
	}
	n := 0
	for _, ch := range raw {
		if ch < '0' || ch > '9' {
			return 0, errors.New(key + " must be a non-negative integer")
		}
		n = n*10 + int(ch-'0')
	}
	return n, nil
}

func (m *Module) requireWebUser(w http.ResponseWriter, r *http.Request) (string, bool) {
	p, ok := access.Require(m.ctx, w, r, access.Web)
	if !ok {
		return "", false
	}
	user := p.UserID
	if err := auth.RequireMatchingQueryUserID(r, user); err != nil {
		httpx.Error(w, http.StatusForbidden, err)
		return "", false
	}
	return user, true
}
