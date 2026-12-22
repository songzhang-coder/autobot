package nodes

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"autoai/agent/internal/access"
	"autoai/agent/internal/auth"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/common/v2proto"

	"github.com/gorilla/websocket"
)

const (
	defaultHeartbeatSec    = 20
	defaultHelloTimeout    = 10 * time.Second
	defaultRateLimitPerSec = 50
	apiPrefix              = "/api/runtime/nodes"
	// 后台任务默认间隔（M4.6 运维补强）。
	defaultOutboxPruneInterval = 6 * time.Hour
	defaultOutboxRetention     = 7 * 24 * time.Hour
	defaultPermissionSweepSec  = 5
	defaultTokenSweepSec       = 300
	// M5.4 / S6：模型凭据到期告警扫描间隔（1 小时；到期窗口 14 天）。
	defaultProviderKeySweepSec = 3600
)

// Options 控制节点模块行为；WS_V2_NODE=0（默认）时不注册 /ws/v2/node。
type Options struct {
	Enabled            bool
	HeartbeatSec       int
	HelloTimeout       time.Duration
	HeartbeatTimeout   time.Duration
	ServerCapabilities []string
	RateLimitPerSec    int
	// MaxConnsPerNode / MaxConnsTotal 是 S10 / M5.7 连接上限（默认 4 / 1000；非正数用默认）。
	MaxConnsPerNode int
	MaxConnsTotal   int
	// OutboxPruneInterval 是 node_outbox 清理间隔（WS_NODE_OUTBOX_PRUNE_INTERVAL，默认 6h）。
	OutboxPruneInterval time.Duration
	// OutboxRetention 是终态 outbox 行保留期（WS_NODE_OUTBOX_RETENTION_DAYS，默认 7 天）。
	OutboxRetention time.Duration
	// PermissionSweepSec 是权限请求过期扫描间隔秒（WS_NODE_PERMISSION_SWEEP_SEC，默认 5）。
	PermissionSweepSec int
	// TokenSweepSec 是过期 token 吊销扫描间隔秒（WS_NODE_TOKEN_SWEEP_SEC，默认 300）。
	TokenSweepSec int
	// ProviderKeySweepSec 是模型凭据到期告警扫描间隔秒（WS_NODE_KEY_SWEEP_SEC，默认 3600）。
	ProviderKeySweepSec int
	// LeaseSec 是 bot 分配租约时长（秒），默认 90（M3-D5）。
	LeaseSec int
	// M5.3 / S1：节点 mTLS（客户端证书）。TLSMode 取 off|optional|required，默认 off（零影响）。
	TLSMode string
	// TLSCertFile / TLSKeyFile 是网关 TLS 服务端证书与私钥（required/optional 时必填）。
	TLSCertFile string
	TLSKeyFile  string
	// TLSClientCAFile 是校验客户端证书的 CA（required/optional 时必填；可为运维自备 CA）。
	TLSClientCAFile string
	// TLSListen 是节点 mTLS 监听地址（默认 127.0.0.1:18443，仅回环）。
	TLSListen string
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
	// rateAudit 是 node.rate_limited 审计的 30s 去重状态（每连接限流共用）。
	rateAudit rateLimitAuditState
	// rateLimitedTotal 是逐帧限流拒绝次数（M5.2 /metrics autobot_v2_node_rate_limited_total）。
	rateLimitedTotal atomic.Uint64
	// 后台任务生命周期（M4.6）：Stop 关闭 ticker 并等待 goroutine 退出。
	backgroundMu     sync.Mutex
	backgroundCancel context.CancelFunc
	backgroundWg     sync.WaitGroup
	// M5.3：节点 mTLS 独立监听器（与主 HTTP 端口分离，不改动既有 18080）。
	tlsMu       sync.Mutex
	tlsServer   *http.Server
	tlsListener net.Listener
	tlsAddr     string
	// R9：等待 runtime 响应的 memory.request 待决表（只在内存，live-only）。
	memoryMu      sync.Mutex
	memoryPending map[string]chan *v2proto.Envelope
	// R11：等待 runtime 响应的 wake.history.request 待决表（只在内存，live-only）。
	wakeMu      sync.Mutex
	wakePending map[string]chan *v2proto.Envelope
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
	// S10 / M5.7：连接上限（<=0 用默认）。
	if opts.MaxConnsPerNode <= 0 {
		opts.MaxConnsPerNode = DefaultMaxConnsPerNode
	}
	if opts.MaxConnsTotal <= 0 {
		opts.MaxConnsTotal = DefaultMaxConnsTotal
	}
	if opts.OutboxPruneInterval <= 0 {
		opts.OutboxPruneInterval = defaultOutboxPruneInterval
	}
	if opts.OutboxRetention <= 0 {
		opts.OutboxRetention = defaultOutboxRetention
	}
	if opts.PermissionSweepSec <= 0 {
		opts.PermissionSweepSec = defaultPermissionSweepSec
	}
	if opts.TokenSweepSec <= 0 {
		opts.TokenSweepSec = defaultTokenSweepSec
	}
	if opts.ProviderKeySweepSec <= 0 {
		opts.ProviderKeySweepSec = defaultProviderKeySweepSec
	}
	// M5.3：mTLS 模式归一化（非法值回退 off，避免误开强制把老客户端挡在门外）。
	opts.TLSMode = NormalizeTLSMode(opts.TLSMode)
	if opts.TLSMode != TLSModeOff && strings.TrimSpace(opts.TLSListen) == "" {
		opts.TLSListen = DefaultNodeTLSListen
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

// Start 启动 M4.6 后台任务：outbox 保留期清理、权限请求过期扫描、过期 token 吊销。
// 重复调用幂等；Stop 会取消 context 并等待 goroutine 退出。
func (m *Module) Start(ctx context.Context) error {
	if m == nil {
		return nil
	}
	m.backgroundMu.Lock()
	defer m.backgroundMu.Unlock()
	if m.backgroundCancel != nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithCancel(ctx)
	m.backgroundCancel = cancel
	m.backgroundWg.Add(4)
	go m.runOutboxPrune(runCtx)
	go m.runPermissionSweep(runCtx)
	go m.runTokenSweep(runCtx)
	// M5.4 / S6：凭据到期告警扫描（14 天内到期/已过期写 node_audit provider.expiring）。
	go m.runProviderKeyExpirySweep(runCtx)
	// M5.3：模式非 off 时另起节点 mTLS listener；证书/CA 配错直接返回错误（fail fast）。
	if err := m.startTLSListener(); err != nil {
		return err
	}
	return nil
}

// startTLSListener 在节点 mTLS 端口上只暴露 /ws/v2/node（与主 HTTP 端口解耦）。
// mode=off 或模块未启用时不监听，保持既有部署完全一致。
func (m *Module) startTLSListener() error {
	if m == nil || !m.opts.Enabled {
		return nil
	}
	mode := NormalizeTLSMode(m.opts.TLSMode)
	if mode == TLSModeOff {
		return nil
	}
	tlsCfg, err := LoadNodeTLS(NodeTLSConfigOf(m.opts))
	if err != nil {
		return err
	}
	addr := strings.TrimSpace(m.opts.TLSListen)
	if addr == "" {
		addr = DefaultNodeTLSListen
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("nodes: 监听节点 mTLS 地址失败: %w", err)
	}
	srv := &http.Server{
		Handler:           m.tlsMux(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	m.tlsMu.Lock()
	m.tlsServer = srv
	m.tlsListener = ln
	m.tlsAddr = ln.Addr().String()
	m.tlsMu.Unlock()
	modeName := mode
	go func() {
		if m.ctx != nil && m.ctx.Logger != nil {
			m.ctx.Logger.Info("v2 node mtls listener started", "addr", ln.Addr().String(), "mode", modeName)
		}
		if serveErr := srv.Serve(tls.NewListener(ln, tlsCfg)); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			if m.ctx != nil && m.ctx.Logger != nil {
				m.ctx.Logger.Error("v2 node mtls listener failed", "addr", ln.Addr().String(), "err", serveErr)
			}
		}
	}()
	return nil
}

// tlsMux 是 mTLS listener 的路由：只挂 /ws/v2/node（不暴露 Web API，避免多一个免 TLS 的入口面）。
func (m *Module) tlsMux() *http.ServeMux {
	mux := http.NewServeMux()
	access.HandlePublic(mux, "/ws/v2/node", m.handleNodeWS)
	return mux
}

// TLSAddr 返回实际监听地址（测试与运维诊断用）；mode=off 返回空串。
func (m *Module) TLSAddr() string {
	if m == nil {
		return ""
	}
	m.tlsMu.Lock()
	defer m.tlsMu.Unlock()
	return m.tlsAddr
}

// TLSMode 返回归一化后的当前 mTLS 模式。
func (m *Module) TLSMode() string {
	if m == nil {
		return TLSModeOff
	}
	return NormalizeTLSMode(m.opts.TLSMode)
}

// Stop 取消后台任务并等待 goroutine 退出（受 ctx deadline 约束）。
func (m *Module) Stop(ctx context.Context) error {
	if m == nil {
		return nil
	}
	m.backgroundMu.Lock()
	cancel := m.backgroundCancel
	m.backgroundCancel = nil
	m.backgroundMu.Unlock()
	if cancel != nil {
		cancel()
	}
	// M5.3：先停 mTLS listener，避免 Stop 后仍有新握手。
	m.tlsMu.Lock()
	tlsSrv := m.tlsServer
	m.tlsServer = nil
	m.tlsAddr = ""
	m.tlsMu.Unlock()
	if tlsSrv != nil {
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = tlsSrv.Shutdown(shutdownCtx)
		shutdownCancel()
	}
	done := make(chan struct{})
	go func() {
		m.backgroundWg.Wait()
		close(done)
	}()
	if ctx == nil {
		<-done
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// runOutboxPrune 按保留期清理 node_outbox 终态行（日志只记数量）。
func (m *Module) runOutboxPrune(ctx context.Context) {
	defer m.backgroundWg.Done()
	ticker := time.NewTicker(m.opts.OutboxPruneInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runCtx, cancel := dbCtx()
			rows, err := m.PruneNodeOutbox(runCtx, m.opts.OutboxRetention)
			cancel()
			if m.ctx == nil || m.ctx.Logger == nil {
				continue
			}
			if err != nil {
				m.ctx.Logger.Warn("prune node outbox failed", "error", err)
			} else if rows > 0 {
				m.ctx.Logger.Info("node outbox pruned", "rows", rows)
			}
		}
	}
}

// runPermissionSweep 定期把过期权限请求置 deny 并回 permission.response（M4.4 逻辑复用）。
func (m *Module) runPermissionSweep(ctx context.Context) {
	defer m.backgroundWg.Done()
	ticker := time.NewTicker(time.Duration(m.opts.PermissionSweepSec) * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runCtx, cancel := dbCtx()
			_, err := m.ExpireNodePermissions(runCtx, time.Now().UTC())
			cancel()
			if err != nil && m.ctx != nil && m.ctx.Logger != nil {
				m.ctx.Logger.Warn("expire node permissions failed", "error", err)
			}
		}
	}
}

// runTokenSweep 定期吊销过期 token 并踢掉使用该 token 的连接。
func (m *Module) runTokenSweep(ctx context.Context) {
	defer m.backgroundWg.Done()
	ticker := time.NewTicker(time.Duration(m.opts.TokenSweepSec) * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runCtx, cancel := dbCtx()
			m.sweepExpiredTokens(runCtx)
			cancel()
		}
	}
}

// sweepExpiredTokens 吊销过期 token 并对每个被吊销 token 踢掉当前连接（4002 auth_revoked）。
func (m *Module) sweepExpiredTokens(ctx context.Context) int {
	if m == nil || m.store == nil {
		return 0
	}
	tokens, err := m.store.RevokeExpiredTokens(ctx)
	if err != nil {
		if m.ctx != nil && m.ctx.Logger != nil {
			m.ctx.Logger.Warn("revoke expired node tokens failed", "error", err)
		}
		return 0
	}
	for _, tok := range tokens {
		if m.hub != nil {
			m.hub.KickToken(tok.NodeID, tok.TokenID, closeAuthRevoked, closeReasonAuthRevoked)
		}
	}
	if len(tokens) > 0 && m.ctx != nil && m.ctx.Logger != nil {
		m.ctx.Logger.Info("expired node tokens revoked", "count", len(tokens))
	}
	return len(tokens)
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
	m.hub = NewHubWithLimits(m.opts.MaxConnsPerNode, m.opts.MaxConnsTotal)
	m.memoryMu.Lock()
	if m.memoryPending == nil {
		m.memoryPending = map[string]chan *v2proto.Envelope{}
	}
	m.memoryMu.Unlock()
	m.wakeMu.Lock()
	if m.wakePending == nil {
		m.wakePending = map[string]chan *v2proto.Envelope{}
	}
	m.wakeMu.Unlock()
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
		if parts[1] == "memories" {
			m.handleNodeMemories(w, r, user, ref)
			return
		}
		if parts[1] == "wake-history" {
			m.handleNodeWakeHistory(w, r, user, ref)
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
		if parts[1] == "memories" {
			m.handleNodeMemoryItem(w, r, user, ref, parts[2])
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
	case 4:
		// M5.4 / S6：POST /providers/<id>/rotate 手动轮转模型凭据。
		if parts[1] == "providers" && parts[3] == "rotate" {
			m.handleProviderRotate(w, r, user, ref, parts[2])
			return
		}
		httpx.Error(w, http.StatusNotFound, ErrNotFound)
	default:
		httpx.Error(w, http.StatusNotFound, ErrNotFound)
	}
}
