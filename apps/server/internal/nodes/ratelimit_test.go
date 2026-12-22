package nodes

import (
	"context"
	"strings"
	"testing"
	"time"

	"autoai/agent/internal/common/v2proto"

	"github.com/gorilla/websocket"
)

// TestRateLimiterTokenBucket 校验每连接令牌桶：50/s 下前 50 帧放行、第 51 帧拒绝，
// 1 秒后恢复；阈值低于 10 时容量仍为 10；不同连接互不影响。
func TestRateLimiterTokenBucket(t *testing.T) {
	now := time.Unix(1700000000, 0)
	clock := func() time.Time { return now }

	rl := newRateLimiter(50, clock)
	for i := 1; i <= 50; i++ {
		if !rl.allow() {
			t.Fatalf("frame %d of 50 rejected, want allowed", i)
		}
	}
	if rl.allow() {
		t.Fatal("51st frame allowed, want rejected")
	}
	// 500ms 后按速率补充 25 个令牌 → 放行；再发 24 帧后桶空，下一帧仍拒绝。
	now = now.Add(500 * time.Millisecond)
	if !rl.allow() {
		t.Fatal("frame after 500ms rejected, want allowed (25 tokens refilled)")
	}
	for i := 0; i < 24; i++ {
		if !rl.allow() {
			t.Fatalf("refilled frame %d of 24 rejected, want allowed", i+1)
		}
	}
	if rl.allow() {
		t.Fatal("bucket not empty after 25 refilled frames, want rejected")
	}
	// 1 秒后恢复满容量（不超过 max(rate,10)）。
	now = now.Add(1 * time.Second)
	if !rl.allow() {
		t.Fatal("frame after 1s rejected, want allowed")
	}

	// 低阈值：容量取 max(rate, 10)。
	low := newRateLimiter(5, clock)
	for i := 1; i <= 10; i++ {
		if !low.allow() {
			t.Fatalf("low-rate frame %d of 10 rejected, want allowed", i)
		}
	}
	if low.allow() {
		t.Fatal("low-rate 11th frame allowed, want rejected")
	}

	// 连接隔离：另一个桶不受第一个桶影响。
	other := newRateLimiter(50, clock)
	if !other.allow() {
		t.Fatal("independent limiter rejected first frame")
	}
}

// TestReadLoopClosesOnRateLimit 校验读循环逐帧计费：超限回 node.reject{code:"rate_limited",reason:"rate_limited"}、
// 以 1008 关闭连接，并只写一条 node.rate_limited 审计（30s 去重）。
func TestReadLoopClosesOnRateLimit(t *testing.T) {
	e := newWSTestEnv(t, Options{Enabled: true, HeartbeatSec: 20, RateLimitPerSec: 5})
	ctx := context.Background()
	// 先清掉该节点的历史审计行（其他测试可能留下同名事件），再建连触发新的限流审计。
	if _, err := e.m.store.db.ExecContext(ctx, `DELETE FROM node_audit WHERE node_id = $1`, e.nodeID); err != nil {
		t.Fatalf("reset audit: %v", err)
	}
	conn, resp, err := e.dial(e.token)
	if err != nil {
		t.Fatalf("dial: %v (resp=%v)", err, resp)
	}
	defer conn.Close()

	writeFrame(t, conn, helloEnvelope(e.nodeID, defaultHelloData()))
	if welcome := readFrame(t, conn, 2*time.Second); welcome.Type != v2proto.MsgNodeWelcome {
		t.Fatalf("type = %s, want node.welcome", welcome.Type)
	}

	// 容量 10（max(5,10)）：突发 30 帧必然超限。
	for i := 0; i < 30; i++ {
		raw, encErr := v2proto.Encode(&v2proto.Envelope{
			V:      v2proto.ProtocolVersion,
			Type:   v2proto.MsgPing,
			ID:     "ping-rate",
			TS:     time.Now().UTC().Format(time.RFC3339),
			NodeID: e.nodeID,
			Data:   map[string]any{"nonce": i},
		})
		if encErr != nil {
			t.Fatalf("encode ping: %v", encErr)
		}
		if werr := conn.WriteMessage(1, raw); werr != nil {
			break
		}
	}

	rejected := false
	var closeErr *websocket.CloseError
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		_, raw, rerr := conn.ReadMessage()
		if rerr != nil {
			_ = asCloseError(rerr, &closeErr)
			break
		}
		env, derr := v2proto.Decode(raw)
		if derr != nil {
			continue
		}
		if env.Type == v2proto.MsgNodeReject {
			code, _ := env.Data["code"].(string)
			reason, _ := env.Data["reason"].(string)
			if code == "rate_limited" && reason == "rate_limited" {
				rejected = true
			}
		}
	}
	if !rejected {
		t.Fatal("no node.reject with code/reason=rate_limited observed")
	}
	if closeErr == nil || closeErr.Code != 1008 {
		t.Fatalf("close code = %+v, want 1008", closeErr)
	}

	var audits int
	if err := e.m.store.db.QueryRowContext(ctx, `
		SELECT count(*) FROM node_audit WHERE node_id = $1 AND event_type = 'node.rate_limited'`,
		e.nodeID).Scan(&audits); err != nil {
		t.Fatalf("count rate_limited audit: %v", err)
	}
	if audits != 1 {
		t.Fatalf("node.rate_limited audit rows = %d, want 1 (30s dedupe)", audits)
	}
	var detail string
	if err := e.m.store.db.QueryRowContext(ctx, `
		SELECT detail FROM node_audit WHERE node_id = $1 AND event_type = 'node.rate_limited'`,
		e.nodeID).Scan(&detail); err != nil {
		t.Fatalf("read rate_limited audit: %v", err)
	}
	if !strings.Contains(detail, `"count"`) {
		t.Fatalf("rate_limited detail = %q, want count", detail)
	}
}
