package nodes

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func newAuditTestEnv(t *testing.T, nodeID string) (*apiTestEnv, string) {
	t.Helper()
	e := newAPITestEnv(t)
	db := e.m.Store().db
	_, _ = db.Exec(`DELETE FROM node_audit`)
	nodeUUID, _ := e.createNode(t, e.alice, nodeID, "audit-node")
	return e, nodeUUID
}

func auditItems(t *testing.T, parsed map[string]any) []any {
	t.Helper()
	items, ok := dataOf(t, parsed)["items"].([]any)
	if !ok {
		t.Fatalf("response missing items array: %v", parsed)
	}
	return items
}

func auditID(t *testing.T, item any) int64 {
	t.Helper()
	row, ok := item.(map[string]any)
	if !ok {
		t.Fatalf("audit item not an object: %v", item)
	}
	raw, ok := row["id"].(float64)
	if !ok {
		t.Fatalf("audit item missing numeric id: %v", row)
	}
	return int64(raw)
}

// TestNodeAuditListPaginationAndOwnership 覆盖审计查询的 owner 隔离、id DESC 分页与 eventType 过滤。
func TestNodeAuditListPaginationAndOwnership(t *testing.T) {
	const nodeID = "rt-a0d1000000000001"
	e, nodeUUID := newAuditTestEnv(t, nodeID)
	ctx := context.Background()

	for i := 1; i <= 5; i++ {
		e.m.recordAudit(ctx, nodeID, "node-api-alice", "turn.prompt", map[string]any{"idempotencyKey": "k-" + string(rune('0'+i))})
	}
	e.m.recordAudit(ctx, nodeID, "node-api-alice", "provider.push", map[string]any{"providerId": "prov-1"})

	// 未登录 → 401。
	if code, _, _ := e.do(t, nil, http.MethodGet, "/api/runtime/nodes/"+nodeUUID+"/audit", ""); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated audit = %d, want 401", code)
	}
	// 他人节点 → 404（不泄露存在性）。
	if code, _, _ := e.do(t, e.bob, http.MethodGet, "/api/runtime/nodes/"+nodeUUID+"/audit", ""); code != http.StatusNotFound {
		t.Fatalf("other owner audit = %d, want 404", code)
	}
	// 未知节点 → 404。
	if code, _, _ := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/missing/audit", ""); code != http.StatusNotFound {
		t.Fatalf("missing node audit = %d, want 404", code)
	}

	// 默认分页：全部 6 条，id DESC，nextBeforeId=0（没有更多）。
	code, parsed, raw := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeUUID+"/audit", "")
	if code != http.StatusOK {
		t.Fatalf("audit list = %d body=%s", code, raw)
	}
	items := auditItems(t, parsed)
	if len(items) != 6 {
		t.Fatalf("audit items = %d, want 6 (%s)", len(items), raw)
	}
	for i := 1; i < len(items); i++ {
		if auditID(t, items[i-1]) <= auditID(t, items[i]) {
			t.Fatalf("audit not id DESC: %v", items)
		}
	}
	if next := dataOf(t, parsed)["nextBeforeId"]; next != float64(0) {
		t.Fatalf("nextBeforeId = %v, want 0", next)
	}
	first := items[0].(map[string]any)
	if first["eventType"] != "provider.push" {
		t.Fatalf("newest audit eventType = %v, want provider.push", first["eventType"])
	}
	if first["nodeId"] != nodeID || first["userId"] != "node-api-alice" {
		t.Fatalf("audit row = %v", first)
	}
	if detail, ok := first["detail"].(map[string]any); !ok || detail["providerId"] != "prov-1" {
		t.Fatalf("audit detail = %v", first["detail"])
	}
	if _, ok := first["createdAt"].(string); !ok {
		t.Fatalf("audit createdAt missing: %v", first)
	}

	// 第一页 limit=2 → nextBeforeId 指向最后一条。
	code, parsed, raw = e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeUUID+"/audit?limit=2", "")
	if code != http.StatusOK {
		t.Fatalf("audit page1 = %d body=%s", code, raw)
	}
	page1 := auditItems(t, parsed)
	if len(page1) != 2 {
		t.Fatalf("page1 items = %d, want 2", len(page1))
	}
	next := int64(dataOf(t, parsed)["nextBeforeId"].(float64))
	if next != auditID(t, page1[1]) {
		t.Fatalf("nextBeforeId = %d, want %d", next, auditID(t, page1[1]))
	}
	// 第二页：beforeId 之后（更旧）的条目，不重复。
	code, parsed, raw = e.do(t, e.alice, http.MethodGet,
		"/api/runtime/nodes/"+nodeUUID+"/audit?limit=2&beforeId="+itoa64(next), "")
	if code != http.StatusOK {
		t.Fatalf("audit page2 = %d body=%s", code, raw)
	}
	page2 := auditItems(t, parsed)
	if len(page2) != 2 {
		t.Fatalf("page2 items = %d, want 2", len(page2))
	}
	if auditID(t, page2[0]) >= next {
		t.Fatalf("page2 first id = %d, want < %d", auditID(t, page2[0]), next)
	}

	// 最后一页（不足 limit）→ nextBeforeId=0。
	code, parsed, raw = e.do(t, e.alice, http.MethodGet,
		"/api/runtime/nodes/"+nodeUUID+"/audit?limit=50&beforeId="+itoa64(auditID(t, page2[1])), "")
	if code != http.StatusOK {
		t.Fatalf("audit page3 = %d body=%s", code, raw)
	}
	if items3 := auditItems(t, parsed); len(items3) != 2 {
		t.Fatalf("page3 items = %d, want 2", len(items3))
	}
	if next3 := dataOf(t, parsed)["nextBeforeId"]; next3 != float64(0) {
		t.Fatalf("page3 nextBeforeId = %v, want 0", next3)
	}

	// eventType 过滤。
	code, parsed, raw = e.do(t, e.alice, http.MethodGet,
		"/api/runtime/nodes/"+nodeUUID+"/audit?eventType=provider.push", "")
	if code != http.StatusOK {
		t.Fatalf("audit eventType = %d body=%s", code, raw)
	}
	filtered := auditItems(t, parsed)
	if len(filtered) != 1 {
		t.Fatalf("eventType filter items = %d, want 1", len(filtered))
	}
	if filtered[0].(map[string]any)["eventType"] != "provider.push" {
		t.Fatalf("eventType filter row = %v", filtered[0])
	}

	// 边界与非法参数。
	if code, _, _ := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeUUID+"/audit?limit=0", ""); code != http.StatusOK {
		t.Fatalf("limit=0 = %d, want 200（落到默认值）", code)
	}
	if code, _, _ := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeUUID+"/audit?limit=abc", ""); code != http.StatusBadRequest {
		t.Fatalf("limit=abc = %d, want 400", code)
	}
	if code, _, _ := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeUUID+"/audit?beforeId=abc", ""); code != http.StatusBadRequest {
		t.Fatalf("beforeId=abc = %d, want 400", code)
	}
	code, parsed, raw = e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeUUID+"/audit?limit=1000", "")
	if code != http.StatusOK {
		t.Fatalf("limit=1000 = %d body=%s", code, raw)
	}
	if got := len(auditItems(t, parsed)); got != 6 {
		t.Fatalf("limit=1000 items = %d, want 6", got)
	}
	if code, _, _ := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/audit", "{}"); code != http.StatusMethodNotAllowed {
		t.Fatalf("POST audit = %d, want 405", code)
	}
}

func itoa64(v int64) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

// TestNodeAuditDetailSanitized 覆盖历史行读取时脱敏：键名敏感值替换、长字符串截断、整体截断、非法 JSON 兜底。
func TestNodeAuditDetailSanitized(t *testing.T) {
	const nodeID = "rt-a0d2000000000002"
	e, nodeUUID := newAuditTestEnv(t, nodeID)
	db := e.m.Store().db

	longToken := "nt_" + strings.Repeat("a", 40)
	longValue := strings.Repeat("x", 600)
	sensitive := map[string]any{
		"token":         longToken,
		"apiKey":        "plain-provider-key",
		"api_key":       "plain-provider-key-2",
		"password":      "hunter2",
		"authorization": "Bearer abcdef",
		"auth_token":    "auth-token-value",
		"secret":        "top-secret",
		"nested": map[string]any{
			"nv1_cipher": "nv1:abcdefghijklmnop",
			"ok":         "fine",
		},
		"long":    longValue,
		"leak":    "prefix " + longToken + " suffix",
		"numbers": []any{1, 2, 3},
	}
	rawSensitive, err := json.Marshal(sensitive)
	if err != nil {
		t.Fatalf("marshal sensitive: %v", err)
	}
	bigDetail, err := json.Marshal(map[string]any{"blob": strings.Repeat("y", 5000)})
	if err != nil {
		t.Fatalf("marshal big: %v", err)
	}
	for _, row := range []struct{ eventType, detail string }{
		{"raw.token", string(rawSensitive)},
		{"raw.big", string(bigDetail)},
		{"raw.invalid", "not-json-at-all"},
	} {
		if _, err := db.Exec(`INSERT INTO node_audit (node_id, user_id, event_type, detail) VALUES ($1, $2, $3, $4)`,
			nodeID, "node-api-alice", row.eventType, row.detail); err != nil {
			t.Fatalf("insert audit %s: %v", row.eventType, err)
		}
	}

	code, parsed, raw := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeUUID+"/audit?limit=10", "")
	if code != http.StatusOK {
		t.Fatalf("audit list = %d body=%s", code, raw)
	}
	if strings.Contains(raw, longToken) {
		t.Fatalf("audit response leaks full node token: %s", raw)
	}
	if strings.Contains(raw, "nv1:abcdefghijklmnop") {
		t.Fatalf("audit response leaks nv1 ciphertext: %s", raw)
	}
	if strings.Contains(raw, "hunter2") || strings.Contains(raw, "top-secret") || strings.Contains(raw, "plain-provider-key") {
		t.Fatalf("audit response leaks sensitive values: %s", raw)
	}

	byType := map[string]map[string]any{}
	for _, item := range auditItems(t, parsed) {
		row := item.(map[string]any)
		detail, ok := row["detail"].(map[string]any)
		if !ok {
			t.Fatalf("detail not object for %v", row["eventType"])
		}
		byType[row["eventType"].(string)] = detail
	}

	sanitized := byType["raw.token"]
	if sanitized == nil {
		t.Fatalf("missing raw.token row: %v", byType)
	}
	for _, key := range []string{"token", "apiKey", "api_key", "password", "authorization", "auth_token", "secret"} {
		if sanitized[key] != "***" {
			t.Fatalf("detail[%s] = %v, want ***", key, sanitized[key])
		}
	}
	nested, ok := sanitized["nested"].(map[string]any)
	if !ok || nested["nv1_cipher"] != "***" || nested["ok"] != "fine" {
		t.Fatalf("nested detail = %v", sanitized["nested"])
	}
	longOut, _ := sanitized["long"].(string)
	if len([]rune(longOut)) != 513 || !strings.HasSuffix(longOut, "…") {
		t.Fatalf("long value runes=%d suffix=%q, want 513 with …", len([]rune(longOut)), longOut[len(longOut)-3:])
	}
	leakOut, _ := sanitized["leak"].(string)
	if strings.Contains(leakOut, longToken) {
		t.Fatalf("leak value still contains token: %s", leakOut)
	}
	if nums, ok := sanitized["numbers"].([]any); !ok || len(nums) != 3 {
		t.Fatalf("numbers = %v", sanitized["numbers"])
	}

	big := byType["raw.big"]
	if big == nil || big["truncated"] != true {
		t.Fatalf("big detail truncated flag = %v", big)
	}
	if preview, _ := big["preview"].(string); len(preview) == 0 || len(preview) > auditDetailMaxBytes {
		t.Fatalf("big detail preview len = %d", len(preview))
	}

	invalid := byType["raw.invalid"]
	if invalid == nil || invalid["raw"] != "not-json-at-all" {
		t.Fatalf("invalid detail = %v", invalid)
	}

	// 单条详情也必须脱敏（详情视图与列表共用 view 函数）。
	code, detailParsed, detailRaw := e.do(t, e.bob, http.MethodGet, "/api/runtime/nodes/"+nodeUUID+"/audit", "")
	if code != http.StatusNotFound {
		t.Fatalf("bob audit = %d body=%s", code, detailRaw)
	}
	_ = detailParsed
}

// TestNodeViewOnlineAndPatchName 覆盖 online 字段与 PATCH /api/runtime/nodes/<ref> 改名校验。
func TestNodeViewOnlineAndPatchName(t *testing.T) {
	const nodeID = "rt-a0d3000000000003"
	e, nodeUUID := newAuditTestEnv(t, nodeID)

	// 无连接 → online=false，status 保持 offline。
	code, parsed, raw := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeUUID, "")
	if code != http.StatusOK {
		t.Fatalf("get node = %d body=%s", code, raw)
	}
	if online, ok := dataOf(t, parsed)["online"].(bool); !ok || online {
		t.Fatalf("online = %v, want false", dataOf(t, parsed)["online"])
	}

	// 连接登记后 → online=true 且 status 提升为 online。
	e.m.hub.Register(nodeID, "token-id", fixtureToken, &recordingConn{})
	code, parsed, raw = e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeUUID, "")
	if code != http.StatusOK {
		t.Fatalf("get online node = %d body=%s", code, raw)
	}
	if online, _ := dataOf(t, parsed)["online"].(bool); !online {
		t.Fatalf("online = %v, want true", dataOf(t, parsed)["online"])
	}
	if status := dataOf(t, parsed)["status"]; status != "online" {
		t.Fatalf("status = %v, want online", status)
	}

	// 改名成功。
	code, parsed, raw = e.do(t, e.alice, http.MethodPatch, "/api/runtime/nodes/"+nodeUUID, `{"name":"renamed-node"}`)
	if code != http.StatusOK {
		t.Fatalf("patch name = %d body=%s", code, raw)
	}
	if name := dataOf(t, parsed)["name"]; name != "renamed-node" {
		t.Fatalf("patched name = %v", name)
	}
	if nodeIDOut := dataOf(t, parsed)["nodeId"]; nodeIDOut != nodeID {
		t.Fatalf("patched nodeId = %v", nodeIDOut)
	}

	// 超长（>64 字符）→ 400。
	tooLong := strings.Repeat("名", 65)
	if code, _, _ := e.do(t, e.alice, http.MethodPatch, "/api/runtime/nodes/"+nodeUUID, `{"name":"`+tooLong+`"}`); code != http.StatusBadRequest {
		t.Fatalf("too long name = %d, want 400", code)
	}
	// 缺少 name → 400。
	if code, _, _ := e.do(t, e.alice, http.MethodPatch, "/api/runtime/nodes/"+nodeUUID, `{}`); code != http.StatusBadRequest {
		t.Fatalf("missing name = %d, want 400", code)
	}
	// 非法 JSON → 400。
	if code, _, _ := e.do(t, e.alice, http.MethodPatch, "/api/runtime/nodes/"+nodeUUID, `{`); code != http.StatusBadRequest {
		t.Fatalf("invalid json = %d, want 400", code)
	}
	// 他人节点 → 404。
	if code, _, _ := e.do(t, e.bob, http.MethodPatch, "/api/runtime/nodes/"+nodeUUID, `{"name":"hijack"}`); code != http.StatusNotFound {
		t.Fatalf("other owner patch = %d, want 404", code)
	}
	// 集合端点仍不支持 PATCH。
	if code, _, _ := e.do(t, e.alice, http.MethodPatch, "/api/runtime/nodes", `{"name":"x"}`); code != http.StatusMethodNotAllowed {
		t.Fatalf("PATCH collection = %d, want 405", code)
	}
	// 64 字符（边界）允许。
	boundary := strings.Repeat("名", 64)
	if code, _, raw := e.do(t, e.alice, http.MethodPatch, "/api/runtime/nodes/"+nodeUUID, `{"name":"`+boundary+`"}`); code != http.StatusOK {
		t.Fatalf("boundary name = %d body=%s", code, raw)
	}
}

// TestAuditSanitizeAndTruncate 校验写侧统一脱敏与截断：敏感键值→"***"、nv1: 前缀→"***"、
// 单值 >512 字符截断、总字节 >4096 截断并标记 truncated。
func TestAuditSanitizeAndTruncate(t *testing.T) {
	e := newWSTestEnv(t, Options{Enabled: true, HeartbeatSec: 20})
	ctx := context.Background()

	long := strings.Repeat("x", 600)
	e.m.recordAudit(ctx, e.nodeID, "audit-alice", "test.sanitize", map[string]any{
		"token":         "plain-token-value",
		"API_KEY":       "secret-value",
		"Authorization": "Bearer abc",
		"sealed":        "nv1:abcdefghijklmnop",
		"nested":        map[string]any{"password": "p", "keep": "ok"},
		"list":          []any{"nv1:zzzzzzzzzzzzzzzz", "ok"},
		"longString":    long,
	})
	var raw string
	if err := e.m.store.db.QueryRowContext(ctx, `
		SELECT detail FROM node_audit WHERE node_id = $1 AND event_type = 'test.sanitize'`,
		e.nodeID).Scan(&raw); err != nil {
		t.Fatalf("read audit: %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("detail is not JSON: %v (%s)", err, raw)
	}
	for _, key := range []string{"token", "API_KEY", "Authorization", "sealed"} {
		if got[key] != auditRedacted {
			t.Fatalf("detail[%s] = %v, want %q", key, got[key], auditRedacted)
		}
	}
	nested, _ := got["nested"].(map[string]any)
	if nested["password"] != auditRedacted || nested["keep"] != "ok" {
		t.Fatalf("nested = %v", nested)
	}
	list, _ := got["list"].([]any)
	if len(list) != 2 || list[0] != auditRedacted || list[1] != "ok" {
		t.Fatalf("list = %v", list)
	}
	longValue, _ := got["longString"].(string)
	if runes := []rune(longValue); len(runes) != auditStringMaxRunes+1 {
		t.Fatalf("longString runes = %d, want %d", len(runes), auditStringMaxRunes+1)
	}

	// 总字节超限：每个值截断到 512 后仍超过 4096 → 只保留截断预览并标记 truncated。
	oversize := map[string]any{}
	for i := 0; i < 20; i++ {
		oversize["k"+string(rune('a'+i))] = strings.Repeat("y", 500)
	}
	e.m.recordAudit(ctx, e.nodeID, "audit-alice", "test.oversize", oversize)
	if err := e.m.store.db.QueryRowContext(ctx, `
		SELECT detail FROM node_audit WHERE node_id = $1 AND event_type = 'test.oversize'`,
		e.nodeID).Scan(&raw); err != nil {
		t.Fatalf("read oversize audit: %v", err)
	}
	got = nil
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("oversize detail is not JSON: %v", err)
	}
	if got["truncated"] != true {
		t.Fatalf("oversize detail = %v, want truncated=true", got)
	}
	if len(raw) > auditDetailMaxBytes {
		t.Fatalf("stored detail bytes = %d, want <= %d", len(raw), auditDetailMaxBytes)
	}
}
