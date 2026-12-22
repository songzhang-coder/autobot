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

// memoryFakeNode 模拟一个 runtime 节点连接：收到 memory.request 后按 action 回 memory.response。
type memoryFakeNode struct {
	mu       sync.Mutex
	frames   []map[string]any
	respond  func(data map[string]any) map[string]any
	noReply  bool
	closed   bool
	m        *Module
	nodeID   string
	sendHook func(frame []byte)
}

func (f *memoryFakeNode) Send(frame []byte) error {
	env, err := v2proto.Decode(frame)
	if err != nil {
		return err
	}
	data := env.Data
	f.mu.Lock()
	f.frames = append(f.frames, data)
	hook := f.sendHook
	noReply := f.noReply
	respond := f.respond
	f.mu.Unlock()
	if hook != nil {
		hook(frame)
	}
	if noReply || env.Type != v2proto.MsgMemoryRequest {
		return nil
	}
	if respond == nil {
		return nil
	}
	respData := respond(data)
	respEnv := &v2proto.Envelope{
		V:      v2proto.ProtocolVersion,
		Type:   v2proto.MsgMemoryResponse,
		ID:     "resp-" + time.Now().UTC().Format("150405.000000"),
		TS:     time.Now().UTC().Format(time.RFC3339),
		NodeID: f.nodeID,
		Data:   respData,
	}
	f.m.deliverMemoryResponse(f.nodeID, respEnv)
	return nil
}

func (f *memoryFakeNode) Close(code int, reason string) {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
}

func (f *memoryFakeNode) lastFrame() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.frames) == 0 {
		return nil
	}
	return f.frames[len(f.frames)-1]
}

func (f *memoryFakeNode) frameCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.frames)
}

// simpleMemoryResponder 用进程内 map 模拟 runtime 的 memories 表（只覆盖测试用动作）。
func simpleMemoryResponder() func(data map[string]any) map[string]any {
	var mu sync.Mutex
	rows := map[string]map[string]any{}
	seq := 0
	return func(data map[string]any) map[string]any {
		mu.Lock()
		defer mu.Unlock()
		action, _ := data["action"].(string)
		reqID, _ := data["requestId"].(string)
		resp := map[string]any{"requestId": reqID, "ok": true, "action": action}
		switch action {
		case "list", "search":
			items := []any{}
			for _, row := range rows {
				items = append(items, row)
			}
			resp["items"] = items
		case "add":
			seq++
			id := "mem-test-" + time.Now().UTC().Format("150405") + "-" + string(rune('a'+seq%26))
			row := map[string]any{
				"id": id, "botId": data["botId"], "layer": data["layer"], "key": data["key"],
				"content": data["content"], "source": "web", "provenance": "", "createdAt": 100, "updatedAt": 100,
			}
			rows[id] = row
			resp["item"] = row
		case "update":
			id, _ := data["id"].(string)
			row, ok := rows[id]
			if !ok {
				return map[string]any{"requestId": reqID, "ok": false, "action": action,
					"error": map[string]any{"code": "not_found", "message": "记忆不存在或已被忘记，请刷新列表后重试"}}
			}
			if v, ok := data["layer"].(string); ok && v != "" {
				row["layer"] = v
			}
			if v, ok := data["key"].(string); ok {
				row["key"] = v
			}
			if v, ok := data["content"].(string); ok {
				row["content"] = v
			}
			row["updatedAt"] = 200
			resp["item"] = row
		case "forget":
			id, _ := data["id"].(string)
			_, ok := rows[id]
			if ok {
				delete(rows, id)
			}
			resp["forgotten"] = ok
		default:
			return map[string]any{"requestId": reqID, "ok": false, "action": action,
				"error": map[string]any{"code": "invalid_args", "message": "记忆 action 非法"}}
		}
		return resp
	}
}

func registerFakeMemoryNode(t *testing.T, e *apiTestEnv, nodeID string, fake *memoryFakeNode) {
	t.Helper()
	fake.m = e.m
	fake.nodeID = nodeID
	if _, ok := e.m.hub.TryRegister(nodeID, "tk-fake", "fake-token", fake); !ok {
		t.Fatalf("register fake node %s", nodeID)
	}
	t.Cleanup(func() { e.m.hub.RemoveIfCurrent(nodeID, fake) })
}

func assignTestBot(t *testing.T, e *apiTestEnv, botID, nodeID string) {
	t.Helper()
	insertTestBot(t, e.m.Store().db, botID, "node-api-alice", "Memory Bot", "running", "", "")
	if _, err := e.m.Store().db.Exec(`UPDATE bots SET owner_node_id = $2 WHERE id = $1`, botID, nodeID); err != nil {
		t.Fatalf("assign bot %s: %v", botID, err)
	}
	t.Cleanup(func() { _, _ = e.m.Store().db.Exec(`DELETE FROM bots WHERE id = $1`, botID) })
}

func TestMemoryProxyCRUDAndAudit(t *testing.T) {
	e := newAPITestEnv(t)
	const nodeID = "rt-a101010101010101"
	const botID = "bot-mem-proxy"
	_, _ = e.createNode(t, e.alice, nodeID, "mem-node")
	assignTestBot(t, e, botID, nodeID)
	fake := &memoryFakeNode{respond: simpleMemoryResponder()}
	registerFakeMemoryNode(t, e, nodeID, fake)

	// 新建：POST /api/runtime/nodes/<ref>/memories
	code, parsed, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeID+"/memories",
		`{"botId":"`+botID+`","layer":"projects","key":"alpha","content":"项目 alpha 用 Rust"}`)
	if code != http.StatusCreated {
		t.Fatalf("create memory = %d body=%s", code, raw)
	}
	item := dataOf(t, parsed)["item"].(map[string]any)
	memID, _ := item["id"].(string)
	if memID == "" || item["source"] != "web" {
		t.Fatalf("created item = %v", item)
	}
	frame := fake.lastFrame()
	if frame["action"] != "add" || frame["botId"] != botID || frame["content"] != "项目 alpha 用 Rust" {
		t.Fatalf("memory.request add frame = %v", frame)
	}
	if _, ok := frame["source"]; ok {
		t.Fatalf("source must be decided by runtime (web), got frame=%v", frame)
	}

	// 列表 + 搜索。
	code, parsed, raw = e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeID+"/memories?botId="+botID+"&layer=projects&limit=20", "")
	if code != http.StatusOK {
		t.Fatalf("list memories = %d body=%s", code, raw)
	}
	if items, _ := dataOf(t, parsed)["items"].([]any); len(items) != 1 {
		t.Fatalf("list items = %v", dataOf(t, parsed)["items"])
	}
	code, _, raw = e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeID+"/memories?botId="+botID+"&q=alpha", "")
	if code != http.StatusOK {
		t.Fatalf("search memories = %d body=%s", code, raw)
	}
	if fake.lastFrame()["action"] != "search" || fake.lastFrame()["query"] != "alpha" {
		t.Fatalf("search frame = %v", fake.lastFrame())
	}

	// 编辑：PATCH /api/runtime/nodes/<ref>/memories/<id>
	code, parsed, raw = e.do(t, e.alice, http.MethodPatch, "/api/runtime/nodes/"+nodeID+"/memories/"+memID,
		`{"botId":"`+botID+`","layer":"profile","key":"alpha-v2","content":"更新后的偏好"}`)
	if code != http.StatusOK {
		t.Fatalf("update memory = %d body=%s", code, raw)
	}
	updated := dataOf(t, parsed)["item"].(map[string]any)
	if updated["layer"] != "profile" || updated["content"] != "更新后的偏好" {
		t.Fatalf("updated item = %v", updated)
	}
	if fake.lastFrame()["action"] != "update" || fake.lastFrame()["id"] != memID {
		t.Fatalf("update frame = %v", fake.lastFrame())
	}

	// 忘记：DELETE /api/runtime/nodes/<ref>/memories/<id>?botId=...
	code, parsed, raw = e.do(t, e.alice, http.MethodDelete, "/api/runtime/nodes/"+nodeID+"/memories/"+memID+"?botId="+botID, "")
	if code != http.StatusOK {
		t.Fatalf("forget memory = %d body=%s", code, raw)
	}
	if dataOf(t, parsed)["forgotten"] != true {
		t.Fatalf("forget data = %v", dataOf(t, parsed))
	}

	// 审计只记元信息，不含正文；至少覆盖 add/list/search/update/forget。
	for _, evt := range []string{"memory.add", "memory.list", "memory.search", "memory.update", "memory.forget"} {
		n := countRows(t, e.m.Store().db, `SELECT COUNT(*) FROM node_audit WHERE node_id=$1 AND event_type=$2`, nodeID, evt)
		if n < 1 {
			t.Fatalf("audit missing %s (n=%d)", evt, n)
		}
	}
	var detail string
	if err := e.m.Store().db.QueryRow(`SELECT detail FROM node_audit WHERE node_id=$1 AND event_type='memory.add' ORDER BY id DESC LIMIT 1`, nodeID).Scan(&detail); err != nil {
		t.Fatalf("read audit detail: %v", err)
	}
	if strings.Contains(detail, "项目 alpha 用 Rust") {
		t.Fatalf("audit must not contain memory content: %s", detail)
	}
	if !strings.Contains(detail, botID) {
		t.Fatalf("audit detail should include botId: %s", detail)
	}
}

func TestMemoryProxyOwnershipAndValidation(t *testing.T) {
	e := newAPITestEnv(t)
	const nodeID = "rt-a202020202020202"
	const botID = "bot-mem-own"
	_, _ = e.createNode(t, e.alice, nodeID, "mem-node-2")
	assignTestBot(t, e, botID, nodeID)
	// 未分配的 bot（alice 自己的，但 owner_node_id 为空）。
	insertTestBot(t, e.m.Store().db, "bot-mem-unassigned", "node-api-alice", "Unassigned", "running", "", "")
	t.Cleanup(func() { _, _ = e.m.Store().db.Exec(`DELETE FROM bots WHERE id = $1`, "bot-mem-unassigned") })
	fake := &memoryFakeNode{respond: simpleMemoryResponder()}
	registerFakeMemoryNode(t, e, nodeID, fake)

	// 未登录 401。
	if code, _, _ := e.do(t, nil, http.MethodGet, "/api/runtime/nodes/"+nodeID+"/memories?botId="+botID, ""); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated = %d, want 401", code)
	}
	// 别人的节点 → 404。
	if code, _, _ := e.do(t, e.bob, http.MethodGet, "/api/runtime/nodes/"+nodeID+"/memories?botId="+botID, ""); code != http.StatusNotFound {
		t.Fatalf("bob list = %d, want 404", code)
	}
	// 缺 botId → 400。
	if code, _, _ := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeID+"/memories", ""); code != http.StatusBadRequest {
		t.Fatalf("missing botId = %d, want 400", code)
	}
	// 未分配给该节点的 bot → 409，且不向 runtime 发帧。
	before := fake.frameCount()
	code, _, raw := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeID+"/memories?botId=bot-mem-unassigned", "")
	if code != http.StatusConflict {
		t.Fatalf("unassigned bot = %d body=%s, want 409", code, raw)
	}
	if fake.frameCount() != before {
		t.Fatalf("unassigned bot must not reach runtime, frames=%d", fake.frameCount()-before)
	}
	// 非法 layer → 400（网关本地校验，不发帧）。
	before = fake.frameCount()
	code, _, _ = e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeID+"/memories?botId="+botID+"&layer=secret", "")
	if code != http.StatusBadRequest {
		t.Fatalf("invalid layer = %d, want 400", code)
	}
	if fake.frameCount() != before {
		t.Fatalf("invalid layer must not reach runtime")
	}
	// 新建空正文 → 400。
	code, _, _ = e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeID+"/memories",
		`{"botId":"`+botID+`","layer":"profile","content":"   "}`)
	if code != http.StatusBadRequest {
		t.Fatalf("empty content = %d, want 400", code)
	}
	// 节点离线（无连接）→ 409/503，中文下一步。
	offline := e.m.hub.ActiveConns(nodeID)
	_ = offline
	e.m.hub.RemoveIfCurrent(nodeID, fake)
	code, _, raw = e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeID+"/memories?botId="+botID, "")
	if code != http.StatusConflict && code != http.StatusServiceUnavailable {
		t.Fatalf("offline node = %d body=%s, want 409/503", code, raw)
	}
	if !strings.Contains(raw, "离线") && !strings.Contains(raw, "在线") {
		t.Fatalf("offline error should be actionable Chinese: %s", raw)
	}
}

func TestMemoryProxyMapsRuntimeErrors(t *testing.T) {
	e := newAPITestEnv(t)
	const nodeID = "rt-a303030303030303"
	const botID = "bot-mem-err"
	_, _ = e.createNode(t, e.alice, nodeID, "mem-node-3")
	assignTestBot(t, e, botID, nodeID)
	fake := &memoryFakeNode{respond: func(data map[string]any) map[string]any {
		reqID, _ := data["requestId"].(string)
		return map[string]any{"requestId": reqID, "ok": false, "action": data["action"],
			"error": map[string]any{"code": "not_found", "message": "记忆不存在或已被忘记，请刷新列表后重试"}}
	}}
	registerFakeMemoryNode(t, e, nodeID, fake)
	code, _, raw := e.do(t, e.alice, http.MethodPatch, "/api/runtime/nodes/"+nodeID+"/memories/mem-x",
		`{"botId":"`+botID+`","content":"x"}`)
	if code != http.StatusNotFound {
		t.Fatalf("runtime not_found = %d body=%s, want 404", code, raw)
	}
	if !strings.Contains(raw, "记忆不存在") {
		t.Fatalf("mapped message = %s", raw)
	}
	// runtime invalid_args → 400。
	fake.respond = func(data map[string]any) map[string]any {
		reqID, _ := data["requestId"].(string)
		return map[string]any{"requestId": reqID, "ok": false, "action": data["action"],
			"error": map[string]any{"code": "invalid_args", "message": "记忆层非法：bad（只支持 profile|projects|episodic）"}}
	}
	code, _, raw = e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeID+"/memories",
		`{"botId":"`+botID+`","layer":"profile","content":"x"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("runtime invalid_args = %d body=%s, want 400", code, raw)
	}
	// 超时 → 504，中文提示。
	fake.respond = nil
	fake.noReply = true
	data, err := e.m.callMemory(context.Background(), nodeID, map[string]any{
		"botId": botID, "action": "list",
	}, 80*time.Millisecond)
	if err == nil {
		t.Fatalf("expected timeout error, got data=%v", data)
	}
	if !errors.Is(err, errMemoryTimeout) {
		t.Fatalf("expected errMemoryTimeout, got %v", err)
	}
}

func TestDeliverMemoryResponseIgnoresUnknownRequest(t *testing.T) {
	e := newAPITestEnv(t)
	// 未知 requestId 直接忽略（不 panic、不阻塞）。
	e.m.deliverMemoryResponse("rt-deadbeefdeadbeef", &v2proto.Envelope{
		V: v2proto.ProtocolVersion, Type: v2proto.MsgMemoryResponse, ID: "x", TS: time.Now().UTC().Format(time.RFC3339),
		NodeID: "rt-deadbeefdeadbeef", Data: map[string]any{"requestId": "unknown", "ok": true},
	})
	raw, _ := json.Marshal(map[string]any{"ok": true})
	if len(raw) == 0 {
		t.Fatal("unreachable")
	}
}
