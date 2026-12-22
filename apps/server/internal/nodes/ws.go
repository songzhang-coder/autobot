package nodes

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/common/v2proto"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
)

const (
	closeReplaced            = 4001
	closeAuthRevoked         = 4002
	closeUnsupportedVersion  = 4003
	closeHeartbeatTimeout    = 4004
	closePolicyViolation     = 1008
	closeReasonReplaced      = "replaced"
	closeReasonAuthRevoked   = "auth_revoked"
	closeReasonHelloTimeout  = "hello_timeout"
	closeReasonUnsupported   = "unsupported_version"
	closeReasonHeartbeatTO   = "heartbeat_timeout"
	closeReasonProtocolError = "protocol_error"
	closeReasonRateLimited   = "rate_limited"
)

// wsConn 是一条 /ws/v2/node 连接：写操作串行化，Close 幂等。
type wsConn struct {
	conn   *websocket.Conn
	mu     sync.Mutex
	closed bool
	nodeID string
}

func (c *wsConn) Send(frame []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errors.New("connection closed")
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return c.conn.WriteMessage(websocket.TextMessage, frame)
}

func (c *wsConn) Close(code int, reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	_ = c.conn.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(code, reason), time.Now().Add(2*time.Second))
	_ = c.conn.Close()
}

func bearerToken(header string) string {
	raw := strings.TrimSpace(header)
	if len(raw) < len("Bearer ") || !strings.EqualFold(raw[:len("Bearer ")], "Bearer ") {
		return ""
	}
	return strings.TrimSpace(raw[len("Bearer "):])
}

func dbCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 5*time.Second)
}

func numberToInt(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || n != math.Trunc(n) {
			return 0, false
		}
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	default:
		return 0, false
	}
}

func stringList(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok {
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func truncateField(v string, max int) string {
	v = strings.TrimSpace(v)
	if len(v) > max {
		return v[:max]
	}
	return v
}

func (m *Module) sendEnvelope(wc *wsConn, msgType v2proto.MessageType, nodeID string, data map[string]any) error {
	if data == nil {
		data = map[string]any{}
	}
	env := &v2proto.Envelope{
		V:      v2proto.ProtocolVersion,
		Type:   msgType,
		ID:     uuid.NewString(),
		TS:     time.Now().UTC().Format(time.RFC3339),
		NodeID: nodeID,
		Data:   data,
	}
	raw, err := v2proto.Encode(env)
	if err != nil {
		return err
	}
	return wc.Send(raw)
}

func (m *Module) sendReject(wc *wsConn, nodeID, reason, message string, supported []int) {
	data := map[string]any{"code": reason, "reason": reason, "message": message}
	if len(supported) > 0 {
		data["supportedVersions"] = supported
	}
	if nodeID == "" {
		nodeID = "unknown"
	}
	_ = m.sendEnvelope(wc, v2proto.MsgNodeReject, nodeID, data)
}

// handleNodeWS 是 /ws/v2/node 的握手与读循环（仅 WS_V2_NODE=1 时注册）。
func (m *Module) handleNodeWS(w http.ResponseWriter, r *http.Request) {
	// M5.3 / S1：先取 mTLS 客户端证书身份。required 模式无证书（例如前置代理终止 TLS 后未转发证书）
	// 在 Upgrade 前 403，避免把明文连接当成合法节点。
	peer, peerErr := peerIdentity(r, m.opts.TLSMode)
	if peerErr != nil {
		httpx.Error(w, http.StatusForbidden, errors.New("client_certificate_required"))
		return
	}
	headerToken := bearerToken(r.Header.Get("Authorization"))
	rawNodeToken := headerToken
	var headerAuth TokenAuth
	if headerToken != "" {
		auth, err := m.store.VerifyToken(r.Context(), headerToken)
		if err != nil {
			// 令牌无效在 HTTP Upgrade 前返回 401；不返回具体原因与令牌内容。
			httpx.Error(w, http.StatusUnauthorized, errors.New("invalid node token"))
			return
		}
		headerAuth = auth
	}
	rawConn, err := m.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	wc := &wsConn{conn: rawConn}
	defer func() {
		wc.Close(closePolicyViolation, closeReasonProtocolError)
	}()

	// 1) 握手首帧：必须在 HelloTimeout 内发 node.hello。
	rawConn.SetReadLimit(int64(v2proto.MaxFrameBytes))
	_ = rawConn.SetReadDeadline(time.Now().Add(m.opts.HelloTimeout))
	msgType, raw, err := rawConn.ReadMessage()
	if err != nil {
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			wc.Close(closePolicyViolation, closeReasonHelloTimeout)
		}
		return
	}
	if msgType != websocket.TextMessage {
		m.sendReject(wc, "", "invalid_json", "binary frames are not supported", nil)
		wc.Close(closePolicyViolation, closeReasonProtocolError)
		return
	}
	hello, perr := v2proto.Decode(raw)
	if perr != nil {
		code := v2proto.ErrorCode(perr)
		supported := []int(nil)
		if code == "unsupported_version" {
			supported = []int{v2proto.ProtocolVersion}
		}
		m.sendReject(wc, "", code, perr.Error(), supported)
		if code == "unsupported_version" {
			wc.Close(closeUnsupportedVersion, closeReasonUnsupported)
		} else {
			wc.Close(closePolicyViolation, closeReasonProtocolError)
		}
		return
	}
	if hello.Type != v2proto.MsgNodeHello {
		m.sendReject(wc, hello.NodeID, "unexpected_message", "first frame must be node.hello", nil)
		wc.Close(closePolicyViolation, closeReasonProtocolError)
		return
	}

	// 2) 鉴权：Bearer 头优先，否则接受首帧 node.hello.data.auth。
	nodeAuth := headerAuth
	if nodeAuth.TokenID == "" {
		rawAuth, _ := hello.Data["auth"].(string)
		rawAuth = strings.TrimSpace(rawAuth)
		if rawAuth == "" {
			m.sendReject(wc, hello.NodeID, "unauthorized", "node token is required", nil)
			wc.Close(closeAuthRevoked, closeReasonAuthRevoked)
			return
		}
		rawNodeToken = rawAuth
		parsed, err := m.store.VerifyToken(r.Context(), rawAuth)
		if err != nil {
			m.sendReject(wc, hello.NodeID, "unauthorized", "invalid node token", nil)
			wc.Close(closeAuthRevoked, closeReasonAuthRevoked)
			return
		}
		nodeAuth = parsed
	}
	if hello.NodeID != nodeAuth.NodeID {
		m.sendReject(wc, hello.NodeID, "node_id_mismatch", "hello.nodeId does not match token node", nil)
		wc.Close(closePolicyViolation, "node_id_mismatch")
		return
	}

	// 2b) mTLS 证书与节点绑定校验（S1）：证书 nodeId 必须与 hello/token 的 node 一致。
	if peer != nil {
		auditCtx, auditCancel := dbCtx()
		switch {
		case peer.NodeID == "":
			m.recordAudit(auditCtx, hello.NodeID, "", "node.tls_rejected", map[string]any{
				"reason": "certificate_invalid", "fingerprint": peer.Fingerprint, "subject": peer.Subject,
			})
			auditCancel()
			m.sendReject(wc, hello.NodeID, "certificate_invalid", "client certificate has no node identity", nil)
			wc.Close(closePolicyViolation, "certificate_invalid")
			return
		case peer.NodeID != hello.NodeID:
			m.recordAudit(auditCtx, hello.NodeID, "", "node.tls_rejected", map[string]any{
				"reason": "node_mismatch", "certNodeId": peer.NodeID,
				"fingerprint": peer.Fingerprint, "subject": peer.Subject,
			})
			auditCancel()
			m.sendReject(wc, hello.NodeID, "node_mismatch", "client certificate node id does not match hello.nodeId", nil)
			wc.Close(closePolicyViolation, "node_mismatch")
			return
		}
		auditCancel()
	}

	// 3) 协议版本与能力协商。
	protoVer, ok := numberToInt(hello.Data["protocolVersion"])
	if !ok || protoVer != v2proto.ProtocolVersion {
		m.sendReject(wc, hello.NodeID, "unsupported_version",
			fmt.Sprintf("protocolVersion %d not supported", protoVer), []int{v2proto.ProtocolVersion})
		wc.Close(closeUnsupportedVersion, closeReasonUnsupported)
		return
	}
	clientCaps := stringList(hello.Data["capabilities"])
	features, err := v2proto.NegotiateCapabilities(m.opts.ServerCapabilities, clientCaps)
	if err != nil {
		m.sendReject(wc, hello.NodeID, v2proto.ErrorCode(err), err.Error(), nil)
		wc.Close(closePolicyViolation, closeReasonProtocolError)
		return
	}
	platform, _ := hello.Data["platform"].(string)
	nodeVersion, _ := hello.Data["nodeVersion"].(string)
	upsertCtx, cancel := dbCtx()
	err = m.store.UpsertOnHello(upsertCtx, hello.NodeID, HelloInfo{
		Platform:        truncateField(platform, 128),
		Version:         truncateField(nodeVersion, 128),
		ProtocolVersion: protoVer,
		Capabilities:    features,
	})
	cancel()
	if err != nil {
		m.sendReject(wc, hello.NodeID, "unknown_node", "node not registered", nil)
		wc.Close(closePolicyViolation, closeReasonProtocolError)
		return
	}

	// 4) 单节点单连接 + 连接上限（S10 / M5.7）：先校验名额，超限回 node.reject{too_many_connections}
	//    并以 1008 关闭；在名额内先登记新连接，再踢旧连接（旧连接清理时不会误删新连接，退出时释放名额）。
	wc.nodeID = hello.NodeID
	old, ok := m.hub.TryRegister(hello.NodeID, nodeAuth.TokenID, rawNodeToken, wc)
	if !ok {
		m.sendReject(wc, hello.NodeID, RejectTooManyConnections,
			fmt.Sprintf("节点连接数已达上限（每节点 %d / 全实例 %d），请稍后重试",
				m.hub.MaxConnsPerNode(), m.hub.MaxConnsTotal()), nil)
		wc.Close(closePolicyViolation, RejectTooManyConnections)
		return
	}
	if old != nil {
		old.Close(closeReplaced, closeReasonReplaced)
	}
	// 5) 补发该节点名下已分配的 bot：welcome.assignedBots + bot.assign/bot.config（重连全量下发）。
	owned, ownedErr := m.botsOwnedByNode(r.Context(), hello.NodeID)
	if ownedErr != nil && m.ctx != nil && m.ctx.Logger != nil {
		m.ctx.Logger.Warn("list assigned bots failed", "nodeId", hello.NodeID, "error", ownedErr)
	}
	assignedIDs := make([]string, 0, len(owned))
	for _, b := range owned {
		assignedIDs = append(assignedIDs, b.ID)
	}
	welcomeData := map[string]any{
		"protocolVersion": v2proto.ProtocolVersion,
		"heartbeatSec":    m.opts.HeartbeatSec,
		"features":        features,
		"maxFrameBytes":   v2proto.MaxFrameBytes,
		"rateLimitPerSec": m.opts.RateLimitPerSec,
		"assignedBots":    assignedIDs,
	}
	if err := m.sendEnvelope(wc, v2proto.MsgNodeWelcome, hello.NodeID, welcomeData); err != nil {
		m.finishConnection(hello.NodeID, wc, 0, "")
		return
	}
	for _, b := range owned {
		frames, ferr := m.encodeBotFrames(r.Context(), hello.NodeID, b)
		if ferr != nil {
			continue
		}
		for _, raw := range frames {
			if err := wc.Send(raw); err != nil {
				m.finishConnection(hello.NodeID, wc, 0, "")
				return
			}
		}
	}
	// 6) 重连补发离线 provider 队列（用当前连接的 token 现算密文，outbox 只存元信息）。
	if _, ferr := m.FlushProviderOutbox(r.Context(), hello.NodeID, rawNodeToken); ferr != nil && m.ctx != nil && m.ctx.Logger != nil {
		m.ctx.Logger.Warn("flush provider outbox failed", "nodeId", hello.NodeID, "error", ferr)
	}
	// 6b) M3.5：重连补发未 ack 的 turn.prompt（runtime processed_prompts 幂等去重）。
	if fctx, fcancel := dbCtx(); true {
		if res, ferr := m.FlushTurnOutbox(fctx, hello.NodeID); ferr != nil && m.ctx != nil && m.ctx.Logger != nil {
			m.ctx.Logger.Warn("flush turn outbox failed", "nodeId", hello.NodeID, "error", ferr)
		} else if ferr == nil && len(res.Pushed) > 0 && m.ctx != nil && m.ctx.Logger != nil {
			m.ctx.Logger.Info("v2 node turn outbox flushed", "nodeId", hello.NodeID, "pushed", len(res.Pushed), "queued", len(res.Queued))
		}
		fcancel()
	}
	if peer != nil {
		// M6：证书指纹入审计（只记指纹/主体，不含私钥与令牌）。
		auditCtx, auditCancel := dbCtx()
		m.recordAudit(auditCtx, hello.NodeID, "", "node.tls_identity", map[string]any{
			"certNodeId": peer.NodeID, "fingerprint": peer.Fingerprint,
			"subject": peer.Subject, "mode": m.TLSMode(),
		})
		auditCancel()
	}
	if m.ctx != nil && m.ctx.Logger != nil {
		m.ctx.Logger.Info("v2 node connected",
			"nodeId", hello.NodeID, "tokenPrefix", nodeAuth.TokenPrefix,
			"platform", truncateField(platform, 64), "version", truncateField(nodeVersion, 64),
			"features", features, "tlsMode", m.TLSMode(), "tlsPeer", peer != nil)
	}
	m.readLoop(wc, hello.NodeID)
}

func (m *Module) finishConnection(nodeID string, wc *wsConn, closeCode int, closeReason string) {
	if m.hub.RemoveIfCurrent(nodeID, wc) {
		ctx, cancel := dbCtx()
		_ = m.store.SetOnline(ctx, nodeID, false)
		cancel()
		if closeCode != 0 {
			wc.Close(closeCode, closeReason)
		} else {
			wc.Close(closePolicyViolation, closeReasonProtocolError)
		}
	}
}

func (m *Module) readLoop(wc *wsConn, nodeID string) {
	// M4.6 逐帧限流：每连接独立令牌桶，解码前计费（hello 不计入）。
	limiter := newRateLimiter(m.opts.RateLimitPerSec, nil)
	for {
		_ = wc.conn.SetReadDeadline(time.Now().Add(m.opts.HeartbeatTimeout))
		msgType, raw, err := wc.conn.ReadMessage()
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				m.finishConnection(nodeID, wc, closeHeartbeatTimeout, closeReasonHeartbeatTO)
				return
			}
			// 客户端正常关闭/被替换/连接断开：仅在仍是当前连接时标记离线。
			m.finishConnection(nodeID, wc, 0, "")
			return
		}
		if msgType != websocket.TextMessage {
			m.sendReject(wc, nodeID, "invalid_json", "binary frames are not supported", nil)
			m.finishConnection(nodeID, wc, closePolicyViolation, closeReasonProtocolError)
			return
		}
		if !limiter.allow() {
			// 超限帧不入业务处理：回 node.reject{rate_limited} + 审计（30s 去重）+ 1008 关闭。
			m.rateLimitedTotal.Add(1)
			m.sendReject(wc, nodeID, "rate_limited", "rate limit exceeded", nil)
			m.auditRateLimited(nodeID)
			m.finishConnection(nodeID, wc, closePolicyViolation, closeReasonRateLimited)
			return
		}
		env, perr := v2proto.Decode(raw)
		if perr != nil {
			m.sendReject(wc, nodeID, v2proto.ErrorCode(perr), perr.Error(), nil)
			m.finishConnection(nodeID, wc, closePolicyViolation, closeReasonProtocolError)
			return
		}
		if env.NodeID != nodeID {
			m.sendReject(wc, nodeID, "node_id_mismatch", "nodeId does not match connection", nil)
			m.finishConnection(nodeID, wc, closePolicyViolation, "node_id_mismatch")
			return
		}
		switch env.Type {
		case v2proto.MsgNodeHeartbeat:
			ctx, cancel := dbCtx()
			if err := m.store.TouchHeartbeat(ctx, nodeID); err != nil && m.ctx != nil && m.ctx.Logger != nil {
				m.ctx.Logger.Warn("v2 node heartbeat update failed", "nodeId", nodeID, "error", err)
			}
			// 心跳续租 + 回收过期租约（M3.3）。
			if err := m.renewNodeLeases(ctx, nodeID); err != nil && m.ctx != nil && m.ctx.Logger != nil {
				m.ctx.Logger.Warn("renew bot leases failed", "nodeId", nodeID, "error", err)
			}
			if _, err := m.ReclaimExpiredLeases(ctx); err != nil && m.ctx != nil && m.ctx.Logger != nil {
				m.ctx.Logger.Warn("reclaim expired bot leases failed", "error", err)
			}
			// M4.4：心跳顺带扫描过期权限请求（超时一律 deny 并回 permission.response）。
			if _, err := m.ExpireNodePermissions(ctx, time.Now().UTC()); err != nil && m.ctx != nil && m.ctx.Logger != nil {
				m.ctx.Logger.Warn("expire node permissions failed", "error", err)
			}
			cancel()
		case v2proto.MsgPing:
			data := map[string]any{}
			if nonce, ok := env.Data["nonce"]; ok && nonce != nil {
				data["nonce"] = nonce
			}
			if err := m.sendEnvelope(wc, v2proto.MsgPong, nodeID, data); err != nil {
				m.finishConnection(nodeID, wc, 0, "")
				return
			}
		case v2proto.MsgPong:
			ctx, cancel := dbCtx()
			_ = m.store.TouchHeartbeat(ctx, nodeID)
			cancel()
		case v2proto.MsgNodeHello:
			// 重复 hello：忽略（握手已完成）。
		case v2proto.MsgBotState, v2proto.MsgScheduleReport:
			// runtime 上报的 bot 运行态/本地计划仅作展示（不覆盖网关计划），此处由后续审计/展示层消费。
			if m.ctx != nil && m.ctx.Logger != nil {
				m.ctx.Logger.Debug("v2 node bot report", "nodeId", nodeID, "type", env.Type)
			}
		case v2proto.MsgTurnEvent:
			// M3.5：turn 事件（eventId 去重、同 run seq 单调、terminal 触发 turn.prompt ack）。
			ctx, cancel := dbCtx()
			if err := m.handleTurnEventFrame(ctx, nodeID, env); err != nil {
				if m.ctx != nil && m.ctx.Logger != nil {
					m.ctx.Logger.Warn("v2 turn.event rejected", "nodeId", nodeID, "error", err)
				}
				m.sendReject(wc, nodeID, "invalid_event", err.Error(), nil)
			}
			cancel()
		case v2proto.MsgSyncPush:
			// M3.5：离线 outbox 批量上送；按 eventId 去重后回 sync.ack{cursor, ackedIds}。
			ctx, cancel := dbCtx()
			ack, outcome := m.ProcessSyncPush(ctx, nodeID, env)
			cancel()
			if m.ctx != nil && m.ctx.Logger != nil {
				m.ctx.Logger.Debug("v2 sync.push processed", "nodeId", nodeID, "botId", outcome.BotID,
					"accepted", outcome.Accepted, "duplicate", outcome.Duplicate, "rejected", outcome.Rejected,
					"cursor", outcome.Cursor)
			}
			if raw, err := encodeEnvelope(ack); err == nil {
				if err := wc.Send(raw); err != nil {
					m.finishConnection(nodeID, wc, 0, "")
					return
				}
			}
		case v2proto.MsgSyncPull:
			// M4.5：按网关 botSeq 游标返回 sync.pull.result（仅 owner 且已分配该节点的 bot）。
			ctx, cancel := dbCtx()
			result := m.ProcessSyncPull(ctx, nodeID, env)
			cancel()
			if raw, err := encodeEnvelope(result); err == nil {
				if err := wc.Send(raw); err != nil {
					m.finishConnection(nodeID, wc, 0, "")
					return
				}
			}
		case v2proto.MsgPermissionResponse:
			// L9 方向：permission.response 是 gw→runtime，runtime 入站误发只审计。
			ctx, cancel := dbCtx()
			m.handlePermissionResponseFrame(ctx, nodeID, env)
			cancel()
		case v2proto.MsgWakeHistoryResponse:
			// R11：runtime 对网关任务历史查询的响应（live-only，按 requestId 唤醒等待者）。
			m.deliverWakeHistoryResponse(nodeID, env)
		case v2proto.MsgMemoryResponse:
			// R9：runtime 对网关代理记忆请求的响应（live-only，按 requestId 唤醒等待者）。
			m.deliverMemoryResponse(nodeID, env)
		case v2proto.MsgPermissionRequest:
			// L9 方向：permission.request 是 runtime→gw；落库 + 推浏览器确认（无浏览器立即 deny）。
			ctx, cancel := dbCtx()
			if err := m.handlePermissionRequestFrame(ctx, nodeID, env); err != nil {
				if m.ctx != nil && m.ctx.Logger != nil {
					m.ctx.Logger.Warn("v2 permission.request rejected", "nodeId", nodeID, "error", err)
				}
				m.sendReject(wc, nodeID, "invalid_permission_request", err.Error(), nil)
			}
			cancel()
		default:
			// 未知/后续切片帧忽略（前向兼容）。
		}
	}
}
