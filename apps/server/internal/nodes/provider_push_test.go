package nodes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"autoai/agent/internal/common/v2proto"
)

// recordingConn 是测试用 hub 连接：记录所有发送帧，Close 标记。
type recordingConn struct {
	mu     sync.Mutex
	frames [][]byte
	closed bool
}

func (c *recordingConn) Send(frame []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errors.New("connection closed")
	}
	c.frames = append(c.frames, append([]byte(nil), frame...))
	return nil
}

func (c *recordingConn) Close(code int, reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
}

func (c *recordingConn) drain(t *testing.T) []*v2proto.Envelope {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]*v2proto.Envelope, 0, len(c.frames))
	for _, raw := range c.frames {
		env, err := v2proto.Decode(raw)
		if err != nil {
			t.Fatalf("decode recorded frame: %v (%s)", err, string(raw))
		}
		out = append(out, env)
	}
	return out
}

func (c *recordingConn) raw(t *testing.T) string {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	parts := make([]string, 0, len(c.frames))
	for _, f := range c.frames {
		parts = append(parts, string(f))
	}
	return strings.Join(parts, "\n")
}

const (
	testProviderID   = "prov-test-1"
	testProviderKey  = "test-key"
	testProviderAuth = "test-auth"
)

func insertTestProvider(t *testing.T, db *sql.DB, id, protocol, baseURL, model, apiKey, authToken string, isDefault bool) {
	t.Helper()
	if _, err := db.Exec(`DELETE FROM llm_providers WHERE id = $1`, id); err != nil {
		t.Fatalf("cleanup provider %s: %v", id, err)
	}
	if _, err := db.Exec(`
		INSERT INTO llm_providers (id, name, protocol, base_url, model, api_key, auth_token, is_default)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
		id, "测试服务商", protocol, baseURL, model, apiKey, authToken, isDefault); err != nil {
		t.Fatalf("insert provider %s: %v", id, err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM llm_providers WHERE id = $1`, id)
	})
}

func findFrame(frames []*v2proto.Envelope, typ v2proto.MessageType) *v2proto.Envelope {
	for _, f := range frames {
		if f.Type == typ {
			return f
		}
	}
	return nil
}

func TestProviderPushOnlineSealsFrameAndKeepsAuditClean(t *testing.T) {
	e := newAPITestEnv(t)
	ctx := context.Background()
	db := e.m.Store().db
	_, _ = db.Exec(`DELETE FROM node_outbox; DELETE FROM node_audit`)

	insertTestProvider(t, db, testProviderID, "openai", "http://127.0.0.1:18090", "mock-b1", testProviderKey, testProviderAuth, true)

	conn := &recordingConn{}
	e.m.hub.Register(fixtureNodeID, "token-test", fixtureToken, conn)

	res, err := e.m.PushProvidersToNode(ctx, fixtureNodeID)
	if err != nil {
		t.Fatalf("push providers: %v", err)
	}
	if len(res.Pushed) != 1 || res.Pushed[0] != testProviderID {
		t.Fatalf("push result = %+v", res)
	}

	frames := conn.drain(t)
	cfg := findFrame(frames, v2proto.MsgProviderConfig)
	if cfg == nil {
		t.Fatalf("no provider.config frame in %v", frames)
	}
	if cfg.NodeID != fixtureNodeID {
		t.Fatalf("nodeId = %q", cfg.NodeID)
	}
	if cfg.Data["providerId"] != testProviderID || cfg.Data["protocol"] != "openai-chat" {
		t.Fatalf("provider payload = %v", cfg.Data)
	}
	if cfg.Data["authScheme"] != "bearer" {
		t.Fatalf("authScheme = %v", cfg.Data["authScheme"])
	}
	if cfg.Data["baseUrl"] != "http://127.0.0.1:18090" || cfg.Data["model"] != "mock-b1" {
		t.Fatalf("baseUrl/model = %v/%v", cfg.Data["baseUrl"], cfg.Data["model"])
	}
	if int64(cfg.Data["keyVersion"].(float64)) < 1 {
		t.Fatalf("keyVersion = %v", cfg.Data["keyVersion"])
	}
	sealed, _ := cfg.Data["sealed"].(map[string]any)
	if sealed == nil {
		t.Fatalf("sealed missing: %v", cfg.Data)
	}
	apiKeySealed, _ := sealed["apiKey"].(string)
	authSealed, _ := sealed["authToken"].(string)
	if !strings.HasPrefix(apiKeySealed, SealedPrefix) || !strings.HasPrefix(authSealed, SealedPrefix) {
		t.Fatalf("sealed values not nv1: (%q, %q)", apiKeySealed, authSealed)
	}

	// 帧里不得出现明文 key/token。
	raw := conn.raw(t)
	if strings.Contains(raw, testProviderKey) || strings.Contains(raw, testProviderAuth) {
		t.Fatalf("frame leaks plaintext credential: %s", raw)
	}

	// 接收侧（runtime）用同一 token 派生可解开。
	gotKey, err := OpenForNode(fixtureToken, fixtureNodeID, testProviderID, "apiKey", apiKeySealed)
	if err != nil || gotKey != testProviderKey {
		t.Fatalf("open apiKey = %q err=%v", gotKey, err)
	}
	gotAuth, err := OpenForNode(fixtureToken, fixtureNodeID, testProviderID, "authToken", authSealed)
	if err != nil || gotAuth != testProviderAuth {
		t.Fatalf("open authToken = %q err=%v", gotAuth, err)
	}

	// 审计只留元信息：不得含密文/明文。
	var detail string
	if err := db.QueryRow(`SELECT detail FROM node_audit WHERE node_id = $1 AND event_type = 'provider.push' ORDER BY id DESC LIMIT 1`, fixtureNodeID).Scan(&detail); err != nil {
		t.Fatalf("query audit: %v", err)
	}
	if !strings.Contains(detail, testProviderID) {
		t.Fatalf("audit detail = %q", detail)
	}
	if strings.Contains(detail, SealedPrefix) || strings.Contains(detail, testProviderKey) {
		t.Fatalf("audit leaks credential/cipher: %q", detail)
	}
	assertAuditClean(t, db)
}

func assertAuditClean(t *testing.T, db *sql.DB) {
	t.Helper()
	rows, err := db.Query(`SELECT COALESCE(detail, '') FROM node_audit`)
	if err != nil {
		t.Fatalf("query node_audit: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var detail string
		if err := rows.Scan(&detail); err != nil {
			t.Fatalf("scan audit: %v", err)
		}
		if strings.Contains(detail, SealedPrefix) || strings.Contains(detail, testProviderKey) || strings.Contains(detail, testProviderAuth) {
			t.Fatalf("audit row leaks credential/cipher: %q", detail)
		}
	}
}

func TestProviderPushOfflineQueuesMetadataAndReconnectDelivers(t *testing.T) {
	e := newWSTestEnv(t, Options{Enabled: true, HeartbeatSec: 20})
	ctx := context.Background()
	db := e.m.store.db
	_, _ = db.Exec(`DELETE FROM node_outbox; DELETE FROM node_audit`)
	insertTestProvider(t, db, testProviderID, "openai", "http://127.0.0.1:18090", "mock-b1", testProviderKey, testProviderAuth, true)

	// 离线：进 node_outbox，payload 只存元信息（无密文/明文）。
	res, err := e.m.PushProvidersToNode(ctx, e.nodeID)
	if err != nil {
		t.Fatalf("push offline: %v", err)
	}
	if len(res.Queued) != 1 || res.Queued[0] != testProviderID {
		t.Fatalf("offline push result = %+v", res)
	}
	var payload string
	if err := db.QueryRow(`SELECT payload_json FROM node_outbox WHERE node_id = $1 AND kind = 'provider.config' AND status = 'pending'`, e.nodeID).Scan(&payload); err != nil {
		t.Fatalf("query outbox: %v", err)
	}
	if !strings.Contains(payload, testProviderID) {
		t.Fatalf("outbox payload = %q", payload)
	}
	if strings.Contains(payload, SealedPrefix) || strings.Contains(payload, testProviderKey) {
		t.Fatalf("outbox leaks cipher/plaintext: %q", payload)
	}

	// 重连：welcome 后补发 provider.config（用新连接的 token 现算密文）。
	conn, _, err := e.dial(e.token)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	writeFrame(t, conn, helloEnvelope(e.nodeID, defaultHelloData()))
	welcome := readFrame(t, conn, 2*time.Second)
	if welcome.Type != v2proto.MsgNodeWelcome {
		t.Fatalf("welcome = %+v", welcome)
	}
	cfg := readFrame(t, conn, 2*time.Second)
	if cfg.Type != v2proto.MsgProviderConfig {
		t.Fatalf("reconnect frame = %s, want provider.config", cfg.Type)
	}
	if cfg.Data["providerId"] != testProviderID {
		t.Fatalf("reconnect providerId = %v", cfg.Data["providerId"])
	}
	sealed, _ := cfg.Data["sealed"].(map[string]any)
	apiKeySealed, _ := sealed["apiKey"].(string)
	if got, err := OpenForNode(e.token, e.nodeID, testProviderID, "apiKey", apiKeySealed); err != nil || got != testProviderKey {
		t.Fatalf("reconnect open apiKey = %q err=%v", got, err)
	}

	// outbox 标记已投递；重复 flush 不再发送。
	deadline := time.Now().Add(2 * time.Second)
	for {
		var status string
		var delivered sql.NullTime
		err := db.QueryRow(`SELECT status, delivered_at FROM node_outbox WHERE node_id = $1 AND kind = 'provider.config' ORDER BY id DESC LIMIT 1`, e.nodeID).Scan(&status, &delivered)
		if err != nil {
			t.Fatalf("query outbox status: %v", err)
		}
		if status == "delivered" && delivered.Valid {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("outbox status = %q delivered=%v, want delivered", status, delivered.Valid)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if res2, err := e.m.FlushProviderOutbox(ctx, e.nodeID, e.token); err != nil {
		t.Fatalf("second flush: %v", err)
	} else if len(res2.Pushed) != 0 || len(res2.Queued) != 0 {
		t.Fatalf("second flush pushed=%v queued=%v, want none", res2.Pushed, res2.Queued)
	}
	assertAuditClean(t, db)
}

func TestProviderRevokeQueueIsIdempotent(t *testing.T) {
	e := newAPITestEnv(t)
	ctx := context.Background()
	db := e.m.Store().db
	_, _ = db.Exec(`DELETE FROM node_outbox; DELETE FROM node_audit`)

	// 离线两次 revoke：同一幂等键只入队一行。
	for i := 0; i < 2; i++ {
		if err := e.m.RevokeProviderForNode(ctx, fixtureNodeID, testProviderID, "deleted"); err != nil {
			t.Fatalf("revoke %d: %v", i, err)
		}
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM node_outbox WHERE node_id = $1 AND kind = 'provider.revoke'`, fixtureNodeID).Scan(&count); err != nil {
		t.Fatalf("count outbox: %v", err)
	}
	if count != 1 {
		t.Fatalf("revoke outbox rows = %d, want 1 (idempotent)", count)
	}

	// 在线：直接下发 provider.revoke 帧。
	conn := &recordingConn{}
	e.m.hub.Register(fixtureNodeID, "token-test", fixtureToken, conn)
	if err := e.m.RevokeProviderForNode(ctx, fixtureNodeID, testProviderID, "deleted"); err != nil {
		t.Fatalf("revoke online: %v", err)
	}
	frames := conn.drain(t)
	rev := findFrame(frames, v2proto.MsgProviderRevoke)
	if rev == nil {
		t.Fatalf("no provider.revoke frame in %v", frames)
	}
	if rev.Data["providerId"] != testProviderID || rev.Data["reason"] != "deleted" {
		t.Fatalf("revoke payload = %v", rev.Data)
	}
	assertAuditClean(t, db)
}

func TestProviderPushSelectsBotModelProvider(t *testing.T) {
	e := newAPITestEnv(t)
	ctx := context.Background()
	db := e.m.Store().db
	_, _ = db.Exec(`DELETE FROM node_outbox; DELETE FROM node_audit`)

	insertTestProvider(t, db, "prov-a", "openai", "http://127.0.0.1:18090", "model-a", "key-a", "", true)
	insertTestProvider(t, db, "prov-b", "openai", "http://127.0.0.1:18091", "model-b", "key-b", "", false)

	// bot 分配给该节点，且 bot 的会话引用 prov-b（LLM_PROVIDER_ID）；默认是 prov-a → 两个都应推送。
	insertTestBot(t, db, "bot-prov-push", "node-api-alice", "Prov Bot", "running", "巡检", "")
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM bots WHERE id = 'bot-prov-push'`) })
	e.createNode(t, e.alice, fixtureNodeID, "push-node")
	if _, err := db.Exec(`UPDATE bots SET owner_node_id = $1, session_id = 'sess-prov-push' WHERE id = 'bot-prov-push'`, fixtureNodeID); err != nil {
		t.Fatalf("attach bot to node: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO session_overrides (session_id, owner_user_id, env_json, created_at, updated_at) VALUES ('sess-prov-push', 'node-api-alice', '{"LLM_PROVIDER_ID":"prov-b"}', NOW()::text, NOW()::text)
		ON CONFLICT (session_id) DO UPDATE SET env_json = EXCLUDED.env_json`); err != nil {
		t.Skipf("session_overrides 写入失败（表结构变化时跳过多 provider 选择断言）: %v", err)
	}
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM session_overrides WHERE session_id = 'sess-prov-push'`) })

	conn := &recordingConn{}
	e.m.hub.Register(fixtureNodeID, "token-test", fixtureToken, conn)
	res, err := e.m.PushProvidersToNode(ctx, fixtureNodeID)
	if err != nil {
		t.Fatalf("push: %v", err)
	}
	pushed := map[string]bool{}
	for _, id := range res.Pushed {
		pushed[id] = true
	}
	if !pushed["prov-a"] || !pushed["prov-b"] {
		t.Fatalf("pushed = %v, want prov-a + prov-b", res.Pushed)
	}
}

func TestProviderSyncAPIRoute(t *testing.T) {
	e := newAPITestEnv(t)
	db := e.m.Store().db
	_, _ = db.Exec(`DELETE FROM node_outbox; DELETE FROM node_audit`)
	insertTestProvider(t, db, testProviderID, "openai", "http://127.0.0.1:18090", "mock-b1", testProviderKey, testProviderAuth, true)

	const nodeID = "rt-9999888877776666"
	nodeUUID, _ := e.createNode(t, e.alice, nodeID, "sync-node")

	if code, _, _ := e.do(t, nil, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/provider-sync", ""); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated sync = %d, want 401", code)
	}
	// 其它用户访问 → 404（不泄露存在性）。
	if code, _, _ := e.do(t, e.bob, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/provider-sync", ""); code != http.StatusNotFound {
		t.Fatalf("cross-user sync = %d, want 404", code)
	}

	code, parsed, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/provider-sync", "")
	if code != http.StatusOK {
		t.Fatalf("sync = %d body=%s", code, raw)
	}
	data := dataOf(t, parsed)
	if data["nodeId"] != nodeID {
		t.Fatalf("sync nodeId = %v", data["nodeId"])
	}
	queued, _ := data["queued"].([]any)
	if len(queued) != 1 || queued[0] != testProviderID {
		t.Fatalf("sync queued = %v", data["queued"])
	}

	// 不支持的协议不推送（M3 只支持 OpenAI 兼容）。
	insertTestProvider(t, db, "prov-anthropic", "anthropic", "http://127.0.0.1:18092", "claude", "ant-key", "", false)
	code, parsed, raw = e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/provider-sync", "")
	if code != http.StatusOK {
		t.Fatalf("sync2 = %d body=%s", code, raw)
	}
	skipped, _ := dataOf(t, parsed)["skipped"].([]any)
	if len(skipped) != 1 || skipped[0] != "prov-anthropic" {
		t.Fatalf("sync skipped = %v (body=%s)", skipped, raw)
	}
}

func TestOnProviderChangePushesToNodesOwnedByUser(t *testing.T) {
	e := newAPITestEnv(t)
	ctx := context.Background()
	db := e.m.Store().db
	_, _ = db.Exec(`DELETE FROM node_outbox; DELETE FROM node_audit`)
	insertTestProvider(t, db, testProviderID, "openai", "http://127.0.0.1:18090", "mock-b1", testProviderKey, testProviderAuth, true)

	nodeUUID, _ := e.createNode(t, e.alice, fixtureNodeID, "hook-node")
	_ = nodeUUID
	conn := &recordingConn{}
	e.m.hub.Register(fixtureNodeID, "token-test", fixtureToken, conn)

	// created/updated 事件 → 推送 provider.config。
	e.m.OnProviderChange("node-api-alice", testProviderID, "created")
	frames := conn.drain(t)
	if findFrame(frames, v2proto.MsgProviderConfig) == nil {
		t.Fatalf("no provider.config after hook; frames=%v", frames)
	}

	// deleted 事件 → provider.revoke。
	e.m.OnProviderChange("node-api-alice", testProviderID, "deleted")
	frames = conn.drain(t)
	if findFrame(frames, v2proto.MsgProviderRevoke) == nil {
		t.Fatalf("no provider.revoke after delete hook; frames=%v", frames)
	}

	// 其它用户的节点不受影响（bob 无节点，落空不报错）。
	e.m.OnProviderChange("node-api-bob", testProviderID, "updated")

	// hook 不阻塞：未初始化模块时安全返回（不 panic）。
	var nilModule *Module
	nilModule.OnProviderChange("u", "p", "created")
	_ = ctx
	assertAuditClean(t, db)
}

func TestProviderPushFrameJSONShape(t *testing.T) {
	// provider.config 帧字段名与 docs/v2-node-fixtures/provider_config.json 对齐。
	e := newAPITestEnv(t)
	db := e.m.Store().db
	insertTestProvider(t, db, testProviderID, "openai", "http://127.0.0.1:18090", "mock-b1", testProviderKey, testProviderAuth, true)
	conn := &recordingConn{}
	e.m.hub.Register(fixtureNodeID, "token-test", fixtureToken, conn)
	if _, err := e.m.PushProvidersToNode(context.Background(), fixtureNodeID); err != nil {
		t.Fatalf("push: %v", err)
	}
	frames := conn.drain(t)
	cfg := findFrame(frames, v2proto.MsgProviderConfig)
	if cfg == nil {
		t.Fatalf("no provider.config")
	}
	body, err := json.Marshal(cfg.Data)
	if err != nil {
		t.Fatalf("marshal data: %v", err)
	}
	var shape map[string]any
	if err := json.Unmarshal(body, &shape); err != nil {
		t.Fatalf("unmarshal data: %v", err)
	}
	for _, key := range []string{"providerId", "configVersion", "protocol", "baseUrl", "model", "authScheme", "sealed", "keyVersion"} {
		if _, ok := shape[key]; !ok {
			t.Fatalf("provider.config missing %q: %s", key, body)
		}
	}
	sealed, _ := shape["sealed"].(map[string]any)
	for _, key := range []string{"apiKey", "authToken"} {
		if _, ok := sealed[key]; !ok {
			t.Fatalf("sealed missing %q: %s", key, body)
		}
	}
}
