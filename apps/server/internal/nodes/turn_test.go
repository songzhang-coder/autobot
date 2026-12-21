package nodes

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"autoai/agent/internal/common/v2proto"
)

func promptTestEnvelope(nodeID, botID, sessionID, key, eventID, runID string, seq int, kind, typ string, data map[string]any) *v2proto.Envelope {
	if data == nil {
		data = map[string]any{}
	}
	inner := map[string]any{
		"eventId": eventID,
		"runId":   runID,
		"seq":     seq,
		"kind":    kind,
		"type":    typ,
		"data":    data,
	}
	env := newEnvelope(v2proto.MsgTurnEvent, nodeID, botID, inner)
	env.SessionID = sessionID
	if kind == turnEventKindTerm {
		env.IdempotencyKey = key
	}
	return env
}

func (e *apiTestEnv) setupPromptNode(t *testing.T, nodeID, botID string) (nodeUUID string, conn *recordingConn) {
	t.Helper()
	db := e.m.Store().db
	_, _ = db.Exec(`DELETE FROM node_outbox; DELETE FROM node_audit`)
	nodeUUID, _ = e.createNode(t, e.alice, nodeID, "turn-node")
	insertTestBot(t, db, botID, "node-api-alice", "Turn Bot", "running", "巡检", "")
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM bots WHERE id = $1`, botID) })
	code, _, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/bots", `{"botId":"`+botID+`"}`)
	if code != http.StatusOK {
		t.Fatalf("assign bot = %d body=%s", code, raw)
	}
	conn = &recordingConn{}
	e.m.hub.Register(nodeID, "token-id", fixtureToken, conn)
	return nodeUUID, conn
}

func TestNodePromptOnlineDeliveredAndAckedByTerminal(t *testing.T) {
	e := newAPITestEnv(t)
	const nodeID = "rt-1111000011110001"
	const botID = "bot-turn-online"
	nodeUUID, conn := e.setupPromptNode(t, nodeID, botID)
	db := e.m.Store().db

	body := `{"botId":"` + botID + `","sessionId":"s-online","text":"你好","idempotencyKey":"bot:key:1"}`
	code, parsed, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/prompt", body)
	if code != http.StatusOK {
		t.Fatalf("prompt = %d body=%s", code, raw)
	}
	data := dataOf(t, parsed)
	if data["idempotencyKey"] != "bot:key:1" || data["queued"] != false {
		t.Fatalf("prompt data = %v", data)
	}

	frames := conn.drain(t)
	conn.mu.Lock()
	conn.frames = nil
	conn.mu.Unlock()
	promptFrame := findFrame(frames, v2proto.MsgTurnPrompt)
	if promptFrame == nil {
		t.Fatalf("no turn.prompt frame in %v", frames)
	}
	if promptFrame.BotID != botID || promptFrame.SessionID != "s-online" || promptFrame.IdempotencyKey != "bot:key:1" {
		t.Fatalf("prompt envelope = %+v", promptFrame)
	}
	if promptFrame.Data["text"] != "你好" || promptFrame.Data["trigger"] != "web" {
		t.Fatalf("prompt data = %v", promptFrame.Data)
	}
	var status string
	if err := db.QueryRow(`SELECT status FROM node_outbox WHERE node_id=$1 AND idempotency_key='bot:key:1'`, nodeID).Scan(&status); err != nil {
		t.Fatalf("query outbox: %v", err)
	}
	if status != "delivered" {
		t.Fatalf("outbox status = %q, want delivered", status)
	}

	// 重复幂等键：返回 duplicate，不产生新的 node_outbox 行。
	code, parsed, raw = e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/prompt", body)
	if code != http.StatusOK {
		t.Fatalf("duplicate prompt = %d body=%s", code, raw)
	}
	if dataOf(t, parsed)["duplicate"] != true {
		t.Fatalf("duplicate response = %v", parsed)
	}
	var rows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM node_outbox WHERE node_id=$1 AND idempotency_key='bot:key:1'`, nodeID).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("outbox rows = %d err=%v, want 1", rows, err)
	}

	// runtime 回 turn.terminal（信封带 prompt idempotencyKey）→ node_outbox 置 acked。
	term := promptTestEnvelope(nodeID, botID, "s-online", "bot:key:1", "evt-t1", "run-1", 2, turnEventKindTerm, "turn.terminal",
		map[string]any{"status": "ok", "reason": ""})
	if err := e.m.handleTurnEventFrame(context.Background(), nodeID, term); err != nil {
		t.Fatalf("terminal event: %v", err)
	}
	var ackStatus string
	var ackedAt *time.Time
	if err := db.QueryRow(`SELECT status, acked_at FROM node_outbox WHERE node_id=$1 AND idempotency_key='bot:key:1'`, nodeID).Scan(&ackStatus, &ackedAt); err != nil {
		t.Fatalf("query acked outbox: %v", err)
	}
	if ackStatus != "acked" || ackedAt == nil {
		t.Fatalf("outbox after terminal = status=%q acked_at=%v", ackStatus, ackedAt)
	}

	// 审计：含 turn.prompt/turn.event/turn.prompt.ack，且不含 prompt 正文。
	var audits []string
	rs, err := db.Query(`SELECT event_type || ' ' || detail FROM node_audit WHERE node_id=$1 ORDER BY id`, nodeID)
	if err != nil {
		t.Fatalf("query audit: %v", err)
	}
	for rs.Next() {
		var line string
		if err := rs.Scan(&line); err != nil {
			t.Fatalf("scan audit: %v", err)
		}
		audits = append(audits, line)
	}
	rs.Close()
	joined := strings.Join(audits, "\n")
	for _, want := range []string{"turn.prompt ", "turn.event ", "turn.prompt.ack "} {
		if !strings.Contains(joined, want) {
			t.Fatalf("audit missing %q: %s", want, joined)
		}
	}
	if strings.Contains(joined, "你好") || strings.Contains(joined, "nv1:") {
		t.Fatalf("audit leaked prompt/ciphertext: %s", joined)
	}

	// 清理：ack 后把保留期设为 0 仍不删（显式保留期 1ns 时删除）。
	if _, err := db.Exec(`UPDATE node_outbox SET acked_at = NOW() - interval '30 days' WHERE node_id=$1`, nodeID); err != nil {
		t.Fatalf("backdate acked: %v", err)
	}
	if n, err := e.m.PruneNodeOutbox(context.Background(), 7*24*time.Hour); err != nil || n != 1 {
		t.Fatalf("prune = %d, %v, want 1", n, err)
	}
}

func TestNodePromptOfflineQueuedAndReconnectFlush(t *testing.T) {
	e := newAPITestEnv(t)
	const nodeID = "rt-2222000022220002"
	const botID = "bot-turn-offline"
	db := e.m.Store().db
	nodeUUID, _ := e.createNode(t, e.alice, nodeID, "offline-node")
	insertTestBot(t, db, botID, "node-api-alice", "Offline Bot", "running", "", "")
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM bots WHERE id = $1`, botID) })
	if code, _, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/bots", `{"botId":"`+botID+`"}`); code != http.StatusOK {
		t.Fatalf("assign = %d body=%s", code, raw)
	}
	_, _ = db.Exec(`DELETE FROM node_outbox; DELETE FROM node_audit`)

	// 节点离线：入队 pending，返回 queued=true。
	code, parsed, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/prompt",
		`{"botId":"`+botID+`","sessionId":"s-off","text":"离线消息","idempotencyKey":"off:key:1"}`)
	if code != http.StatusOK {
		t.Fatalf("offline prompt = %d body=%s", code, raw)
	}
	if dataOf(t, parsed)["queued"] != true {
		t.Fatalf("offline response = %v", parsed)
	}
	var status string
	if err := db.QueryRow(`SELECT status FROM node_outbox WHERE node_id=$1 AND idempotency_key='off:key:1'`, nodeID).Scan(&status); err != nil || status != "pending" {
		t.Fatalf("offline outbox status=%q err=%v", status, err)
	}

	// 重连：FlushTurnOutbox 补发，行转 delivered；再次 flush（未 ack）可幂等重发。
	conn := &recordingConn{}
	e.m.hub.Register(nodeID, "token-id", fixtureToken, conn)
	res, err := e.m.FlushTurnOutbox(context.Background(), nodeID)
	if err != nil || len(res.Pushed) != 1 || res.Pushed[0] != "off:key:1" {
		t.Fatalf("flush = %+v err=%v", res, err)
	}
	frames := conn.drain(t)
	if findFrame(frames, v2proto.MsgTurnPrompt) == nil {
		t.Fatalf("flush did not send turn.prompt: %v", frames)
	}
	if err := db.QueryRow(`SELECT status FROM node_outbox WHERE node_id=$1 AND idempotency_key='off:key:1'`, nodeID).Scan(&status); err != nil || status != "delivered" {
		t.Fatalf("after flush status=%q err=%v", status, err)
	}
	conn.mu.Lock()
	conn.frames = nil
	conn.mu.Unlock()
	res, err = e.m.FlushTurnOutbox(context.Background(), nodeID)
	if err != nil || len(res.Pushed) != 1 {
		t.Fatalf("second flush = %+v err=%v (delivered-unacked resend)", res, err)
	}

	// runtime 回 terminal（含 promptIdempotencyKey 也可，不带信封 key 的路径由 sync.push 覆盖）。
	term := promptTestEnvelope(nodeID, botID, "s-off", "off:key:1", "evt-off-1", "run-off", 1, turnEventKindTerm, "turn.terminal",
		map[string]any{"status": "ok", "reason": ""})
	if err := e.m.handleTurnEventFrame(context.Background(), nodeID, term); err != nil {
		t.Fatalf("terminal: %v", err)
	}
	conn.mu.Lock()
	conn.frames = nil
	conn.mu.Unlock()
	res, err = e.m.FlushTurnOutbox(context.Background(), nodeID)
	if err != nil || len(res.Pushed) != 0 {
		t.Fatalf("flush after ack = %+v err=%v, want empty", res, err)
	}
}

func TestNodePromptValidationIsolationAndCancel(t *testing.T) {
	e := newAPITestEnv(t)
	const nodeID = "rt-3333000033330003"
	const botID = "bot-turn-val"
	nodeUUID, conn := e.setupPromptNode(t, nodeID, botID)
	db := e.m.Store().db

	// 未登录 401。
	if code, _, _ := e.do(t, nil, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/prompt", `{"botId":"`+botID+`","text":"x"}`); code != http.StatusUnauthorized {
		t.Fatalf("unauth prompt = %d", code)
	}
	// bob 访问 alice 节点 404。
	if code, _, _ := e.do(t, e.bob, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/prompt", `{"botId":"`+botID+`","text":"x"}`); code != http.StatusNotFound {
		t.Fatalf("bob prompt = %d", code)
	}
	// 参数校验。
	for _, body := range []string{`{}`, `{"botId":"` + botID + `"}`, `{"botId":"` + botID + `","text":"   "}`, `{bad`} {
		if code, _, _ := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/prompt", body); code != http.StatusBadRequest {
			t.Fatalf("bad body %q = %d, want 400", body, code)
		}
	}
	// 未分配的 bot → 409；不存在 → 404。
	insertTestBot(t, db, "bot-turn-unassigned", "node-api-alice", "Unassigned", "running", "", "")
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM bots WHERE id = 'bot-turn-unassigned'`) })
	if code, _, _ := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/prompt", `{"botId":"bot-turn-unassigned","text":"x"}`); code != http.StatusConflict {
		t.Fatalf("unassigned prompt = %d, want 409", code)
	}
	if code, _, _ := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/prompt", `{"botId":"bot-missing","text":"x"}`); code != http.StatusNotFound {
		t.Fatalf("missing bot prompt = %d, want 404", code)
	}
	// 未给出 idempotencyKey 时自动生成 `<botId>:<sessionId|->:uuid`。
	code, parsed, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/prompt", `{"botId":"`+botID+`","text":"自动键"}`)
	if code != http.StatusOK {
		t.Fatalf("auto-key prompt = %d body=%s", code, raw)
	}
	key, _ := dataOf(t, parsed)["idempotencyKey"].(string)
	if !strings.HasPrefix(key, botID+":"+"-") {
		t.Fatalf("auto idempotencyKey = %q", key)
	}

	// cancel 端点：在线转发 turn.cancel 帧；参数缺失 400。
	conn.mu.Lock()
	conn.frames = nil
	conn.mu.Unlock()
	code, parsed, raw = e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/cancel",
		`{"botId":"`+botID+`","sessionId":"s-1","runId":"run-42"}`)
	if code != http.StatusOK || dataOf(t, parsed)["sent"] != true {
		t.Fatalf("cancel = %d body=%s", code, raw)
	}
	frames := conn.drain(t)
	cancelFrame := findFrame(frames, v2proto.MsgTurnCancel)
	if cancelFrame == nil || cancelFrame.Data["runId"] != "run-42" || cancelFrame.BotID != botID {
		t.Fatalf("cancel frame = %+v", cancelFrame)
	}
	if code, _, _ := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/cancel", `{"botId":"`+botID+`"}`); code != http.StatusBadRequest {
		t.Fatalf("cancel missing runId = %d, want 400", code)
	}
	// 离线 cancel：sent=false，不落 node_outbox。
	e.m.hub.Kick(nodeID, 1000, "test")
	code, parsed, raw = e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/cancel",
		`{"botId":"`+botID+`","runId":"run-43"}`)
	if code != http.StatusOK || dataOf(t, parsed)["sent"] != false {
		t.Fatalf("offline cancel = %d body=%s", code, raw)
	}
	var cancelRows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM node_outbox WHERE kind='turn.cancel'`).Scan(&cancelRows); err != nil || cancelRows != 0 {
		t.Fatalf("cancel outbox rows = %d err=%v", cancelRows, err)
	}
}

func TestTurnEventValidationDedupSeqAndAudit(t *testing.T) {
	e := newAPITestEnv(t)
	const nodeID = "rt-4444000044440004"
	const botID = "bot-turn-evt"
	_, _ = e.setupPromptNode(t, nodeID, botID)
	db := e.m.Store().db
	ctx := context.Background()

	ev1 := promptTestEnvelope(nodeID, botID, "s1", "", "evt-1", "run-a", 1, turnEventKindSnap, "item.started",
		map[string]any{"itemId": "i1", "itemKind": "user"})
	if err := e.m.handleTurnEventFrame(ctx, nodeID, ev1); err != nil {
		t.Fatalf("evt1: %v", err)
	}
	// 重复 eventId：幂等忽略，不报错。
	if err := e.m.handleTurnEventFrame(ctx, nodeID, ev1); err != nil {
		t.Fatalf("duplicate evt1: %v", err)
	}
	// 同 seq 新 eventId：拒绝（seq 非递增）。
	sameSeq := promptTestEnvelope(nodeID, botID, "s1", "", "evt-x", "run-a", 1, turnEventKindDelta, "item.delta",
		map[string]any{"delta": "x"})
	if err := e.m.handleTurnEventFrame(ctx, nodeID, sameSeq); err == nil {
		t.Fatal("same seq new eventId must be rejected")
	}
	// seq 2 正常；另一 run 从 1 开始独立计数。
	ev2 := promptTestEnvelope(nodeID, botID, "s1", "", "evt-2", "run-a", 2, turnEventKindDelta, "item.delta",
		map[string]any{"delta": "hello"})
	if err := e.m.handleTurnEventFrame(ctx, nodeID, ev2); err != nil {
		t.Fatalf("evt2: %v", err)
	}
	otherRun := promptTestEnvelope(nodeID, botID, "s1", "", "evt-3", "run-b", 1, turnEventKindDelta, "item.delta",
		map[string]any{"delta": "y"})
	if err := e.m.handleTurnEventFrame(ctx, nodeID, otherRun); err != nil {
		t.Fatalf("other run evt1: %v", err)
	}
	// 非法字段：kind/seq/type 缺失 → 错误且不写审计 turn.event。
	for _, bad := range []map[string]any{
		{"eventId": "e", "runId": "r", "seq": 0, "kind": "snapshot", "type": "item.started"},
		{"eventId": "e", "runId": "r", "seq": 1, "kind": "bogus", "type": "item.started"},
		{"eventId": "", "runId": "r", "seq": 1, "kind": "snapshot", "type": "item.started"},
		{"eventId": "e", "runId": "r", "seq": 1, "kind": "snapshot", "type": ""},
	} {
		env := newEnvelope(v2proto.MsgTurnEvent, nodeID, botID, bad)
		if err := e.m.handleTurnEventFrame(ctx, nodeID, env); err == nil {
			t.Fatalf("invalid turn.event accepted: %v", bad)
		}
	}

	// 审计计数与内容：两条 turn.event（重复与拒绝各一条），不含 delta 正文。
	var accepted, dup, rejected int
	rows, err := db.Query(`SELECT event_type, detail FROM node_audit WHERE node_id=$1 ORDER BY id`, nodeID)
	if err != nil {
		t.Fatalf("query audit: %v", err)
	}
	for rows.Next() {
		var typ, detail string
		if err := rows.Scan(&typ, &detail); err != nil {
			t.Fatalf("scan: %v", err)
		}
		var d map[string]any
		_ = json.Unmarshal([]byte(detail), &d)
		switch typ {
		case "turn.event":
			accepted++
			if _, hasText := d["delta"]; hasText {
				t.Fatalf("turn.event audit must not include delta body: %s", detail)
			}
		case "turn.event.duplicate":
			dup++
		case "turn.event.rejected":
			rejected++
		}
	}
	rows.Close()
	if accepted != 3 || dup != 1 || rejected != 1 {
		t.Fatalf("audit counts accepted=%d dup=%d rejected=%d, want 3/1/1", accepted, dup, rejected)
	}
}
