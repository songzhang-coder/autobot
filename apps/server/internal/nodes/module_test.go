package nodes

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"autoai/agent/internal/auth"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/config"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/common/v2proto"
	"autoai/agent/internal/testdb"

	"github.com/gorilla/websocket"
)

type apiTestEnv struct {
	m     *Module
	mux   *http.ServeMux
	alice *http.Cookie
	bob   *http.Cookie
	srv   *httptest.Server
}

func newAPITestEnv(t *testing.T) *apiTestEnv {
	t.Helper()
	db := testdb.OpenDB(t)
	if _, err := db.Exec(`DELETE FROM runtime_node_tokens; DELETE FROM runtime_nodes`); err != nil {
		t.Fatalf("reset nodes tables: %v", err)
	}
	st := store.NewFromDB(db)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := NewModule(Options{Enabled: true, HeartbeatSec: 20})
	if err := m.Init(&app.AppContext{Store: st, Logger: logger, Config: config.Config{}}); err != nil {
		t.Fatalf("init module: %v", err)
	}
	mux := http.NewServeMux()
	if err := m.RegisterRoutes(mux); err != nil {
		t.Fatalf("register routes: %v", err)
	}
	return &apiTestEnv{
		m:     m,
		mux:   mux,
		alice: &http.Cookie{Name: "ws_auth", Value: auth.CreateWebSessionWithProvider("node-api-alice", "")},
		bob:   &http.Cookie{Name: "ws_auth", Value: auth.CreateWebSessionWithProvider("node-api-bob", "")},
	}
}

func (e *apiTestEnv) do(t *testing.T, cookie *http.Cookie, method, path, body string) (int, map[string]any, string) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rr := httptest.NewRecorder()
	e.mux.ServeHTTP(rr, req)
	raw := rr.Body.String()
	var parsed map[string]any
	_ = json.Unmarshal([]byte(raw), &parsed)
	return rr.Code, parsed, raw
}

func dataOf(t *testing.T, parsed map[string]any) map[string]any {
	t.Helper()
	data, ok := parsed["data"].(map[string]any)
	if !ok {
		t.Fatalf("response missing object data: %v", parsed)
	}
	return data
}

func TestNodesAPILifecycleAndIsolation(t *testing.T) {
	e := newAPITestEnv(t)
	const nodeID = "rt-aaaabbbbccccdddd"

	// 未登录 → 401。
	if code, _, _ := e.do(t, nil, http.MethodGet, "/api/runtime/nodes", ""); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET = %d, want 401", code)
	}
	// 非法 nodeId → 400。
	if code, _, _ := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes", `{"nodeId":"bad","name":"x"}`); code != http.StatusBadRequest {
		t.Fatalf("invalid nodeId = %d, want 400", code)
	}

	code, created, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes", `{"nodeId":"`+nodeID+`","name":"office-mac"}`)
	if code != http.StatusCreated {
		t.Fatalf("create node = %d body=%s", code, raw)
	}
	if strings.Contains(raw, "tokenHash") || strings.Contains(raw, "token_hash") {
		t.Fatalf("create response leaks token hash: %s", raw)
	}
	data := dataOf(t, created)
	nodeView := data["node"].(map[string]any)
	tokenView := data["token"].(map[string]any)
	secret, _ := tokenView["token"].(string)
	if !strings.HasPrefix(secret, "nt_") {
		t.Fatalf("expected one-time token secret, got len=%d", len(secret))
	}
	if tokenView["tokenPrefix"] != secret[:8] {
		t.Fatalf("tokenPrefix = %v, want %q", tokenView["tokenPrefix"], secret[:8])
	}
	nodeUUID, _ := nodeView["id"].(string)
	if nodeUUID == "" || nodeUUID == nodeID {
		t.Fatalf("node id = %q", nodeUUID)
	}

	// 重复 nodeId → 409。
	if code, _, _ := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes", `{"nodeId":"`+nodeID+`","name":"dup"}`); code != http.StatusConflict {
		t.Fatalf("duplicate create = %d, want 409", code)
	}

	// 列表：alice 看到节点且不包含令牌明文；bob 看不到。
	code, listAlice, rawList := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes", "")
	if code != http.StatusOK {
		t.Fatalf("list alice = %d", code)
	}
	if strings.Contains(rawList, secret) {
		t.Fatal("list response leaks token secret")
	}
	if total := int(listAlice["total"].(float64)); total != 1 {
		t.Fatalf("alice total = %d, want 1", total)
	}
	_, listBob, _ := e.do(t, e.bob, http.MethodGet, "/api/runtime/nodes", "")
	if total := int(listBob["total"].(float64)); total != 0 {
		t.Fatalf("bob total = %d, want 0", total)
	}
	if code, _, _ := e.do(t, e.bob, http.MethodGet, "/api/runtime/nodes/"+nodeUUID, ""); code != http.StatusNotFound {
		t.Fatalf("bob get node = %d, want 404", code)
	}

	// 详情（按 nodeId 也可查）不含明文。
	code, got, rawGot := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeID, "")
	if code != http.StatusOK || strings.Contains(rawGot, secret) {
		t.Fatalf("get node = %d leak=%v", code, strings.Contains(rawGot, secret))
	}
	if toks := dataOf(t, got)["tokens"].([]any); len(toks) != 1 {
		t.Fatalf("tokens len = %d, want 1", len(toks))
	}

	// 轮换：旧 token 吊销、新 token 可用。
	code, rotated, rawRot := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/tokens", `{"rotate":true}`)
	if code != http.StatusCreated {
		t.Fatalf("rotate = %d body=%s", code, rawRot)
	}
	newSecret, _ := dataOf(t, rotated)["token"].(map[string]any)["token"].(string)
	if newSecret == "" || newSecret == secret {
		t.Fatal("rotate should return a new secret")
	}
	if _, err := e.m.Store().VerifyToken(t.Context(), secret); err == nil {
		t.Fatal("old token should be revoked after rotate")
	} else if err.Error() == "" {
		t.Fatal("empty error")
	}
	if _, err := e.m.Store().VerifyToken(t.Context(), newSecret); err != nil {
		t.Fatalf("new token verify: %v", err)
	}

	// 吊销新 token。
	newTokenID := dataOf(t, rotated)["token"].(map[string]any)["id"].(string)
	if code, _, _ := e.do(t, e.alice, http.MethodDelete, "/api/runtime/nodes/"+nodeUUID+"/tokens/"+newTokenID, ""); code != http.StatusOK {
		t.Fatalf("revoke token = %d", code)
	}
	if _, err := e.m.Store().VerifyToken(t.Context(), newSecret); err == nil {
		t.Fatal("token should be revoked")
	}

	// 删除节点：bob 404、alice 200，随后列表为空。
	if code, _, _ := e.do(t, e.bob, http.MethodDelete, "/api/runtime/nodes/"+nodeUUID, ""); code != http.StatusNotFound {
		t.Fatalf("bob delete = %d, want 404", code)
	}
	if code, _, _ := e.do(t, e.alice, http.MethodDelete, "/api/runtime/nodes/"+nodeUUID, ""); code != http.StatusOK {
		t.Fatalf("alice delete = %d", code)
	}
	_, listAfter, _ := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes", "")
	if total := int(listAfter["total"].(float64)); total != 0 {
		t.Fatalf("after delete total = %d", total)
	}
}

func TestNodeAPIDeleteAndRevokeKickActiveConnection(t *testing.T) {
	e := newAPITestEnv(t)
	const nodeID = "rt-1111222233334444"
	code, created, _ := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes", `{"nodeId":"`+nodeID+`","name":"kick-node"}`)
	if code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	data := dataOf(t, created)
	tokenView := data["token"].(map[string]any)
	secret := tokenView["token"].(string)
	tokenID := tokenView["id"].(string)

	// HTTP 测试服务器（复用同一个 mux）用于 WS 连接。
	e.srv = httptest.NewServer(e.mux)
	t.Cleanup(e.srv.Close)
	url := "ws" + strings.TrimPrefix(e.srv.URL, "http") + "/ws/v2/node"
	hdr := http.Header{"Authorization": []string{"Bearer " + secret}}
	conn, resp, err := websocket.DefaultDialer.Dial(url, hdr)
	if err != nil {
		t.Fatalf("dial: %v (resp=%v)", err, resp)
	}
	defer conn.Close()
	env := helloEnvelope(nodeID, defaultHelloData())
	if err := conn.WriteMessage(websocket.TextMessage, mustEncode(t, env)); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read welcome: %v", err)
	}
	if welcome, err := v2proto.Decode(raw); err != nil || welcome.Type != v2proto.MsgNodeWelcome {
		t.Fatalf("welcome = %v err=%v", welcome, err)
	}

	// 通过 API 吊销该 token → 连接应收到 4002 auth_revoked。
	if code, _, _ := e.do(t, e.alice, http.MethodDelete,
		"/api/runtime/nodes/"+nodeID+"/tokens/"+tokenID, ""); code != http.StatusOK {
		t.Fatalf("revoke via API = %d", code)
	}
	ce := readClose(t, conn, 2*time.Second)
	if ce.Code != 4002 || ce.Text != "auth_revoked" {
		t.Fatalf("close = %d %q, want 4002 auth_revoked", ce.Code, ce.Text)
	}
}

// TestNodesListIncludesOnlineAndAssignedBotCount 覆盖 M4.3 节点视图补充：列表项带 online 与 assignedBotCount。
func TestNodesListIncludesOnlineAndAssignedBotCount(t *testing.T) {
	e := newAPITestEnv(t)
	db := e.m.Store().db
	const nodeID = "rt-1111222233334444"
	const botID = "bot-list-count"
	nodeUUID, _ := e.createNode(t, e.alice, nodeID, "list-node")
	insertTestBot(t, db, botID, "node-api-alice", "List Bot", "running", "", "")
	t.Cleanup(func() { _, _ = db.Exec(`DELETE FROM bots WHERE id = $1`, botID) })
	if code, _, raw := e.do(t, e.alice, http.MethodPost, "/api/runtime/nodes/"+nodeUUID+"/bots", `{"botId":"`+botID+`"}`); code != http.StatusOK {
		t.Fatalf("assign bot = %d body=%s", code, raw)
	}

	code, parsed, raw := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes", "")
	if code != http.StatusOK {
		t.Fatalf("list nodes = %d body=%s", code, raw)
	}
	items, ok := parsed["data"].([]any)
	if !ok || len(items) != 1 {
		t.Fatalf("list data = %v", parsed["data"])
	}
	row := items[0].(map[string]any)
	if online, _ := row["online"].(bool); online {
		t.Fatalf("online = %v, want false", row["online"])
	}
	if count, _ := row["assignedBotCount"].(float64); int(count) != 1 {
		t.Fatalf("assignedBotCount = %v, want 1", row["assignedBotCount"])
	}

	// 详情同样带 assignedBotCount。
	code, parsed, raw = e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/"+nodeUUID, "")
	if code != http.StatusOK {
		t.Fatalf("detail node = %d body=%s", code, raw)
	}
	if count, _ := dataOf(t, parsed)["assignedBotCount"].(float64); int(count) != 1 {
		t.Fatalf("detail assignedBotCount = %v, want 1", dataOf(t, parsed)["assignedBotCount"])
	}
}

func TestNodesAPIRejectsNonWebMethodsAndUnknownRoutes(t *testing.T) {
	e := newAPITestEnv(t)
	if code, _, _ := e.do(t, e.alice, http.MethodPut, "/api/runtime/nodes", `{}`); code != http.StatusMethodNotAllowed {
		t.Fatalf("PUT nodes = %d, want 405", code)
	}
	if code, _, _ := e.do(t, e.alice, http.MethodGet, "/api/runtime/nodes/missing/tokens", ""); code != http.StatusNotFound && code != http.StatusMethodNotAllowed {
		t.Fatalf("GET tokens = %d", code)
	}
}

func mustEncode(t *testing.T, env *v2proto.Envelope) []byte {
	t.Helper()
	raw, err := v2proto.Encode(env)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return raw
}
