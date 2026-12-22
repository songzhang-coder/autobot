package nodes

import (
	"errors"
	"sort"
	"sync"
	"time"
)

// ErrNodeOffline 目标节点当前没有在线连接。
var ErrNodeOffline = errors.New("node is offline")

// S10 / M5.7 连接上限默认值与拒绝码（与 node.reject 既有口径一致：code==reason）。
const (
	DefaultMaxConnsPerNode = 4
	DefaultMaxConnsTotal   = 1000
	// RejectTooManyConnections 是连接数超限的 node.reject code/reason。
	RejectTooManyConnections = "too_many_connections"
)

// Conn 是 hub 管理的连接抽象（真实实现为 wsConn；测试可注入）。
type Conn interface {
	Send(frame []byte) error
	Close(code int, reason string)
}

type hubEntry struct {
	conn    Conn
	tokenID string
	// sessionKey 是握手时由 node token 派生的 32B 会话密钥（只在内存，不落库/不写日志，断线即丢）。
	sessionKey []byte
	since      time.Time
}

// Hub 进程内节点连接表：单节点单活跃连接，新连接注册时返回旧连接由调用方踢掉。
// S10 / M5.7：同时统计每个节点的已登记连接数（含被替换后尚未退出读循环的旧连接）与实例总数，
// 超限时 TryRegister 拒绝新连接（ws.go 回 node.reject{too_many_connections} + 1008）。
type Hub struct {
	mu         sync.RWMutex
	conns      map[string]*hubEntry
	slots      map[Conn]string // 已登记未清理的连接 → nodeID（身份键，避免重复计数）
	perNode    map[string]int
	total      int
	maxPerNode int
	maxTotal   int
}

// NewHub 创建空连接表（默认上限：每节点 4 / 实例 1000）。
func NewHub() *Hub {
	return NewHubWithLimits(DefaultMaxConnsPerNode, DefaultMaxConnsTotal)
}

// NewHubWithLimits 创建带连接上限的连接表；非正数回退默认值。
func NewHubWithLimits(perNode, total int) *Hub {
	if perNode <= 0 {
		perNode = DefaultMaxConnsPerNode
	}
	if total <= 0 {
		total = DefaultMaxConnsTotal
	}
	return &Hub{
		conns:      map[string]*hubEntry{},
		slots:      map[Conn]string{},
		perNode:    map[string]int{},
		maxPerNode: perNode,
		maxTotal:   total,
	}
}

// TryRegister 在连接上限内登记（或替换）节点连接。
// 返回被替换的旧连接（无则 nil）与是否获得名额；false 表示超限（调用方回明确拒绝码并关闭）。
// 先写入新连接再返回旧连接，调用方踢旧连接时不会误删新连接。
// token 是握手拿到的原始 node token，只用于当场派生会话密钥，不保存明文。
func (h *Hub) TryRegister(nodeID, tokenID, token string, conn Conn) (Conn, bool) {
	if conn == nil {
		return nil, false
	}
	key, err := deriveNodeSessionKey(token, nodeID)
	if err != nil {
		key = nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.slots[conn]; !ok {
		if h.perNode[nodeID] >= h.maxPerNode || h.total >= h.maxTotal {
			return nil, false
		}
		h.slots[conn] = nodeID
		h.perNode[nodeID]++
		h.total++
	}
	var old Conn
	if prev, ok := h.conns[nodeID]; ok && prev.conn != nil {
		old = prev.conn
	}
	h.conns[nodeID] = &hubEntry{conn: conn, tokenID: tokenID, sessionKey: key, since: time.Now()}
	return old, true
}

// Register 是 TryRegister 的兼容封装：超限时返回 nil（不替换现有连接）。
// 需要区分拒绝的调用方（ws.go 握手）应直接用 TryRegister。
func (h *Hub) Register(nodeID, tokenID, token string, conn Conn) Conn {
	old, _ := h.TryRegister(nodeID, tokenID, token, conn)
	return old
}

// RemoveIfCurrent 仅当 conn 仍是该节点当前连接时移除并返回 true；
// 无论是否当前连接，只要 conn 已登记就释放其连接名额（被替换旧连接退出读循环时也走这里）。
func (h *Hub) RemoveIfCurrent(nodeID string, conn Conn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.releaseSlotLocked(conn)
	entry, ok := h.conns[nodeID]
	if !ok || entry.conn != conn {
		return false
	}
	delete(h.conns, nodeID)
	return true
}

func (h *Hub) releaseSlotLocked(conn Conn) {
	owner, ok := h.slots[conn]
	if !ok {
		return
	}
	delete(h.slots, conn)
	if h.perNode[owner] > 1 {
		h.perNode[owner]--
	} else {
		delete(h.perNode, owner)
	}
	if h.total > 0 {
		h.total--
	}
}

// ActiveConns 返回某节点当前已登记连接数（含被替换但尚未退出的旧连接）。
func (h *Hub) ActiveConns(nodeID string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.perNode[nodeID]
}

// TotalConns 返回实例当前已登记连接总数。
func (h *Hub) TotalConns() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.total
}

// MaxConnsPerNode / MaxConnsTotal 返回生效的连接上限（诊断用）。
func (h *Hub) MaxConnsPerNode() int { return h.maxPerNode }
func (h *Hub) MaxConnsTotal() int   { return h.maxTotal }

// Send 向在线节点发送一帧；节点不在线返回 ErrNodeOffline。
func (h *Hub) Send(nodeID string, frame []byte) error {
	h.mu.RLock()
	entry, ok := h.conns[nodeID]
	h.mu.RUnlock()
	if !ok || entry.conn == nil {
		return ErrNodeOffline
	}
	return entry.conn.Send(frame)
}

// Kick 关闭节点当前连接（close code/reason 由调用方定）；不在线返回 false。
func (h *Hub) Kick(nodeID string, code int, reason string) bool {
	h.mu.RLock()
	entry, ok := h.conns[nodeID]
	h.mu.RUnlock()
	if !ok || entry.conn == nil {
		return false
	}
	entry.conn.Close(code, reason)
	return true
}

// KickToken 仅当节点当前连接使用的正是 tokenID 时踢掉（吊销/轮换用）。
func (h *Hub) KickToken(nodeID, tokenID string, code int, reason string) bool {
	h.mu.RLock()
	entry, ok := h.conns[nodeID]
	h.mu.RUnlock()
	if !ok || entry.conn == nil || entry.tokenID != tokenID {
		return false
	}
	entry.conn.Close(code, reason)
	return true
}

// SessionKey 返回当前连接的会话密钥副本（离线/未派生返回 nil,false）。
func (h *Hub) SessionKey(nodeID string) ([]byte, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	entry, ok := h.conns[nodeID]
	if !ok || entry.conn == nil || len(entry.sessionKey) != 32 {
		return nil, false
	}
	key := make([]byte, len(entry.sessionKey))
	copy(key, entry.sessionKey)
	return key, true
}

// Online 节点当前是否有连接。
func (h *Hub) Online(nodeID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	entry, ok := h.conns[nodeID]
	return ok && entry.conn != nil
}

// ActiveToken 节点当前连接使用的 token id（不在线返回空串）。
func (h *Hub) ActiveToken(nodeID string) string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if entry, ok := h.conns[nodeID]; ok {
		return entry.tokenID
	}
	return ""
}

// OnlineNodes 返回当前在线节点（按 nodeId 排序，便于测试与诊断）。
func (h *Hub) OnlineNodes() []string {
	h.mu.RLock()
	out := make([]string, 0, len(h.conns))
	for id := range h.conns {
		out = append(out, id)
	}
	h.mu.RUnlock()
	sort.Strings(out)
	return out
}
