package channel

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"autoai/agent/internal/access"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/common/v2proto"
	"autoai/agent/internal/common/wsx"
	"autoai/agent/internal/nodes"
)

// relayTestEnv 在 v2 路由环境上装一个 IngressModule，供 M4.7 渠道 relay 测试直接调 ingest。
type relayTestEnv struct {
	*v2RouteEnv
	mod  *IngressModule
	life *stubLife
}

func newRelayTestEnv(t *testing.T, online bool) *relayTestEnv {
	t.Helper()
	e := newV2RouteEnv(t, online)
	if _, err := e.db.Exec(`DELETE FROM v2_channel_messages`); err != nil {
		t.Fatalf("clean v2_channel_messages: %v", err)
	}
	mod := NewIngressModule(nil)
	if err := mod.Init(&app.AppContext{
		Store:   e.st,
		Runtime: e.mgr,
		Logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	}); err != nil {
		t.Fatalf("init ingress module: %v", err)
	}
	// 本地路径一旦被走到就报错，用来证明 v2 relay 没有回落到 EnqueuePrompt。
	life := &stubLife{allowTurnErr: errLocalPathUsed}
	e.mgr.SetAssistantLife(life)
	return &relayTestEnv{v2RouteEnv: e, mod: mod, life: life}
}

var errLocalPathUsed = &localPathError{}

type localPathError struct{}

func (*localPathError) Error() string { return "local-enqueue-called" }

func (e *relayTestEnv) principal() access.Principal {
	return access.Principal{Kind: access.Web, UserID: e.user}
}

func (e *relayTestEnv) ingestV2(text, messageID string) (string, error) {
	return e.mod.ingest(context.Background(), e.principal(), ingressBody{
		Channel:   "web",
		Text:      text,
		SessionID: e.sid,
		BotID:     e.botID,
		Attrs:     map[string]string{"messageId": messageID},
	})
}

// pushItemCompleted 模拟 runtime 上送的一条 assistant item.completed。
func (e *relayTestEnv) pushItemCompleted(runID, text string, seq int) {
	_ = e.mgr.PushNodeTurnEvent(nodes.NodeTurnEvent{
		EventID:   "evt-" + runID + "-item-" + text,
		NodeID:    e.nodeID,
		BotID:     e.botID,
		SessionID: e.sid,
		RunID:     runID,
		BotSeq:    int64(seq),
		Kind:      "snapshot",
		Type:      "item.completed",
		Data:      map[string]any{"message": map[string]any{"role": "assistant", "content": text}},
		CreatedAt: time.Now().UTC(),
	})
}

// pushTerminal 模拟 runtime 上送的 turn.terminal（带 prompt 幂等键）。
func (e *relayTestEnv) pushTerminal(runID, status, reason, promptKey string, seq int) {
	e.mgr.PushNodeTurnEvent(nodes.NodeTurnEvent{
		EventID:   "evt-" + runID + "-term",
		NodeID:    e.nodeID,
		BotID:     e.botID,
		SessionID: e.sid,
		RunID:     runID,
		BotSeq:    int64(seq),
		Kind:      "terminal",
		Type:      "turn.terminal",
		Data: map[string]any{
			"status": status, "reason": reason,
			"idempotencyKey": promptKey, "promptIdempotencyKey": promptKey,
		},
		CreatedAt: time.Now().UTC(),
	})
}

func channelReplies(envs []wsx.Envelope) []map[string]any {
	out := make([]map[string]any, 0, len(envs))
	for _, env := range envs {
		if env.Type != TypeChannelReply {
			continue
		}
		data, _ := env.Data.(map[string]any)
		out = append(out, data)
	}
	return out
}

func TestIngressV2RoutesToNode(t *testing.T) {
	e := newRelayTestEnv(t, true)
	runID, err := e.ingestV2("你好 v2", "msg-1")
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	wantKey := "im:web:" + e.botID + ":msg-1"
	if runID != wantKey {
		t.Fatalf("runId = %q, want %q", runID, wantKey)
	}
	if e.life.allowTurnCalls != 0 {
		t.Fatalf("relay fell through to local EnqueuePrompt: calls=%d", e.life.allowTurnCalls)
	}
	frames := e.nodeConn.drain()
	if len(frames) != 1 || frames[0].Type != v2proto.MsgTurnPrompt {
		t.Fatalf("node frames = %+v", frames)
	}
	f := frames[0]
	if f.IdempotencyKey != wantKey || f.BotID != e.botID || f.SessionID != e.sid {
		t.Fatalf("turn.prompt envelope = %+v", f)
	}
	if got := f.Data["trigger"]; got != "channel" {
		t.Fatalf("turn.prompt trigger = %v, want channel", got)
	}
	if got := f.Data["text"]; got != "你好 v2" {
		t.Fatalf("turn.prompt text = %v", got)
	}
	var outbox int
	var status string
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM node_outbox WHERE node_id = $1 AND idempotency_key = $2`,
		e.nodeID, wantKey).Scan(&outbox); err != nil || outbox != 1 {
		t.Fatalf("node_outbox rows = %d err=%v, want 1", outbox, err)
	}
	if err := e.db.QueryRow(`SELECT status FROM node_outbox WHERE node_id = $1 AND idempotency_key = $2`,
		e.nodeID, wantKey).Scan(&status); err != nil || status != "delivered" {
		t.Fatalf("outbox status = %q err=%v, want delivered", status, err)
	}
	in, err := e.st.GetV2ChannelMessageByKey(context.Background(), wantKey)
	if err != nil {
		t.Fatalf("get in row: %v", err)
	}
	if in.ChannelMessageID != "web:msg-1" || in.Direction != "in" || in.Status != "accepted" ||
		in.BotID != e.botID || in.SessionID != e.sid || in.NodeID != e.nodeID {
		t.Fatalf("in row = %+v", in)
	}
}

func TestIngressV2DeduplicatesByMessageId(t *testing.T) {
	e := newRelayTestEnv(t, true)
	first, err := e.ingestV2("重复一次", "msg-dup")
	if err != nil {
		t.Fatalf("first ingest: %v", err)
	}
	if frames := e.nodeConn.drain(); len(frames) != 1 {
		t.Fatalf("first frames = %+v", frames)
	}
	second, err := e.ingestV2("重复一次", "msg-dup")
	if err != nil {
		t.Fatalf("second ingest: %v", err)
	}
	if second != first {
		t.Fatalf("second runId = %q, want %q", second, first)
	}
	// 重复入站不得再发 turn.prompt / 不再写 outbox。
	if frames := e.nodeConn.drain(); len(frames) != 0 {
		t.Fatalf("duplicate frames = %+v, want none", frames)
	}
	var outbox, rows int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM node_outbox WHERE idempotency_key = $1`, first).Scan(&outbox); err != nil || outbox != 1 {
		t.Fatalf("outbox rows = %d err=%v, want 1", outbox, err)
	}
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM v2_channel_messages WHERE direction = 'in'`).Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("in rows = %d err=%v, want 1", rows, err)
	}
	if e.life.allowTurnCalls != 0 {
		t.Fatalf("local path called %d times", e.life.allowTurnCalls)
	}
}

func TestTerminalOkPushesChannelReplyWithFinalText(t *testing.T) {
	e := newRelayTestEnv(t, true)
	key, err := e.ingestV2("给最终回复", "msg-ok")
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	runID := "gw-run-ok"
	e.pushItemCompleted(runID, "第一段", 1)
	e.pushItemCompleted(runID, "最终回复", 2)
	e.pushTerminal(runID, "ok", "", key, 3)

	replies := channelReplies(e.browser.drain())
	if len(replies) != 1 {
		t.Fatalf("channel.reply count = %d, want 1: %+v", len(replies), replies)
	}
	got := replies[0]
	if got["kind"] != "text" || got["text"] != "最终回复" {
		t.Fatalf("channel.reply = %+v", got)
	}
	if got["sessionId"] != e.sid || got["botId"] != e.botID || got["runId"] != runID || got["channelType"] != "web" {
		t.Fatalf("channel.reply fields = %+v", got)
	}
	out, err := e.st.GetV2ChannelMessageByKey(context.Background(), key+":out")
	if err != nil || out.ChannelMessageID == "" {
		t.Fatalf("out row missing: %+v err=%v", out, err)
	}
	if out.Direction != "out" || out.Status != "replied" || out.Text != "最终回复" {
		t.Fatalf("out row = %+v", out)
	}
	in, err := e.st.GetV2ChannelMessageByKey(context.Background(), key)
	if err != nil || in.Status != "replied" {
		t.Fatalf("in row status = %+v err=%v, want replied", in, err)
	}

	// 同一 terminal 重复到达：out 行唯一约束挡住，不再推第二条回复。
	e.pushTerminal(runID, "ok", "", key, 4)
	if dup := channelReplies(e.browser.drain()); len(dup) != 0 {
		t.Fatalf("duplicate channel.reply = %+v", dup)
	}
}

func TestTerminalErrorPushesErrorReplyNoSecret(t *testing.T) {
	e := newRelayTestEnv(t, true)
	key, err := e.ingestV2("失败一次", "msg-fail")
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	runID := "gw-run-fail"
	secret := "sk-live-0123456789abcdefghij"
	e.pushTerminal(runID, "failed", "llm http 500: Authorization: Bearer "+secret, key, 1)

	replies := channelReplies(e.browser.drain())
	if len(replies) != 1 {
		t.Fatalf("channel.reply count = %d, want 1: %+v", len(replies), replies)
	}
	got := replies[0]
	if got["kind"] != "error" || got["text"] != "执行失败" {
		t.Fatalf("error reply = %+v", got)
	}
	// 非安全短码一律回落 failed，绝不带出内部原因串。
	if got["code"] != "failed" {
		t.Fatalf("error code = %v, want failed", got["code"])
	}
	for _, v := range got {
		if s, ok := v.(string); ok && strings.Contains(s, secret) {
			t.Fatalf("error reply leaked secret: %+v", got)
		}
	}
	out, err := e.st.GetV2ChannelMessageByKey(context.Background(), key+":out")
	if err != nil || out.Status != "failed" {
		t.Fatalf("out row = %+v err=%v, want failed", out, err)
	}
	in, err := e.st.GetV2ChannelMessageByKey(context.Background(), key)
	if err != nil || in.Status != "failed" {
		t.Fatalf("in row = %+v err=%v, want failed", in, err)
	}

	// 安全短码原样透出（前端据此映射中文下一步）。
	key2, err := e.ingestV2("取消一次", "msg-cancel")
	if err != nil {
		t.Fatalf("ingest 2: %v", err)
	}
	e.pushTerminal("gw-run-cancel", "cancelled", "cancelled", key2, 2)
	replies = channelReplies(e.browser.drain())
	if len(replies) != 1 || replies[0]["code"] != "cancelled" {
		t.Fatalf("cancelled reply = %+v", replies)
	}
}

func TestChannelTimeoutSweeper(t *testing.T) {
	// 节点离线：入站只入 node_outbox，入站行保持 accepted 等终态。
	e := newRelayTestEnv(t, false)
	key, err := e.ingestV2("离线也要有回音", "msg-timeout")
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if frames := e.nodeConn.drain(); len(frames) != 0 {
		t.Fatalf("offline node frames = %+v, want none", frames)
	}
	var outbox int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM node_outbox WHERE idempotency_key = $1 AND status = 'pending'`, key).Scan(&outbox); err != nil || outbox != 1 {
		t.Fatalf("pending outbox rows = %d err=%v, want 1", outbox, err)
	}
	in, err := e.st.GetV2ChannelMessageByKey(context.Background(), key)
	if err != nil || in.Status != "accepted" {
		t.Fatalf("in row before sweep = %+v err=%v", in, err)
	}

	// 关闭超时：不处理。
	if n := e.mgr.sweepChannelRelay(context.Background()); n != 0 {
		t.Fatalf("sweep with timeout disabled handled %d rows", n)
	}

	// 打开超时并把入站行做旧：置 expired + 推错误回复。
	e.mgr.config.V2ChannelTimeoutSec = 600
	if _, err := e.db.Exec(`UPDATE v2_channel_messages SET created_at = NOW() - interval '11 minutes' WHERE direction = 'in'`); err != nil {
		t.Fatalf("backdate in row: %v", err)
	}
	if n := e.mgr.sweepChannelRelay(context.Background()); n != 1 {
		t.Fatalf("sweep handled %d rows, want 1", n)
	}
	in, err = e.st.GetV2ChannelMessageByKey(context.Background(), key)
	if err != nil || in.Status != "expired" {
		t.Fatalf("in row after sweep = %+v err=%v, want expired", in, err)
	}
	out, err := e.st.GetV2ChannelMessageByKey(context.Background(), key+":out")
	if err != nil || out.Status != "expired" || out.Direction != "out" {
		t.Fatalf("out row = %+v err=%v, want expired", out, err)
	}
	replies := channelReplies(e.browser.drain())
	if len(replies) != 1 {
		t.Fatalf("timeout channel.reply count = %d: %+v", len(replies), replies)
	}
	if replies[0]["kind"] != "error" || replies[0]["code"] != "timeout" || replies[0]["text"] != "执行超时" {
		t.Fatalf("timeout reply = %+v", replies[0])
	}
	// 再扫一次不重复处理/不重复推。
	if n := e.mgr.sweepChannelRelay(context.Background()); n != 0 {
		t.Fatalf("second sweep handled %d rows, want 0", n)
	}
	if dup := channelReplies(e.browser.drain()); len(dup) != 0 {
		t.Fatalf("duplicate timeout reply = %+v", dup)
	}
}

// 保证 store 包类型在本文件被引用（GetV2ChannelMessageByKey 返回类型）。
var _ = store.V2ChannelMessage{}
