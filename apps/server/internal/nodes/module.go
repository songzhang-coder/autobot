package nodes

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"autoai/agent/internal/access"
	"autoai/agent/internal/auth"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/httpx"

	"github.com/gorilla/websocket"
)

const (
	defaultHeartbeatSec    = 20
	defaultHelloTimeout    = 10 * time.Second
	defaultRateLimitPerSec = 50
	apiPrefix              = "/api/runtime/nodes"
)

// Options 控制节点模块行为；WS_V2_NODE=0（默认）时不注册 /ws/v2/node。
type Options struct {
	Enabled            bool
	HeartbeatSec       int
	HelloTimeout       time.Duration
	HeartbeatTimeout   time.Duration
	ServerCapabilities []string
	RateLimitPerSec    int
	// LeaseSec 是 bot 分配租约时长（秒），默认 90（M3-D5）。
	LeaseSec int
}

// Module 提供 node 身份 API（Web 鉴权）与 /ws/v2/node 握手端点。
type Module struct {
	app.BaseModule
	ctx      *app.AppContext
	opts     Options
	store    *Store
	hub      *Hub
	upgrader websocket.Upgrader
	// eventSink 是实时事件出口（channel.Manager），M4.2 组装期注入；未注入时只入库。
	eventSink EventSink
	// permissionSink 是 M4.4 权限请求推浏览器的出口（channel.Manager）；未注入视为无浏览器。
	permissionSink PermissionSink
}

// NewModule 构造节点模块；零值选项使用默认值（心跳 20s、握手超时 10s、心跳超时 3×心跳间隔）。
func NewModule(opts Options) *Module {
	if opts.HeartbeatSec <= 0 {
		opts.HeartbeatSec = defaultHeartbeatSec
	}
	if opts.HeartbeatSec > 300 {
		opts.HeartbeatSec = 300
	}
	if opts.HelloTimeout <= 0 {
		opts.HelloTimeout = defaultHelloTimeout
	}
	if opts.HeartbeatTimeout <= 0 {
		opts.HeartbeatTimeout = time.Duration(opts.HeartbeatSec*3) * time.Second
	}
	if len(opts.ServerCapabilities) == 0 {
		opts.ServerCapabilities = []string{"bot.host", "provider.push", "session.sync"}
	}
	if opts.RateLimitPerSec <= 0 {
		opts.RateLimitPerSec = defaultRateLimitPerSec
	}
	return &Module{
		BaseModule: app.BaseModule{ModuleName: "nodes"},
		opts:       opts,
		upgrader: websocket.Upgrader{
			CheckOrigin:     access.SameOrigin,
			ReadBufferSize:  4096,
			WriteBufferSize: 4096,
		},
	}
}

// SetPermissionSink 组装期注入权限请求推送出口（channel.Manager）。
func (m *Module) SetPermissionSink(sink PermissionSink) {
	if m == nil {
		return
	}
	m.permissionSink = sink
}

// Store 暴露节点存储（供 M3.3+ 模块与测试使用）。
func (m *Module) Store() *Store { return m.store }

// Hub 暴露进程内连接表（供 M3.3+ 下发消息与测试使用）。
func (m *Module) Hub() *Hub { return m.hub }

// Init 绑定 store 与 hub。
func (m *Module) Init(ctx *app.AppContext) error {
	if ctx == nil || ctx.Store == nil || ctx.Store.DB() == nil {
		return errors.New("nodes module requires store")
	}
	m.ctx = ctx
	m.store = NewStore(ctx.Store.DB())
	m.hub = NewHub()
	return nil
}

// RegisterRoutes 注册 Web 鉴权 API；WS_V2_NODE=1 时才注册 /ws/v2/node。
func (m *Module) RegisterRoutes(mux *http.ServeMux) error {
	access.Handle(m.ctx, mux, apiPrefix, access.Kinds(access.Web), m.handleNodes)
	access.Handle(m.ctx, mux, apiPrefix+"/", access.Kinds(access.Web), m.handleNodeItem)
	if m.opts.Enabled {
		access.HandlePublic(mux, "/ws/v2/node", m.handleNodeWS)
	}
	return nil
}

type tokenView struct {
	ID          string     `json:"id"`
	NodeID      string     `json:"nodeId"`
	TokenPrefix string     `json:"tokenPrefix"`
	CreatedAt   time.Time  `json:"createdAt"`
	LastUsedAt  *time.Time `json:"lastUsedAt"`
	RevokedAt   *time.Time `json:"revokedAt"`
	ExpiresAt   *time.Time `json:"expiresAt"`
	RotatedFrom string     `json:"rotatedFrom,omitempty"`
	// Token 只在签发响应里出现一次；列表/详情永不为它赋值。
	Token string `json:"token,omitempty"`
}

type nodeView struct {
	ID              string      `json:"id"`
	NodeID          string      `json:"nodeId"`
	OwnerUserID     string      `json:"ownerUserId"`
	Name            string      `json:"name"`
	Platform        string      `json:"platform"`
	Version         string      `json:"version"`
	ProtocolVersion int         `json:"protocolVersion"`
	Capabilities    []string    `json:"capabilities"`
	Status          string      `json:"status"`
	Online          bool        `json:"online"`
	LastSeenAt      *time.Time  `json:"lastSeenAt"`
	ConnectedAt     *time.Time  `json:"connectedAt"`
	CreatedAt       time.Time   `json:"createdAt"`
	UpdatedAt       time.Time   `json:"updatedAt"`
	Tokens          []tokenView `json:"tokens"`
	// AssignedBotCount 是该节点名下（owner_node_id 命中）仍在绑定的 bot 数。
	AssignedBotCount int `json:"assignedBotCount"`
}

func viewToken(tok Token) tokenView {
	return tokenView{
		ID:          tok.ID,
		NodeID:      tok.NodeID,
		TokenPrefix: tok.TokenPrefix,
		CreatedAt:   tok.CreatedAt,
		LastUsedAt:  tok.LastUsedAt,
		RevokedAt:   tok.RevokedAt,
		ExpiresAt:   tok.ExpiresAt,
		RotatedFrom: tok.RotatedFrom,
	}
}

func (m *Module) viewNode(node Node) nodeView {
	tokens := make([]tokenView, 0, len(node.Tokens))
	for _, tok := range node.Tokens {
		tokens = append(tokens, viewToken(tok))
	}
	caps := node.Capabilities
	if caps == nil {
		caps = []string{}
	}
	online := m.hub != nil && m.hub.Online(node.NodeID)
	status := node.Status
	if online {
		status = "online"
	}
	return nodeView{
		ID:              node.ID,
		NodeID:          node.NodeID,
		OwnerUserID:     node.OwnerUserID,
		Name:            node.Name,
		Platform:        node.Platform,
		Version:         node.Version,
		ProtocolVersion: node.ProtocolVersion,
		Capabilities:    caps,
		Status:          status,
		Online:          online,
		LastSeenAt:      node.LastSeenAt,
		ConnectedAt:     node.ConnectedAt,
		CreatedAt:       node.CreatedAt,
		UpdatedAt:       node.UpdatedAt,
		Tokens:          tokens,
	}
}

func (m *Module) requireUser(w http.ResponseWriter, r *http.Request) (string, bool) {
	user, err := auth.ResolveWebUser(r)
	if err != nil || strings.TrimSpace(user) == "" {
		httpx.Error(w, http.StatusUnauthorized, errors.New("未登录"))
		return "", false
	}
	return user, true
}

func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidNodeID), errors.Is(err, ErrInvalidNodeName):
		httpx.Error(w, http.StatusBadRequest, err)
	case errors.Is(err, ErrNodeExists):
		httpx.Error(w, http.StatusConflict, err)
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrBotNotFound):
		httpx.Error(w, http.StatusNotFound, err)
	case errors.Is(err, ErrBotForbidden):
		httpx.Error(w, http.StatusForbidden, err)
	case errors.Is(err, ErrBotAssigned), errors.Is(err, ErrBotNotAssigned):
		httpx.Error(w, http.StatusConflict, err)
	default:
		httpx.Error(w, http.StatusInternalServerError, err)
	}
}

func (m *Module) handleNodes(w http.ResponseWriter, r *http.Request) {
	user, ok := m.requireUser(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		nodes, err := m.store.ListNodes(r.Context(), user)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		out := make([]nodeView, 0, len(nodes))
		counts, countErr := m.store.CountAssignedBots(r.Context(), user)
		if countErr != nil {
			writeStoreError(w, countErr)
			return
		}
		for _, node := range nodes {
			view := m.viewNode(node)
			view.AssignedBotCount = counts[node.NodeID]
			out = append(out, view)
		}
		total := len(out)
		httpx.List(w, out, httpx.ListMeta{Total: &total})
	case http.MethodPost:
		var input struct {
			NodeID string `json:"nodeId"`
			Name   string `json:"name"`
		}
		if err := httpx.DecodeJSON(r, &input); err != nil {
			httpx.Error(w, http.StatusBadRequest, errors.New("请求体不是合法 JSON"))
			return
		}
		node, err := m.store.CreateNode(r.Context(), user, input.NodeID, input.Name)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		issued, err := m.store.IssueToken(r.Context(), user, node.ID, IssueTokenOptions{})
		if err != nil {
			writeStoreError(w, err)
			return
		}
		refreshed, err := m.store.GetNode(r.Context(), user, node.ID)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		tok := viewToken(issued.Token)
		tok.Token = issued.Secret
		httpx.Created(w, map[string]any{
			"node":  m.viewNode(refreshed),
			"token": tok,
		})
	default:
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持"))
	}
}

func (m *Module) handleNodeItem(w http.ResponseWriter, r *http.Request) {
	user, ok := m.requireUser(w, r)
	if !ok {
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, apiPrefix+"/"), "/")
	if rest == "" {
		httpx.Error(w, http.StatusNotFound, ErrNotFound)
		return
	}
	parts := strings.Split(rest, "/")
	ref := parts[0]
	switch len(parts) {
	case 1:
		switch r.Method {
		case http.MethodGet:
			node, err := m.store.GetNode(r.Context(), user, ref)
			if err != nil {
				writeStoreError(w, err)
				return
			}
			view := m.viewNode(node)
			view.AssignedBotCount = m.assignedBotCount(r.Context(), user, node.NodeID)
			httpx.Success(w, view)
		case http.MethodPatch:
			m.handleNodePatch(w, r, user, ref)
		case http.MethodDelete:
			node, err := m.store.DeleteNode(r.Context(), user, ref)
			if err != nil {
				writeStoreError(w, err)
				return
			}
			// 删除节点后在线连接立即失效，并释放该节点名下的 bot 绑定。
			m.releaseNodeBots(r.Context(), node.NodeID)
			m.hub.Kick(node.NodeID, closeAuthRevoked, closeReasonAuthRevoked)
			httpx.Success(w, map[string]any{"deleted": true, "nodeId": node.NodeID})
		default:
			httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持"))
		}
	case 2:
		if parts[1] == "bots" {
			m.handleNodeBots(w, r, user, ref)
			return
		}
		if parts[1] == "provider-sync" {
			m.handleProviderSync(w, r, user, ref)
			return
		}
		if parts[1] == "prompt" {
			m.handleNodePrompt(w, r, user, ref)
			return
		}
		if parts[1] == "events" {
			m.handleNodeEvents(w, r, user, ref)
			return
		}
		if parts[1] == "audit" {
			m.handleNodeAudit(w, r, user, ref)
			return
		}
		if parts[1] == "cancel" {
			m.handleNodeCancel(w, r, user, ref)
			return
		}
		if parts[1] != "tokens" {
			httpx.Error(w, http.StatusNotFound, ErrNotFound)
			return
		}
		if r.Method != http.MethodPost {
			httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持"))
			return
		}
		var input struct {
			Rotate    bool   `json:"rotate"`
			ExpiresAt string `json:"expiresAt"`
		}
		if r.ContentLength != 0 {
			if err := httpx.DecodeJSON(r, &input); err != nil {
				httpx.Error(w, http.StatusBadRequest, errors.New("请求体不是合法 JSON"))
				return
			}
		}
		var expiresAt *time.Time
		if strings.TrimSpace(input.ExpiresAt) != "" {
			parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(input.ExpiresAt))
			if err != nil {
				httpx.Error(w, http.StatusBadRequest, errors.New("expiresAt 必须是 RFC3339 时间"))
				return
			}
			expiresAt = &parsed
		}
		issued, err := m.store.IssueToken(r.Context(), user, ref, IssueTokenOptions{
			Rotate:    input.Rotate,
			ExpiresAt: expiresAt,
		})
		if err != nil {
			writeStoreError(w, err)
			return
		}
		if input.Rotate {
			// 轮换后旧连接立即失效（4002），客户端用新 token 重连。
			m.hub.Kick(issued.Token.NodeID, closeAuthRevoked, closeReasonAuthRevoked)
		}
		tok := viewToken(issued.Token)
		tok.Token = issued.Secret
		httpx.Created(w, map[string]any{"token": tok})
	case 3:
		if parts[1] == "bots" {
			m.handleNodeBotItem(w, r, user, ref, parts[2])
			return
		}
		if parts[1] != "tokens" {
			httpx.Error(w, http.StatusNotFound, ErrNotFound)
			return
		}
		if r.Method != http.MethodDelete {
			httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持"))
			return
		}
		tok, err := m.store.RevokeToken(r.Context(), user, ref, parts[2])
		if err != nil {
			writeStoreError(w, err)
			return
		}
		m.hub.KickToken(tok.NodeID, tok.ID, closeAuthRevoked, closeReasonAuthRevoked)
		httpx.Success(w, map[string]any{"revoked": true, "tokenId": tok.ID})
	default:
		httpx.Error(w, http.StatusNotFound, ErrNotFound)
	}
}
