package nodes

import (
	"errors"
	"sort"
	"sync"
	"time"
)

// ErrNodeOffline 目标节点当前没有在线连接。
var ErrNodeOffline = errors.New("node is offline")

// Conn 是 hub 管理的连接抽象（真实实现为 wsConn；测试可注入）。
type Conn interface {
	Send(frame []byte) error
	Close(code int, reason string)
}

type hubEntry struct {
	conn    Conn
	tokenID string
	since   time.Time
}

// Hub 进程内节点连接表：单节点单连接，新连接注册时返回旧连接由调用方踢掉。
type Hub struct {
	mu    sync.RWMutex
	conns map[string]*hubEntry
}

// NewHub 创建空连接表。
func NewHub() *Hub {
	return &Hub{conns: map[string]*hubEntry{}}
}

// Register 登记（或替换）节点连接；返回被替换的旧连接（无则 nil）。
// 先写入新连接再返回旧连接，调用方踢旧连接时不会误删新连接。
func (h *Hub) Register(nodeID, tokenID string, conn Conn) Conn {
	h.mu.Lock()
	var old Conn
	if prev, ok := h.conns[nodeID]; ok && prev.conn != nil {
		old = prev.conn
	}
	h.conns[nodeID] = &hubEntry{conn: conn, tokenID: tokenID, since: time.Now()}
	h.mu.Unlock()
	return old
}

// RemoveIfCurrent 仅当 conn 仍是该节点当前连接时移除并返回 true。
func (h *Hub) RemoveIfCurrent(nodeID string, conn Conn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	entry, ok := h.conns[nodeID]
	if !ok || entry.conn != conn {
		return false
	}
	delete(h.conns, nodeID)
	return true
}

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
