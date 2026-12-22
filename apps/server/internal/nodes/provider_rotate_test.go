package nodes

// M5.4 / S6：模型凭据轮转（手动 + 到期告警）测试。
//
// 覆盖：
// - 轮转 API 的鉴权/二次确认/错误码；
// - RotateProviderKey：key_version+1、90 天到期、secretbox 重新封装、provider.config 推新版本、provider.rotate 审计；
// - 离线节点轮转入 node_outbox（payload 不带明文）；
// - 到期 sweeper：14 天内/已过期写 provider.expiring，同一到期周期不重复刷屏。

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"autoai/agent/internal/common/v2proto"
	"autoai/agent/internal/secretbox"
)

// enableProviderKeySealing 为轮转测试启用 secretbox 主密钥：未配置主密钥时凭据按明文落库
// （兼容模式），无法断言「重新封装」。用完恢复全局密钥环，避免影响同包其它测试。
func enableProviderKeySealing(t *testing.T) {
	t.Helper()
	t.Setenv("AUTOBOT_SECRET_KEY", base64.StdEncoding.EncodeToString([]byte(strings.Repeat("m", 32))))
	t.Setenv("AUTOBOT_SECRET_KEYS", "")
	t.Setenv("AUTOBOT_SECRET_KEY_VERSION", "v1")
	if err := secretbox.InitFromEnv(); err != nil {
		t.Fatalf("init secretbox: %v", err)
	}
	t.Cleanup(secretbox.ResetForTest)
}

func TestProviderRotateRequiresConfirmAndRotatesKey(t *testing.T) {
	enableProviderKeySealing(t)
	e := newAPITestEnv(t)
	ctx := context.Background()
	db := e.m.Store().db
	_, _ = db.Exec(`DELETE FROM node_outbox; DELETE FROM node_audit`)
	insertTestProvider(t, db, testProviderID, "openai", "http://127.0.0.1:18090", "mock-b1", testProviderKey, testProviderAuth, true)
	const nodeID = "rt-aaaa1111bbbb2222"
	nodeUUID, token := e.createNode(t, e.alice, nodeID, "rotate-node")
	conn := &recordingConn{}
	e.m.hub.Register(nodeID, "token-test", token, conn)

	// 缺 confirm → 400 中文提示。
	code, _, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/providers/"+testProviderID+"/rotate", `{}`)
	if code != http.StatusBadRequest || !strings.Contains(raw, "confirm") || !strings.Contains(raw, "确认") {
		t.Fatalf("missing confirm = %d body=%s", code, raw)
	}
	// 未登录 → 401；其它用户 → 404；GET → 405；未知 provider → 404。
	if code, _, _ := e.do(t, nil, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/providers/"+testProviderID+"/rotate", `{"confirm":true}`); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated rotate = %d, want 401", code)
	}
	if code, _, _ := e.do(t, e.bob, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/providers/"+testProviderID+"/rotate", `{"confirm":true}`); code != http.StatusNotFound {
		t.Fatalf("cross-user rotate = %d, want 404", code)
	}
	if code, _, _ := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeUUID+"/providers/"+testProviderID+"/rotate", ""); code != http.StatusMethodNotAllowed {
		t.Fatalf("GET rotate = %d, want 405", code)
	}
	if code, _, _ := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/providers/prov-missing/rotate", `{"confirm":true}`); code != http.StatusNotFound {
		t.Fatalf("missing provider rotate = %d, want 404", code)
	}

	// 在线轮转：keyVersion+1、到期约 90 天、provider.config 推新版本、审计 provider.rotate。
	code, parsed, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/providers/"+testProviderID+"/rotate", `{"confirm":true}`)
	if code != http.StatusOK {
		t.Fatalf("rotate = %d body=%s", code, raw)
	}
	data := dataOf(t, parsed)
	if got := int64(data["keyVersion"].(float64)); got != 2 {
		t.Fatalf("keyVersion = %v, want 2", data["keyVersion"])
	}
	if data["pushed"] != true || data["mode"] != "online" {
		t.Fatalf("rotate push result = %v", data)
	}
	if strings.Contains(raw, testProviderKey) || strings.Contains(raw, testProviderAuth) || strings.Contains(raw, SealedPrefix) {
		t.Fatalf("rotate response leaks credential/cipher: %s", raw)
	}

	frames := conn.drain(t)
	cfg := findFrame(frames, v2proto.MsgProviderConfig)
	if cfg == nil {
		t.Fatalf("no provider.config frame after rotate")
	}
	if int64(cfg.Data["keyVersion"].(float64)) != 2 {
		t.Fatalf("frame keyVersion = %v", cfg.Data["keyVersion"])
	}
	if _, ok := cfg.Data["keyExpiresAt"].(string); !ok {
		t.Fatalf("frame missing keyExpiresAt: %v", cfg.Data["keyExpiresAt"])
	}
	sealed, _ := cfg.Data["sealed"].(map[string]any)
	if sealed == nil {
		t.Fatalf("frame missing sealed: %v", cfg.Data)
	}
	gotKey, err := OpenForNode(token, nodeID, testProviderID, "apiKey", sealed["apiKey"].(string))
	if err != nil || gotKey != testProviderKey {
		t.Fatalf("open rotated apiKey = %q err=%v", gotKey, err)
	}
	gotAuth, err := OpenForNode(token, nodeID, testProviderID, "authToken", sealed["authToken"].(string))
	if err != nil || gotAuth != testProviderAuth {
		t.Fatalf("open rotated authToken = %q err=%v", gotAuth, err)
	}

	// 数据库：key_version=2、key_rotated_at/key_expires_at 落库、api_key 非明文。
	var ver int64
	var rotatedAt, expiresAt *time.Time
	if err := db.QueryRow(`SELECT key_version, key_rotated_at, key_expires_at FROM llm_providers WHERE id = $1`, testProviderID).Scan(&ver, &rotatedAt, &expiresAt); err != nil {
		t.Fatalf("read rotation columns: %v", err)
	}
	if ver != 2 || rotatedAt == nil || expiresAt == nil {
		t.Fatalf("rotation columns = %d %v %v", ver, rotatedAt, expiresAt)
	}
	if d := expiresAt.Sub(*rotatedAt); d < 89*24*time.Hour || d > 91*24*time.Hour {
		t.Fatalf("expiry window = %v, want ~90d", d)
	}
	var storedAPI string
	if err := db.QueryRow(`SELECT api_key FROM llm_providers WHERE id = $1`, testProviderID).Scan(&storedAPI); err != nil {
		t.Fatalf("read stored api_key: %v", err)
	}
	if storedAPI == testProviderKey || strings.Contains(storedAPI, testProviderKey) {
		t.Fatalf("stored api_key contains plaintext")
	}

	// 审计 provider.rotate {providerId, keyVersion}（不含凭据/密文）。
	var detail string
	if err := db.QueryRow(`SELECT detail FROM node_audit WHERE node_id = $1 AND event_type = 'provider.rotate' ORDER BY id DESC LIMIT 1`, nodeID).Scan(&detail); err != nil {
		t.Fatalf("query provider.rotate audit: %v", err)
	}
	var d map[string]any
	if err := json.Unmarshal([]byte(detail), &d); err != nil {
		t.Fatalf("decode audit detail: %v (%s)", err, detail)
	}
	if d["providerId"] != testProviderID || int64(d["keyVersion"].(float64)) != 2 {
		t.Fatalf("rotate audit detail = %s", detail)
	}
	assertAuditClean(t, db)

	// 离线节点轮转：入 node_outbox（幂等键 provider.config:<id>），payload 不含明文。
	e.m.hub.RemoveIfCurrent(nodeID, conn)
	_ = ctx
	code, parsed, raw = e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/providers/"+testProviderID+"/rotate", `{"confirm":true}`)
	if code != http.StatusOK {
		t.Fatalf("offline rotate = %d body=%s", code, raw)
	}
	od := dataOf(t, parsed)
	if int64(od["keyVersion"].(float64)) != 3 || od["pushed"] == true || od["queued"] != true || od["mode"] != "queued" {
		t.Fatalf("offline rotate data = %v", od)
	}
	var payload string
	if err := db.QueryRow(`SELECT payload_json FROM node_outbox WHERE node_id = $1 AND kind = 'provider.config' AND idempotency_key = $2`, nodeID, "provider.config:"+testProviderID).Scan(&payload); err != nil {
		t.Fatalf("query outbox: %v", err)
	}
	var pl map[string]any
	if err := json.Unmarshal([]byte(payload), &pl); err != nil {
		t.Fatalf("decode outbox payload: %v", err)
	}
	if int64(pl["keyVersion"].(float64)) != 3 {
		t.Fatalf("outbox payload keyVersion = %v, want 3", pl["keyVersion"])
	}
	if strings.Contains(payload, testProviderKey) || strings.Contains(payload, testProviderAuth) || strings.Contains(payload, SealedPrefix) {
		t.Fatalf("outbox payload leaks credential/cipher: %s", payload)
	}
}

func TestProviderRotateNewCredentialAndVersionOrdering(t *testing.T) {
	enableProviderKeySealing(t)
	e := newAPITestEnv(t)
	ctx := context.Background()
	db := e.m.Store().db
	_, _ = db.Exec(`DELETE FROM node_outbox; DELETE FROM node_audit`)
	insertTestProvider(t, db, testProviderID, "openai", "http://127.0.0.1:18090", "mock-b1", testProviderKey, testProviderAuth, true)
	const nodeID = "rt-cccc3333dddd4444"
	nodeUUID, _ := e.createNode(t, e.alice, nodeID, "rotate-offline")

	// 传入新凭据轮转（旧 key 泄露场景）：替换明文并推进版本，返回 queued。
	code, parsed, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/providers/"+testProviderID+"/rotate", `{"confirm":true,"apiKey":"new-key-2","authToken":"new-auth-2"}`)
	if code != http.StatusOK {
		t.Fatalf("rotate with new credential = %d body=%s", code, raw)
	}
	if int64(dataOf(t, parsed)["keyVersion"].(float64)) != 2 {
		t.Fatalf("keyVersion = %v", parsed)
	}
	got, ok, err := e.m.ctx.Store.GetLLMProvider(ctx, testProviderID)
	if err != nil || !ok || got.APIKey != "new-key-2" || got.AuthToken != "new-auth-2" || got.KeyVersion != 2 {
		t.Fatalf("provider after rotate = %+v ok=%v err=%v", got, ok, err)
	}
	// 再次轮转不带凭据：保留新明文、版本再 +1。
	code, parsed, raw = e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/providers/"+testProviderID+"/rotate", `{"confirm":true}`)
	if code != http.StatusOK {
		t.Fatalf("second rotate = %d body=%s", code, raw)
	}
	if int64(dataOf(t, parsed)["keyVersion"].(float64)) != 3 {
		t.Fatalf("second rotate keyVersion = %v", parsed)
	}
	got, _, _ = e.m.ctx.Store.GetLLMProvider(ctx, testProviderID)
	if got.APIKey != "new-key-2" || got.AuthToken != "new-auth-2" || got.KeyVersion != 3 {
		t.Fatalf("re-seal must keep plaintext and bump version: %+v", got)
	}
	// 审计累计两条 provider.rotate。
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM node_audit WHERE node_id = $1 AND event_type = 'provider.rotate'`, nodeID).Scan(&count); err != nil {
		t.Fatalf("count rotate audits: %v", err)
	}
	if count != 2 {
		t.Fatalf("provider.rotate audit count = %d, want 2", count)
	}
	assertAuditClean(t, db)
}

func TestKeyExpirySweeperAuditsOnce(t *testing.T) {
	e := newAPITestEnv(t)
	ctx := context.Background()
	db := e.m.Store().db
	_, _ = db.Exec(`DELETE FROM node_outbox; DELETE FROM node_audit`)
	insertTestProvider(t, db, "prov-exp-warn", "openai", "http://127.0.0.1:18090", "m1", "k1", "", true)
	insertTestProvider(t, db, "prov-exp-ok", "openai", "http://127.0.0.1:18091", "m2", "k2", "", false)
	insertTestProvider(t, db, "prov-exp-expired", "openai", "http://127.0.0.1:18092", "m3", "k3", "", false)
	const nodeID = "rt-eeee5555ffff6666"
	_, _ = e.createNode(t, e.alice, nodeID, "expiry-node")

	now := time.Now().UTC()
	set := func(id string, delta time.Duration) {
		if _, err := db.Exec(`UPDATE llm_providers SET key_expires_at = $2 WHERE id = $1`, id, now.Add(delta)); err != nil {
			t.Fatalf("set expiry %s: %v", id, err)
		}
	}
	set("prov-exp-warn", 10*24*time.Hour)
	set("prov-exp-ok", 30*24*time.Hour)
	set("prov-exp-expired", -24*time.Hour)

	if n := e.m.SweepProviderKeyExpiry(ctx, now); n != 2 {
		t.Fatalf("sweep recorded = %d, want 2 (warn + expired)", n)
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM node_audit WHERE event_type = 'provider.expiring' AND node_id = $1`, nodeID).Scan(&count); err != nil {
		t.Fatalf("count expiring audits: %v", err)
	}
	if count != 2 {
		t.Fatalf("provider.expiring rows = %d, want 2", count)
	}

	// 同一到期周期再次扫描不重复刷屏。
	if n := e.m.SweepProviderKeyExpiry(ctx, now.Add(time.Minute)); n != 0 {
		t.Fatalf("second sweep recorded = %d, want 0", n)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM node_audit WHERE event_type = 'provider.expiring' AND node_id = $1`, nodeID).Scan(&count); err != nil {
		t.Fatalf("count expiring audits after second sweep: %v", err)
	}
	if count != 2 {
		t.Fatalf("provider.expiring rows after second sweep = %d, want 2", count)
	}

	// 详情字段：providerId/keyVersion/keyExpiresAt/daysLeft；不泄露凭据/密文。
	rows, err := db.Query(`SELECT detail FROM node_audit WHERE event_type = 'provider.expiring'`)
	if err != nil {
		t.Fatalf("query expiring details: %v", err)
	}
	defer rows.Close()
	seen := map[string]bool{}
	for rows.Next() {
		var detail string
		if err := rows.Scan(&detail); err != nil {
			t.Fatalf("scan detail: %v", err)
		}
		var d map[string]any
		if err := json.Unmarshal([]byte(detail), &d); err != nil {
			t.Fatalf("decode detail: %v (%s)", err, detail)
		}
		pid, _ := d["providerId"].(string)
		seen[pid] = true
		if _, ok := d["keyVersion"]; !ok {
			t.Fatalf("expiring detail missing keyVersion: %s", detail)
		}
		if _, ok := d["keyExpiresAt"]; !ok {
			t.Fatalf("expiring detail missing keyExpiresAt: %s", detail)
		}
		if _, ok := d["daysLeft"]; !ok {
			t.Fatalf("expiring detail missing daysLeft: %s", detail)
		}
	}
	if !seen["prov-exp-warn"] || !seen["prov-exp-expired"] || seen["prov-exp-ok"] {
		t.Fatalf("expiring audit providers = %v, want warn+expired only", seen)
	}
	assertAuditClean(t, db)
}
