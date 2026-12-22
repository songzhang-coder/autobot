package nodes

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// M5.2 / S5（S5-D1）：手写 Prometheus 文本，不引 prometheus/client_golang（零依赖）。
// 8 条指标名与标签基数口径见 docs/v2-ops.md §6：
//   - connections{platform}、turns_total{status}、events_total{kind,type}、
//     event_lag_seconds{bot_id}（top-N）、outbox_pending{status}、rate_limited_total、
//     permission_pending、relay_pending{status}。
const (
	metricConnections       = "autobot_v2_node_connections"
	metricTurnsTotal        = "autobot_v2_node_turns_total"
	metricEventsTotal       = "autobot_v2_node_events_total"
	metricEventLagSeconds   = "autobot_v2_node_event_lag_seconds"
	metricOutboxPending     = "autobot_v2_node_outbox_pending"
	metricRateLimitedTotal  = "autobot_v2_node_rate_limited_total"
	metricPermissionPending = "autobot_v2_node_permission_pending"
	metricRelayPending      = "autobot_v2_node_relay_pending"
)

const (
	// metricsEventLagMaxBots 是 event_lag_seconds 的 bot_id 标签基数上限（按最近事件倒序取前 N 个 bot）。
	metricsEventLagMaxBots = 20
	// metricsEventLagWindow 只统计最近 24h 内有事件的 bot，避免长期离线 bot 占满 top-N。
	metricsEventLagWindow = "24 hours"
)

// 已知标签取值白名单（未知值折叠为 other，控制基数）。
var (
	knownTurnStatuses = []string{"ok", "failed", "cancelled", "duplicate", "timeout"}
	knownEventKinds   = []string{"snapshot", "delta", "terminal"}
	knownEventTypes   = []string{"item.started", "item.delta", "item.completed", "turn.terminal"}
)

// kindType 是 events_total 的标签组合。
type kindType struct{ kind, typ string }

// canonicalEventPairs 是 runtime 实际会产生的 kind/type 组合；即使计数为 0 也输出样本，
// 保证 Prometheus 抓取序列连续（rate() 不会因首个事件才出现而断点）。
var canonicalEventPairs = []kindType{
	{"snapshot", "item.started"},
	{"snapshot", "item.completed"},
	{"delta", "item.delta"},
	{"terminal", "turn.terminal"},
}

type metricLabel struct {
	name  string
	value string
}

// MetricsText 渲染全部 8 条指标的 Prometheus 文本（Content-Type: text/plain; version=0.0.4）。
// 只读查询；单条指标查询失败时跳过该指标的样本并记 warn，不影响其它指标。
func (m *Module) MetricsText(ctx context.Context) string {
	if m == nil {
		return ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var b strings.Builder
	m.writeMetricConnections(&b, ctx)
	m.writeMetricTurns(&b, ctx)
	m.writeMetricEvents(&b, ctx)
	m.writeMetricEventLag(&b, ctx)
	m.writeMetricOutboxPending(&b, ctx)
	writeMetricHeader(&b, metricRateLimitedTotal, "counter", "被逐帧限流拒绝的帧总数（进程启动以来累计）。")
	writeMetricSample(&b, metricRateLimitedTotal, nil, float64(m.rateLimitedTotal.Load()))
	m.writeMetricPermissionPending(&b, ctx)
	m.writeMetricRelayPending(&b, ctx)
	return b.String()
}

func (m *Module) metricsDB() *sql.DB {
	if m == nil || m.store == nil {
		return nil
	}
	return m.store.db
}

func (m *Module) logMetricsError(metric string, err error) {
	if m == nil || m.ctx == nil || m.ctx.Logger == nil || err == nil {
		return
	}
	m.ctx.Logger.Warn("render v2 metrics failed", "metric", metric, "error", err)
}

func writeMetricHeader(b *strings.Builder, name, typ, help string) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s %s\n", name, help, name, typ)
}

func writeMetricSample(b *strings.Builder, name string, labels []metricLabel, value float64) {
	b.WriteString(name)
	if len(labels) > 0 {
		b.WriteByte('{')
		for i, l := range labels {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(l.name)
			b.WriteString(`="`)
			b.WriteString(escapeMetricLabelValue(l.value))
			b.WriteString(`"`)
		}
		b.WriteByte('}')
	}
	b.WriteByte(' ')
	b.WriteString(formatMetricValue(value))
	b.WriteByte('\n')
}

// escapeMetricLabelValue 按 Prometheus 文本格式转义标签值（反斜杠、双引号、换行）。
func escapeMetricLabelValue(v string) string {
	if !strings.ContainsAny(v, "\\\"\n") {
		return v
	}
	var b strings.Builder
	for _, r := range v {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func formatMetricValue(v float64) string {
	if v != v || v > 1e300 || v < -1e300 { // NaN / ±Inf 不应出现，按 0 输出保证文本可解析
		return "0"
	}
	if v == float64(int64(v)) {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'f', 3, 64)
}

func normalizeMetricEnum(v string, allowed []string) string {
	v = strings.TrimSpace(v)
	for _, a := range allowed {
		if v == a {
			return v
		}
	}
	return "other"
}

// writeMetricConnections 输出 connections{platform}：DB 中每个 platform 一条（无在线连接时为 0）。
func (m *Module) writeMetricConnections(b *strings.Builder, ctx context.Context) {
	writeMetricHeader(b, metricConnections, "gauge", "当前在线 v2 节点连接数（按 platform）。")
	db := m.metricsDB()
	if db == nil || m.hub == nil {
		return
	}
	online := map[string]bool{}
	for _, id := range m.hub.OnlineNodes() {
		online[id] = true
	}
	rows, err := db.QueryContext(ctx, `SELECT node_id, COALESCE(NULLIF(platform, ''), 'unknown') FROM runtime_nodes`)
	if err != nil {
		m.logMetricsError(metricConnections, err)
		return
	}
	defer rows.Close()
	seen := map[string]bool{}
	counts := map[string]int{}
	for rows.Next() {
		var nodeID, platform string
		if err := rows.Scan(&nodeID, &platform); err != nil {
			m.logMetricsError(metricConnections, err)
			return
		}
		seen[platform] = true
		if online[nodeID] {
			counts[platform]++
		}
	}
	if err := rows.Err(); err != nil {
		m.logMetricsError(metricConnections, err)
		return
	}
	platforms := make([]string, 0, len(seen))
	for p := range seen {
		platforms = append(platforms, p)
	}
	sort.Strings(platforms)
	for _, p := range platforms {
		writeMetricSample(b, metricConnections, []metricLabel{{"platform", p}}, float64(counts[p]))
	}
}

// writeMetricTurns 输出 turns_total{status}：v2_node_events 里 terminal/turn.terminal 事件按 status 计数。
func (m *Module) writeMetricTurns(b *strings.Builder, ctx context.Context) {
	writeMetricHeader(b, metricTurnsTotal, "counter", "已终态 turn 数（turn.terminal 事件按 status 分）。")
	db := m.metricsDB()
	if db == nil {
		return
	}
	rows, err := db.QueryContext(ctx, `
		SELECT COALESCE(payload_json->'data'->>'status', ''), COUNT(*)
		FROM v2_node_events
		WHERE kind = 'terminal' AND event_type = 'turn.terminal'
		GROUP BY 1`)
	if err != nil {
		m.logMetricsError(metricTurnsTotal, err)
		return
	}
	defer rows.Close()
	counts := map[string]int64{}
	for rows.Next() {
		var status string
		var n int64
		if err := rows.Scan(&status, &n); err != nil {
			m.logMetricsError(metricTurnsTotal, err)
			return
		}
		counts[normalizeMetricEnum(status, knownTurnStatuses)] += n
	}
	if err := rows.Err(); err != nil {
		m.logMetricsError(metricTurnsTotal, err)
		return
	}
	for _, status := range knownTurnStatuses {
		writeMetricSample(b, metricTurnsTotal, []metricLabel{{"status", status}}, float64(counts[status]))
	}
	if other := counts["other"]; other > 0 {
		writeMetricSample(b, metricTurnsTotal, []metricLabel{{"status", "other"}}, float64(other))
	}
}

// writeMetricEvents 输出 events_total{kind,type}：v2_node_events 按 kind/event_type 计数（未知值折叠为 other）。
func (m *Module) writeMetricEvents(b *strings.Builder, ctx context.Context) {
	writeMetricHeader(b, metricEventsTotal, "counter", "已持久化 turn.event 数（按 kind,type 分）。")
	db := m.metricsDB()
	if db == nil {
		return
	}
	rows, err := db.QueryContext(ctx, `
		SELECT kind, event_type, COUNT(*)
		FROM v2_node_events
		GROUP BY 1, 2
		ORDER BY 1, 2`)
	if err != nil {
		m.logMetricsError(metricEventsTotal, err)
		return
	}
	defer rows.Close()
	counts := map[kindType]int64{}
	// 先给 canonical 组合置 0：空表时仍输出连续样本。
	for _, p := range canonicalEventPairs {
		counts[p] = 0
	}
	for rows.Next() {
		var kind, typ string
		var n int64
		if err := rows.Scan(&kind, &typ, &n); err != nil {
			m.logMetricsError(metricEventsTotal, err)
			return
		}
		k := kindType{normalizeMetricEnum(kind, knownEventKinds), normalizeMetricEnum(typ, knownEventTypes)}
		counts[k] += n
	}
	if err := rows.Err(); err != nil {
		m.logMetricsError(metricEventsTotal, err)
		return
	}
	keys := make([]kindType, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].kind != keys[j].kind {
			return keys[i].kind < keys[j].kind
		}
		return keys[i].typ < keys[j].typ
	})
	for _, k := range keys {
		writeMetricSample(b, metricEventsTotal, []metricLabel{
			{"kind", k.kind},
			{"type", k.typ},
		}, float64(counts[k]))
	}
}

// writeMetricEventLag 输出 event_lag_seconds{bot_id}：最近 24h 有事件的 bot 中取最近活跃 top-N，
// 值为 now - max(created_at)（秒，3 位小数）；控制 bot_id 标签基数。
func (m *Module) writeMetricEventLag(b *strings.Builder, ctx context.Context) {
	writeMetricHeader(b, metricEventLagSeconds, "gauge",
		"最近一条 turn.event 距今秒数（仅最近 24h 有事件的 top-"+strconv.Itoa(metricsEventLagMaxBots)+" 个 bot）。")
	db := m.metricsDB()
	if db == nil {
		return
	}
	rows, err := db.QueryContext(ctx, `
		SELECT bot_id, EXTRACT(EPOCH FROM (NOW() - MAX(created_at)))::float8
		FROM v2_node_events
		WHERE created_at > NOW() - $1::interval
		GROUP BY bot_id
		ORDER BY MAX(created_at) DESC, bot_id ASC
		LIMIT $2`, metricsEventLagWindow, metricsEventLagMaxBots)
	if err != nil {
		m.logMetricsError(metricEventLagSeconds, err)
		return
	}
	defer rows.Close()
	type lagRow struct {
		botID string
		lag   float64
	}
	out := make([]lagRow, 0, metricsEventLagMaxBots)
	for rows.Next() {
		var botID string
		var lag float64
		if err := rows.Scan(&botID, &lag); err != nil {
			m.logMetricsError(metricEventLagSeconds, err)
			return
		}
		if lag < 0 {
			lag = 0
		}
		out = append(out, lagRow{botID: botID, lag: lag})
	}
	if err := rows.Err(); err != nil {
		m.logMetricsError(metricEventLagSeconds, err)
		return
	}
	for _, r := range out {
		writeMetricSample(b, metricEventLagSeconds, []metricLabel{{"bot_id", r.botID}}, r.lag)
	}
}

// writeMetricOutboxPending 输出 outbox_pending{status}：未 ack 的 node_outbox 行（pending / delivered）。
func (m *Module) writeMetricOutboxPending(b *strings.Builder, ctx context.Context) {
	writeMetricHeader(b, metricOutboxPending, "gauge", "未 ack 的 node_outbox 行数（按 status：pending/delivered）。")
	db := m.metricsDB()
	if db == nil {
		return
	}
	rows, err := db.QueryContext(ctx, `
		SELECT status, COUNT(*) FROM node_outbox
		WHERE status IN ('pending', 'delivered')
		GROUP BY status`)
	if err != nil {
		m.logMetricsError(metricOutboxPending, err)
		return
	}
	defer rows.Close()
	counts := map[string]int64{}
	for rows.Next() {
		var status string
		var n int64
		if err := rows.Scan(&status, &n); err != nil {
			m.logMetricsError(metricOutboxPending, err)
			return
		}
		counts[status] = n
	}
	if err := rows.Err(); err != nil {
		m.logMetricsError(metricOutboxPending, err)
		return
	}
	for _, status := range []string{"pending", "delivered"} {
		writeMetricSample(b, metricOutboxPending, []metricLabel{{"status", status}}, float64(counts[status]))
	}
}

// writeMetricPermissionPending 输出 permission_pending：待浏览器确认的权限请求数。
func (m *Module) writeMetricPermissionPending(b *strings.Builder, ctx context.Context) {
	writeMetricHeader(b, metricPermissionPending, "gauge", "待确认（status=pending）的权限请求数。")
	db := m.metricsDB()
	if db == nil {
		return
	}
	var n int64
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM v2_node_permission_requests WHERE status = 'pending'`).Scan(&n); err != nil {
		m.logMetricsError(metricPermissionPending, err)
		return
	}
	writeMetricSample(b, metricPermissionPending, nil, float64(n))
}

// writeMetricRelayPending 输出 relay_pending{status}：入站渠道消息中尚未终态的行（accepted）。
func (m *Module) writeMetricRelayPending(b *strings.Builder, ctx context.Context) {
	writeMetricHeader(b, metricRelayPending, "gauge", "尚未终态的入站渠道中继消息数（direction=in，按 status）。")
	db := m.metricsDB()
	if db == nil {
		return
	}
	rows, err := db.QueryContext(ctx, `
		SELECT status, COUNT(*) FROM v2_channel_messages
		WHERE direction = 'in' AND status = 'accepted'
		GROUP BY status`)
	if err != nil {
		m.logMetricsError(metricRelayPending, err)
		return
	}
	defer rows.Close()
	var accepted int64
	for rows.Next() {
		var status string
		var n int64
		if err := rows.Scan(&status, &n); err != nil {
			m.logMetricsError(metricRelayPending, err)
			return
		}
		if status == "accepted" {
			accepted = n
		}
	}
	if err := rows.Err(); err != nil {
		m.logMetricsError(metricRelayPending, err)
		return
	}
	writeMetricSample(b, metricRelayPending, []metricLabel{{"status", "accepted"}}, float64(accepted))
}
