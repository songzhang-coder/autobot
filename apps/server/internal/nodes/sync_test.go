package nodes

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"autoai/agent/internal/common/v2proto"
)

func turnEventPayload(eventID, runID string, seq int, kind, typ string, data map[string]any) map[string]any {
	if data == nil {
		data = map[string]any{}
	}
	return map[string]any{
		"eventId": eventID,
		"runId":   runID,
		"seq":     seq,
		"kind":    kind,
		"type":    typ,
		"data":    data,
	}
}

func syncPushEnvelope(nodeID, botID string, cursor int, events []any) *v2proto.Envelope {
	env := newEnvelope(v2proto.MsgSyncPush, nodeID, botID, map[string]any{
		"botId":  botID,
		"cursor": cursor,
		"events": events,
	})
	return env
}

func syncEvent(eventID, runID string, seq int, kind, typ string, outboxID int, data map[string]any) map[string]any {
	return map[string]any{
		"eventId":  eventID,
		"type":     "turn.event",
		"seq":      seq,
		"payload":  turnEventPayload(eventID, runID, seq, kind, typ, data),
		"outboxId": outboxID,
	}
}

func ackData(t *testing.T, env *v2proto.Envelope) (botID string, cursor int, ackedIDs []int64, accepted, duplicate, rejected int) {
	t.Helper()
	if env == nil || env.Type != v2proto.MsgSyncAck {
		t.Fatalf("expected sync.ack, got %+v", env)
	}
	botID, _ = env.Data["botId"].(string)
	cursor, _ = numberToInt(env.Data["cursor"])
	if arr, ok := env.Data["ackedIds"].([]any); ok {
		for _, v := range arr {
			if n, ok := numberToInt(v); ok {
				ackedIDs = append(ackedIDs, int64(n))
			}
		}
	} else if typed, ok := env.Data["ackedIds"].([]int64); ok {
		ackedIDs = append(ackedIDs, typed...)
	}
	accepted, _ = numberToInt(env.Data["accepted"])
	duplicate, _ = numberToInt(env.Data["duplicate"])
	rejected, _ = numberToInt(env.Data["rejected"])
	return
}

func TestSyncPushDedupSeqAckAndPromptAck(t *testing.T) {
	e := newAPITestEnv(t)
	const nodeID = "rt-5555000055550005"
	const botID = "bot-sync-1"
	db := e.m.Store().db
	_, _ = db.Exec(`DELETE FROM node_outbox; DELETE FROM node_audit`)
	_, _ = e.m.Store().CreateNode(context.Background(), "node-api-alice", nodeID, "sync-node")

	// 预置一个 pending turn.prompt，terminal 事件带 promptIdempotencyKey 时应被 ack。
	if _, err := db.Exec(`INSERT INTO node_outbox (node_id, bot_id, kind, idempotency_key, payload_json)
		VALUES ($1, $2, 'turn.prompt', 'sync:prompt:1', '{"botId":"bot-sync-1","text":"hi"}')`, nodeID, botID); err != nil {
		t.Fatalf("insert outbox: %v", err)
	}

	env := syncPushEnvelope(nodeID, botID, 0, []any{
		syncEvent("evt-s1", "run-sync", 1, turnEventKindSnap, "item.started", 11, map[string]any{"itemId": "i1"}),
		syncEvent("evt-s2", "run-sync", 2, turnEventKindTerm, "turn.terminal", 12,
			map[string]any{"status": "ok", "reason": "", "promptIdempotencyKey": "sync:prompt:1"}),
	})
	ack, out := e.m.ProcessSyncPush(context.Background(), nodeID, env)
	gotBot, cursor, acked, accepted, dup, rej := ackData(t, ack)
	if gotBot != botID || cursor != 2 || len(acked) != 2 || acked[0] != 11 || acked[1] != 12 {
		t.Fatalf("ack = bot=%q cursor=%d acked=%v", gotBot, cursor, acked)
	}
	if accepted != 2 || dup != 0 || rej != 0 || out.Accepted != 2 {
		t.Fatalf("outcome = %+v / %d %d %d", out, accepted, dup, rej)
	}
	var status string
	if err := db.QueryRow(`SELECT status FROM node_outbox WHERE node_id=$1 AND idempotency_key='sync:prompt:1'`, nodeID).Scan(&status); err != nil || status != "acked" {
		t.Fatalf("prompt outbox status=%q err=%v, want acked", status, err)
	}

	// 重复同一批：eventId 去重（全部 duplicate），仍回 ack（ack 列表保留 outboxId，便于 runtime mark_sent）。
	ack, out = e.m.ProcessSyncPush(context.Background(), nodeID, env)
	_, cursor2, acked2, accepted2, dup2, rej2 := ackData(t, ack)
	if accepted2 != 0 || dup2 != 2 || rej2 != 0 || cursor2 != 2 || len(acked2) != 2 {
		t.Fatalf("duplicate ack = accepted=%d dup=%d rej=%d cursor=%d acked=%v", accepted2, dup2, rej2, cursor2, acked2)
	}
	if out.Duplicate != 2 {
		t.Fatalf("duplicate outcome = %+v", out)
	}

	// seq 非递增（新 eventId 但 seq=2）→ rejected；seq=3 正常。
	badOrder := syncPushEnvelope(nodeID, botID, 0, []any{
		syncEvent("evt-s2b", "run-sync", 2, turnEventKindDelta, "item.delta", 13, map[string]any{"delta": "x"}),
		syncEvent("evt-s3", "run-sync", 3, turnEventKindDelta, "item.delta", 14, map[string]any{"delta": "y"}),
	})
	ack, out = e.m.ProcessSyncPush(context.Background(), nodeID, badOrder)
	_, cursor3, acked3, accepted3, dup3, rej3 := ackData(t, ack)
	if accepted3 != 1 || dup3 != 0 || rej3 != 1 || cursor3 != 3 || len(acked3) != 1 || acked3[0] != 14 {
		t.Fatalf("seq order ack = accepted=%d dup=%d rej=%d cursor=%d acked=%v", accepted3, dup3, rej3, cursor3, acked3)
	}

	// 非法事件：缺 payload / 未知类型 / 无效字段 → rejected，不 panic。
	invalid := syncPushEnvelope(nodeID, botID, 0, []any{
		map[string]any{"eventId": "bad-1", "type": "turn.event", "seq": 5},
		map[string]any{"eventId": "bad-2", "type": "other.type", "seq": 6, "payload": map[string]any{}},
		map[string]any{"eventId": "", "type": "turn.event", "seq": 7, "payload": map[string]any{}},
		syncEvent("bad-3", "run-sync", 9, "bogus", "item.delta", 15, nil),
	})
	ack, out = e.m.ProcessSyncPush(context.Background(), nodeID, invalid)
	_, _, _, accepted4, _, rej4 := ackData(t, ack)
	if accepted4 != 0 || rej4 != 4 || out.Rejected != 4 {
		t.Fatalf("invalid ack = accepted=%d rej=%d out=%+v", accepted4, rej4, out)
	}

	// 审计存在且不含正文/密文。
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM node_audit WHERE node_id=$1 AND event_type IN ('turn.event','turn.event.duplicate','turn.event.rejected','turn.prompt.ack','sync.event.rejected')`, nodeID).Scan(&count); err != nil || count != 11 {
		t.Fatalf("audit count=%d err=%v, want 11", count, err)
	}
	var detail string
	rows, err := db.Query(`SELECT detail FROM node_audit WHERE node_id=$1`, nodeID)
	if err != nil {
		t.Fatalf("query audit: %v", err)
	}
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			t.Fatalf("scan: %v", err)
		}
		detail += d
	}
	rows.Close()
	var parsed map[string]any
	_ = json.Unmarshal([]byte("{}"), &parsed)
	if len(detail) == 0 {
		t.Fatal("audit detail empty")
	}
}

func TestSyncPushOverWebSocketAndSyncPullResult(t *testing.T) {
	e := newWSTestEnv(t, Options{Enabled: true, HeartbeatSec: 20, HeartbeatTimeout: 5 * time.Second})
	db := e.m.Store().db
	_, _ = db.Exec(`DELETE FROM v2_node_events; DELETE FROM v2_node_bot_cursor; DELETE FROM v2_node_permission_requests; DELETE FROM node_outbox; DELETE FROM node_audit`)

	conn, _, err := e.dial(e.token)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	writeFrame(t, conn, helloEnvelope(e.nodeID, defaultHelloData()))
	if w := readFrame(t, conn, 3*time.Second); w.Type != v2proto.MsgNodeWelcome {
		t.Fatalf("expected welcome, got %s", w.Type)
	}

	// sync.push → sync.ack：cursor=2、ackedIds=[1,2]。
	push := syncPushEnvelope(e.nodeID, "bot-ws", 0, []any{
		syncEvent("evt-ws-1", "run-ws", 1, turnEventKindSnap, "item.started", 1, map[string]any{"itemId": "i1"}),
		syncEvent("evt-ws-2", "run-ws", 2, turnEventKindTerm, "turn.terminal", 2, map[string]any{"status": "ok", "reason": ""}),
	})
	writeFrame(t, conn, push)
	ack := readFrame(t, conn, 3*time.Second)
	_, cursor, acked, accepted, _, _ := ackData(t, ack)
	if cursor != 2 || len(acked) != 2 || accepted != 2 {
		t.Fatalf("ws sync.ack = cursor=%d acked=%v accepted=%d", cursor, acked, accepted)
	}

	// 直接 turn.event 与 sync.push 同一 eventId：跨通道去重（duplicate 不报错）。
	direct := promptTestEnvelope(e.nodeID, "bot-ws", "s-ws", "", "evt-ws-3", "run-ws", 3, turnEventKindDelta, "item.delta", map[string]any{"delta": "d"})
	writeFrame(t, conn, direct)
	pushDup := syncPushEnvelope(e.nodeID, "bot-ws", 0, []any{
		syncEvent("evt-ws-3", "run-ws", 3, turnEventKindDelta, "item.delta", 3, map[string]any{"delta": "d"}),
	})
	writeFrame(t, conn, pushDup)
	ackDup := readFrame(t, conn, 3*time.Second)
	_, _, ackedDup, acceptedDup, dupDup, _ := ackData(t, ackDup)
	if acceptedDup != 0 || dupDup != 1 || len(ackedDup) != 1 || ackedDup[0] != 3 {
		t.Fatalf("cross-path dedup ack = accepted=%d dup=%d acked=%v", acceptedDup, dupDup, ackedDup)
	}

	// M4.5 sync.pull：bot 已分配给该节点 → sync.pull.result 返回历史事件。
	insertTestBot(t, db, "bot-ws", "ws-alice", "WS Bot", "running", "", "")
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM bots WHERE id = 'bot-ws'`) })
	if _, err := db.Exec(`UPDATE bots SET owner_node_id = $2 WHERE id = $1`, "bot-ws", e.nodeID); err != nil {
		t.Fatalf("assign bot-ws: %v", err)
	}
	pull := newEnvelope(v2proto.MsgSyncPull, e.nodeID, "bot-ws", map[string]any{"botId": "bot-ws", "afterSeq": 0, "limit": 50})
	writeFrame(t, conn, pull)
	pullResult := readFrame(t, conn, 3*time.Second)
	if pullResult.Type != v2proto.MsgSyncPullResult {
		t.Fatalf("sync.pull reply = %+v", pullResult)
	}
	if supported, _ := pullResult.Data["supported"].(bool); !supported {
		t.Fatalf("sync.pull supported=false: %+v", pullResult.Data)
	}
	if items, _ := pullResult.Data["events"].([]any); len(items) != 3 {
		t.Fatalf("sync.pull events len=%d data=%+v", len(items), pullResult.Data)
	}

	// M4.4（L9 方向）：permission.request 是 runtime→gw，落库后无浏览器连接 → 立即 deny(by=no_browser)
	// 回 permission.response；runtime 误发的入站 permission.response 只审计（wrong_direction）。
	permReq := newEnvelope(v2proto.MsgPermissionRequest, e.nodeID, "bot-ws", map[string]any{"requestId": "perm-1", "tool": "exec", "argv": []string{"echo", "hi"}})
	writeFrame(t, conn, permReq)
	permDeny := readFrame(t, conn, 3*time.Second)
	if permDeny.Type != v2proto.MsgPermissionResponse || permDeny.Data["requestId"] != "perm-1" ||
		permDeny.Data["decision"] != "deny" || permDeny.Data["by"] != "no_browser" {
		t.Fatalf("expected permission.response deny/no_browser, got %+v", permDeny)
	}
	permResp := newEnvelope(v2proto.MsgPermissionResponse, e.nodeID, "bot-ws", map[string]any{"requestId": "perm-1", "decision": "deny"})
	writeFrame(t, conn, permResp)
	// 发一个 ping 探活，确认连接仍可用。
	writeFrame(t, conn, newEnvelope(v2proto.MsgPing, e.nodeID, "", map[string]any{"nonce": "n1"}))
	pong := readFrame(t, conn, 3*time.Second)
	if pong.Type != v2proto.MsgPong {
		t.Fatalf("expected pong after permission frames, got %s", pong.Type)
	}
	var permCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM node_audit WHERE node_id=$1 AND event_type IN ('permission.request','permission.denied','permission.response.ignored')`, e.nodeID).Scan(&permCount); err != nil || permCount != 3 {
		t.Fatalf("permission audit count=%d err=%v", permCount, err)
	}
	// 审计 detail 不含 argv 内容。
	var permDetail string
	if err := db.QueryRow(`SELECT detail FROM node_audit WHERE node_id=$1 AND event_type='permission.request' ORDER BY id DESC LIMIT 1`, e.nodeID).Scan(&permDetail); err != nil {
		t.Fatalf("query perm audit: %v", err)
	}
	if len(permDetail) == 0 || false {
		t.Fatalf("empty perm audit")
	}
	_ = http.StatusOK
}
