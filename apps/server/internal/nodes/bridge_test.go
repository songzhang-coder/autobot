package nodes

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/v2proto"
)

// sinkRecorder 记录 nodes 事件 sink 收到的已接受事件（模拟 channel.Manager）。
type sinkRecorder struct {
	mu     sync.Mutex
	events []NodeTurnEvent
}

func (s *sinkRecorder) PushNodeTurnEvent(ev NodeTurnEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, ev)
	return nil
}

func (s *sinkRecorder) snapshot() []NodeTurnEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]NodeTurnEvent, len(s.events))
	copy(out, s.events)
	return out
}

func TestNodeBridgeRouteSession(t *testing.T) {
	e := newAPITestEnv(t)
	db := e.m.Store().db
	const nodeID = "rt-b0010000b0010000"
	const botID = "bot-bridge-route"
	const localBotID = "bot-bridge-local"
	const lostBotID = "bot-bridge-lost"
	_, _ = db.Exec(`DELETE FROM v2_node_sessions; DELETE FROM v2_node_events; DELETE FROM v2_node_bot_cursor; DELETE FROM node_outbox; DELETE FROM node_audit`)
	_, _ = db.Exec(`DELETE FROM bots WHERE id IN ($1, $2, $3)`, botID, localBotID, lostBotID)
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM bots WHERE id IN ($1, $2, $3)`, botID, localBotID, lostBotID)
		_, _ = db.Exec(`DELETE FROM v2_node_sessions WHERE session_id LIKE 's-route-%'`)
	})
	_, _ = e.setupPromptNode(t, nodeID, botID)
	ctx := context.Background()
	owner := "node-api-alice"
	now := time.Now().UTC().Format(time.RFC3339Nano)

	// sessions.bot_id 指向已分配节点 bot → v2 路径。
	if _, err := db.Exec(`INSERT INTO sessions (id, owner_user_id, status, title, event_count, created_at, updated_at, bot_id)
		VALUES ('s-route-bind', $1, 'active', 't', 0, $2, $2, $3)`, owner, now, botID); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	route, err := e.m.RouteNodeSession(ctx, owner, "s-route-bind")
	if err != nil {
		t.Fatalf("route session.bot_id: %v", err)
	}
	if !route.Managed || route.BotID != botID || route.NodeID != nodeID {
		t.Fatalf("route session.bot_id = %+v", route)
	}

	// bots.session_id（本尊主会话）且 owner_node_id 非空 → v2 路径。
	if _, err := db.Exec(`UPDATE bots SET session_id = 's-route-main' WHERE id = $1`, botID); err != nil {
		t.Fatalf("update bot session: %v", err)
	}
	route, err = e.m.RouteNodeSession(ctx, owner, "s-route-main")
	if err != nil || !route.Managed || route.NodeID != nodeID || route.BotID != botID {
		t.Fatalf("route bots.session_id = %+v err=%v", route, err)
	}

	// 本地 bot：owner_node_id 为空且无 v2_node_sessions 绑定 → 本地路径不受影响。
	insertTestBot(t, db, localBotID, owner, "Local Bot", "running", "", "")
	if _, err := db.Exec(`UPDATE bots SET session_id = 's-route-local', owner_node_id = '' WHERE id = $1`, localBotID); err != nil {
		t.Fatalf("update local bot: %v", err)
	}
	route, err = e.m.RouteNodeSession(ctx, owner, "s-route-local")
	if err != nil || route.Managed {
		t.Fatalf("local bot route = %+v err=%v, want unmanaged", route, err)
	}

	// 曾经绑定 v2 节点（v2_node_sessions 有行）但 bot 当前未分配节点 → managed + 空 nodeId（v2_not_assigned）。
	insertTestBot(t, db, lostBotID, owner, "Lost Bot", "running", "", "")
	if _, err := db.Exec(`UPDATE bots SET owner_node_id = '' WHERE id = $1`, lostBotID); err != nil {
		t.Fatalf("update lost bot: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO v2_node_sessions (session_id, owner_user_id, bot_id, node_id, runtime_session_id, title, created_at, updated_at)
		VALUES ('s-route-lost', $1, $2, $3, 's-route-lost', 't', NOW(), NOW())`, owner, lostBotID, nodeID); err != nil {
		t.Fatalf("insert v2 session: %v", err)
	}
	route, err = e.m.RouteNodeSession(ctx, owner, "s-route-lost")
	if err != nil || !route.Managed || route.NodeID != "" || route.BotID != lostBotID {
		t.Fatalf("unassigned v2 route = %+v err=%v", route, err)
	}

	// 其他用户看不到别人的会话路由。
	route, err = e.m.RouteNodeSession(ctx, "node-api-bob", "s-route-bind")
	if err != nil || route.Managed {
		t.Fatalf("other user route = %+v err=%v, want unmanaged", route, err)
	}
}

func TestV2EventSinkAcceptedOnlyAndProjection(t *testing.T) {
	e := newAPITestEnv(t)
	db := e.m.Store().db
	const nodeID = "rt-b0020000b0020000"
	const botID = "bot-bridge-sink"
	sessionID := "s-sink-" + time.Now().UTC().Format("150405.000000")
	_, _ = db.Exec(`DELETE FROM v2_node_events; DELETE FROM v2_node_bot_cursor; DELETE FROM v2_node_sessions; DELETE FROM session_events; DELETE FROM node_outbox; DELETE FROM node_audit`)
	_, _ = e.setupPromptNode(t, nodeID, botID)
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM session_events WHERE session_id = $1`, sessionID)
		_, _ = db.Exec(`DELETE FROM sessions WHERE id = $1`, sessionID)
	})
	ctx := context.Background()
	sink := &sinkRecorder{}
	e.m.SetEventSink(sink)

	events := []struct {
		env  *v2proto.Envelope
		data map[string]any
	}{
		{promptTestEnvelope(nodeID, botID, sessionID, "", "evt-sink-1", "run-sink", 1, turnEventKindSnap, "item.started",
			map[string]any{"itemId": "i1", "index": 0, "itemKind": "user"}), map[string]any{"itemId": "i1", "index": 0, "itemKind": "user"}},
		{promptTestEnvelope(nodeID, botID, sessionID, "", "evt-sink-2", "run-sink", 2, turnEventKindDelta, "item.delta",
			map[string]any{"delta": "hi"}), map[string]any{"delta": "hi"}},
		{promptTestEnvelope(nodeID, botID, sessionID, "", "evt-sink-3", "run-sink", 3, turnEventKindSnap, "item.completed",
			map[string]any{"itemId": "i1", "index": 0, "itemKind": "assistant", "message": map[string]any{"role": "assistant", "content": "hi"}}),
			map[string]any{"itemId": "i1", "index": 0, "itemKind": "assistant", "message": map[string]any{"role": "assistant", "content": "hi"}}},
		{promptTestEnvelope(nodeID, botID, sessionID, "", "evt-sink-4", "run-sink", 4, turnEventKindTerm, "turn.terminal",
			map[string]any{"status": "ok", "reason": ""}), map[string]any{"status": "ok", "reason": ""}},
	}
	for i, item := range events {
		if err := e.m.handleTurnEventFrame(ctx, nodeID, item.env); err != nil {
			t.Fatalf("event %d: %v", i+1, err)
		}
	}
	got := sink.snapshot()
	if len(got) != 4 {
		t.Fatalf("sink events = %d, want 4", len(got))
	}
	wantTypes := []string{"item.started", "item.delta", "item.completed", "turn.terminal"}
	for i, ev := range got {
		wantID := "evt-sink-" + string(rune('1'+i))
		if ev.EventID != wantID || ev.Type != wantTypes[i] || ev.RunID != "run-sink" || ev.SessionID != sessionID ||
			ev.BotID != botID || ev.NodeID != nodeID || ev.BotSeq != int64(i+1) || ev.CreatedAt.IsZero() {
			t.Fatalf("sink event[%d] = %+v", i, ev)
		}
	}
	if got[2].Data["message"].(map[string]any)["content"] != "hi" || got[3].Data["status"] != "ok" {
		t.Fatalf("sink data mismatch: %+v / %+v", got[2].Data, got[3].Data)
	}

	// 重复 eventId：不再次推送。
	if err := e.m.handleTurnEventFrame(ctx, nodeID, events[1].env); err != nil {
		t.Fatalf("duplicate event: %v", err)
	}
	if n := len(sink.snapshot()); n != 4 {
		t.Fatalf("sink events after duplicate = %d, want 4", n)
	}
	// 乱序 seq：被拒绝，不推送。
	bad := promptTestEnvelope(nodeID, botID, sessionID, "", "evt-sink-bad", "run-sink", 4, turnEventKindSnap, "item.completed",
		map[string]any{"itemId": "x"})
	if err := e.m.handleTurnEventFrame(ctx, nodeID, bad); err == nil {
		t.Fatal("out-of-order event must be rejected")
	}
	if n := len(sink.snapshot()); n != 4 {
		t.Fatalf("sink events after rejected = %d, want 4", n)
	}

	// session_events 投影：item.delta 属 live-only，不落库；其余 3 条落库。
	var rows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM session_events WHERE session_id = $1 AND id LIKE 'v2:%'`, sessionID).Scan(&rows); err != nil || rows != 3 {
		t.Fatalf("session_events projection rows = %d err=%v, want 3", rows, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM session_events WHERE id = 'v2:evt-sink-2'`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("item.delta projection rows = %d err=%v, want 0", rows, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM session_events WHERE session_id = $1 AND id IN ('v2:evt-sink-1','v2:evt-sink-3','v2:evt-sink-4')`, sessionID).Scan(&rows); err != nil || rows != 3 {
		t.Fatalf("non-live projection rows = %d err=%v, want 3", rows, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM v2_node_events WHERE bot_id = $1`, botID).Scan(&rows); err != nil || rows != 4 {
		t.Fatalf("v2_node_events rows = %d err=%v, want 4", rows, err)
	}
}

func TestV2CancelForwardsRunId(t *testing.T) {
	e := newAPITestEnv(t)
	db := e.m.Store().db
	const nodeID = "rt-b0030000b0030000"
	const botID = "bot-bridge-cancel"
	_, _ = db.Exec(`DELETE FROM node_outbox; DELETE FROM node_audit`)
	_, conn := e.setupPromptNode(t, nodeID, botID)
	ctx := context.Background()
	// 清掉 assign 阶段产生的审计，只保留 cancel 断言。
	_, _ = db.Exec(`DELETE FROM node_audit WHERE node_id = $1`, nodeID)
	conn.mu.Lock()
	conn.frames = nil
	conn.mu.Unlock()

	res, err := e.m.CancelNodeBot(ctx, botID, "s-cancel", "run-77")
	if err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if !res.Sent || res.RunID != "run-77" || res.Offline {
		t.Fatalf("cancel result = %+v", res)
	}
	frames := conn.drain(t)
	cancelFrame := findFrame(frames, v2proto.MsgTurnCancel)
	if cancelFrame == nil {
		t.Fatalf("no turn.cancel frame in %v", frames)
	}
	if cancelFrame.BotID != botID || cancelFrame.NodeID != nodeID ||
		cancelFrame.Data["runId"] != "run-77" || cancelFrame.Data["sessionId"] != "s-cancel" {
		t.Fatalf("turn.cancel frame = %+v data=%v", cancelFrame, cancelFrame.Data)
	}
	var audits int
	if err := db.QueryRow(`SELECT COUNT(*) FROM node_audit WHERE node_id = $1 AND event_type = 'turn.cancel'
		AND detail::jsonb->>'runId' = 'run-77' AND detail::jsonb->>'sent' = 'true'`, nodeID).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("sent audit = %d err=%v, want 1", audits, err)
	}

	// 节点离线：不发送、不落 outbox，审计 sent=false + 原因 node_offline。
	e.m.hub.Kick(nodeID, 1000, "test")
	conn.mu.Lock()
	conn.frames = nil
	conn.mu.Unlock()
	res, err = e.m.CancelNodeBot(ctx, botID, "s-cancel", "run-78")
	if err != nil {
		t.Fatalf("offline cancel: %v", err)
	}
	if res.Sent || !res.Offline {
		t.Fatalf("offline cancel result = %+v", res)
	}
	var cancelOutbox int
	if err := db.QueryRow(`SELECT COUNT(*) FROM node_outbox WHERE kind = 'turn.cancel'`).Scan(&cancelOutbox); err != nil || cancelOutbox != 0 {
		t.Fatalf("turn.cancel outbox rows = %d err=%v, want 0", cancelOutbox, err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM node_audit WHERE node_id = $1 AND event_type = 'turn.cancel'
		AND detail::jsonb->>'runId' = 'run-78' AND detail::jsonb->>'sent' = 'false' AND detail::jsonb->>'reason' = 'node_offline'`, nodeID).Scan(&audits); err != nil || audits != 1 {
		t.Fatalf("offline audit = %d err=%v, want 1", audits, err)
	}
	if frames := conn.drain(t); len(frames) != 0 {
		t.Fatalf("offline cancel sent frames: %v", frames)
	}

	// 未分配节点 bot：返回 ErrV2NotAssigned。
	const localBotID = "bot-bridge-cancel-local"
	insertTestBot(t, db, localBotID, "node-api-alice", "Local", "running", "", "")
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM bots WHERE id = $1`, localBotID) })
	if _, err := e.m.CancelNodeBot(ctx, localBotID, "s-cancel", "run-79"); !errors.Is(err, app.ErrV2NotAssigned) {
		t.Fatalf("unassigned cancel err = %v, want ErrV2NotAssigned", err)
	}
}

func TestV2BridgePromptAndActiveRun(t *testing.T) {
	e := newAPITestEnv(t)
	const nodeID = "rt-b0040000b0040000"
	const botID = "bot-bridge-active"
	db := e.m.Store().db
	_, _ = db.Exec(`DELETE FROM v2_node_events; DELETE FROM v2_node_bot_cursor; DELETE FROM v2_node_sessions; DELETE FROM session_events; DELETE FROM node_outbox; DELETE FROM node_audit`)
	_, conn := e.setupPromptNode(t, nodeID, botID)
	ctx := context.Background()
	sessionID := "s-active-" + time.Now().UTC().Format("150405.000000")
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM session_events WHERE session_id = $1`, sessionID)
		_, _ = db.Exec(`DELETE FROM sessions WHERE id = $1`, sessionID)
		_, _ = db.Exec(`DELETE FROM v2_node_sessions WHERE session_id = $1`, sessionID)
		_, _ = db.Exec(`DELETE FROM v2_node_events WHERE session_id = $1`, sessionID)
	})

	// 稳定幂等键：同一 key 第二次返回 duplicate，不新增 outbox 行。
	key := BuildIdempotencyKey(botID, sessionID, "cm-key-1")
	if key != botID+":"+sessionID+":cm-key-1" {
		t.Fatalf("key = %q", key)
	}
	res, err := e.m.PromptNodeBot(ctx, nodeID, botID, sessionID, "hello", key)
	if err != nil || res.Duplicate || res.Queued || res.IdempotencyKey != key {
		t.Fatalf("first prompt = %+v err=%v", res, err)
	}
	res2, err := e.m.PromptNodeBot(ctx, nodeID, botID, sessionID, "hello", key)
	if err != nil || !res2.Duplicate || res2.IdempotencyKey != key {
		t.Fatalf("duplicate prompt = %+v err=%v", res2, err)
	}
	var rows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM node_outbox WHERE node_id = $1 AND idempotency_key = $2`, nodeID, key).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("outbox rows = %d err=%v, want 1", rows, err)
	}
	conn.mu.Lock()
	conn.frames = nil
	conn.mu.Unlock()

	// ActiveNodeRun：在途 prompt（已投递未 ack）优先返回网关生成的 runId（落在 outbox payload）。
	var payloadRunID string
	if perr := db.QueryRow(`SELECT payload_json::jsonb->>'runId' FROM node_outbox WHERE node_id = $1 AND idempotency_key = $2`, nodeID, key).Scan(&payloadRunID); perr != nil || payloadRunID == "" {
		t.Fatalf("outbox payload runId = %q err=%v", payloadRunID, perr)
	}
	runID, ok, err := e.m.ActiveNodeRun(ctx, botID, sessionID)
	if err != nil || !ok || runID != payloadRunID || !strings.HasPrefix(runID, "gw-") {
		t.Fatalf("ActiveNodeRun in-flight = %q ok=%v err=%v, want %q", runID, ok, err, payloadRunID)
	}
	if _, err := e.m.ingestTurnEvent(ctx, nodeID, eventFields("evt-active-1", botID, sessionID, runID, turnEventKindSnap, "item.started", 1), map[string]any{"itemId": "i1"}); err != nil {
		t.Fatalf("ingest started: %v", err)
	}
	if active, ok, err := e.m.ActiveNodeRun(ctx, botID, sessionID); err != nil || !ok || active != runID {
		t.Fatalf("ActiveNodeRun with events = %q ok=%v err=%v, want %q", active, ok, err, runID)
	}
	// terminal 带 promptIdempotencyKey 触发 node_outbox ack；之后无活跃 run。
	term := eventFields("evt-active-2", botID, sessionID, runID, turnEventKindTerm, "turn.terminal", 2)
	term.PromptKey = key
	term.Data = map[string]any{"status": "ok", "promptIdempotencyKey": key}
	if err := e.m.recordTurnEvent(ctx, nodeID, term); err != nil {
		t.Fatalf("record terminal: %v", err)
	}
	if runID2, ok, err := e.m.ActiveNodeRun(ctx, botID, sessionID); err != nil || ok || runID2 != "" {
		t.Fatalf("ActiveNodeRun after terminal = %q ok=%v err=%v, want none", runID2, ok, err)
	}
	// 兜底：没有在途 prompt 行时，按最新非 terminal 事件所属 run 判定。
	const sessFallback = "s-active-fallback"
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM v2_node_events WHERE session_id = $1`, sessFallback)
		_, _ = db.Exec(`DELETE FROM session_events WHERE session_id = $1`, sessFallback)
	})
	if _, err := e.m.ingestTurnEvent(ctx, nodeID, eventFields("evt-fb-1", botID, sessFallback, "run-evt-only", turnEventKindSnap, "item.started", 1), map[string]any{"itemId": "i2"}); err != nil {
		t.Fatalf("ingest fallback started: %v", err)
	}
	if rid, ok, err := e.m.ActiveNodeRun(ctx, botID, sessFallback); err != nil || !ok || rid != "run-evt-only" {
		t.Fatalf("ActiveNodeRun fallback = %q ok=%v err=%v, want run-evt-only", rid, ok, err)
	}

	// 未分配节点 bot 调 PromptNodeBot → ErrV2NotAssigned。
	const localBotID = "bot-bridge-active-local"
	insertTestBot(t, db, localBotID, "node-api-alice", "Local", "running", "", "")
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM bots WHERE id = $1`, localBotID) })
	if _, err := e.m.PromptNodeBot(ctx, nodeID, localBotID, sessionID, "x", ""); !errors.Is(err, app.ErrV2NotAssigned) {
		t.Fatalf("unassigned prompt err = %v, want ErrV2NotAssigned", err)
	}
}
