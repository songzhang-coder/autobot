package channel

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/config"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/common/v2proto"
	"autoai/agent/internal/common/wsx"
	"autoai/agent/internal/nodes"
	"autoai/agent/internal/testdb"
)

// stubLife 只覆盖 EnqueuePrompt 最先调用到的 AllowTurn，用于证明本地路径被走到。
type stubLife struct {
	AssistantLife
	allowTurnCalls int
	allowTurnErr   error
}

func (s *stubLife) AllowTurn(ctx context.Context, user, sessionID string) error {
	s.allowTurnCalls++
	if s.allowTurnErr != nil {
		return s.allowTurnErr
	}
	return nil
}

// nodeFrameRecorder 记录网关下发给 runtime 节点的 v2 信封。
type nodeFrameRecorder struct {
	mu      sync.Mutex
	frames  []*v2proto.Envelope
	closed  bool
	onClose func()
}

func (r *nodeFrameRecorder) Send(raw []byte) error {
	env, err := v2proto.Decode(raw)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.frames = append(r.frames, env)
	return nil
}

func (r *nodeFrameRecorder) Close(code int, reason string) {
	r.mu.Lock()
	r.closed = true
	hook := r.onClose
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
}

func (r *nodeFrameRecorder) drain() []*v2proto.Envelope {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := append([]*v2proto.Envelope(nil), r.frames...)
	r.frames = nil
	return out
}

type browserEnvRecorder struct {
	mu   sync.Mutex
	envs []wsx.Envelope
}

func (b *browserEnvRecorder) push(env wsx.Envelope) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.envs = append(b.envs, env)
	return nil
}

func (b *browserEnvRecorder) drain() []wsx.Envelope {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]wsx.Envelope, len(b.envs))
	copy(out, b.envs)
	b.envs = nil
	return out
}

type v2RouteEnv struct {
	mgr      *Manager
	nd       *nodes.Module
	db       *sql.DB
	st       *store.Store
	user     string
	sid      string
	nodeID   string
	botID    string
	browser  *browserEnvRecorder
	connID   string
	nodeConn *nodeFrameRecorder
}

func newV2RouteEnv(t *testing.T, online bool) *v2RouteEnv {
	t.Helper()
	// M5.6 / S8：默认 WS_BOT_HOST=gateway 不再自动路由；本文件验证既有 v2 路由能力，显式打开 runtime + 100%。
	t.Setenv("WS_BOT_HOST", "runtime")
	t.Setenv("WS_V2_GRAY_PERCENT", "100")
	t.Setenv("WS_V2_GRAY_BOTS", "")
	t.Setenv("WS_V2_GRAY_USERS", "")
	db := testdb.OpenDB(t)
	for _, q := range []string{
		`DELETE FROM node_outbox`, `DELETE FROM node_audit`,
		`DELETE FROM v2_node_events`, `DELETE FROM v2_node_bot_cursor`, `DELETE FROM v2_node_sessions`,
		`DELETE FROM session_events`, `DELETE FROM sessions`, `DELETE FROM bots`,
		`DELETE FROM runtime_node_tokens`, `DELETE FROM runtime_nodes`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("clean %s: %v", q, err)
		}
	}
	st := store.NewFromDB(db)
	cfg := config.Config{AgentsRoot: t.TempDir()}
	mgr := NewManager(st, cfg)
	nd := nodes.NewModule(nodes.Options{Enabled: true, HeartbeatSec: 20})
	if err := nd.Init(&app.AppContext{Store: st, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Config: cfg}); err != nil {
		t.Fatalf("init nodes module: %v", err)
	}
	mgr.SetNodeBridge(nd)
	// 组装期同 main.go：节点事件经 Manager 映射成 v4 信封推给浏览器。
	nd.SetEventSink(mgr)

	const user = "route-user"
	const sid = "sess-route-v2"
	const nodeID = "rt-aaaa0000aaaa0000"
	const botID = "bot-route-v2"
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := db.Exec(`INSERT INTO runtime_nodes (id, node_id, owner_user_id, name) VALUES ('node-uuid-route', $1, $2, 'route-node')`, nodeID, user); err != nil {
		t.Fatalf("insert node: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO bots (id, owner_user_id, title, session_id, status, created_at, updated_at, owner_node_id, config_version)
		VALUES ($1, $2, '路由助手', '', 'running', $3, $3, $4, 1)`, botID, user, now, nodeID); err != nil {
		t.Fatalf("insert bot: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO sessions (id, owner_user_id, status, title, event_count, created_at, updated_at, bot_id)
		VALUES ($1, $2, 'active', 't', 0, $3, $3, $4)`, sid, user, now, botID); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	mgr.mu.Lock()
	mgr.sessions[sid] = app.SessionAttachResult{SessionID: sid, UserID: user}
	mgr.mu.Unlock()

	browser := &browserEnvRecorder{}
	connID, err := mgr.RegisterChannelConnection(context.Background(), app.ChannelConnectionRequest{
		UserID: user, Channel: app.ChannelWeb, Push: browser.push,
	})
	if err != nil {
		t.Fatalf("register channel connection: %v", err)
	}
	mgr.FocusChannelSession(sid, connID)

	env := &v2RouteEnv{
		mgr: mgr, nd: nd, db: db, st: st, user: user, sid: sid, nodeID: nodeID, botID: botID,
		browser: browser, connID: connID, nodeConn: &nodeFrameRecorder{},
	}
	env.nodeConn.onClose = func() { nd.Hub().RemoveIfCurrent(nodeID, env.nodeConn) }
	if online {
		nd.Hub().Register(nodeID, "token-id", "fixture-token", env.nodeConn)
	}
	return env
}

func (e *v2RouteEnv) promptPayload(text, clientMsgID string) []byte {
	obj := map[string]any{"type": "prompt", "sessionId": e.sid, "text": text}
	if clientMsgID != "" {
		obj["clientMsgId"] = clientMsgID
	}
	raw, err := json.Marshal(obj)
	if err != nil {
		panic(err)
	}
	return raw
}

func TestV2RouteLocalBotUnaffected(t *testing.T) {
	db := testdb.OpenDB(t)
	for _, q := range []string{
		`DELETE FROM node_outbox`, `DELETE FROM node_audit`, `DELETE FROM v2_node_events`,
		`DELETE FROM v2_node_bot_cursor`, `DELETE FROM v2_node_sessions`, `DELETE FROM session_events`,
		`DELETE FROM sessions`, `DELETE FROM bots`, `DELETE FROM runtime_node_tokens`, `DELETE FROM runtime_nodes`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("clean %s: %v", q, err)
		}
	}
	st := store.NewFromDB(db)
	cfg := config.Config{AgentsRoot: t.TempDir()}
	mgr := NewManager(st, cfg)
	nd := nodes.NewModule(nodes.Options{Enabled: true, HeartbeatSec: 20})
	if err := nd.Init(&app.AppContext{Store: st, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Config: cfg}); err != nil {
		t.Fatalf("init nodes: %v", err)
	}
	mgr.SetNodeBridge(nd)
	nd.SetEventSink(mgr)
	stub := &stubLife{allowTurnErr: errors.New("local-enqueue-called")}
	mgr.SetAssistantLife(stub)

	ctx := context.Background()
	user := "local-user"
	sid := "sess-local-bot"
	now := time.Now().UTC().Format(time.RFC3339Nano)
	// 本地 bot：owner_node_id 为空。
	if _, err := db.Exec(`INSERT INTO bots (id, owner_user_id, title, session_id, status, created_at, updated_at)
		VALUES ('bot-local-route', $1, '本地助手', $2, 'running', $3, $3)`, user, sid, now); err != nil {
		t.Fatalf("insert local bot: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO sessions (id, owner_user_id, status, title, event_count, created_at, updated_at, bot_id)
		VALUES ($1, $2, 'active', 't', 0, $3, $3, 'bot-local-route')`, sid, user, now); err != nil {
		t.Fatalf("insert local session: %v", err)
	}
	mgr.mu.Lock()
	mgr.sessions[sid] = app.SessionAttachResult{SessionID: sid, UserID: user}
	mgr.mu.Unlock()
	browser := &browserEnvRecorder{}
	connID, err := mgr.RegisterChannelConnection(ctx, app.ChannelConnectionRequest{UserID: user, Channel: app.ChannelWeb, Push: browser.push})
	if err != nil {
		t.Fatalf("register conn: %v", err)
	}
	mgr.FocusChannelSession(sid, connID)

	err = mgr.HandleSessionMessage(ctx, sid, "web", []byte(`{"type":"prompt","sessionId":"`+sid+`","text":"hello local"}`))
	if err == nil || !strings.Contains(err.Error(), "local-enqueue-called") {
		t.Fatalf("HandleSessionMessage err = %v, want local EnqueuePrompt path", err)
	}
	if stub.allowTurnCalls != 1 {
		t.Fatalf("local EnqueuePrompt calls = %d, want 1", stub.allowTurnCalls)
	}
	var outboxRows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM node_outbox`).Scan(&outboxRows); err != nil || outboxRows != 0 {
		t.Fatalf("node_outbox rows = %d err=%v, want 0 (local bot must not route to v2)", outboxRows, err)
	}
	envs := browser.drain()
	foundError := false
	for _, env := range envs {
		if env.Type == "session.error" {
			foundError = true
		}
		if env.Type == "turn.progress" || strings.HasPrefix(env.Type, "item.") {
			t.Fatalf("local path unexpectedly got v2 event envelope: %+v", env)
		}
	}
	if !foundError {
		t.Fatalf("local prompt error envelope not pushed; got %+v", envs)
	}
}

// TestV2HostGatewayFallsBackToLocal 验证 S8 默认值翻转：WS_BOT_HOST=gateway 时，
// 即使 WS_V2_GRAY_PERCENT=100，v2 助手也回落既有本地 backend（不发 turn.prompt、不写 node_outbox）。
func TestV2HostGatewayFallsBackToLocal(t *testing.T) {
	e := newV2RouteEnv(t, true)
	t.Setenv("WS_BOT_HOST", "gateway")
	ctx := context.Background()
	stub := &stubLife{allowTurnErr: errors.New("local-enqueue-called")}
	e.mgr.SetAssistantLife(stub)

	if err := e.mgr.HandleSessionMessage(ctx, e.sid, "web", e.promptPayload("hello gateway", "cm-gw-1")); err == nil || !strings.Contains(err.Error(), "local-enqueue-called") {
		t.Fatalf("HandleSessionMessage err = %v, want local EnqueuePrompt path", err)
	}
	if stub.allowTurnCalls != 1 {
		t.Fatalf("local EnqueuePrompt calls = %d, want 1", stub.allowTurnCalls)
	}
	if frames := e.nodeConn.drain(); len(frames) != 0 {
		t.Fatalf("host=gateway 仍向节点下发帧: %+v", frames)
	}
	var outboxRows int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM node_outbox`).Scan(&outboxRows); err != nil || outboxRows != 0 {
		t.Fatalf("node_outbox rows = %d err=%v, want 0", outboxRows, err)
	}
	var bindings int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM v2_node_sessions WHERE session_id = $1`, e.sid).Scan(&bindings); err != nil || bindings != 0 {
		t.Fatalf("v2_node_sessions rows = %d err=%v, want 0", bindings, err)
	}
}

// TestV2HostGrayPercentZeroFallsBackToLocal 验证 host=runtime 但灰度 0% 时不路由。
func TestV2HostGrayPercentZeroFallsBackToLocal(t *testing.T) {
	e := newV2RouteEnv(t, true)
	t.Setenv("WS_V2_GRAY_PERCENT", "0")
	ctx := context.Background()
	stub := &stubLife{allowTurnErr: errors.New("local-enqueue-called")}
	e.mgr.SetAssistantLife(stub)

	if err := e.mgr.HandleSessionMessage(ctx, e.sid, "web", e.promptPayload("hello 0%", "cm-p0-1")); err == nil || !strings.Contains(err.Error(), "local-enqueue-called") {
		t.Fatalf("HandleSessionMessage err = %v, want local EnqueuePrompt path", err)
	}
	if frames := e.nodeConn.drain(); len(frames) != 0 {
		t.Fatalf("0%% 灰度仍向节点下发帧: %+v", frames)
	}
}

// TestV2HostGrayBotWhitelistRoutesToRuntime 验证 bot 白名单在 0% 时仍能把单个 bot 切到 runtime。
func TestV2HostGrayBotWhitelistRoutesToRuntime(t *testing.T) {
	e := newV2RouteEnv(t, true)
	t.Setenv("WS_V2_GRAY_PERCENT", "0")
	t.Setenv("WS_V2_GRAY_BOTS", "bot-other, "+e.botID)
	ctx := context.Background()
	stub := &stubLife{allowTurnErr: errors.New("must not enqueue locally")}
	e.mgr.SetAssistantLife(stub)

	if err := e.mgr.HandleSessionMessage(ctx, e.sid, "web", e.promptPayload("hello gray", "cm-wl-1")); err != nil {
		t.Fatalf("whitelisted prompt: %v", err)
	}
	frames := e.nodeConn.drain()
	if len(frames) != 1 || frames[0].Type != v2proto.MsgTurnPrompt {
		t.Fatalf("node frames = %+v, want 1 turn.prompt", frames)
	}
	if stub.allowTurnCalls != 0 {
		t.Fatalf("whitelisted bot 走了本地 EnqueuePrompt: calls=%d", stub.allowTurnCalls)
	}
}

// TestExecutePromptWakeRoutesToRuntime 验证不走通道消息的 wake 入口同样受 host+灰度约束。
func TestExecutePromptWakeRoutesToRuntime(t *testing.T) {
	e := newV2RouteEnv(t, true)
	ctx := context.Background()
	stub := &stubLife{allowTurnErr: errors.New("must not enqueue locally")}
	e.mgr.SetAssistantLife(stub)

	job := PromptJob{Source: "wake", UserID: e.user, SessionID: e.sid, QueueID: "q-wake-1", Text: "wake tick", Beat: "wake"}
	if err := e.mgr.ExecutePrompt(ctx, job, nil); err != nil {
		t.Fatalf("ExecutePrompt: %v", err)
	}
	frames := e.nodeConn.drain()
	if len(frames) != 1 || frames[0].Type != v2proto.MsgTurnPrompt {
		t.Fatalf("node frames = %+v, want 1 turn.prompt", frames)
	}
	if got := frames[0].Data["trigger"]; got != "wake" {
		t.Fatalf("trigger = %v, want wake", got)
	}
	if stub.allowTurnCalls != 0 {
		t.Fatalf("wake 走了本地 EnqueuePrompt: calls=%d", stub.allowTurnCalls)
	}

	// 同一 wake 再执行一次：幂等键稳定，不产生第二条 outbox。
	if err := e.mgr.ExecutePrompt(ctx, job, nil); err != nil {
		t.Fatalf("ExecutePrompt dup: %v", err)
	}
	var rows int
	wantKey := e.botID + ":" + e.sid + ":q-wake-1"
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM node_outbox WHERE node_id = $1 AND idempotency_key = $2`, e.nodeID, wantKey).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("outbox rows = %d err=%v, want 1", rows, err)
	}
}

// TestExecutePromptWakeGatewayHostKeepsLocalPath 验证 host=gateway 时 wake 仍走本地 backend。
func TestExecutePromptWakeGatewayHostKeepsLocalPath(t *testing.T) {
	e := newV2RouteEnv(t, true)
	t.Setenv("WS_BOT_HOST", "gateway")
	ctx := context.Background()
	stub := &stubLife{allowTurnErr: errors.New("local-enqueue-called")}
	e.mgr.SetAssistantLife(stub)

	job := PromptJob{Source: "wake", UserID: e.user, SessionID: e.sid, QueueID: "q-wake-gw", Text: "wake tick", Beat: "wake"}
	// 本地 backend 会继续走工作区/runner 装配（本机无 Docker 会在装配阶段报错），
	// 关键断言是「没有一条帧下发到 v2 节点、也没有写 node_outbox」。
	if err := e.mgr.ExecutePrompt(ctx, job, nil); err == nil {
		t.Fatalf("ExecutePrompt err = nil, want local backend error (workspace unavailable in unit env)")
	}
	if frames := e.nodeConn.drain(); len(frames) != 0 {
		t.Fatalf("host=gateway 的 wake 仍下发帧: %+v", frames)
	}
	var rows int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM node_outbox`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("node_outbox rows = %d err=%v, want 0", rows, err)
	}
}

func TestV2RouteEnqueuesPromptWithStableKey(t *testing.T) {
	e := newV2RouteEnv(t, true)
	ctx := context.Background()
	stub := &stubLife{allowTurnErr: errors.New("must not enqueue locally")}
	e.mgr.SetAssistantLife(stub)

	payload := e.promptPayload("hello v2", "cm-1")
	if err := e.mgr.HandleSessionMessage(ctx, e.sid, "web", payload); err != nil {
		t.Fatalf("first prompt: %v", err)
	}
	wantKey := e.botID + ":" + e.sid + ":cm-1"
	frames := e.nodeConn.drain()
	if len(frames) != 1 || frames[0].Type != v2proto.MsgTurnPrompt {
		t.Fatalf("node frames = %+v", frames)
	}
	f := frames[0]
	if f.IdempotencyKey != wantKey || f.BotID != e.botID || f.SessionID != e.sid || f.NodeID != e.nodeID {
		t.Fatalf("turn.prompt envelope = %+v", f)
	}
	if f.Data["text"] != "hello v2" || f.Data["idempotencyKey"] != wantKey {
		t.Fatalf("turn.prompt data = %v", f.Data)
	}
	var rows int
	var status string
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM node_outbox WHERE node_id = $1 AND idempotency_key = $2`, e.nodeID, wantKey).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("outbox rows after first = %d err=%v, want 1", rows, err)
	}
	if err := e.db.QueryRow(`SELECT status FROM node_outbox WHERE node_id = $1 AND idempotency_key = $2`, e.nodeID, wantKey).Scan(&status); err != nil || status != "delivered" {
		t.Fatalf("outbox status = %q err=%v, want delivered", status, err)
	}
	// 会话绑定由 PromptNodeBot ensureV2Session 建立。
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM v2_node_sessions WHERE session_id = $1 AND bot_id = $2 AND node_id = $3`, e.sid, e.botID, e.nodeID).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("v2_node_sessions rows = %d err=%v, want 1", rows, err)
	}

	// 相同 clientMsgId 重发：duplicate，不重复入队/不重发 turn.prompt。
	if err := e.mgr.HandleSessionMessage(ctx, e.sid, "web", payload); err != nil {
		t.Fatalf("duplicate prompt: %v", err)
	}
	// 重发同一 clientMsgId：网关不新增 outbox 行；最多补发一次同 key 的 turn.prompt
	//（M4.1 的 delivered-but-unacked 重发语义，runtime 侧按 processed_prompts 幂等去重）。
	dupFrames := e.nodeConn.drain()
	if len(dupFrames) > 1 || (len(dupFrames) == 1 && dupFrames[0].IdempotencyKey != wantKey) {
		t.Fatalf("duplicate prompt sent frames: %+v", dupFrames)
	}
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM node_outbox WHERE node_id = $1 AND idempotency_key = $2`, e.nodeID, wantKey).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("outbox rows after duplicate = %d err=%v, want 1", rows, err)
	}
	if stub.allowTurnCalls != 0 {
		t.Fatalf("v2 route fell through to local EnqueuePrompt: calls=%d", stub.allowTurnCalls)
	}

	// 未带 clientMsgId：回退 uuid，键前缀 <botId>:<sessionId>:。
	if err := e.mgr.HandleSessionMessage(ctx, e.sid, "web", e.promptPayload("no client id", "")); err != nil {
		t.Fatalf("prompt without clientMsgId: %v", err)
	}
	frames = e.nodeConn.drain()
	if len(frames) != 1 || !strings.HasPrefix(frames[0].IdempotencyKey, e.botID+":"+e.sid+":") {
		t.Fatalf("auto key frames = %+v", frames)
	}
	if got := frames[0].IdempotencyKey; got == wantKey || len(strings.TrimPrefix(got, e.botID+":"+e.sid+":")) == 0 {
		t.Fatalf("auto idempotencyKey = %q", got)
	}
}

func syncPushEvents(events []map[string]any) map[string]any {
	items := make([]any, 0, len(events))
	for i, ev := range events {
		items = append(items, map[string]any{
			"eventId":  ev["eventId"],
			"type":     "turn.event",
			"seq":      i + 1,
			"outboxId": i + 1,
			"payload":  ev,
		})
	}
	return map[string]any{"events": items, "cursor": 0}
}

func eventPayload(eventID, runID string, seq int, kind, typ, sessionID string, data map[string]any) map[string]any {
	return map[string]any{
		"eventId": eventID, "runId": runID, "seq": seq, "kind": kind, "type": typ,
		"sessionId": sessionID, "data": data,
	}
}

func TestV2EventPushMappingAndDedup(t *testing.T) {
	// 节点离线（hub 无连接）时 sync.push 入库后仍应推给在线的浏览器连接。
	e := newV2RouteEnv(t, false)
	ctx := context.Background()
	runID := "run-map"
	payloads := []map[string]any{
		eventPayload("evt-map-1", runID, 1, "snapshot", "item.started", e.sid, map[string]any{"itemId": "item-1", "index": 0, "itemKind": "user"}),
		eventPayload("evt-map-2", runID, 2, "delta", "item.delta", e.sid, map[string]any{"itemId": "item-1", "index": 1, "itemKind": "assistant", "delta": "hello"}),
		eventPayload("evt-map-3", runID, 3, "snapshot", "item.completed", e.sid, map[string]any{"itemId": "item-1", "index": 1, "itemKind": "assistant", "message": map[string]any{"role": "assistant", "content": "hello"}}),
		eventPayload("evt-map-4", runID, 4, "terminal", "turn.terminal", e.sid, map[string]any{"status": "ok", "reason": ""}),
	}
	push := &v2proto.Envelope{
		V: v2proto.ProtocolVersion, Type: v2proto.MsgSyncPush, ID: "sync-map-1",
		TS: time.Now().UTC().Format(time.RFC3339), NodeID: e.nodeID,
		Data: map[string]any{"botId": e.botID, "cursor": 0, "events": syncPushEvents(payloads)["events"]},
	}
	if _, out := e.nd.ProcessSyncPush(ctx, e.nodeID, push); out.Accepted != 4 || out.Rejected != 0 {
		t.Fatalf("sync push outcome = %+v", out)
	}
	envs := e.browser.drain()
	if len(envs) != 4 {
		t.Fatalf("browser envelopes = %d, want 4: %+v", len(envs), envs)
	}
	wantTypes := []string{"item.started", "item.delta", "item.completed", "turn.terminal"}
	for i, env := range envs {
		if env.EventID != payloads[i]["eventId"] || env.SessionID != e.sid || env.RunID != runID ||
			env.Type != wantTypes[i] || env.Seq != i+1 || env.ProtocolVersion != wsx.ProtocolVersion {
			t.Fatalf("envelope[%d] = %+v", i, env)
		}
		data, ok := env.Data.(map[string]any)
		if !ok {
			t.Fatalf("envelope[%d] data type = %T", i, env.Data)
		}
		if i == 2 {
			msg, _ := data["message"].(map[string]any)
			if msg["role"] != "assistant" || msg["content"] != "hello" {
				t.Fatalf("item.completed data.message = %v", data["message"])
			}
		}
		if i == 3 && data["status"] != "ok" {
			t.Fatalf("turn.terminal data = %v", data)
		}
	}

	// item.delta 不进 session_events；其余 3 条投影落库。
	var rows int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM session_events WHERE session_id = $1 AND id LIKE 'v2:%'`, e.sid).Scan(&rows); err != nil || rows != 3 {
		t.Fatalf("projection rows = %d err=%v, want 3", rows, err)
	}
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM session_events WHERE id = 'v2:evt-map-2'`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("item.delta projection = %d err=%v, want 0", rows, err)
	}

	// 重复事件（重复 eventId）：不重复推送。
	dup := &v2proto.Envelope{
		V: v2proto.ProtocolVersion, Type: v2proto.MsgSyncPush, ID: "sync-map-2",
		TS: time.Now().UTC().Format(time.RFC3339), NodeID: e.nodeID,
		Data: map[string]any{"botId": e.botID, "cursor": 0, "events": syncPushEvents(payloads)["events"]},
	}
	ack, dupOut := e.nd.ProcessSyncPush(ctx, e.nodeID, dup)
	if dupOut.Duplicate != 4 || dupOut.Accepted != 0 {
		t.Fatalf("duplicate outcome = %+v", dupOut)
	}
	if ack != nil {
		dupN, ok := ackInt(ack.Data["duplicate"])
		if !ok || dupN != 4 {
			t.Fatalf("duplicate ack = %v", ack.Data)
		}
	}
	if envs := e.browser.drain(); len(envs) != 0 {
		t.Fatalf("duplicate events pushed again: %+v", envs)
	}
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM v2_node_events WHERE bot_id = $1`, e.botID).Scan(&rows); err != nil || rows != 4 {
		t.Fatalf("v2_node_events rows = %d err=%v, want 4", rows, err)
	}
}

func TestV2OfflineQueuesAndProgress(t *testing.T) {
	e := newV2RouteEnv(t, false) // 节点离线
	ctx := context.Background()
	stub := &stubLife{allowTurnErr: errors.New("must not enqueue locally")}
	e.mgr.SetAssistantLife(stub)

	payload := e.promptPayload("offline hello", "cm-offline")
	if err := e.mgr.HandleSessionMessage(ctx, e.sid, "web", payload); err != nil {
		t.Fatalf("offline prompt: %v", err)
	}
	wantKey := e.botID + ":" + e.sid + ":cm-offline"
	var status string
	if err := e.db.QueryRow(`SELECT status FROM node_outbox WHERE node_id = $1 AND idempotency_key = $2`, e.nodeID, wantKey).Scan(&status); err != nil || status != "pending" {
		t.Fatalf("offline outbox status = %q err=%v, want pending", status, err)
	}
	if frames := e.nodeConn.drain(); len(frames) != 0 {
		t.Fatalf("offline node should not receive frames: %+v", frames)
	}
	envs := e.browser.drain()
	queued := false
	for _, env := range envs {
		if env.Type == "turn.progress" {
			data, _ := env.Data.(map[string]any)
			if data["phase"] == "queued" {
				queued = true
			}
		}
	}
	if !queued {
		t.Fatalf("offline prompt did not push turn.progress{phase:queued}; envs=%+v", envs)
	}
	if stub.allowTurnCalls != 0 {
		t.Fatalf("offline v2 prompt fell through to local EnqueuePrompt: %d", stub.allowTurnCalls)
	}

	// 重连：FlushTurnOutbox 补发 turn.prompt，行转 delivered。
	rec := &nodeFrameRecorder{}
	rec.onClose = func() { e.nd.Hub().RemoveIfCurrent(e.nodeID, rec) }
	e.nd.Hub().Register(e.nodeID, "token-id", "fixture-token", rec)
	res, err := e.nd.FlushTurnOutbox(ctx, e.nodeID)
	if err != nil || len(res.Pushed) != 1 || res.Pushed[0] != wantKey {
		t.Fatalf("flush = %+v err=%v", res, err)
	}
	frames := rec.drain()
	if len(frames) != 1 || frames[0].Type != v2proto.MsgTurnPrompt || frames[0].IdempotencyKey != wantKey {
		t.Fatalf("flushed frames = %+v", frames)
	}
	if err := e.db.QueryRow(`SELECT status FROM node_outbox WHERE node_id = $1 AND idempotency_key = $2`, e.nodeID, wantKey).Scan(&status); err != nil || status != "delivered" {
		t.Fatalf("after flush status = %q err=%v, want delivered", status, err)
	}
	// 重复离线请求仍 duplicate，不重复入队。
	if err := e.mgr.HandleSessionMessage(ctx, e.sid, "web", payload); err != nil {
		t.Fatalf("duplicate offline prompt: %v", err)
	}
	var rows int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM node_outbox WHERE node_id = $1 AND idempotency_key = $2`, e.nodeID, wantKey).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("outbox rows after duplicate = %d err=%v, want 1", rows, err)
	}
}

func TestV2PromptErrorCodes(t *testing.T) {
	e := newV2RouteEnv(t, true)
	ctx := context.Background()

	// text 空 → invalid_prompt。
	if err := e.mgr.HandleSessionMessage(ctx, e.sid, "web", e.promptPayload("   ", "cm-empty")); err != nil {
		t.Fatalf("empty prompt: %v", err)
	}
	envs := e.browser.drain()
	if !hasSessionErrorCode(envs, "invalid_prompt") {
		t.Fatalf("empty prompt missing invalid_prompt: %+v", envs)
	}

	// text > 64 KiB → text_too_long。
	long := strings.Repeat("a", 64*1024+1)
	if err := e.mgr.HandleSessionMessage(ctx, e.sid, "web", e.promptPayload(long, "cm-long")); err != nil {
		t.Fatalf("long prompt: %v", err)
	}
	envs = e.browser.drain()
	if !hasSessionErrorCode(envs, "text_too_long") {
		t.Fatalf("long prompt missing text_too_long: %+v", envs)
	}
	if frames := e.nodeConn.drain(); len(frames) != 0 {
		t.Fatalf("invalid prompts should not reach node: %+v", frames)
	}

	// 曾绑定 v2 节点但 bot 未分配节点 → v2_not_assigned。
	const lostSID = "sess-route-lost"
	if _, err := e.db.Exec(`UPDATE bots SET owner_node_id = '' WHERE id = $1`, e.botID); err != nil {
		t.Fatalf("clear owner_node_id: %v", err)
	}
	if _, err := e.db.Exec(`INSERT INTO v2_node_sessions (session_id, owner_user_id, bot_id, node_id, runtime_session_id, title, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $1, 't', NOW(), NOW())`, lostSID, e.user, e.botID, e.nodeID); err != nil {
		t.Fatalf("insert lost session: %v", err)
	}
	if _, err := e.db.Exec(`INSERT INTO sessions (id, owner_user_id, status, title, event_count, created_at, updated_at, bot_id)
		VALUES ($1, $2, 'active', 't', 0, NOW(), NOW(), $3)`, lostSID, e.user, e.botID); err != nil {
		t.Fatalf("insert lost session row: %v", err)
	}
	e.mgr.mu.Lock()
	e.mgr.sessions[lostSID] = app.SessionAttachResult{SessionID: lostSID, UserID: e.user}
	e.mgr.mu.Unlock()
	e.mgr.FocusChannelSession(lostSID, e.connID)
	if err := e.mgr.HandleSessionMessage(ctx, lostSID, "web", []byte(`{"type":"prompt","sessionId":"`+lostSID+`","text":"x"}`)); err != nil {
		t.Fatalf("lost prompt: %v", err)
	}
	envs = e.browser.drain()
	if !hasSessionErrorCode(envs, "v2_not_assigned") {
		t.Fatalf("unassigned prompt missing v2_not_assigned: %+v", envs)
	}
}

// ackInt 兼容 JSON 解码（float64）与直接构造（int）两种数字形态。
func ackInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	default:
		return 0, false
	}
}

func hasSessionErrorCode(envs []wsx.Envelope, code string) bool {
	for _, env := range envs {
		if env.Type != "session.error" {
			continue
		}
		if data, ok := env.Data.(map[string]any); ok && data["code"] == code {
			return true
		}
	}
	return false
}

func TestV2AbortRoutesToCancelAndOfflineError(t *testing.T) {
	e := newV2RouteEnv(t, true)
	ctx := context.Background()
	// 先让网关通过 turn.event 跟踪到当前 runId。
	started := eventPayload("evt-abort-1", "run-abort", 1, "snapshot", "item.started", e.sid, map[string]any{"itemId": "i1", "index": 0, "itemKind": "user"})
	push := &v2proto.Envelope{
		V: v2proto.ProtocolVersion, Type: v2proto.MsgSyncPush, ID: "sync-abort-1",
		TS: time.Now().UTC().Format(time.RFC3339), NodeID: e.nodeID,
		Data: map[string]any{"botId": e.botID, "cursor": 0, "events": syncPushEvents([]map[string]any{started})["events"]},
	}
	if _, out := e.nd.ProcessSyncPush(ctx, e.nodeID, push); out.Accepted != 1 || out.Rejected != 0 {
		t.Fatalf("sync push outcome = %+v", out)
	}
	e.browser.drain()
	e.nodeConn.drain()

	if err := e.mgr.HandleSessionMessage(ctx, e.sid, "web", []byte(`{"type":"abort","sessionId":"`+e.sid+`"}`)); err != nil {
		t.Fatalf("abort: %v", err)
	}
	frames := e.nodeConn.drain()
	if len(frames) != 1 || frames[0].Type != v2proto.MsgTurnCancel {
		t.Fatalf("abort node frames = %+v", frames)
	}
	if frames[0].Data["runId"] != "run-abort" || frames[0].BotID != e.botID || frames[0].Data["sessionId"] != e.sid {
		t.Fatalf("turn.cancel frame = %+v data=%v", frames[0], frames[0].Data)
	}
	envs := e.browser.drain()
	cancelling := false
	for _, env := range envs {
		if env.Type == "turn.progress" {
			if data, ok := env.Data.(map[string]any); ok && data["phase"] == "cancelling" {
				cancelling = true
			}
		}
		if env.Type == "turn.terminal" {
			t.Fatalf("abort must not synthesize turn.terminal locally: %+v", env)
		}
	}
	if !cancelling {
		t.Fatalf("abort did not push turn.progress{phase:cancelling}: %+v", envs)
	}

	// abort 可显式带 runId（覆盖网关跟踪值）。
	if err := e.mgr.HandleSessionMessage(ctx, e.sid, "web", []byte(`{"type":"abort","sessionId":"`+e.sid+`","runId":"run-explicit"}`)); err != nil {
		t.Fatalf("abort with runId: %v", err)
	}
	frames = e.nodeConn.drain()
	if len(frames) != 1 || frames[0].Data["runId"] != "run-explicit" {
		t.Fatalf("explicit runId frames = %+v", frames)
	}
	e.browser.drain()

	// 节点离线：审计 + session.error{code:v2_node_offline}，不发帧。
	e.nd.Hub().Kick(e.nodeID, 1000, "test")
	if err := e.mgr.HandleSessionMessage(ctx, e.sid, "web", []byte(`{"type":"abort","sessionId":"`+e.sid+`"}`)); err != nil {
		t.Fatalf("offline abort: %v", err)
	}
	if frames := e.nodeConn.drain(); len(frames) != 0 {
		t.Fatalf("offline abort sent frames: %+v", frames)
	}
	envs = e.browser.drain()
	if !hasSessionErrorCode(envs, "v2_node_offline") {
		t.Fatalf("offline abort missing v2_node_offline: %+v", envs)
	}
	var audits int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM node_audit WHERE event_type = 'turn.cancel' AND detail::jsonb->>'sent' = 'false'`).Scan(&audits); err != nil || audits < 1 {
		t.Fatalf("offline abort audit = %d err=%v", audits, err)
	}
}
