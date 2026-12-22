package nodes

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"

	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/config"
	commonstore "autoai/agent/internal/common/store"
	"autoai/agent/internal/common/v2proto"
)

func newEventsTestEnv(t *testing.T, nodeID, botID string) (*apiTestEnv, string) {
	t.Helper()
	e := newAPITestEnv(t)
	db := e.m.Store().db
	_, _ = db.Exec(`DELETE FROM v2_node_events; DELETE FROM v2_node_bot_cursor; DELETE FROM v2_node_sessions; DELETE FROM session_events; DELETE FROM sessions; DELETE FROM node_outbox; DELETE FROM node_audit`)
	nodeUUID, _ := e.createNode(t, e.alice, nodeID, "events-node")
	insertTestBot(t, db, botID, "node-api-alice", "Events Bot", "running", "", "")
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM bots WHERE id = $1`, botID) })
	return e, nodeUUID
}

func restartModule(t *testing.T, e *apiTestEnv) *Module {
	t.Helper()
	st := commonstore.NewFromDB(e.m.Store().db)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := NewModule(Options{Enabled: true, HeartbeatSec: 20})
	if err := m.Init(&app.AppContext{Store: st, Logger: logger, Config: config.Config{}}); err != nil {
		t.Fatalf("init restarted module: %v", err)
	}
	return m
}

func eventFields(eventID, botID, sessionID, runID, kind, typ string, seq int) turnEventFields {
	return turnEventFields{
		EventID:   eventID,
		RunID:     runID,
		Seq:       seq,
		Kind:      kind,
		Type:      typ,
		BotID:     botID,
		SessionID: sessionID,
	}
}

func countRows(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("count: %v (%s)", err, query)
	}
	return n
}

func TestV2EventsDedupAcrossRestart(t *testing.T) {
	const nodeID = "rt-e0010000e0010000"
	const botID = "bot-evt-restart"
	e, _ := newEventsTestEnv(t, nodeID, botID)
	ctx := context.Background()
	db := e.m.Store().db

	// 用快照类事件做投影断言：item.delta 自 M4.2 起是 live-only，不再落 session_events。
	f := eventFields("evt-restart-1", botID, "s-restart", "run-restart", turnEventKindSnap, "item.started", 1)
	out, err := e.m.ingestTurnEvent(ctx, nodeID, f, map[string]any{"itemId": "i1"})
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	if out.Duplicate || out.OutOfOrder || !out.Accepted || out.BotSeq != 1 {
		t.Fatalf("first outcome = %+v", out)
	}
	out2, err := e.m.ingestTurnEvent(ctx, nodeID, f, map[string]any{"itemId": "i1"})
	if err != nil || !out2.Duplicate || out2.BotSeq != 1 {
		t.Fatalf("duplicate outcome = %+v err=%v", out2, err)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM v2_node_events WHERE event_id=$1`, "evt-restart-1"); n != 1 {
		t.Fatalf("events rows = %d, want 1", n)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM session_events WHERE id=$1`, "v2:evt-restart-1"); n != 1 {
		t.Fatalf("session_events projection = %d, want 1", n)
	}

	// 模拟网关重启：新 Module 共享同一 PG，仍应识别为 duplicate 且不新增行/不消耗 bot_seq。
	restarted := restartModule(t, e)
	out3, err := restarted.ingestTurnEvent(ctx, nodeID, f, map[string]any{"itemId": "i1"})
	if err != nil || !out3.Duplicate || out3.BotSeq != 1 {
		t.Fatalf("restart duplicate = %+v err=%v", out3, err)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM v2_node_events`); n != 1 {
		t.Fatalf("events rows after restart = %d, want 1", n)
	}
	var lastSeq int64
	if err := db.QueryRow(`SELECT last_seq FROM v2_node_bot_cursor WHERE bot_id=$1`, botID).Scan(&lastSeq); err != nil || lastSeq != 1 {
		t.Fatalf("bot cursor = %d err=%v, want 1", lastSeq, err)
	}
}

func TestV2EventsSeqMonotonicFromDB(t *testing.T) {
	const nodeID = "rt-e0020000e0020000"
	const botID = "bot-evt-seq"
	e, _ := newEventsTestEnv(t, nodeID, botID)
	ctx := context.Background()
	db := e.m.Store().db

	first := eventFields("evt-seq-1", botID, "s-seq", "run-seq", turnEventKindSnap, "item.started", 1)
	if out, err := e.m.ingestTurnEvent(ctx, nodeID, first, map[string]any{"itemId": "i1"}); err != nil || !out.Accepted {
		t.Fatalf("first = %+v err=%v", out, err)
	}
	second := eventFields("evt-seq-2", botID, "s-seq", "run-seq", turnEventKindDelta, "item.delta", 2)
	if out, err := e.m.ingestTurnEvent(ctx, nodeID, second, map[string]any{"delta": "y"}); err != nil || !out.Accepted {
		t.Fatalf("second = %+v err=%v", out, err)
	}
	// 同 run 同 seq、不同 eventId → 拒绝（DB 里 MAX(seq) 判定）。
	same := eventFields("evt-seq-2b", botID, "s-seq", "run-seq", turnEventKindDelta, "item.delta", 2)
	out, err := e.m.ingestTurnEvent(ctx, nodeID, same, map[string]any{"delta": "z"})
	if err != nil || !out.OutOfOrder || out.Accepted {
		t.Fatalf("same seq outcome = %+v err=%v", out, err)
	}
	// 网关重启后，乱序判定仍来自 DB。
	restarted := restartModule(t, e)
	if out, err := restarted.ingestTurnEvent(ctx, nodeID, same, map[string]any{"delta": "z"}); err != nil || !out.OutOfOrder {
		t.Fatalf("restart same seq = %+v err=%v", out, err)
	}
	third := eventFields("evt-seq-3", botID, "s-seq", "run-seq", turnEventKindTerm, "turn.terminal", 3)
	if out, err := e.m.ingestTurnEvent(ctx, nodeID, third, map[string]any{"status": "ok"}); err != nil || !out.Accepted || out.BotSeq != 3 {
		t.Fatalf("third = %+v err=%v", out, err)
	}
	// 另一个 run 从 1 开始独立递增。
	other := eventFields("evt-seq-4", botID, "s-seq", "run-seq-2", turnEventKindDelta, "item.delta", 1)
	if out, err := e.m.ingestTurnEvent(ctx, nodeID, other, map[string]any{"delta": "w"}); err != nil || !out.Accepted || out.BotSeq != 4 {
		t.Fatalf("other run = %+v err=%v", out, err)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM v2_node_events WHERE bot_id=$1`, botID); n != 4 {
		t.Fatalf("events rows = %d, want 4", n)
	}
}

func TestV2EventsBotSeqMonotonicAndConcurrent(t *testing.T) {
	const nodeID = "rt-e0030000e0030000"
	const botID = "bot-evt-concurrent"
	e, _ := newEventsTestEnv(t, nodeID, botID)
	ctx := context.Background()
	db := e.m.Store().db

	const n = 16
	var wg sync.WaitGroup
	outcomes := make([]ingestOutcome, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			f := eventFields(
				"evt-conc-"+string(rune('a'+i)),
				botID,
				"s-conc",
				"run-conc-"+string(rune('a'+i)),
				turnEventKindDelta,
				"item.delta",
				1,
			)
			outcomes[i], errs[i] = e.m.ingestTurnEvent(ctx, nodeID, f, map[string]any{"i": i})
		}(i)
	}
	wg.Wait()
	seqs := make([]int, 0, n)
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("ingest %d: %v", i, errs[i])
		}
		if outcomes[i].Duplicate || outcomes[i].OutOfOrder || !outcomes[i].Accepted {
			t.Fatalf("outcome %d = %+v", i, outcomes[i])
		}
		seqs = append(seqs, int(outcomes[i].BotSeq))
	}
	sort.Ints(seqs)
	for i, v := range seqs {
		if v != i+1 {
			t.Fatalf("bot_seq not continuous: %v", seqs)
		}
	}
	if got := countRows(t, db, `SELECT COUNT(*) FROM v2_node_events WHERE bot_id=$1`, botID); got != n {
		t.Fatalf("events rows = %d, want %d", got, n)
	}
	var lastSeq int64
	if err := db.QueryRow(`SELECT last_seq FROM v2_node_bot_cursor WHERE bot_id=$1`, botID).Scan(&lastSeq); err != nil || lastSeq != n {
		t.Fatalf("cursor = %d err=%v, want %d", lastSeq, err, n)
	}
}

func TestV2EventsSessionBindingAndProjection(t *testing.T) {
	const nodeID = "rt-e0040000e0040000"
	const botID = "bot-evt-binding"
	e, _ := newEventsTestEnv(t, nodeID, botID)
	ctx := context.Background()
	db := e.m.Store().db

	f := eventFields("evt-bind-1", botID, "s-bind", "run-bind", turnEventKindSnap, "item.started", 1)
	if out, err := e.m.ingestTurnEvent(ctx, nodeID, f, map[string]any{"itemId": "i1"}); err != nil || !out.Accepted {
		t.Fatalf("ingest: %+v err=%v", out, err)
	}
	var owner, title, botIDCol string
	if err := db.QueryRow(`SELECT owner_user_id, title, bot_id FROM sessions WHERE id='s-bind'`).Scan(&owner, &title, &botIDCol); err != nil {
		t.Fatalf("session row: %v", err)
	}
	if owner != "node-api-alice" || botIDCol != botID || strings.TrimSpace(title) == "" {
		t.Fatalf("session = owner=%q bot=%q title=%q", owner, botIDCol, title)
	}
	var v2Owner, runtimeSession string
	if err := db.QueryRow(`SELECT owner_user_id, runtime_session_id FROM v2_node_sessions WHERE session_id='s-bind'`).Scan(&v2Owner, &runtimeSession); err != nil {
		t.Fatalf("v2 session row: %v", err)
	}
	if v2Owner != "node-api-alice" || runtimeSession != "s-bind" {
		t.Fatalf("v2 session = %q/%q", v2Owner, runtimeSession)
	}
	var payload string
	if err := db.QueryRow(`SELECT payload_json FROM session_events WHERE id='v2:evt-bind-1'`).Scan(&payload); err != nil {
		t.Fatalf("projection row: %v", err)
	}
	var projected map[string]any
	if err := json.Unmarshal([]byte(payload), &projected); err != nil {
		t.Fatalf("projection json: %v", err)
	}
	if projected["v2"] != true || projected["botId"] != botID || projected["nodeId"] != nodeID || projected["eventId"] != "evt-bind-1" || projected["sessionId"] != "s-bind" {
		t.Fatalf("projection payload = %v", projected)
	}
	if data, ok := projected["data"].(map[string]any); !ok || data["itemId"] != "i1" {
		t.Fatalf("projection data = %v", projected["data"])
	}
	// 第二条事件：同一会话只保留一行，event_count 递增。
	f2 := eventFields("evt-bind-2", botID, "s-bind", "run-bind", turnEventKindTerm, "turn.terminal", 2)
	if out, err := e.m.ingestTurnEvent(ctx, nodeID, f2, map[string]any{"status": "ok"}); err != nil || !out.Accepted {
		t.Fatalf("second ingest: %+v err=%v", out, err)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM v2_node_sessions WHERE session_id='s-bind'`); n != 1 {
		t.Fatalf("v2 sessions rows = %d", n)
	}
	var eventCount int
	if err := db.QueryRow(`SELECT event_count FROM sessions WHERE id='s-bind'`).Scan(&eventCount); err != nil || eventCount != 2 {
		t.Fatalf("event_count = %d err=%v, want 2", eventCount, err)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM session_events WHERE session_id='s-bind'`); n != 2 {
		t.Fatalf("projection rows = %d, want 2", n)
	}

	// 未传 sessionId 的 prompt 使用 bot.SessionID 并绑定会话。
	if _, err := db.Exec(`UPDATE bots SET session_id='s-bot-main' WHERE id=$1`, botID); err != nil {
		t.Fatalf("set bot session: %v", err)
	}
	if code, _, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeID+"/bots", `{"botId":"`+botID+`"}`); code != http.StatusOK {
		t.Fatalf("assign bot = %d body=%s", code, raw)
	}
	if code, _, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeID+"/prompt", `{"botId":"`+botID+`","text":"绑定会话"}`); code != http.StatusOK {
		t.Fatalf("prompt = %d body=%s", code, raw)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM sessions WHERE id='s-bot-main' AND bot_id=$1`, botID); n != 1 {
		t.Fatalf("prompt session binding rows = %d", n)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM v2_node_sessions WHERE session_id='s-bot-main'`); n != 1 {
		t.Fatalf("prompt v2 session rows = %d", n)
	}
	// sync.push 事件 payload 未带 sessionId 时回退到该节点上该 bot 的最新绑定会话。
	f3 := eventFields("evt-bind-3", botID, "", "run-bind-2", turnEventKindSnap, "item.started", 1)
	if out, err := e.m.ingestTurnEvent(ctx, nodeID, f3, map[string]any{"itemId": "i1"}); err != nil || !out.Accepted || out.SessionID != "s-bot-main" {
		t.Fatalf("fallback ingest: %+v err=%v", out, err)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM v2_node_events WHERE event_id='evt-bind-3' AND session_id='s-bot-main'`); n != 1 {
		t.Fatalf("fallback event rows = %d", n)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM session_events WHERE id='v2:evt-bind-3' AND session_id='s-bot-main'`); n != 1 {
		t.Fatalf("fallback projection rows = %d", n)
	}
}

func TestV2EventsReplayAPI(t *testing.T) {
	const nodeID = "rt-e0050000e0050000"
	const botID = "bot-evt-replay"
	e, nodeUUID := newEventsTestEnv(t, nodeID, botID)
	ctx := context.Background()

	for i := 1; i <= 3; i++ {
		kind := turnEventKindDelta
		typ := "item.delta"
		if i == 3 {
			kind = turnEventKindTerm
			typ = "turn.terminal"
		}
		f := eventFields("evt-replay-"+string(rune('0'+i)), botID, "s-replay", "run-replay", kind, typ, i)
		data := map[string]any{"i": i}
		if i == 3 {
			data = map[string]any{"status": "ok", "reason": ""}
		}
		if out, err := e.m.ingestTurnEvent(ctx, nodeID, f, data); err != nil || !out.Accepted {
			t.Fatalf("ingest %d: %+v err=%v", i, out, err)
		}
	}

	code, parsed, raw := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeUUID+"/events?botId="+botID+"&sessionId=s-replay&limit=2", "")
	if code != http.StatusOK {
		t.Fatalf("replay = %d body=%s", code, raw)
	}
	data := dataOf(t, parsed)
	items := data["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("first page items = %d", len(items))
	}
	first := items[0].(map[string]any)
	if first["eventId"] != "evt-replay-1" || int(first["botSeq"].(float64)) != 1 || first["runId"] != "run-replay" || first["kind"] != "delta" || first["type"] != "item.delta" || first["sessionId"] != "s-replay" {
		t.Fatalf("first item = %v", first)
	}
	if _, ok := first["createdAt"].(string); !ok {
		t.Fatalf("createdAt missing: %v", first)
	}
	if int(data["nextSeq"].(float64)) != 2 || data["hasMore"] != true {
		t.Fatalf("first page meta = %v", data)
	}
	if strings.Contains(raw, "nt_") || strings.Contains(raw, "nv1:") || strings.Contains(raw, "sk-") {
		t.Fatalf("replay leaks sensitive marker: %s", raw)
	}

	code, parsed, _ = e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeUUID+"/events?botId="+botID+"&afterSeq=2&limit=1", "")
	if code != http.StatusOK {
		t.Fatalf("page2 = %d", code)
	}
	data = dataOf(t, parsed)
	items = data["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["eventId"] != "evt-replay-3" || data["hasMore"] != false || int(data["nextSeq"].(float64)) != 3 {
		t.Fatalf("page2 = %v", data)
	}

	// 缺 botId/sessionId → 400；他人节点 → 404；limit 超界被截断（不报错）。
	if code, _, _ := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeUUID+"/events", ""); code != http.StatusBadRequest {
		t.Fatalf("missing filters = %d, want 400", code)
	}
	if code, _, _ := e.do(t, e.bob, http.MethodGet, "/api/runtime/nodes/"+nodeUUID+"/events?botId="+botID, ""); code != http.StatusNotFound {
		t.Fatalf("bob replay = %d, want 404", code)
	}
	if code, _, _ := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeUUID+"/events?botId="+botID+"&limit=999", ""); code != http.StatusOK {
		t.Fatalf("limit clamp = %d", code)
	}
}

func TestV2EventsTerminalAcksOutbox(t *testing.T) {
	const nodeID = "rt-e0060000e0060000"
	const botID = "bot-evt-ack"
	e, _ := newEventsTestEnv(t, nodeID, botID)
	ctx := context.Background()
	db := e.m.Store().db

	if _, err := db.Exec(`INSERT INTO node_outbox (node_id, bot_id, kind, idempotency_key, payload_json)
		VALUES ($1, $2, 'turn.prompt', 'evt:key:ack', '{"botId":"`+botID+`","text":"hi"}')`, nodeID, botID); err != nil {
		t.Fatalf("insert outbox: %v", err)
	}
	term := promptTestEnvelope(nodeID, botID, "s-ack", "evt:key:ack", "evt-ack-1", "run-ack", 1, turnEventKindTerm, "turn.terminal",
		map[string]any{"status": "ok", "reason": ""})
	if err := e.m.handleTurnEventFrame(ctx, nodeID, term); err != nil {
		t.Fatalf("terminal: %v", err)
	}
	var status string
	var ackedAt *string
	if err := db.QueryRow(`SELECT status, acked_at::text FROM node_outbox WHERE node_id=$1 AND idempotency_key='evt:key:ack'`, nodeID).Scan(&status, &ackedAt); err != nil {
		t.Fatalf("query outbox: %v", err)
	}
	if status != "acked" || ackedAt == nil {
		t.Fatalf("outbox = status=%q acked_at=%v", status, ackedAt)
	}
	// 重复 terminal 幂等：不新增事件行，outbox 仍 acked。
	if err := e.m.handleTurnEventFrame(ctx, nodeID, term); err != nil {
		t.Fatalf("duplicate terminal: %v", err)
	}
	if n := countRows(t, db, `SELECT COUNT(*) FROM v2_node_events WHERE event_id='evt-ack-1'`); n != 1 {
		t.Fatalf("terminal event rows = %d", n)
	}
}

var _ = v2proto.MsgTurnEvent
