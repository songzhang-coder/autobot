package nodes

import (
	"sync"
	"time"
)

const (
	// rateLimiterMinCapacity 是令牌桶最小容量（低阈值下仍允许小突发）。
	rateLimiterMinCapacity = 10
	// rateLimitAuditWindow 是 node.rate_limited 审计去重窗口。
	rateLimitAuditWindow = 30 * time.Second
)

// rateLimiter 是每连接令牌桶：容量 max(ratePerSec, 10)，按 ratePerSec/秒补充。
// 时钟可注入，便于测试不依赖真实时间。
type rateLimiter struct {
	rate     float64
	capacity float64
	tokens   float64
	last     time.Time
	now      func() time.Time
}

// newRateLimiter 构造令牌桶；ratePerSec <= 0 时回退默认速率。
func newRateLimiter(ratePerSec int, now func() time.Time) *rateLimiter {
	if ratePerSec <= 0 {
		ratePerSec = defaultRateLimitPerSec
	}
	if now == nil {
		now = time.Now
	}
	capacity := float64(ratePerSec)
	if capacity < rateLimiterMinCapacity {
		capacity = rateLimiterMinCapacity
	}
	return &rateLimiter{
		rate:     float64(ratePerSec),
		capacity: capacity,
		tokens:   capacity,
		last:     now(),
		now:      now,
	}
}

// allow 按经过时间补充令牌后尝试消费一帧；桶空返回 false。
func (r *rateLimiter) allow() bool {
	now := r.now()
	if now.After(r.last) {
		r.tokens += now.Sub(r.last).Seconds() * r.rate
		if r.tokens > r.capacity {
			r.tokens = r.capacity
		}
		r.last = now
	}
	if r.tokens < 1 {
		return false
	}
	r.tokens--
	return true
}

// rateLimitAuditState 记录某节点最近一次 node.rate_limited 审计时间（30s 去重防刷）。
type rateLimitAuditState struct {
	mu   sync.Mutex
	last map[string]time.Time
}

// auditRateLimited 写 node.rate_limited 审计（每节点 30s 最多一条，detail 只含 nodeId+count）。
func (m *Module) auditRateLimited(nodeID string) {
	now := time.Now()
	m.rateAudit.mu.Lock()
	if m.rateAudit.last == nil {
		m.rateAudit.last = map[string]time.Time{}
	}
	if last, ok := m.rateAudit.last[nodeID]; ok && now.Sub(last) < rateLimitAuditWindow {
		m.rateAudit.mu.Unlock()
		return
	}
	m.rateAudit.last[nodeID] = now
	m.rateAudit.mu.Unlock()

	ctx, cancel := dbCtx()
	defer cancel()
	m.recordAudit(ctx, nodeID, m.nodeOwner(ctx, nodeID), "node.rate_limited", map[string]any{
		"nodeId": nodeID,
		"count":  1,
	})
}
