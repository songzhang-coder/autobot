package nodes

import (
	"context"
	"math"
	"time"
)

// SweepProviderKeyExpiry 扫描即将到期（ProviderKeyExpiryWarnDays 天内）或已过期的模型凭据，
// 为每个节点写一条 node_audit{event_type:"provider.expiring"}（M5.4 / S6 到期告警）。
//   - detail 只含元信息 providerId/keyVersion/keyExpiresAt/daysLeft，不含明文/密文；
//   - 同一 (node, providerId, keyExpiresAt) 只写一次，避免定时扫描重复刷屏；
//   - 返回本次新增的审计条数（0 表示没有需要新告警的凭据）。
func (m *Module) SweepProviderKeyExpiry(ctx context.Context, now time.Time) int {
	if m == nil || m.store == nil || m.store.db == nil {
		return 0
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if now.IsZero() {
		now = time.Now()
	}
	now = now.UTC()
	threshold := now.Add(time.Duration(ProviderKeyExpiryWarnDays) * 24 * time.Hour)

	type expiringProvider struct {
		id        string
		keyVer    int64
		expiresAt time.Time
	}
	rows, err := m.store.db.QueryContext(ctx, `
		SELECT id, key_version, key_expires_at
		FROM llm_providers
		WHERE key_expires_at IS NOT NULL AND key_expires_at < $1
		ORDER BY id ASC`, threshold)
	if err != nil {
		if m.ctx != nil && m.ctx.Logger != nil {
			m.ctx.Logger.Warn("sweep provider key expiry failed", "error", err)
		}
		return 0
	}
	expiring := make([]expiringProvider, 0)
	for rows.Next() {
		var p expiringProvider
		if err := rows.Scan(&p.id, &p.keyVer, &p.expiresAt); err != nil {
			rows.Close()
			return 0
		}
		expiring = append(expiring, p)
	}
	rows.Close()
	if len(expiring) == 0 {
		return 0
	}

	nodeIDs := make([]string, 0)
	nodeRows, err := m.store.db.QueryContext(ctx, `SELECT node_id FROM runtime_nodes ORDER BY node_id ASC`)
	if err != nil {
		if m.ctx != nil && m.ctx.Logger != nil {
			m.ctx.Logger.Warn("sweep provider key expiry: list nodes failed", "error", err)
		}
		return 0
	}
	for nodeRows.Next() {
		var nodeID string
		if err := nodeRows.Scan(&nodeID); err != nil {
			nodeRows.Close()
			return 0
		}
		nodeIDs = append(nodeIDs, nodeID)
	}
	nodeRows.Close()

	written := 0
	for _, p := range expiring {
		expiresText := p.expiresAt.UTC().Format(time.RFC3339)
		daysLeft := int(math.Ceil(p.expiresAt.Sub(now).Hours() / 24))
		for _, nodeID := range nodeIDs {
			// node_audit.detail 是 text 列（历史行也可能是非 JSON），这里用 LIKE 匹配 JSON 片段，
			// 避免 detail::jsonb 在历史非 JSON 行上抛错；结尾引号保证 providerId 精确匹配。
			var exists bool
			if err := m.store.db.QueryRowContext(ctx, `
				SELECT EXISTS (
					SELECT 1 FROM node_audit
					WHERE node_id = $1 AND event_type = 'provider.expiring'
					  AND detail LIKE '%"providerId":"' || $2 || '"%'
					  AND detail LIKE '%"keyExpiresAt":"' || $3 || '"%'
				)`, nodeID, p.id, expiresText).Scan(&exists); err != nil {
				if m.ctx != nil && m.ctx.Logger != nil {
					m.ctx.Logger.Warn("sweep provider key expiry: dedupe query failed", "error", err, "node", nodeID, "provider", p.id)
				}
				continue
			}
			if exists {
				continue
			}
			m.recordAudit(ctx, nodeID, m.nodeOwner(ctx, nodeID), "provider.expiring", map[string]any{
				"providerId":   p.id,
				"keyVersion":   p.keyVer,
				"keyExpiresAt": expiresText,
				"daysLeft":     daysLeft,
			})
			written++
		}
	}
	return written
}

// runProviderKeyExpirySweep 定期执行到期告警扫描（默认 1h 一次）。
func (m *Module) runProviderKeyExpirySweep(ctx context.Context) {
	defer m.backgroundWg.Done()
	ticker := time.NewTicker(time.Duration(m.opts.ProviderKeySweepSec) * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runCtx, cancel := dbCtx()
			written := m.SweepProviderKeyExpiry(runCtx, time.Now().UTC())
			cancel()
			if written > 0 && m.ctx != nil && m.ctx.Logger != nil {
				m.ctx.Logger.Info("provider key expiry audited", "rows", written)
			}
		}
	}
}
