package nodes

import (
	"context"
	"testing"
	"time"
)

// TestOutboxPruneScheduler 校验后台 outbox 清理调度：过期 acked 行与过期 provider delivered 行被删，
// 新鲜 acked 行与 pending 行保留。
func TestOutboxPruneScheduler(t *testing.T) {
	e := newWSTestEnv(t, Options{
		Enabled:             true,
		HeartbeatSec:        20,
		OutboxPruneInterval: 100 * time.Millisecond,
		OutboxRetention:     time.Hour,
	})
	ctx := context.Background()
	db := e.m.store.db
	if _, err := db.ExecContext(ctx, `DELETE FROM node_outbox WHERE node_id = $1`, e.nodeID); err != nil {
		t.Fatalf("reset outbox: %v", err)
	}

	insert := func(key, kind, status string, terminal time.Time) {
		t.Helper()
		var acked, delivered any
		switch status {
		case "acked":
			acked = terminal
		case "delivered":
			delivered = terminal
		}
		if _, err := db.ExecContext(ctx, `
			INSERT INTO node_outbox (node_id, bot_id, kind, idempotency_key, payload_json, status, created_at, delivered_at, acked_at)
			VALUES ($1, 'bot-e2e', $2, $3, '{}', $4, $5, $6, $7)`,
			e.nodeID, kind, key, status, terminal, delivered, acked); err != nil {
			t.Fatalf("insert outbox %s: %v", key, err)
		}
	}
	old := time.Now().Add(-2 * time.Hour)
	insert("old-acked", "turn.prompt", "acked", old)
	insert("fresh-acked", "turn.prompt", "acked", time.Now())
	insert("pending-row", "turn.prompt", "pending", time.Now())
	insert("old-provider", "provider.config", "delivered", old)

	if err := e.m.Start(ctx); err != nil {
		t.Fatalf("start module: %v", err)
	}
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = e.m.Stop(stopCtx)
		// 测试共用固定 nodeID：清掉本测试插入的行，避免残留 turn.prompt 被后续测试的 hello 补发。
		_, _ = db.Exec(`DELETE FROM node_outbox WHERE node_id = $1`, e.nodeID)
	})

	remaining := func() map[string]bool {
		rows, err := db.QueryContext(ctx, `SELECT idempotency_key FROM node_outbox WHERE node_id = $1`, e.nodeID)
		if err != nil {
			t.Fatalf("query outbox: %v", err)
		}
		defer rows.Close()
		out := map[string]bool{}
		for rows.Next() {
			var key string
			if err := rows.Scan(&key); err != nil {
				t.Fatalf("scan outbox: %v", err)
			}
			out[key] = true
		}
		return out
	}

	deadline := time.Now().Add(10 * time.Second)
	for {
		left := remaining()
		if !left["old-acked"] && !left["old-provider"] {
			if !left["fresh-acked"] || !left["pending-row"] {
				t.Fatalf("scheduler pruned non-terminal rows: %v", left)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("outbox prune did not remove expired rows in time: %v", left)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
