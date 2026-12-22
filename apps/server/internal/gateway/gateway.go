package gateway

import (
	"compress/gzip"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"autoai/agent/internal/access"
	"autoai/agent/internal/auth"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/common/wsx"
	"autoai/agent/internal/desktop"
	"autoai/agent/internal/kernel"
	"autoai/agent/internal/linuxhost"

	"github.com/gorilla/websocket"
)

// Server 承载 HTTP、REST、静态资源和浏览器 WebSocket 网关。
type Server struct {
	ctx      *app.AppContext
	kernel   *kernel.Kernel
	modules  []app.AppModule
	mux      *http.ServeMux
	upgrader websocket.Upgrader
	// static 是前端静态资源源，目录由 WS_STATIC_DIR 指定（外置，不进二进制）。
	static      fs.FS
	staticLabel string
	// pluginUI 插件源（WS_PLUGIN_ORIGIN）的唯一处理器；pluginHost 为该源的 Host，按请求 Host 分流。
	pluginUI   http.Handler
	pluginHost string
	// deviceByConn：控制面连接 → deviceId；connByDevice：deviceId → 当前持有连接（防旧连接断开误删）。
	deviceMu     sync.Mutex
	deviceByConn map[string]string
	connByDevice map[string]string
	// metricsToken 非空时主网关 /metrics 要求 Bearer token（WS_METRICS_TOKEN）；空=不注册 /metrics。
	metricsToken string
}

// NewServer 创建 Go 版 Agent 网关。
func NewServer(ctx *app.AppContext, modules []app.AppModule, k *kernel.Kernel) *Server {
	return &Server{
		ctx:          ctx,
		kernel:       k,
		modules:      modules,
		mux:          http.NewServeMux(),
		deviceByConn: map[string]string{},
		connByDevice: map[string]string{},
		upgrader: websocket.Upgrader{
			CheckOrigin: access.SameOrigin,
		},
	}
}

// Init 初始化模块、注册公共路由和领域路由。
func (s *Server) Init() error {
	staticFS, err := openStaticDir(s.ctx.Config.StaticDir)
	if err != nil {
		return err
	}
	s.static = staticFS
	s.staticLabel = strings.TrimSpace(s.ctx.Config.StaticDir)
	access.HandlePublic(s.mux, "/healthz", s.handleHealthz)
	s.registerMetrics()
	access.Handle(s.ctx, s.mux, "/ws", access.Kinds(access.Web, access.Runner), s.handleChannelWS)
	access.Handle(s.ctx, s.mux, "/ws/voice", access.Kinds(access.Web, access.Runner), s.handleVoiceWS)
	access.HandlePublic(s.mux, "/ws/device", s.handleDeviceWS)
	access.HandlePublic(s.mux, "/ws/device/rc", s.handleDeviceRCWS)
	access.HandlePublic(s.mux, "/ws/device/live", s.handleDeviceLiveWS)
	access.HandlePublic(s.mux, "/ws/device/audio", s.handleDeviceAudioWS)
	for _, module := range s.modules {
		if err := module.Init(s.ctx); err != nil {
			return fmt.Errorf("init module %s: %w", module.Name(), err)
		}
		if err := module.RegisterRoutes(s.mux); err != nil {
			return fmt.Errorf("register module %s: %w", module.Name(), err)
		}
	}
	access.HandlePublic(s.mux, "/", s.handleRoot)
	return s.initPluginOrigin()
}

type pluginUIProvider interface {
	PluginUIHandler() (http.Handler, error)
}

// initPluginOrigin 配置了插件源时挂上插件页面处理器；插件源不能与主站同 Host。
func (s *Server) initPluginOrigin() error {
	raw := s.ctx.Config.PluginOrigin
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || (u.Path != "" && u.Path != "/") {
		return fmt.Errorf("WS_PLUGIN_ORIGIN=%s 必须是 scheme://host[:port]", raw)
	}
	if pub, err := url.Parse(auth.PublicOrigin(nil)); err == nil && strings.EqualFold(pub.Host, u.Host) {
		return fmt.Errorf("WS_PLUGIN_ORIGIN=%s 不能与主站同源", raw)
	}
	for _, module := range s.modules {
		if p, ok := module.(pluginUIProvider); ok {
			h, err := p.PluginUIHandler()
			if err != nil {
				return err
			}
			s.pluginUI = h
			s.pluginHost = strings.ToLower(u.Host)
			return nil
		}
	}
	return errors.New("WS_PLUGIN_ORIGIN 已配置但没有模块提供插件页面")
}

// Start 启动所有模块并监听端口；配置了 TLS 时由网关自己终止 HTTPS（单镜像直接对外提供 443）。
//
// 服务以 root 运行，443 由这里直接绑定——不需要 setcap / 文件能力 / 反向代理。
// TLS 开启时另在 127.0.0.1 与 desk 网络网关 IP 的 WS_LOOPBACK_PORT 起明文 HTTP，供 Cursor Host MCP / 插件脚本按会话回调。
func (s *Server) Start(ctx context.Context) error {
	for _, module := range s.modules {
		if err := module.Start(ctx); err != nil {
			return fmt.Errorf("start module %s: %w", module.Name(), err)
		}
	}
	addr := s.ctx.Config.Addr()
	tlsCfg := s.ctx.Config.TLS
	s.startMetricsListener(strings.TrimSpace(s.ctx.Config.MetricsAddr))
	if !tlsCfg.Enabled {
		s.listenPluginPort(func(a string) error { return http.ListenAndServe(a, s) })
		s.ctx.Logger.Info("agent go gateway started", "addr", addr, "scheme", "http", "static", s.staticLabel)
		return http.ListenAndServe(addr, s)
	}
	certFile, keyFile, err := tlsCfg.CertFiles()
	if err != nil {
		return fmt.Errorf("prepare tls cert: %w", err)
	}
	s.listenPluginPort(func(a string) error { return http.ListenAndServeTLS(a, certFile, keyFile, s) })
	loopback := s.ctx.Config.LoopbackHTTPOrigin()
	guestOrigin := s.ctx.Config.GuestHTTPOrigin()
	loopPort := strconv.Itoa(s.ctx.Config.LoopbackPort)
	if s.ctx.Config.LoopbackPort <= 0 {
		loopPort = "8765"
	}
	// desk 网络仍保证内置 Linux 容器可达宿主机；明文口按 AUTOAI_HTTP_ORIGIN 对齐监听。
	if _, err := linuxhost.EnsureDeskNetwork(ctx); err != nil {
		return fmt.Errorf("prepare linux host network: %w", err)
	}
	for _, loopAddr := range plaintextHTTPBindAddrs(loopPort, s.ctx.Config.GuestHTTPOriginHost()) {
		go func(loopAddr string) {
			s.ctx.Logger.Info("agent go plaintext http", "addr", loopAddr, "loopback", loopback, "guestOrigin", guestOrigin)
			if err := http.ListenAndServe(loopAddr, s); err != nil {
				s.ctx.Logger.Error("plaintext http failed", "addr", loopAddr, "err", err)
			}
		}(loopAddr)
	}
	s.ctx.Logger.Info("agent go gateway started", "addr", addr, "scheme", "https", "cert", certFile, "static", s.staticLabel, "loopback", loopback, "guestOrigin", guestOrigin)
	return http.ListenAndServeTLS(addr, certFile, keyFile, s)
}

// plaintextHTTPBindAddrs TLS 旁路明文口监听地址。
// 配置为回环时只听 127.0.0.1；否则听 0.0.0.0，使 AUTOAI_HTTP_ORIGIN 上写的可达 IP 都能进。
func plaintextHTTPBindAddrs(loopPort, guestHost string) []string {
	guestHost = strings.TrimSpace(guestHost)
	switch strings.ToLower(guestHost) {
	case "", "127.0.0.1", "localhost", "::1":
		return []string{net.JoinHostPort("127.0.0.1", loopPort)}
	default:
		return []string{net.JoinHostPort("0.0.0.0", loopPort)}
	}
}

// listenPluginPort 无反向代理时插件源靠独立端口区分 Host；同一处理器按 Host 分流。
func (s *Server) listenPluginPort(serve func(addr string) error) {
	port := s.ctx.Config.PluginPort
	if port <= 0 {
		return
	}
	addr := net.JoinHostPort(s.ctx.Config.ListenHost, strconv.Itoa(port))
	go func() {
		s.ctx.Logger.Info("plugin origin listener", "addr", addr, "origin", s.ctx.Config.PluginOrigin)
		if err := serve(addr); err != nil {
			s.ctx.Logger.Error("plugin origin listener failed", "addr", addr, "err", err)
		}
	}()
}

// Stop 按注册顺序逆序停止模块。
func (s *Server) Stop(ctx context.Context) error {
	var result error
	for i := len(s.modules) - 1; i >= 0; i-- {
		if err := s.modules[i].Stop(ctx); err != nil {
			result = errors.Join(result, err)
		}
	}
	return result
}

// ServeHTTP 处理静态资源优先级，然后交给路由表。
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.pluginUI != nil && strings.EqualFold(r.Host, s.pluginHost) {
		s.pluginUI.ServeHTTP(w, r)
		return
	}
	if (strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/ws" || strings.HasPrefix(r.URL.Path, "/ws/")) && !access.SameOrigin(r) {
		httpx.Error(w, http.StatusForbidden, errors.New("cross-origin request rejected"))
		return
	}
	if s.tryStatic(w, r) {
		return
	}
	if gzipEnabledForAPI(r) {
		gz := gzip.NewWriter(w)
		defer gz.Close()
		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Add("Vary", "Accept-Encoding")
		s.mux.ServeHTTP(gzipResponseWriter{ResponseWriter: w, Writer: gz}, r)
		return
	}
	s.mux.ServeHTTP(w, r)
}

type gzipResponseWriter struct {
	http.ResponseWriter
	io.Writer
}

// Write 将 API 响应体写入 gzip 流，减少历史回放这类大 JSON 在浏览器链路上的传输耗时。
func (w gzipResponseWriter) Write(body []byte) (int, error) {
	return w.Writer.Write(body)
}

// Flush 将 gzip 缓冲刷到客户端，供流式 API 在启用 gzip 时仍能实时推送。
func (w gzipResponseWriter) Flush() {
	if gz, ok := w.Writer.(*gzip.Writer); ok {
		_ = gz.Flush()
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func gzipEnabledForAPI(r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		return false
	}
	if strings.Contains(strings.ToLower(r.Header.Get("Connection")), "upgrade") {
		return false
	}
	return strings.Contains(r.Header.Get("Accept-Encoding"), "gzip")
}

// metricsProvider 是模块提供 Prometheus 文本指标的扩展接口（nodes 模块实现）。
type metricsProvider interface {
	MetricsText(ctx context.Context) string
}

// registerMetrics 仅在 WS_METRICS_TOKEN 非空时把 /metrics 注册到主网关（默认关，不显式开启返回 404）。
func (s *Server) registerMetrics() {
	token := ""
	if s.ctx != nil {
		token = strings.TrimSpace(s.ctx.Config.MetricsToken)
	}
	if token == "" {
		return
	}
	s.metricsToken = token
	access.HandlePublic(s.mux, "/metrics", s.handleMetrics)
}

// startMetricsListener 在 WS_METRICS_ADDR 上起独立 /metrics listener（无鉴权，仅建议绑回环；
// 非回环地址必须同时配置 WS_METRICS_TOKEN，否则拒绝启动并记 warn）。
func (s *Server) startMetricsListener(addr string) {
	if addr == "" || s.ctx == nil {
		return
	}
	if !metricsListenerAllowed(addr, s.ctx.Config.MetricsToken) {
		s.ctx.Logger.Warn("metrics listener refused: non-loopback WS_METRICS_ADDR requires WS_METRICS_TOKEN", "addr", addr)
		return
	}
	mux := s.metricsMux()
	go func() {
		s.ctx.Logger.Info("metrics listener started", "addr", addr)
		if err := http.ListenAndServe(addr, mux); err != nil {
			s.ctx.Logger.Error("metrics listener failed", "addr", addr, "err", err)
		}
	}()
}

// metricsMux 构造独立 metrics listener 的路由（只挂 /metrics）。
func (s *Server) metricsMux() *http.ServeMux {
	mux := http.NewServeMux()
	access.HandlePublic(mux, "/metrics", s.handleMetrics)
	return mux
}

// metricsListenerAllowed 独立 listener 绑定非回环地址时必须配置 WS_METRICS_TOKEN。
func metricsListenerAllowed(addr, token string) bool {
	if strings.TrimSpace(token) != "" {
		return true
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	host = strings.Trim(strings.ToLower(host), "[]")
	if host == "localhost" || host == "::1" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) metricsAuthorized(r *http.Request) bool {
	if s.metricsToken == "" {
		return true
	}
	raw := strings.TrimSpace(r.Header.Get("Authorization"))
	const prefix = "Bearer "
	if len(raw) <= len(prefix) || !strings.EqualFold(raw[:len(prefix)], prefix) {
		return false
	}
	got := strings.TrimSpace(raw[len(prefix):])
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.metricsToken)) == 1
}

// handleMetrics 输出 Prometheus 文本（text/plain; version=0.0.4）；配了 token 时要求 Bearer。
func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !s.metricsAuthorized(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="metrics"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var b strings.Builder
	for _, module := range s.modules {
		if p, ok := module.(metricsProvider); ok {
			b.WriteString(p.MetricsText(r.Context()))
		}
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.WriteString(w, b.String())
}

// handleHealthz 返回服务和模块健康状态。
func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	if !httpx.Method(w, r, http.MethodGet) {
		return
	}
	modules := make([]app.ModuleHealth, 0, len(s.modules))
	for _, module := range s.modules {
		modules = append(modules, module.Health(r.Context()))
	}
	httpx.Success(w, map[string]any{"modules": modules})
}

// handleChannelWS 会话通道：Cookie（web）与 Runner（插件 listen）同一条口，登记后按 listen 收全量信封。
func (s *Server) handleChannelWS(w http.ResponseWriter, r *http.Request) {
	p, ok := access.Require(s.ctx, w, r, access.Web, access.Runner)
	if !ok {
		return
	}
	if p.Kind == access.Web {
		if err := auth.RequireMatchingQueryUserID(r, p.UserID); err != nil {
			httpx.Error(w, http.StatusForbidden, err)
			return
		}
	}
	channel := strings.TrimSpace(r.URL.Query().Get("channel"))
	if channel == "" {
		if p.Kind == access.Web {
			channel = app.ChannelWeb
		} else {
			httpx.Error(w, http.StatusBadRequest, errors.New("channel is required"))
			return
		}
	}
	listenAll := strings.TrimSpace(r.URL.Query().Get("listen")) == app.ChannelListenAll
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	var writeMu sync.Mutex
	writeJSON := func(value any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return wsx.WriteJSON(conn, value)
	}
	stopPing := wsKeepalive(conn, &writeMu)
	defer stopPing()
	connID, err := s.ctx.Runtime.RegisterChannelConnection(r.Context(), app.ChannelConnectionRequest{
		UserID:    p.UserID,
		Channel:   channel,
		ListenAll: listenAll,
		Push:      func(envelope wsx.Envelope) error { return writeJSON(envelope) },
	})
	if err != nil {
		_ = writeJSON(map[string]any{"error": true, "message": err.Error()})
		return
	}
	defer func() {
		_ = s.ctx.Runtime.UnregisterChannelConnection(context.Background(), connID)
	}()

	terminalID := ""
	if dm := s.desktopManager(); dm != nil {
		if rec, err := dm.EnsurePlatformLinuxDevice(p.UserID); err == nil {
			terminalID = rec.DeviceID
		}
	}
	readyData := map[string]any{
		"userId":       p.UserID,
		"connectionId": connID,
		"channel":      channel,
	}
	if s.kernel != nil && terminalID != "" {
		focusBot := ""
		if sid := strings.TrimSpace(r.URL.Query().Get("sessionId")); sid != "" && s.ctx.Store != nil {
			focusBot, _ = s.ctx.Store.SessionBotID(r.Context(), p.UserID, sid)
		}
		if bundle, err := s.kernel.Resolve(r.Context(), p.UserID, focusBot, terminalID); err == nil {
			readyData["contributions"] = kernel.HostContributions(bundle)
		}
	}
	if p.Kind == access.Web {
		readyData["user"] = s.channelReadyUser(r, p.UserID)
	}
	_ = writeJSON(wsx.NewSnapshot("", p.UserID, "channel.ready", readyData))

	focusSessionID := strings.TrimSpace(r.URL.Query().Get("sessionId"))
	if focusSessionID != "" {
		if _, err := s.focusChannelSession(r.Context(), p, focusSessionID, connID, writeJSON); err != nil {
			_ = writeJSON(map[string]any{"error": true, "message": err.Error()})
			return
		}
	}

	pluginActionSlots := make(chan struct{}, pluginActionSlotsPerConn)
	for {
		_, payload, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if handled, _ := s.handlePluginActionWS(r.Context(), payload, p, pluginActionSlots, writeJSON); handled {
			continue
		}
		if listened, _ := s.handleListenSession(r.Context(), payload, p, connID, writeJSON); listened {
			continue
		}
		if s.handleUnlistenSession(payload, connID) {
			continue
		}
		if switched, _ := s.handleSwitchSession(r.Context(), payload, p, connID, writeJSON); switched {
			continue
		}
		targetSessionID, err := sessionIDFromWSPayload(payload)
		if err == nil {
			err = s.authorizeSession(r.Context(), p, targetSessionID)
		}
		if err != nil {
			_ = writeJSON(map[string]any{"error": true, "message": err.Error()})
			continue
		}
		payloadCopy := append([]byte(nil), payload...)
		s.ctx.Runtime.ListenChannelSession(targetSessionID, connID)
		go func() {
			if err := s.ctx.Runtime.HandleSessionMessage(r.Context(), targetSessionID, channel, payloadCopy); err != nil {
				_ = writeJSON(map[string]any{"error": true, "message": err.Error()})
			}
		}()
	}
}

// handleDeviceWS 执行目标控制面：登记、心跳、runtime.* 中继。
// 对端为 autoai-runtime：用户设备令牌（Authorization: Bearer；平台内置或自建）。
func (s *Server) handleDeviceWS(w http.ResponseWriter, r *http.Request) {
	user, runtimeDevice, kindHint, token, status, err := s.resolveDevicePeer(r)
	if err != nil {
		httpx.Error(w, status, err)
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	connID := fmt.Sprintf("device-%p", conn)
	defer s.unbindDeviceConn(connID)

	var writeMu sync.Mutex
	var closeOnce sync.Once
	writeJSON := func(value any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(wsPingWriteWait))
		err := wsx.WriteJSON(conn, value)
		_ = conn.SetWriteDeadline(time.Time{})
		if err != nil {
			closeOnce.Do(func() { _ = conn.Close() })
		}
		return err
	}
	kick := func() {
		closeOnce.Do(func() { _ = conn.Close() })
	}
	stopPing := wsKeepalive(conn, &writeMu)
	defer stopPing()
	_ = writeJSON(map[string]any{"type": "device.ready", "userId": user})

	boundDevice := runtimeDevice
	for {
		_, payload, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if !s.handleDeviceRuntimeWS(payload, user, &boundDevice, kindHint, token, connID, writeJSON, kick) {
			_ = writeJSON(map[string]any{"type": "device.error", "message": "unsupported message"})
		}
	}
}

// handleDeviceRCWS 设备按 runtime.rc.open 下发的 sid 拨入远控数据通道；鉴权与 /ws/device 相同。
func (s *Server) handleDeviceRCWS(w http.ResponseWriter, r *http.Request) {
	user, runtimeDevice, _, _, status, err := s.resolveDevicePeer(r)
	if err != nil {
		httpx.Error(w, status, err)
		return
	}
	mgr := s.desktopManager()
	if mgr == nil || mgr.Devices() == nil {
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("device registry unavailable"))
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	if err := mgr.Devices().AttachRC(conn, user, runtimeDevice, r.URL.Query().Get("sid")); err != nil {
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, err.Error()), time.Now().Add(time.Second))
	}
}

// handleDeviceLiveWS 设备按 runtime.live.open 拨入模型画面通道。
func (s *Server) handleDeviceLiveWS(w http.ResponseWriter, r *http.Request) {
	user, runtimeDevice, _, _, status, err := s.resolveDevicePeer(r)
	if err != nil {
		httpx.Error(w, status, err)
		return
	}
	mgr := s.desktopManager()
	if mgr == nil || mgr.Devices() == nil {
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("device registry unavailable"))
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	if err := mgr.Devices().AttachLive(conn, user, runtimeDevice, r.URL.Query().Get("sid")); err != nil {
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, err.Error()), time.Now().Add(time.Second))
	}
}

// handleDeviceAudioWS 设备按 runtime.audio.open 拨入本机声卡通道，再挂入 /ws/voice Hub。
func (s *Server) handleDeviceAudioWS(w http.ResponseWriter, r *http.Request) {
	user, runtimeDevice, _, _, status, err := s.resolveDevicePeer(r)
	if err != nil {
		httpx.Error(w, status, err)
		return
	}
	mgr := s.desktopManager()
	if mgr == nil || mgr.Devices() == nil {
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("device registry unavailable"))
		return
	}
	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	if err := mgr.Devices().AttachAudio(conn, user, runtimeDevice, r.URL.Query().Get("sid")); err != nil {
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, err.Error()), time.Now().Add(time.Second))
	}
}

// resolveDevicePeer 鉴别 /ws/device 对端：仅接受 Bearer 用户设备令牌。
func (s *Server) resolveDevicePeer(r *http.Request) (user, runtimeDevice, kindHint, token string, status int, err error) {
	tok, ok := strings.CutPrefix(strings.TrimSpace(r.Header.Get("Authorization")), "Bearer ")
	if !ok {
		return "", "", "", "", http.StatusUnauthorized, fmt.Errorf("runtime token required")
	}
	token = strings.TrimSpace(tok)
	user = strings.TrimSpace(r.URL.Query().Get("userId"))
	deviceID, kind, ok := desktop.ResolveRuntimeBearer(s.desktopManager(), user, token)
	if !ok {
		return "", "", "", "", http.StatusUnauthorized, fmt.Errorf("invalid runtime token")
	}
	return user, deviceID, kind, token, 0, nil
}
