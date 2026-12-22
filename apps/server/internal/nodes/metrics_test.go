package nodes

import (
	"context"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"autoai/agent/internal/common/v2proto"

	"github.com/gorilla/websocket"
)

// resetMetricsTables 清空 /metrics 依赖的业务表（同包测试共库，前后都清）。
func resetMetricsTables(t *testing.T, m *Module) {
	t.Helper()
	db := m.Store().db
	stmt := `DELETE FROM v2_node_events; DELETE FROM node_outbox;
		DELETE FROM v2_node_permission_requests; DELETE FROM v2_channel_messages`
	if _, err := db.Exec(stmt); err != nil {
		t.Fatalf("reset metrics tables: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec(stmt) })
}

// metricSampleValue 取指定样本序列（含标签前缀，如 `autobot_v2_node_connections{platform="linux-x64"}`）的数值。
func metricSampleValue(t *testing.T, text, sample string) float64 {
	t.Helper()
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, sample+" ") {
			raw := strings.TrimSpace(strings.TrimPrefix(line, sample+" "))
			v, err := strconv.ParseFloat(raw, 64)
			if err != nil {
				t.Fatalf("parse sample %q value %q: %v", sample, raw, err)
			}
			return v
		}
	}
	t.Fatalf("sample %q not found in metrics text:\n%s", sample, text)
	return 0
}

// countMetricSamples 统计某个指标名的样本行数（不含 HELP/TYPE 注释行）。
func countMetricSamples(text, name string) int {
	n := 0
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "#") && (line == name || strings.HasPrefix(line, name+"{") || strings.HasPrefix(line, name+" ")) {
			n++
		}
	}
	return n
}

func hasMetricLine(text, prefix string) bool {
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, prefix) {
			return true
		}
	}
	return false
}

func TestMetricsTextIncludesAllEightMetrics(t *testing.T) {
	e := newAPITestEnv(t)
	resetMetricsTables(t, e.m)
	db := e.m.Store().db
	const nodeID = "rt-aaaa0000bbbb1111"
	nodeUUID, _ := e.createNode(t, e.alice, nodeID, "metrics-node")
	if _, err := db.Exec(`UPDATE runtime_nodes SET platform = 'linux-x64' WHERE id = $1`, nodeUUID); err != nil {
		t.Fatalf("set platform: %v", err)
	}
	e.m.hub.Register(nodeID, "token-id", fixtureToken, &recordingConn{})
	// 一条最近事件，让 event_lag_seconds 有样本（空表时该指标按设计不输出）。
	if _, err := db.Exec(`INSERT INTO v2_node_events (event_id, bot_id, bot_seq, node_id, session_id, run_id, seq, kind, event_type, payload_json)
		VALUES ('metrics-seed', 'bot-metrics', 1, $1, 's-metrics', 'run-1', 1, 'delta', 'item.delta', '{}'::jsonb)`, nodeID); err != nil {
		t.Fatalf("seed event: %v", err)
	}

	ctx := context.Background()
	text := e.m.MetricsText(ctx)

	wantMetrics := []struct{ name, typ string }{
		{metricConnections, "gauge"},
		{metricTurnsTotal, "counter"},
		{metricEventsTotal, "counter"},
		{metricEventLagSeconds, "gauge"},
		{metricOutboxPending, "gauge"},
		{metricRateLimitedTotal, "counter"},
		{metricPermissionPending, "gauge"},
		{metricRelayPending, "gauge"},
	}
	for _, w := range wantMetrics {
		if !strings.Contains(text, "# HELP "+w.name+" ") {
			t.Fatalf("missing HELP for %s:\n%s", w.name, text)
		}
		if !strings.Contains(text, "# TYPE "+w.name+" "+w.typ+"\n") {
			t.Fatalf("missing/incorrect TYPE for %s (want %s):\n%s", w.name, w.typ, text)
		}
		// 每个指标至少有一条样本（连接数 0/1、turns_total 全 0 也算样本）。
		if got := countMetricSamples(text, w.name); got < 1 {
			t.Fatalf("metric %s has %d samples, want >= 1:\n%s", w.name, got, text)
		}
	}
	// 空表时多个指标仍输出 0 值样本，保证抓取端图表连续。
	if v := metricSampleValue(t, text, metricSampleOutboxPending("pending")); v != 0 {
		t.Fatalf("outbox pending = %v, want 0", v)
	}
	if v := metricSampleValue(t, text, metricPermissionPending); v != 0 {
		t.Fatalf("permission pending = %v, want 0", v)
	}
	if v := metricSampleValue(t, text, metricSampleRelayPending("accepted")); v != 0 {
		t.Fatalf("relay pending = %v, want 0", v)
	}
	if v := metricSampleValue(t, text, metricRateLimitedTotal); v != 0 {
		t.Fatalf("rate limited total = %v, want 0", v)
	}
}

func metricSampleOutboxPending(status string) string {
	return metricOutboxPending + `{status="` + status + `"}`
}

func metricSampleRelayPending(status string) string {
	return metricRelayPending + `{status="` + status + `"}`
}

func TestMetricsConnectionsFollowOnlineState(t *testing.T) {
	e := newAPITestEnv(t)
	resetMetricsTables(t, e.m)
	db := e.m.Store().db
	const nodeID = "rt-bbbb1111cccc2222"
	nodeUUID, _ := e.createNode(t, e.alice, nodeID, "conn-node")
	if _, err := db.Exec(`UPDATE runtime_nodes SET platform = 'linux-x64' WHERE id = $1`, nodeUUID); err != nil {
		t.Fatalf("set platform: %v", err)
	}
	sample := metricConnections + `{platform="linux-x64"}`
	ctx := context.Background()

	// 未连接 → 0。
	if v := metricSampleValue(t, e.m.MetricsText(ctx), sample); v != 0 {
		t.Fatalf("connections before register = %v, want 0", v)
	}
	// 连接登记 → 1。
	conn := &recordingConn{}
	e.m.hub.Register(nodeID, "token-id", fixtureToken, conn)
	if v := metricSampleValue(t, e.m.MetricsText(ctx), sample); v != 1 {
		t.Fatalf("connections after register = %v, want 1", v)
	}
	// 断线移除 → 0。
	if !e.m.hub.RemoveIfCurrent(nodeID, conn) {
		t.Fatal("RemoveIfCurrent = false, want true")
	}
	if v := metricSampleValue(t, e.m.MetricsText(ctx), sample); v != 0 {
		t.Fatalf("connections after remove = %v, want 0", v)
	}

	// 两个不同 platform 各一条：新增第二个节点（darwin-arm64）并连接。
	const node2ID = "rt-cccc2222dddd3333"
	node2UUID, _ := e.createNode(t, e.alice, node2ID, "conn-node-2")
	if _, err := db.Exec(`UPDATE runtime_nodes SET platform = 'darwin-arm64' WHERE id = $1`, node2UUID); err != nil {
		t.Fatalf("set platform 2: %v", err)
	}
	e.m.hub.Register(node2ID, "token-id", fixtureToken, &recordingConn{})
	text := e.m.MetricsText(ctx)
	if v := metricSampleValue(t, text, metricConnections+`{platform="darwin-arm64"}`); v != 1 {
		t.Fatalf("darwin connections = %v, want 1", v)
	}
	if v := metricSampleValue(t, text, sample); v != 0 {
		t.Fatalf("linux connections = %v, want 0", v)
	}
}

func TestMetricsEventsAndTurnsCountsWithEnumFolding(t *testing.T) {
	e := newAPITestEnv(t)
	resetMetricsTables(t, e.m)
	db := e.m.Store().db
	const nodeID = "rt-dddd3333eeee4444"
	_, _ = e.createNode(t, e.alice, nodeID, "events-node")
	ctx := context.Background()

	insertEvent := func(eventID, botID, kind, typ, status string, seq int) {
		t.Helper()
		payload := `{}`
		if status != "" {
			payload = `{"eventId":"` + eventID + `","data":{"status":"` + status + `"}}`
		}
		if _, err := db.ExecContext(ctx, `
			INSERT INTO v2_node_events (event_id, bot_id, bot_seq, node_id, session_id, run_id, seq, kind, event_type, payload_json)
			VALUES ($1, $2, $3, $4, 's-metrics', 'run-1', $3, $5, $6, $7::jsonb)`,
			eventID, botID, seq, nodeID, kind, typ, payload); err != nil {
			t.Fatalf("insert event %s: %v", eventID, err)
		}
	}
	// 2 个 ok、1 个 failed、1 个未知 status（折叠 other）。
	insertEvent("e-ok-1", "bot-metrics", "terminal", "turn.terminal", "ok", 1)
	insertEvent("e-ok-2", "bot-metrics", "terminal", "turn.terminal", "ok", 2)
	insertEvent("e-fail-1", "bot-metrics", "terminal", "turn.terminal", "failed", 3)
	insertEvent("e-weird-1", "bot-metrics", "terminal", "turn.terminal", "weird-status", 4)
	// delta 事件 3 条 + 未知 kind/type 各 1 条（折叠 other）。
	insertEvent("e-d-1", "bot-metrics", "delta", "item.delta", "", 5)
	insertEvent("e-d-2", "bot-metrics", "delta", "item.delta", "", 6)
	insertEvent("e-d-3", "bot-metrics", "delta", "item.delta", "", 7)
	insertEvent("e-u-1", "bot-metrics", "tick", "bot.beat", "", 8)

	text := e.m.MetricsText(ctx)
	if v := metricSampleValue(t, text, metricTurnsTotal+`{status="ok"}`); v != 2 {
		t.Fatalf("turns ok = %v, want 2", v)
	}
	if v := metricSampleValue(t, text, metricTurnsTotal+`{status="failed"}`); v != 1 {
		t.Fatalf("turns failed = %v, want 1", v)
	}
	if v := metricSampleValue(t, text, metricTurnsTotal+`{status="other"}`); v != 1 {
		t.Fatalf("turns other = %v, want 1 (folded)", v)
	}
	if v := metricSampleValue(t, text, metricTurnsTotal+`{status="cancelled"}`); v != 0 {
		t.Fatalf("turns cancelled = %v, want 0", v)
	}
	if v := metricSampleValue(t, text, metricEventsTotal+`{kind="delta",type="item.delta"}`); v != 3 {
		t.Fatalf("events delta/item.delta = %v, want 3", v)
	}
	if v := metricSampleValue(t, text, metricEventsTotal+`{kind="terminal",type="turn.terminal"}`); v != 4 {
		t.Fatalf("events terminal/turn.terminal = %v, want 4", v)
	}
	if v := metricSampleValue(t, text, metricEventsTotal+`{kind="other",type="other"}`); v != 1 {
		t.Fatalf("events folded other = %v, want 1", v)
	}
}

func TestMetricsEventLagTopNAndRecentWindow(t *testing.T) {
	e := newAPITestEnv(t)
	resetMetricsTables(t, e.m)
	db := e.m.Store().db
	ctx := context.Background()

	// 25 个 bot，最近 1..25 分钟各一条事件；再插一个 48h 前的旧 bot（超出 24h 窗口应被排除）。
	if _, err := db.ExecContext(ctx, `
		INSERT INTO v2_node_events (event_id, bot_id, bot_seq, node_id, session_id, run_id, seq, kind, event_type, payload_json, created_at)
		SELECT 'lag-' || i, 'bot-lag-' || i, i, 'rt-lag', 's-lag', 'run-lag', i, 'delta', 'item.delta', '{}'::jsonb,
		       NOW() - (i || ' minutes')::interval
		FROM generate_series(1, 25) AS i`); err != nil {
		t.Fatalf("insert lag events: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO v2_node_events (event_id, bot_id, bot_seq, node_id, session_id, run_id, seq, kind, event_type, payload_json, created_at)
		VALUES ('lag-old', 'bot-lag-old', 1, 'rt-lag', 's-lag', 'run-lag', 1, 'delta', 'item.delta', '{}'::jsonb, NOW() - INTERVAL '48 hours')`); err != nil {
		t.Fatalf("insert old lag event: %v", err)
	}

	text := e.m.MetricsText(ctx)
	if got := countMetricSamples(text, metricEventLagSeconds); got != metricsEventLagMaxBots {
		t.Fatalf("event_lag samples = %d, want top-%d", got, metricsEventLagMaxBots)
	}
	if hasMetricLine(text, metricEventLagSeconds+`{bot_id="bot-lag-old"}`) {
		t.Fatal("48h 前的事件不应出现在 event_lag（24h 窗口）")
	}
	if !hasMetricLine(text, metricEventLagSeconds+`{bot_id="bot-lag-1"}`) {
		t.Fatal("最近 1 分钟的 bot 应在 event_lag 中")
	}
	if hasMetricLine(text, metricEventLagSeconds+`{bot_id="bot-lag-21"}`) {
		t.Fatal("第 21 近的 bot 应被 top-20 截断")
	}
	lag := metricSampleValue(t, text, metricEventLagSeconds+`{bot_id="bot-lag-1"}`)
	if lag < 30 || lag > 180 {
		t.Fatalf("bot-lag-1 lag = %v, want ~60s", lag)
	}
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, metricEventLagSeconds+`{`) {
			continue
		}
		raw := line[strings.LastIndexByte(line, ' ')+1:]
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || v < 0 {
			t.Fatalf("event_lag 样本必须非负可解析: %q", line)
		}
	}
}

func TestMetricsOutboxPermissionAndRelayPending(t *testing.T) {
	e := newAPITestEnv(t)
	resetMetricsTables(t, e.m)
	db := e.m.Store().db
	ctx := context.Background()

	if _, err := db.ExecContext(ctx, `
		INSERT INTO node_outbox (node_id, bot_id, kind, seq, idempotency_key, payload_json, status, delivered_at)
		VALUES ('rt-ob','bot-ob','turn.prompt',1,'k1','{}','pending',NULL),
		       ('rt-ob','bot-ob','turn.prompt',2,'k2','{}','pending',NULL),
		       ('rt-ob','bot-ob','turn.prompt',3,'k3','{}','delivered',NOW()),
		       ('rt-ob','bot-ob','turn.prompt',4,'k4','{}','acked',NOW())`); err != nil {
		t.Fatalf("insert outbox: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO v2_node_permission_requests (request_id, node_id, bot_id, tool, expires_at, status)
		VALUES ('pr-1','rt-ob','bot-ob','exec',NOW() + INTERVAL '5 minutes','pending'),
		       ('pr-2','rt-ob','bot-ob','exec',NOW() + INTERVAL '5 minutes','pending'),
		       ('pr-3','rt-ob','bot-ob','exec',NOW() + INTERVAL '5 minutes','allowed')`); err != nil {
		t.Fatalf("insert permission requests: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
		INSERT INTO v2_channel_messages (channel_message_id, channel_type, bot_id, session_id, node_id, idempotency_key, direction, text, status)
		VALUES ('c-1','wecom','bot-ob','s-1','rt-ob','k-1','in','a','accepted'),
		       ('c-2','wecom','bot-ob','s-1','rt-ob','k-2','in','b','accepted'),
		       ('c-3','wecom','bot-ob','s-1','rt-ob','k-3','in','c','accepted'),
		       ('c-4','wecom','bot-ob','s-1','rt-ob','k-4','in','d','replied'),
		       ('c-out:1','wecom','bot-ob','s-1','rt-ob','k-out:1','out','e','accepted')`); err != nil {
		t.Fatalf("insert channel messages: %v", err)
	}

	text := e.m.MetricsText(ctx)
	if v := metricSampleValue(t, text, metricSampleOutboxPending("pending")); v != 2 {
		t.Fatalf("outbox pending = %v, want 2", v)
	}
	if v := metricSampleValue(t, text, metricSampleOutboxPending("delivered")); v != 1 {
		t.Fatalf("outbox delivered = %v, want 1", v)
	}
	if v := metricSampleValue(t, text, metricPermissionPending); v != 2 {
		t.Fatalf("permission pending = %v, want 2", v)
	}
	if v := metricSampleValue(t, text, metricSampleRelayPending("accepted")); v != 3 {
		t.Fatalf("relay pending = %v, want 3 (out 方向不计)", v)
	}
}

// TestMetricsRateLimitedTotalFromWSReadLoop 校验逐帧限流拒绝会计入 rate_limited_total 指标。
func TestMetricsRateLimitedTotalFromWSReadLoop(t *testing.T) {
	e := newWSTestEnv(t, Options{Enabled: true, HeartbeatSec: 20, RateLimitPerSec: 5})
	resetMetricsTables(t, e.m)
	ctx := context.Background()

	conn, resp, err := e.dial(e.token)
	if err != nil {
		t.Fatalf("dial: %v (resp=%v)", err, resp)
	}
	defer conn.Close()
	writeFrame(t, conn, helloEnvelope(e.nodeID, defaultHelloData()))
	if welcome := readFrame(t, conn, 2*time.Second); welcome.Type != v2proto.MsgNodeWelcome {
		t.Fatalf("type = %s, want node.welcome", welcome.Type)
	}
	// 容量 10：突发 30 帧必然超限并被 1008 关闭。
	for i := 0; i < 30; i++ {
		raw, encErr := v2proto.Encode(&v2proto.Envelope{
			V:      v2proto.ProtocolVersion,
			Type:   v2proto.MsgPing,
			ID:     "ping-metrics-rate",
			TS:     time.Now().UTC().Format(time.RFC3339),
			NodeID: e.nodeID,
			Data:   map[string]any{"nonce": i},
		})
		if encErr != nil {
			t.Fatalf("encode ping: %v", encErr)
		}
		if werr := conn.WriteMessage(websocket.TextMessage, raw); werr != nil {
			break
		}
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		if _, _, rerr := conn.ReadMessage(); rerr != nil {
			break
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for e.m.rateLimitedTotal.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if got := e.m.rateLimitedTotal.Load(); got < 1 {
		t.Fatalf("rateLimitedTotal = %d, want >= 1", got)
	}
	text := e.m.MetricsText(ctx)
	if v := metricSampleValue(t, text, metricRateLimitedTotal); v < 1 {
		t.Fatalf("rate_limited_total sample = %v, want >= 1", v)
	}
}

func TestMetricsTextNilModuleAndHelpers(t *testing.T) {
	var nilModule *Module
	if got := nilModule.MetricsText(context.Background()); got != "" {
		t.Fatalf("nil module metrics = %q, want empty", got)
	}
	if nilModule.metricsDB() != nil {
		t.Fatal("nil module metricsDB != nil")
	}

	cases := []struct{ in, want string }{
		{`plain`, `plain`},
		{`a"b`, `a\"b`},
		{`a\b`, `a\\b`},
		{"a\nb", `a\nb`},
	}
	for _, c := range cases {
		if got := escapeMetricLabelValue(c.in); got != c.want {
			t.Fatalf("escape(%q) = %q, want %q", c.in, got, c.want)
		}
	}

	valueCases := []struct {
		in   float64
		want string
	}{
		{0, "0"},
		{3, "3"},
		{3.5, "3.500"},
		{0.25, "0.250"},
		{math.NaN(), "0"},
		{math.Inf(1), "0"},
		{math.Inf(-1), "0"},
	}
	for _, c := range valueCases {
		if got := formatMetricValue(c.in); got != c.want {
			t.Fatalf("formatMetricValue(%v) = %q, want %q", c.in, got, c.want)
		}
	}

	if got := normalizeMetricEnum(" delta ", knownEventKinds); got != "delta" {
		t.Fatalf("normalize known = %q, want delta", got)
	}
	if got := normalizeMetricEnum("boom", knownEventKinds); got != "other" {
		t.Fatalf("normalize unknown = %q, want other", got)
	}
}

// TestMetricsTextNoDB 校验 store 缺失时渲染不 panic（网关无 DB 兜底场景）。
func TestMetricsTextNoDB(t *testing.T) {
	m := &Module{}
	text := m.MetricsText(context.Background())
	if !strings.Contains(text, "# TYPE "+metricRateLimitedTotal+" counter") {
		t.Fatalf("无 DB 时仍应输出进程内指标:\n%s", text)
	}
	if countMetricSamples(text, metricConnections) != 0 {
		t.Fatal("无 DB 时 connections 不应有样本")
	}
}
