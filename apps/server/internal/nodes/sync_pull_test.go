package nodes

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"autoai/agent/internal/common/v2proto"
)

func pullFixture(t *testing.T, botID, owner, nodeID string) *apiTestEnv {
	t.Helper()
	e := newAPITestEnv(t)
	if _, err := e.m.Store().CreateNode(context.Background(), owner, nodeID, "pull-node"); err != nil {
		t.Fatalf("create node: %v", err)
	}
	insertTestBot(t, e.m.Store().db, botID, owner, "Pull Bot", "running", "", "")
	if _, err := e.m.Store().db.Exec(`UPDATE bots SET owner_node_id = $2 WHERE id = $1`, botID, nodeID); err != nil {
		t.Fatalf("assign bot: %v", err)
	}
	return e
}

func seedNodeEvents(t *testing.T, e *apiTestEnv, botID string, n int) {
	t.Helper()
	tx, err := e.m.Store().db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback() }()
	for i := 1; i <= n; i++ {
		eventID := fmt.Sprintf("evt-%s-%03d", botID, i)
		payload, err := json.Marshal(map[string]any{
			"eventId": eventID, "runId": "run-pull", "seq": i, "kind": "delta",
			"type": "item.delta", "sessionId": "sess-pull", "data": map[string]any{"delta": "SECRET-BODY"},
		})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		if _, err := tx.Exec(`
			INSERT INTO v2_node_events (event_id, bot_id, bot_seq, node_id, session_id, run_id, seq, kind, event_type, payload_json)
			VALUES ($1,$2,$3,'rt-old-node','sess-pull','run-pull',$4,'delta','item.delta',$5)`,
			eventID, botID, i, i, string(payload)); err != nil {
			t.Fatalf("insert event %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
}

func pullEnvelope(nodeID, botID string, afterSeq, limit int) *v2proto.Envelope {
	return newEnvelope(v2proto.MsgSyncPull, nodeID, botID, map[string]any{
		"botId": botID, "afterSeq": afterSeq, "limit": limit,
	})
}

func pullEvents(t *testing.T, env *v2proto.Envelope) []any {
	t.Helper()
	if env == nil || env.Type != v2proto.MsgSyncPullResult {
		t.Fatalf("expected sync.pull.result, got %+v", env)
	}
	items, _ := env.Data["events"].([]any)
	return items
}

func TestSyncPullPaginationAndCursor(t *testing.T) {
	const nodeID = "rt-7777000077770007"
	const botID = "bot-pull-page"
	e := pullFixture(t, botID, "node-api-alice", nodeID)
	seedNodeEvents(t, e, botID, 120)
	db := e.m.Store().db
	_, _ = db.Exec(`DELETE FROM node_audit`)

	// limit=50：第一页 50 条，cursor=50，hasMore=true。
	first := e.m.ProcessSyncPull(context.Background(), nodeID, pullEnvelope(nodeID, botID, 0, 50))
	items := pullEvents(t, first)
	cursor, _ := numberToInt(first.Data["cursor"])
	hasMore, _ := first.Data["hasMore"].(bool)
	supported, _ := first.Data["supported"].(bool)
	if !supported || len(items) != 50 || cursor != 50 || !hasMore {
		t.Fatalf("first page supported=%v len=%d cursor=%d hasMore=%v", supported, len(items), cursor, hasMore)
	}
	firstItem := items[0].(map[string]any)
	firstBotSeq, _ := numberToInt(firstItem["botSeq"])
	wantFirst := fmt.Sprintf("evt-%s-001", botID)
	if firstItem["eventId"] != wantFirst || firstBotSeq != 1 {
		t.Fatalf("first item = %v", firstItem)
	}
	payload, _ := firstItem["payload"].(map[string]any)
	if payload["eventId"] != wantFirst || payload["sessionId"] != "sess-pull" {
		t.Fatalf("payload = %v", payload)
	}

	// afterSeq=50：剩余 70 条；limit 上限 100 不截断 70，hasMore=false，cursor=120。
	second := e.m.ProcessSyncPull(context.Background(), nodeID, pullEnvelope(nodeID, botID, 50, 100))
	items2 := pullEvents(t, second)
	cursor2, _ := numberToInt(second.Data["cursor"])
	hasMore2, _ := second.Data["hasMore"].(bool)
	if len(items2) != 70 || cursor2 != 120 || hasMore2 {
		t.Fatalf("second page len=%d cursor=%d hasMore=%v", len(items2), cursor2, hasMore2)
	}

	// limit 超过 100 收敛到 100；空页 cursor 保持 afterSeq。
	capped := e.m.ProcessSyncPull(context.Background(), nodeID, pullEnvelope(nodeID, botID, 0, 500))
	if n := len(pullEvents(t, capped)); n != 100 {
		t.Fatalf("limit cap len=%d, want 100", n)
	}
	empty := e.m.ProcessSyncPull(context.Background(), nodeID, pullEnvelope(nodeID, botID, 120, 50))
	if n := len(pullEvents(t, empty)); n != 0 {
		t.Fatalf("empty page len=%d", n)
	}
	emptyCursor, _ := numberToInt(empty.Data["cursor"])
	emptyMore, _ := empty.Data["hasMore"].(bool)
	if emptyCursor != 120 || emptyMore {
		t.Fatalf("empty cursor=%d hasMore=%v", emptyCursor, emptyMore)
	}
}

func TestSyncPullRejectsForeignBot(t *testing.T) {
	const nodeID = "rt-8888000088880008"
	const botID = "bot-pull-foreign"
	e := pullFixture(t, botID, "node-api-alice", nodeID)
	db := e.m.Store().db
	seedNodeEvents(t, e, botID, 3)
	_, _ = db.Exec(`UPDATE bots SET owner_node_id = 'rt-other-node' WHERE id = $1`, botID)

	denied := e.m.ProcessSyncPull(context.Background(), nodeID, pullEnvelope(nodeID, botID, 0, 50))
	if denied.Type != v2proto.MsgSyncPullResult {
		t.Fatalf("type=%s", denied.Type)
	}
	supported, _ := denied.Data["supported"].(bool)
	reason, _ := denied.Data["reason"].(string)
	if supported || reason != "forbidden" || len(pullEvents(t, denied)) != 0 {
		t.Fatalf("foreign bot supported=%v reason=%q events=%d", supported, reason, len(pullEvents(t, denied)))
	}
	deniedCursor, _ := numberToInt(denied.Data["cursor"])
	deniedMore, _ := denied.Data["hasMore"].(bool)
	if deniedCursor != 0 || deniedMore {
		t.Fatalf("denied cursor=%d hasMore=%v", deniedCursor, deniedMore)
	}

	missing := e.m.ProcessSyncPull(context.Background(), nodeID, pullEnvelope(nodeID, "bot-missing", 0, 50))
	missingReason, _ := missing.Data["reason"].(string)
	if s, _ := missing.Data["supported"].(bool); s || missingReason != "not_found" {
		t.Fatalf("missing bot supported=%v reason=%q", s, missingReason)
	}

	// 他人节点 owner 也不能拉。
	otherNode := "rt-9999000099990009"
	if _, err := e.m.Store().CreateNode(context.Background(), "node-api-bob", otherNode, "other-node"); err != nil {
		t.Fatalf("create other node: %v", err)
	}
	_, _ = db.Exec(`UPDATE bots SET owner_node_id = $2 WHERE id = $1`, botID, otherNode)
	foreignOwner := e.m.ProcessSyncPull(context.Background(), otherNode, pullEnvelope(otherNode, botID, 0, 50))
	if s, _ := foreignOwner.Data["supported"].(bool); s {
		t.Fatalf("other owner unexpectedly supported")
	}
}

func TestSyncPullAfterEventsAndAudit(t *testing.T) {
	const nodeID = "rt-6666000066660006"
	const botID = "bot-pull-audit"
	e := pullFixture(t, botID, "node-api-alice", nodeID)
	seedNodeEvents(t, e, botID, 5)
	db := e.m.Store().db
	_, _ = db.Exec(`DELETE FROM node_audit`)

	env := e.m.ProcessSyncPull(context.Background(), nodeID, pullEnvelope(nodeID, botID, 2, 50))
	if n := len(pullEvents(t, env)); n != 3 {
		t.Fatalf("afterSeq=2 returned %d, want 3", n)
	}
	cursor, _ := numberToInt(env.Data["cursor"])
	if cursor != 5 {
		t.Fatalf("cursor=%d, want 5", cursor)
	}

	var detail string
	if err := db.QueryRow(`SELECT detail FROM node_audit WHERE event_type='sync.pull' AND node_id=$1 ORDER BY id DESC LIMIT 1`, nodeID).Scan(&detail); err != nil {
		t.Fatalf("audit: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(detail), &parsed); err != nil {
		t.Fatalf("audit json: %v", err)
	}
	if parsed["botId"] != botID || int(parsed["afterSeq"].(float64)) != 2 || int(parsed["returned"].(float64)) != 3 {
		t.Fatalf("audit detail = %v", parsed)
	}
	if strings.Contains(detail, "SECRET-BODY") {
		t.Fatalf("audit detail leaked payload: %s", detail)
	}

	// 未授权 bot 也会写审计（reason=forbidden），且 returned=0。
	_, _ = db.Exec(`UPDATE bots SET owner_node_id = 'rt-other-node' WHERE id = $1`, botID)
	_ = e.m.ProcessSyncPull(context.Background(), nodeID, pullEnvelope(nodeID, botID, 0, 50))
	var deniedDetail string
	if err := db.QueryRow(`SELECT detail FROM node_audit WHERE event_type='sync.pull' AND node_id=$1 ORDER BY id DESC LIMIT 1`, nodeID).Scan(&deniedDetail); err != nil {
		t.Fatalf("denied audit: %v", err)
	}
	var denied map[string]any
	if err := json.Unmarshal([]byte(deniedDetail), &denied); err != nil {
		t.Fatalf("denied audit json: %v", err)
	}
	if denied["reason"] != "forbidden" || int(denied["returned"].(float64)) != 0 {
		t.Fatalf("denied audit = %v", denied)
	}
}
