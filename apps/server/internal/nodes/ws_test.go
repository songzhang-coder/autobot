package nodes

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/config"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/common/v2proto"
	"autoai/agent/internal/testdb"

	"github.com/gorilla/websocket"
)

type wsTestEnv struct {
	m       *Module
	srv     *httptest.Server
	nodeID  string
	token   string
	tokenID string
}

func newWSTestEnv(t *testing.T, opts Options) *wsTestEnv {
	t.Helper()
	db := testdb.OpenDB(t)
	if _, err := db.Exec(`DELETE FROM runtime_node_tokens; DELETE FROM runtime_nodes`); err != nil {
		t.Fatalf("reset nodes tables: %v", err)
	}
	st := store.NewFromDB(db)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := NewModule(opts)
	if err := m.Init(&app.AppContext{Store: st, Logger: logger, Config: config.Config{}}); err != nil {
		t.Fatalf("init module: %v", err)
	}
	mux := http.NewServeMux()
	if err := m.RegisterRoutes(mux); err != nil {
		t.Fatalf("register routes: %v", err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	ctx := context.Background()
	node, err := m.Store().CreateNode(ctx, "ws-alice", testNodeID, "ws-node")
	if err != nil {
		t.Fatalf("create node: %v", err)
	}
	issued, err := m.Store().IssueToken(ctx, "ws-alice", node.ID, IssueTokenOptions{})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	return &wsTestEnv{m: m, srv: srv, nodeID: node.NodeID, token: issued.Secret, tokenID: issued.Token.ID}
}

func (e *wsTestEnv) wsURL() string {
	return "ws" + strings.TrimPrefix(e.srv.URL, "http") + "/ws/v2/node"
}

func (e *wsTestEnv) dial(token string) (*websocket.Conn, *http.Response, error) {
	hdr := http.Header{}
	if token != "" {
		hdr.Set("Authorization", "Bearer "+token)
	}
	return websocket.DefaultDialer.Dial(e.wsURL(), hdr)
}

func helloEnvelope(nodeID string, data map[string]any) *v2proto.Envelope {
	return &v2proto.Envelope{
		V:      v2proto.ProtocolVersion,
		Type:   v2proto.MsgNodeHello,
		ID:     "hello-0001",
		TS:     time.Now().UTC().Format(time.RFC3339),
		NodeID: nodeID,
		Data:   data,
	}
}

func defaultHelloData() map[string]any {
	return map[string]any{
		"protocolVersion": 2,
		"nodeVersion":     "0.9.9",
		"platform":        "linux-x64",
		"capabilities":    []string{"bot.host", "provider.push"},
		"bots":            []string{},
	}
}

func writeFrame(t *testing.T, conn *websocket.Conn, env *v2proto.Envelope) {
	t.Helper()
	raw, err := v2proto.Encode(env)
	if err != nil {
		t.Fatalf("encode frame: %v", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, raw); err != nil {
		t.Fatalf("write frame: %v", err)
	}
}

func readFrame(t *testing.T, conn *websocket.Conn, timeout time.Duration) *v2proto.Envelope {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	env, err := v2proto.Decode(raw)
	if err != nil {
		t.Fatalf("decode frame: %v (%s)", err, string(raw))
	}
	return env
}

func readClose(t *testing.T, conn *websocket.Conn, timeout time.Duration) *websocket.CloseError {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	for {
		_, _, err := conn.ReadMessage()
		if err == nil {
			continue
		}
		var ce *websocket.CloseError
		if ok := asCloseError(err, &ce); ok {
			return ce
		}
		t.Fatalf("expected close error, got %T %v", err, err)
	}
}

func asCloseError(err error, target **websocket.CloseError) bool {
	ce, ok := err.(*websocket.CloseError)
	if ok {
		*target = ce
	}
	return ok
}

func TestNodeWSAuthRejectsBadBearerBeforeUpgrade(t *testing.T) {
	e := newWSTestEnv(t, Options{Enabled: true, HeartbeatSec: 20})
	conn, resp, err := e.dial("nt_invalid_token")
	if err == nil {
		_ = conn.Close()
		t.Fatal("dial with invalid bearer should fail")
	}
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		code := 0
		if resp != nil {
			code = resp.StatusCode
		}
		t.Fatalf("status = %d, want 401", code)
	}
}

func TestNodeHelloWelcomeAndPing(t *testing.T) {
	e := newWSTestEnv(t, Options{Enabled: true, HeartbeatSec: 20})
	conn, resp, err := e.dial(e.token)
	if err != nil {
		t.Fatalf("dial: %v (resp=%v)", err, resp)
	}
	defer conn.Close()

	writeFrame(t, conn, helloEnvelope(e.nodeID, defaultHelloData()))
	welcome := readFrame(t, conn, 2*time.Second)
	if welcome.Type != v2proto.MsgNodeWelcome {
		t.Fatalf("type = %s, want node.welcome", welcome.Type)
	}
	if welcome.NodeID != e.nodeID {
		t.Fatalf("nodeId = %q", welcome.NodeID)
	}
	if got := int(welcome.Data["protocolVersion"].(float64)); got != 2 {
		t.Fatalf("protocolVersion = %d", got)
	}
	if got := int(welcome.Data["heartbeatSec"].(float64)); got != 20 {
		t.Fatalf("heartbeatSec = %d", got)
	}
	if got := int(welcome.Data["maxFrameBytes"].(float64)); got != v2proto.MaxFrameBytes {
		t.Fatalf("maxFrameBytes = %d", got)
	}
	if _, ok := welcome.Data["rateLimitPerSec"]; !ok {
		t.Fatal("welcome missing rateLimitPerSec")
	}
	if _, ok := welcome.Data["assignedBots"]; !ok {
		t.Fatal("welcome missing assignedBots")
	}
	features, _ := welcome.Data["features"].([]any)
	wantFeatures := []string{"bot.host", "provider.push"}
	if len(features) != len(wantFeatures) {
		t.Fatalf("features = %v, want %v", features, wantFeatures)
	}
	for i, want := range wantFeatures {
		if got, _ := features[i].(string); got != want {
			t.Fatalf("features[%d] = %q, want %q", i, got, want)
		}
	}

	// 节点在线态与 hello 元数据落库。
	node, err := e.m.Store().GetNode(context.Background(), "ws-alice", e.nodeID)
	if err != nil {
		t.Fatalf("get node: %v", err)
	}
	if node.Status != "online" || node.Platform != "linux-x64" || node.Version != "0.9.9" {
		t.Fatalf("node after hello = %+v", node)
	}
	if !e.m.Hub().Online(e.nodeID) {
		t.Fatal("hub should report node online")
	}
	if got := e.m.Hub().ActiveToken(e.nodeID); got != e.tokenID {
		t.Fatalf("active token = %q, want %q", got, e.tokenID)
	}

	// ping → pong 带原 nonce。
	writeFrame(t, conn, &v2proto.Envelope{
		V: v2proto.ProtocolVersion, Type: v2proto.MsgPing, ID: "ping-1",
		TS: time.Now().UTC().Format(time.RFC3339), NodeID: e.nodeID,
		Data: map[string]any{"nonce": "n-42"},
	})
	pong := readFrame(t, conn, 2*time.Second)
	if pong.Type != v2proto.MsgPong || pong.Data["nonce"] != "n-42" {
		t.Fatalf("pong = %+v data=%v", pong, pong.Data)
	}
}

func TestNodeHelloWithFirstFrameAuth(t *testing.T) {
	e := newWSTestEnv(t, Options{Enabled: true, HeartbeatSec: 20})
	conn, resp, err := e.dial("")
	if err != nil {
		t.Fatalf("dial without header: %v (resp=%v)", err, resp)
	}
	defer conn.Close()
	data := defaultHelloData()
	data["auth"] = e.token
	writeFrame(t, conn, helloEnvelope(e.nodeID, data))
	welcome := readFrame(t, conn, 2*time.Second)
	if welcome.Type != v2proto.MsgNodeWelcome {
		t.Fatalf("type = %s, want node.welcome", welcome.Type)
	}
}

func TestNodeHelloFirstFrameAuthMissingRejected(t *testing.T) {
	e := newWSTestEnv(t, Options{Enabled: true, HeartbeatSec: 20})
	conn, _, err := e.dial("")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	writeFrame(t, conn, helloEnvelope(e.nodeID, defaultHelloData()))
	reject := readFrame(t, conn, 2*time.Second)
	if reject.Type != v2proto.MsgNodeReject || reject.Data["reason"] != "unauthorized" {
		t.Fatalf("reject = %+v data=%v", reject, reject.Data)
	}
}

func TestNodeUnsupportedVersionRejected(t *testing.T) {
	e := newWSTestEnv(t, Options{Enabled: true, HeartbeatSec: 20})
	conn, _, err := e.dial(e.token)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	data := defaultHelloData()
	data["protocolVersion"] = 1
	writeFrame(t, conn, helloEnvelope(e.nodeID, data))
	reject := readFrame(t, conn, 2*time.Second)
	if reject.Type != v2proto.MsgNodeReject || reject.Data["reason"] != "unsupported_version" {
		t.Fatalf("reject = %+v data=%v", reject, reject.Data)
	}
	versions, _ := reject.Data["supportedVersions"].([]any)
	if len(versions) != 1 || int(versions[0].(float64)) != 2 {
		t.Fatalf("supportedVersions = %v", reject.Data["supportedVersions"])
	}
	closeErr := readClose(t, conn, 2*time.Second)
	if closeErr.Code != 4003 {
		t.Fatalf("close code = %d, want 4003", closeErr.Code)
	}
}

func TestNodeMissingCapabilityRejected(t *testing.T) {
	e := newWSTestEnv(t, Options{Enabled: true, HeartbeatSec: 20})
	conn, _, err := e.dial(e.token)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	data := defaultHelloData()
	data["capabilities"] = []string{"session.sync"}
	writeFrame(t, conn, helloEnvelope(e.nodeID, data))
	reject := readFrame(t, conn, 2*time.Second)
	if reject.Type != v2proto.MsgNodeReject || reject.Data["reason"] != "missing_capability" {
		t.Fatalf("reject = %+v data=%v", reject, reject.Data)
	}
	_ = readClose(t, conn, 2*time.Second)
}

func TestNodeHelloNodeIDMismatchRejected(t *testing.T) {
	e := newWSTestEnv(t, Options{Enabled: true, HeartbeatSec: 20})
	conn, _, err := e.dial(e.token)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	writeFrame(t, conn, helloEnvelope("rt-ffffffffffffffff", defaultHelloData()))
	reject := readFrame(t, conn, 2*time.Second)
	if reject.Type != v2proto.MsgNodeReject || reject.Data["reason"] != "node_id_mismatch" {
		t.Fatalf("reject = %+v data=%v", reject, reject.Data)
	}
	_ = readClose(t, conn, 2*time.Second)
}

func TestNodeHelloTimeout(t *testing.T) {
	e := newWSTestEnv(t, Options{Enabled: true, HeartbeatSec: 20, HelloTimeout: 150 * time.Millisecond})
	conn, _, err := e.dial(e.token)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	closeErr := readClose(t, conn, 2*time.Second)
	if closeErr.Code != 1008 || closeErr.Text != "hello_timeout" {
		t.Fatalf("close = %d %q, want 1008 hello_timeout", closeErr.Code, closeErr.Text)
	}
}

func TestNodeSingleConnectionKicksOld(t *testing.T) {
	e := newWSTestEnv(t, Options{Enabled: true, HeartbeatSec: 20})
	c1, _, err := e.dial(e.token)
	if err != nil {
		t.Fatalf("dial c1: %v", err)
	}
	defer c1.Close()
	writeFrame(t, c1, helloEnvelope(e.nodeID, defaultHelloData()))
	if w := readFrame(t, c1, 2*time.Second); w.Type != v2proto.MsgNodeWelcome {
		t.Fatalf("c1 welcome = %s", w.Type)
	}

	c2, _, err := e.dial(e.token)
	if err != nil {
		t.Fatalf("dial c2: %v", err)
	}
	defer c2.Close()
	writeFrame(t, c2, helloEnvelope(e.nodeID, defaultHelloData()))
	if w := readFrame(t, c2, 2*time.Second); w.Type != v2proto.MsgNodeWelcome {
		t.Fatalf("c2 welcome = %s", w.Type)
	}

	closeErr := readClose(t, c1, 2*time.Second)
	if closeErr.Code != 4001 || closeErr.Text != "replaced" {
		t.Fatalf("old conn close = %d %q, want 4001 replaced", closeErr.Code, closeErr.Text)
	}
	// 新连接不受影响，且 hub 仍指向在线状态。
	writeFrame(t, c2, &v2proto.Envelope{
		V: v2proto.ProtocolVersion, Type: v2proto.MsgPing, ID: "ping-2",
		TS: time.Now().UTC().Format(time.RFC3339), NodeID: e.nodeID, Data: map[string]any{},
	})
	if p := readFrame(t, c2, 2*time.Second); p.Type != v2proto.MsgPong {
		t.Fatalf("c2 pong = %s", p.Type)
	}
	node, _ := e.m.Store().GetNode(context.Background(), "ws-alice", e.nodeID)
	if node.Status != "online" || !e.m.Hub().Online(e.nodeID) {
		t.Fatalf("node should remain online after replacement: %+v", node)
	}
}

func TestNodeHeartbeatTouchesLastSeenAndTimeoutCloses(t *testing.T) {
	e := newWSTestEnv(t, Options{
		Enabled: true, HeartbeatSec: 1, HeartbeatTimeout: 400 * time.Millisecond,
	})
	conn, _, err := e.dial(e.token)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	writeFrame(t, conn, helloEnvelope(e.nodeID, defaultHelloData()))
	if w := readFrame(t, conn, 2*time.Second); w.Type != v2proto.MsgNodeWelcome {
		t.Fatalf("welcome = %s", w.Type)
	}
	before, _ := e.m.Store().GetNode(context.Background(), "ws-alice", e.nodeID)
	time.Sleep(30 * time.Millisecond)
	writeFrame(t, conn, &v2proto.Envelope{
		V: v2proto.ProtocolVersion, Type: v2proto.MsgNodeHeartbeat, ID: "hb-1",
		TS: time.Now().UTC().Format(time.RFC3339), NodeID: e.nodeID,
		Data: map[string]any{"lastSeenAt": time.Now().UTC().Format(time.RFC3339)},
	})
	// 等心跳落库（短轮询）。
	deadline := time.Now().Add(time.Second)
	for {
		after, _ := e.m.Store().GetNode(context.Background(), "ws-alice", e.nodeID)
		if after.LastSeenAt != nil && (before.LastSeenAt == nil || after.LastSeenAt.After(*before.LastSeenAt)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("heartbeat did not advance last_seen_at")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 不再发心跳：服务端应在超时后以 4004 heartbeat_timeout 断开。
	closeErr := readClose(t, conn, 2*time.Second)
	if closeErr.Code != 4004 || closeErr.Text != "heartbeat_timeout" {
		t.Fatalf("close = %d %q, want 4004 heartbeat_timeout", closeErr.Code, closeErr.Text)
	}
	deadline = time.Now().Add(time.Second)
	for {
		node, _ := e.m.Store().GetNode(context.Background(), "ws-alice", e.nodeID)
		if node.Status == "offline" && !e.m.Hub().Online(e.nodeID) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("node not marked offline after timeout: %+v", node)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestNodeWSDisabledByDefault(t *testing.T) {
	e := newWSTestEnv(t, Options{Enabled: false})
	resp, err := http.Get(e.srv.URL + "/ws/v2/node")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("status = %d, want 404 (body=%s)", resp.StatusCode, string(body))
	}
}
