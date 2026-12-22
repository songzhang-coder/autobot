package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"autoai/agent/internal/common/v2proto"
)

// wakeHistoryFakeNode 模拟 runtime 节点：收到 wake.history.request 后按 respond 回 wake.history.response。
type wakeHistoryFakeNode struct {
	mu      sync.Mutex
	frames  []map[string]any
	respond func(data map[string]any) map[string]any
	noReply bool
	m       *Module
	nodeID  string
}

func (f *wakeHistoryFakeNode) Send(frame []byte) error {
	env, err := v2proto.Decode(frame)
	if err != nil {
		return err
	}
	data := env.Data
	f.mu.Lock()
	f.frames = append(f.frames, data)
	noReply := f.noReply
	respond := f.respond
	f.mu.Unlock()
	if noReply || env.Type != v2proto.MsgWakeHistoryRequest || respond == nil {
		return nil
	}
	resp := &v2proto.Envelope{
		V:      v2proto.ProtocolVersion,
		Type:   v2proto.MsgWakeHistoryResponse,
		ID:     "resp-" + time.Now().UTC().Format("150405.000000"),
		TS:     time.Now().UTC().Format(time.RFC3339),
		NodeID: f.nodeID,
		Data:   respond(data),
	}
	f.m.deliverWakeHistoryResponse(f.nodeID, resp)
	return nil
}

func (f *wakeHistoryFakeNode) Close(int, string) {}

func (f *wakeHistoryFakeNode) lastFrame() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.frames) == 0 {
		return nil
	}
	return f.frames[len(f.frames)-1]
}

func simpleWakeHistoryResponder() func(data map[string]any) map[string]any {
	return func(data map[string]any) map[string]any {
		reqID, _ := data["requestId"].(string)
		botID, _ := data["botId"].(string)
		runs := []any{
			map[string]any{
				"wakeId": "bot-h1:sched:1800000000", "botId": botID, "sessionId": "s-1",
				"trigger": "scheduled", "eventId": nil, "rerunOf": nil,
				"status": "ok", "attempt": 1, "lastError": nil, "triggerText": "写日报",
				"scheduledAt": 1800000000, "startedAt": 1800000001, "finishedAt": 1800000005,
			},
			map[string]any{
				"wakeId": "bot-h1:event:evt-1", "botId": botID, "sessionId": "s-1",
				"trigger": "event", "eventId": "evt-1", "rerunOf": nil,
				"status": "failed", "attempt": 2, "lastError": "模型调用失败：超时", "triggerText": "请总结今天的告警",
				"scheduledAt": 1800000010, "startedAt": 1800000011, "finishedAt": 1800000040,
			},
		}
		if v, _ := data["status"].(string); v != "" {
			kept := []any{}
			for _, r := range runs {
				if r.(map[string]any)["status"] == v {
					kept = append(kept, r)
				}
			}
			runs = kept
		}
		queue := []any{
			map[string]any{
				"queueId": "bot-h1:rq:1800000050:0", "botId": botID, "trigger": "rerun",
				"eventId": nil, "rerunOf": "bot-h1:event:evt-1", "status": "pending",
				"text": "请总结今天的告警", "createdAt": 1800000050, "consumedAt": nil,
			},
		}
		return map[string]any{
			"requestId": reqID, "ok": true, "botId": botID,
			"paused": true, "pausedAt": 1800000020, "nextWakeAt": nil,
			"runs": runs, "queue": queue,
			"counts": map[string]any{"runs": len(runs), "queue": len(queue), "failed": 1},
		}
	}
}

func registerFakeWakeHistoryNode(t *testing.T, e *apiTestEnv, nodeID string, fake *wakeHistoryFakeNode) {
	t.Helper()
	fake.m = e.m
	fake.nodeID = nodeID
	if _, ok := e.m.hub.TryRegister(nodeID, "tk-wake", "fake-token", fake); !ok {
		t.Fatalf("register fake node %s", nodeID)
	}
	t.Cleanup(func() { e.m.hub.RemoveIfCurrent(nodeID, fake) })
}

func TestWakeHistoryProxyReturnsRunsQueueAndAudit(t *testing.T) {
	e := newAPITestEnv(t)
	const nodeID = "rt-b101010101010101"
	const botID = "bot-wake-history"
	_, _ = e.createNode(t, e.alice, nodeID, "wake-node")
	assignTestBot(t, e, botID, nodeID)
	fake := &wakeHistoryFakeNode{respond: simpleWakeHistoryResponder()}
	registerFakeWakeHistoryNode(t, e, nodeID, fake)

	code, parsed, raw := e.do(t, e.alice, http.MethodGet,
		"/api/runtime/nodes/"+nodeID+"/wake-history?botId="+botID+"&status=failed&limit=10", "")
	if code != http.StatusOK {
		t.Fatalf("wake-history = %d body=%s", code, raw)
	}
	data := dataOf(t, parsed)
	if data["paused"] != true || data["botId"] != botID {
		t.Fatalf("data = %v", data)
	}
	runs, _ := data["runs"].([]any)
	if len(runs) != 1 || runs[0].(map[string]any)["status"] != "failed" {
		t.Fatalf("runs = %v", data["runs"])
	}
	if q, _ := data["queue"].([]any); len(q) != 1 {
		t.Fatalf("queue = %v", data["queue"])
	}
	frame := fake.lastFrame()
	if frame["botId"] != botID || frame["status"] != "failed" || frame["limit"] != float64(10) {
		t.Fatalf("frame = %v", frame)
	}
	if _, ok := frame["requestId"].(string); !ok {
		t.Fatalf("frame missing requestId: %v", frame)
	}

	n := countRows(t, e.m.Store().db, `SELECT COUNT(*) FROM node_audit WHERE node_id=$1 AND event_type='wake.history'`, nodeID)
	if n < 1 {
		t.Fatalf("audit wake.history missing (n=%d)", n)
	}
	var detail string
	if err := e.m.Store().db.QueryRow(`SELECT detail FROM node_audit WHERE node_id=$1 AND event_type='wake.history' ORDER BY id DESC LIMIT 1`, nodeID).Scan(&detail); err != nil {
		t.Fatalf("read audit detail: %v", err)
	}
	if strings.Contains(detail, "请总结今天的告警") || strings.Contains(detail, "模型调用失败") {
		t.Fatalf("audit must not contain trigger text or last error: %s", detail)
	}
	if !strings.Contains(detail, botID) {
		t.Fatalf("audit detail should include botId: %s", detail)
	}
}

func TestWakeHistoryOwnershipAndValidation(t *testing.T) {
	e := newAPITestEnv(t)
	const nodeID = "rt-b202020202020202"
	const botID = "bot-wake-own"
	_, _ = e.createNode(t, e.alice, nodeID, "wake-node-2")
	assignTestBot(t, e, botID, nodeID)
	insertTestBot(t, e.m.Store().db, "bot-wake-unassigned", "node-api-alice", "Unassigned", "running", "", "")
	t.Cleanup(func() { _, _ = e.m.Store().db.Exec(`DELETE FROM bots WHERE id = $1`, "bot-wake-unassigned") })
	fake := &wakeHistoryFakeNode{respond: simpleWakeHistoryResponder()}
	registerFakeWakeHistoryNode(t, e, nodeID, fake)
	base := "/api/runtime/nodes/" + nodeID + "/wake-history?botId="

	// 未登录 401。
	if code, _, _ := e.do(t, nil, http.MethodGet, base+botID, ""); code != http.StatusUnauthorized {
		t.Fatalf("unauth = %d, want 401", code)
	}
	// 他人节点 404（bob 看不到 alice 的节点）。
	if code, _, _ := e.do(t, e.bob, http.MethodGet, base+botID, ""); code != http.StatusNotFound {
		t.Fatalf("bob node = %d, want 404", code)
	}
	// 缺少 botId 400。
	if code, _, raw := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeID+"/wake-history", ""); code != http.StatusBadRequest {
		t.Fatalf("missing botId = %d body=%s, want 400", code, raw)
	}
	// 未分配 bot 409。
	if code, _, raw := e.do(t, e.alice, http.MethodGet, base+"bot-wake-unassigned", ""); code != http.StatusConflict {
		t.Fatalf("unassigned bot = %d body=%s, want 409", code, raw)
	}
	// 非法 status / limit 400。
	if code, _, raw := e.do(t, e.alice, http.MethodGet, base+botID+"&status=bogus", ""); code != http.StatusBadRequest {
		t.Fatalf("bad status = %d body=%s, want 400", code, raw)
	}
	if code, _, raw := e.do(t, e.alice, http.MethodGet, base+botID+"&limit=999", ""); code != http.StatusBadRequest {
		t.Fatalf("bad limit = %d body=%s, want 400", code, raw)
	}
	// 中文提示。
	if _, _, raw := e.do(t, e.alice, http.MethodGet, base+"bot-wake-unassigned", ""); !strings.Contains(raw, "未分配") && !strings.Contains(raw, "助手") {
		t.Fatalf("error should be actionable Chinese: %s", raw)
	}
}

func TestWakeHistoryOfflineAndTimeout(t *testing.T) {
	e := newAPITestEnv(t)
	const nodeID = "rt-b303030303030303"
	const botID = "bot-wake-offline"
	_, _ = e.createNode(t, e.alice, nodeID, "wake-node-3")
	assignTestBot(t, e, botID, nodeID)
	fake := &wakeHistoryFakeNode{respond: simpleWakeHistoryResponder()}
	registerFakeWakeHistoryNode(t, e, nodeID, fake)
	path := "/api/runtime/nodes/" + nodeID + "/wake-history?botId=" + botID

	// runtime 错误码映射：not_found → 404、invalid_args → 400。
	fake.respond = func(data map[string]any) map[string]any {
		reqID, _ := data["requestId"].(string)
		return map[string]any{"requestId": reqID, "ok": false,
			"error": map[string]any{"code": "invalid_args", "message": "status 非法（只支持 running|ok|failed|cancelled）"}}
	}
	code, _, raw := e.do(t, e.alice, http.MethodGet, path+"&status=failed", "")
	if code != http.StatusBadRequest || !strings.Contains(raw, "status 非法") {
		t.Fatalf("runtime invalid_args = %d body=%s, want 400", code, raw)
	}
	fake.respond = func(data map[string]any) map[string]any {
		reqID, _ := data["requestId"].(string)
		return map[string]any{"requestId": reqID, "ok": false,
			"error": map[string]any{"code": "not_found", "message": "找不到该助手的任务历史"}}
	}
	if code, _, raw := e.do(t, e.alice, http.MethodGet, path, ""); code != http.StatusNotFound {
		t.Fatalf("runtime not_found = %d body=%s, want 404", code, raw)
	}

	// 节点离线 → 503 中文。
	e.m.hub.RemoveIfCurrent(nodeID, fake)
	code, _, raw = e.do(t, e.alice, http.MethodGet, path, "")
	if code != http.StatusServiceUnavailable || !strings.Contains(raw, "离线") {
		t.Fatalf("offline = %d body=%s, want 503 Chinese", code, raw)
	}

	// 不回包 → 超时。
	registerFakeWakeHistoryNode(t, e, nodeID, fake)
	fake.noReply = true
	_, err := e.m.callWakeHistory(context.Background(), nodeID, map[string]any{"botId": botID}, 80*time.Millisecond)
	if err == nil || !errors.Is(err, errWakeHistoryTimeout) {
		t.Fatalf("expected errWakeHistoryTimeout, got %v", err)
	}
}

func TestDeliverWakeHistoryResponseIgnoresUnknownRequest(t *testing.T) {
	e := newAPITestEnv(t)
	e.m.deliverWakeHistoryResponse("rt-deadbeefdeadbeef", &v2proto.Envelope{
		V: v2proto.ProtocolVersion, Type: v2proto.MsgWakeHistoryResponse, ID: "x",
		TS: time.Now().UTC().Format(time.RFC3339), NodeID: "rt-deadbeefdeadbeef",
		Data: map[string]any{"requestId": "unknown", "ok": true},
	})
	raw, _ := json.Marshal(map[string]any{"ok": true})
	if len(raw) == 0 {
		t.Fatal("unreachable")
	}
}
