package nodes

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"autoai/agent/internal/common/v2proto"
)

func insertTestBot(t *testing.T, db *sql.DB, id, owner, title, status, wakeText, wakeCron string) {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339)
	if _, err := db.Exec(`DELETE FROM bots WHERE id = $1`, id); err != nil {
		t.Fatalf("cleanup bot %s: %v", id, err)
	}
	if _, err := db.Exec(`
		INSERT INTO bots (id, owner_user_id, title, session_id, status, wake_text, wake_cron, created_at, updated_at)
		VALUES ($1, $2, $3, '', $4, $5, $6, $7, $7)`,
		id, owner, title, status, wakeText, wakeCron, now); err != nil {
		t.Fatalf("insert bot %s: %v", id, err)
	}
}

func (e *apiTestEnv) createNode(t *testing.T, cookie *http.Cookie, nodeID, name string) (string, string) {
	t.Helper()
	code, parsed, raw := e.do(t, cookie, http.MethodPost, "/api/runtime/nodes", `{"nodeId":"`+nodeID+`","name":"`+name+`"}`)
	if code != http.StatusCreated {
		t.Fatalf("create node = %d body=%s", code, raw)
	}
	data := dataOf(t, parsed)
	nodeView := data["node"].(map[string]any)
	tokenView := data["token"].(map[string]any)
	return nodeView["id"].(string), tokenView["token"].(string)
}

func TestNodeBotsAssignLifecycle(t *testing.T) {
	e := newAPITestEnv(t)
	db := e.m.Store().db
	const nodeID = "rt-1111222233334444"
	nodeUUID, _ := e.createNode(t, e.alice, nodeID, "assign-node")

	insertTestBot(t, db, "bot-assign-a", "node-api-alice", "助手 A", "running", "看看邮件", `[{"id":"e1","expr":"*/5 * * * *","text":"巡检"}]`)
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM bots WHERE id IN ('bot-assign-a','bot-assign-b')`) })

	// 未分配时列表为空。
	code, list, raw := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeUUID+"/bots", "")
	if code != http.StatusOK || int(list["total"].(float64)) != 0 {
		t.Fatalf("initial list = %d body=%s", code, raw)
	}

	// 指派（node UUID 引用）：configVersion 从 1 递增到 2，租约 ~90s。
	code, assigned, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/bots", `{"botId":"bot-assign-a"}`)
	if code != http.StatusOK {
		t.Fatalf("assign = %d body=%s", code, raw)
	}
	items := dataOf(t, assigned)["assigned"].([]any)
	if len(items) != 1 {
		t.Fatalf("assigned len = %d", len(items))
	}
	first := items[0].(map[string]any)
	if first["botId"] != "bot-assign-a" || first["ownerNodeId"] != nodeID {
		t.Fatalf("assigned item = %v", first)
	}
	if v := int64(first["configVersion"].(float64)); v != 2 {
		t.Fatalf("configVersion = %d, want 2", v)
	}
	leaseRaw, _ := first["leaseExpiresAt"].(string)
	leaseAt, err := time.Parse(time.RFC3339Nano, leaseRaw)
	if err != nil {
		t.Fatalf("leaseExpiresAt = %q: %v", leaseRaw, err)
	}
	if d := time.Until(leaseAt); d < 60*time.Second || d > 120*time.Second {
		t.Fatalf("lease=%s (~%s), want ~90s", leaseRaw, d)
	}

	// 列表按 botId 升序，configVersion 同步。
	code, list, raw = e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeUUID+"/bots", "")
	if code != http.StatusOK {
		t.Fatalf("list = %d body=%s", code, raw)
	}
	items = list["data"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["botId"] != "bot-assign-a" {
		t.Fatalf("list items = %v", items)
	}

	// 重复指派（含重复 botIds 去重）：幂等成功，configVersion 单调递增到 3。
	code, again, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeID+"/bots", `{"botIds":["bot-assign-a","bot-assign-a"]}`)
	if code != http.StatusOK {
		t.Fatalf("re-assign = %d body=%s", code, raw)
	}
	items = dataOf(t, again)["assigned"].([]any)
	if len(items) != 1 {
		t.Fatalf("dedup assigned len = %d", len(items))
	}
	if v := int64(items[0].(map[string]any)["configVersion"].(float64)); v != 3 {
		t.Fatalf("re-assign configVersion = %d, want 3", v)
	}

	// 解绑：再次解绑返回 409。
	code, _, raw = e.do(t, e.alice, http.MethodDelete, "/api/runtime/nodes/"+nodeUUID+"/bots/bot-assign-a", "")
	if code != http.StatusOK {
		t.Fatalf("unassign = %d body=%s", code, raw)
	}
	code, _, raw = e.do(t, e.alice, http.MethodDelete, "/api/runtime/nodes/"+nodeUUID+"/bots/bot-assign-a", "")
	if code != http.StatusConflict {
		t.Fatalf("unassign again = %d body=%s, want 409", code, raw)
	}
	code, list, raw = e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeUUID+"/bots", "")
	if code != http.StatusOK || int(list["total"].(float64)) != 0 {
		t.Fatalf("list after unassign = %d body=%s", code, raw)
	}

	// 不存在的 bot → 404。
	if code, _, _ := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/bots", `{"botId":"bot-missing"}`); code != http.StatusNotFound {
		t.Fatalf("unknown bot = %d, want 404", code)
	}
}

func TestNodeBotsAuthIsolationAndValidation(t *testing.T) {
	e := newAPITestEnv(t)
	db := e.m.Store().db
	const aliceNodeID = "rt-aaaa000011112222"
	const bobNodeID = "rt-bbbb000011112222"
	aliceUUID, _ := e.createNode(t, e.alice, aliceNodeID, "alice-node")
	bobUUID, _ := e.createNode(t, e.bob, bobNodeID, "bob-node")
	insertTestBot(t, db, "bot-iso-a", "node-api-alice", "Alice Bot", "running", "", "")
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM bots WHERE id = 'bot-iso-a'`) })

	// 未登录 → 401。
	if code, _, _ := e.do(t, nil, http.MethodGet, "/api/runtime/nodes/"+aliceUUID+"/bots", ""); code != http.StatusUnauthorized {
		t.Fatalf("unauth list = %d", code)
	}
	if code, _, _ := e.do(t, nil, http.MethodPost, "/api/runtime/nodes/"+aliceUUID+"/bots", `{"botId":"bot-iso-a"}`); code != http.StatusUnauthorized {
		t.Fatalf("unauth assign = %d", code)
	}

	// bob 访问 alice 的节点 → 404（不可区分）。
	if code, _, _ := e.do(t, e.bob, http.MethodGet, "/api/runtime/nodes/"+aliceUUID+"/bots", ""); code != http.StatusNotFound {
		t.Fatalf("bob list alice node = %d, want 404", code)
	}
	if code, _, _ := e.do(t, e.bob, http.MethodPost, "/api/runtime/nodes/"+aliceUUID+"/bots", `{"botId":"bot-iso-a"}`); code != http.StatusNotFound {
		t.Fatalf("bob assign to alice node = %d, want 404", code)
	}

	// bob 把自己的节点填 alice 的 bot → 403（越权）。
	if code, _, _ := e.do(t, e.bob, http.MethodPost, "/api/runtime/nodes/"+bobUUID+"/bots", `{"botId":"bot-iso-a"}`); code != http.StatusForbidden {
		t.Fatalf("bob assign alice bot = %d, want 403", code)
	}

	// 参数校验。
	if code, _, _ := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+aliceUUID+"/bots", `{"botIds":[]}`); code != http.StatusBadRequest {
		t.Fatalf("empty botIds = %d, want 400", code)
	}
	if code, _, _ := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+aliceUUID+"/bots", `{bad`); code != http.StatusBadRequest {
		t.Fatalf("bad json = %d, want 400", code)
	}
	if code, _, _ := e.do(t, e.alice, http.MethodPut, "/api/runtime/nodes/"+aliceUUID+"/bots", `{}`); code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT bots = %d, want 405", code)
	}
	if code, _, _ := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+aliceUUID+"/bots/bot-iso-a", ""); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET bot item = %d, want 405", code)
	}

	// 删除节点会释放其名下 bot 绑定。
	code, _, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+aliceUUID+"/bots", `{"botId":"bot-iso-a"}`)
	if code != http.StatusOK {
		t.Fatalf("assign before delete = %d body=%s", code, raw)
	}
	if code, _, raw := e.do(t, e.alice, http.MethodDelete, "/api/runtime/nodes/"+aliceUUID, ""); code != http.StatusOK {
		t.Fatalf("delete node = %d body=%s", code, raw)
	}
	var owner string
	if err := db.QueryRow(`SELECT owner_node_id FROM bots WHERE id = 'bot-iso-a'`).Scan(&owner); err != nil {
		t.Fatalf("query owner: %v", err)
	}
	if owner != "" {
		t.Fatalf("owner_node_id after node delete = %q, want empty", owner)
	}
}

func TestNodeBotsLeaseExpiryAndReassign(t *testing.T) {
	e := newAPITestEnv(t)
	db := e.m.Store().db
	const nodeA = "rt-cccc000011112222"
	const nodeB = "rt-dddd000011112222"
	uuidA, _ := e.createNode(t, e.alice, nodeA, "node-a")
	uuidB, _ := e.createNode(t, e.alice, nodeB, "node-b")
	insertTestBot(t, db, "bot-lease-a", "node-api-alice", "Lease Bot", "running", "", "")
	insertTestBot(t, db, "bot-lease-b", "node-api-alice", "Expired Bot", "running", "", "")
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM bots WHERE id LIKE 'bot-lease-%'`) })

	// 指派到 A。
	code, _, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+uuidA+"/bots", `{"botId":"bot-lease-a"}`)
	if code != http.StatusOK {
		t.Fatalf("assign A = %d body=%s", code, raw)
	}
	// 租约未过期 → 指派到 B 冲突 409。
	if code, _, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+uuidB+"/bots", `{"botId":"bot-lease-a"}`); code != http.StatusConflict {
		t.Fatalf("assign B while leased = %d body=%s, want 409", code, raw)
	}
	// 人为让租约过期 → 可重指派到 B，且 A 列表不再有它。
	if _, err := db.Exec(`UPDATE bots SET lease_expires_at = NOW() - interval '5 seconds' WHERE id = 'bot-lease-a'`); err != nil {
		t.Fatalf("expire lease: %v", err)
	}
	code, reassigned, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+uuidB+"/bots", `{"botId":"bot-lease-a"}`)
	if code != http.StatusOK {
		t.Fatalf("reassign B after expiry = %d body=%s", code, raw)
	}
	items := dataOf(t, reassigned)["assigned"].([]any)
	if items[0].(map[string]any)["ownerNodeId"] != nodeB {
		t.Fatalf("reassigned owner = %v", items[0])
	}
	code, listA, raw := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+uuidA+"/bots", "")
	if code != http.StatusOK || int(listA["total"].(float64)) != 0 {
		t.Fatalf("node A list after reassign = %d body=%s", code, raw)
	}

	// 过期回收：bot-lease-b 指派到 A 后过期，GET 列表触发回收（owner 清空、configVersion 递增）。
	if code, _, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+uuidA+"/bots", `{"botId":"bot-lease-b"}`); code != http.StatusOK {
		t.Fatalf("assign lease-b = %d body=%s", code, raw)
	}
	var beforeVersion int64
	if err := db.QueryRow(`SELECT config_version FROM bots WHERE id = 'bot-lease-b'`).Scan(&beforeVersion); err != nil {
		t.Fatalf("query version: %v", err)
	}
	if _, err := db.Exec(`UPDATE bots SET lease_expires_at = NOW() - interval '1 second' WHERE id = 'bot-lease-b'`); err != nil {
		t.Fatalf("expire lease-b: %v", err)
	}
	code, listA, raw = e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+uuidA+"/bots", "")
	if code != http.StatusOK || int(listA["total"].(float64)) != 0 {
		t.Fatalf("node A list after expiry = %d body=%s", code, raw)
	}
	var (
		owner   string
		version int64
		lease   sql.NullTime
	)
	if err := db.QueryRow(`SELECT owner_node_id, config_version, lease_expires_at FROM bots WHERE id = 'bot-lease-b'`).Scan(&owner, &version, &lease); err != nil {
		t.Fatalf("query lease-b: %v", err)
	}
	if owner != "" || lease.Valid || version != beforeVersion+1 {
		t.Fatalf("reclaimed bot = owner=%q leaseValid=%v version=%d (before %d)", owner, lease.Valid, version, beforeVersion)
	}

	// 心跳续租：模拟在线心跳后租约延长（直接调用同时验证续租 SQL）。
	if _, err := db.Exec(`UPDATE bots SET owner_node_id = $1, lease_expires_at = NOW() + interval '10 seconds' WHERE id = 'bot-lease-b'`, nodeA); err != nil {
		t.Fatalf("set short lease: %v", err)
	}
	if err := e.m.renewNodeLeases(context.Background(), nodeA); err != nil {
		t.Fatalf("renewNodeLeases: %v", err)
	}
	if err := db.QueryRow(`SELECT lease_expires_at FROM bots WHERE id = 'bot-lease-b'`).Scan(&lease); err != nil {
		t.Fatalf("query renewed lease: %v", err)
	}
	if !lease.Valid || time.Until(lease.Time) < 60*time.Second {
		t.Fatalf("renewed lease = %v", lease)
	}
	// 回收不影响未过期租约。
	if n, err := e.m.ReclaimExpiredLeases(context.Background()); err != nil || n != 0 {
		t.Fatalf("reclaim unexpired = %d, %v", n, err)
	}
}

func TestNodeAssignFramesContent(t *testing.T) {
	e := newAPITestEnv(t)
	db := e.m.Store().db
	const nodeID = "rt-eeee000011112222"
	nodeUUID, _ := e.createNode(t, e.alice, nodeID, "frames-node")
	insertTestBot(t, db, "bot-frame-a", "node-api-alice", "Frame Bot", "paused", "写日报", `[{"id":"m1","expr":"0 9 * * *","text":"晨会","tz":"Asia/Shanghai"}]`)
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM bots WHERE id = 'bot-frame-a'`) })

	code, _, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/bots", `{"botId":"bot-frame-a"}`)
	if code != http.StatusOK {
		t.Fatalf("assign = %d body=%s", code, raw)
	}
	bot, err := e.m.loadLeasedBot(context.Background(), "bot-frame-a")
	if err != nil {
		t.Fatalf("load bot: %v", err)
	}
	frames, err := e.m.encodeBotFrames(context.Background(), nodeID, bot)
	if err != nil {
		t.Fatalf("encode frames: %v", err)
	}
	if len(frames) != 2 {
		t.Fatalf("frames = %d, want 2 (assign+config)", len(frames))
	}
	assignEnv, err := v2proto.Decode(frames[0])
	if err != nil {
		t.Fatalf("decode assign: %v", err)
	}
	configEnv, err := v2proto.Decode(frames[1])
	if err != nil {
		t.Fatalf("decode config: %v", err)
	}
	if assignEnv.Type != v2proto.MsgBotAssign || assignEnv.BotID != "bot-frame-a" || assignEnv.NodeID != nodeID {
		t.Fatalf("assign env = %+v", assignEnv)
	}
	if configEnv.Type != v2proto.MsgBotConfig || configEnv.BotID != "bot-frame-a" {
		t.Fatalf("config env = %+v", configEnv)
	}
	if int64(assignEnv.Data["configVersion"].(float64)) != 2 {
		t.Fatalf("assign configVersion = %v", assignEnv.Data["configVersion"])
	}
	if int(assignEnv.Data["leaseSec"].(float64)) != defaultLeaseSec {
		t.Fatalf("leaseSec = %v", assignEnv.Data["leaseSec"])
	}
	fields, _ := json.Marshal(assignEnv.Data["bot"])
	var botFields map[string]any
	if err := json.Unmarshal(fields, &botFields); err != nil {
		t.Fatalf("decode bot fields: %v", err)
	}
	if botFields["name"] != "Frame Bot" || botFields["enabled"] != false || botFields["wakeText"] != "写日报" {
		t.Fatalf("bot fields = %s", string(fields))
	}
	cron, _ := botFields["wakeCron"].([]any)
	if len(cron) != 1 {
		t.Fatalf("wakeCron = %v", botFields["wakeCron"])
	}
	cronEntry := cron[0].(map[string]any)
	if cronEntry["id"] != "m1" || cronEntry["expr"] != "0 9 * * *" || cronEntry["text"] != "晨会" {
		t.Fatalf("wakeCron entry = %v", cronEntry)
	}
	tools, _ := botFields["tools"].(map[string]any)
	exec, _ := tools["exec"].(map[string]any)
	if tools["allowWrite"] != true || exec["enabled"] != false {
		t.Fatalf("tools = %v", tools)
	}
	// config patch 与 assign.bot 同内容。
	patchJSON, _ := json.Marshal(configEnv.Data["patch"])
	if string(patchJSON) != string(fields) {
		t.Fatalf("patch != bot fields:\n%s\n%s", patchJSON, fields)
	}
}
