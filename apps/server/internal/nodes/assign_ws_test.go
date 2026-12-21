package nodes

import (
	"context"
	"testing"
	"time"

	"autoai/agent/internal/common/v2proto"
)

func TestNodeWSAssignResendPushAndRevoke(t *testing.T) {
	e := newWSTestEnv(t, Options{Enabled: true, HeartbeatSec: 20})
	ctx := context.Background()
	insertTestBot(t, e.m.store.db, "bot-ws-a", "ws-alice", "WS Bot", "running", "巡检", "")
	t.Cleanup(func() { _, _ = e.m.store.db.Exec(`DELETE FROM bots WHERE id = 'bot-ws-a'`) })

	// 离线指派：不报错，连接后补发。
	if _, err := e.m.AssignBot(ctx, "ws-alice", e.nodeID, "bot-ws-a"); err != nil {
		t.Fatalf("assign offline: %v", err)
	}

	conn, _, err := e.dial(e.token)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	writeFrame(t, conn, helloEnvelope(e.nodeID, defaultHelloData()))
	welcome := readFrame(t, conn, 2*time.Second)
	if welcome.Type != v2proto.MsgNodeWelcome {
		t.Fatalf("type = %s, want node.welcome", welcome.Type)
	}
	assigned, _ := welcome.Data["assignedBots"].([]any)
	if len(assigned) != 1 || assigned[0] != "bot-ws-a" {
		t.Fatalf("welcome assignedBots = %v", welcome.Data["assignedBots"])
	}
	assignFrame := readFrame(t, conn, 2*time.Second)
	if assignFrame.Type != v2proto.MsgBotAssign || assignFrame.BotID != "bot-ws-a" {
		t.Fatalf("resend frame 1 = %+v", assignFrame)
	}
	configFrame := readFrame(t, conn, 2*time.Second)
	if configFrame.Type != v2proto.MsgBotConfig || configFrame.BotID != "bot-ws-a" {
		t.Fatalf("resend frame 2 = %+v", configFrame)
	}
	if int64(assignFrame.Data["configVersion"].(float64)) != 2 {
		t.Fatalf("resend configVersion = %v", assignFrame.Data["configVersion"])
	}

	// 在线再次指派同节点 → 直接推送 bot.assign + bot.config（版本递增到 3）。
	if _, err := e.m.AssignBot(ctx, "ws-alice", e.nodeID, "bot-ws-a"); err != nil {
		t.Fatalf("assign online: %v", err)
	}
	liveAssign := readFrame(t, conn, 2*time.Second)
	liveConfig := readFrame(t, conn, 2*time.Second)
	if liveAssign.Type != v2proto.MsgBotAssign || liveConfig.Type != v2proto.MsgBotConfig {
		t.Fatalf("live frames = %s, %s", liveAssign.Type, liveConfig.Type)
	}
	if int64(liveAssign.Data["configVersion"].(float64)) != 3 ||
		int64(liveConfig.Data["configVersion"].(float64)) != 3 {
		t.Fatalf("live configVersion = %v / %v", liveAssign.Data["configVersion"], liveConfig.Data["configVersion"])
	}

	// 心跳续租：先把租约改短，再发心跳。
	if _, err := e.m.store.db.Exec(`UPDATE bots SET lease_expires_at = NOW() + interval '5 seconds' WHERE id = 'bot-ws-a'`); err != nil {
		t.Fatalf("shorten lease: %v", err)
	}
	writeFrame(t, conn, &v2proto.Envelope{
		V: v2proto.ProtocolVersion, Type: v2proto.MsgNodeHeartbeat, ID: "hb-1",
		TS: time.Now().UTC().Format(time.RFC3339), NodeID: e.nodeID,
		Data: map[string]any{},
	})
	// 心跳后紧跟 ping，读到 pong 说明心跳已处理完。
	writeFrame(t, conn, &v2proto.Envelope{
		V: v2proto.ProtocolVersion, Type: v2proto.MsgPing, ID: "ping-after-hb",
		TS: time.Now().UTC().Format(time.RFC3339), NodeID: e.nodeID,
		Data: map[string]any{"nonce": "hb-check"},
	})
	pong := readFrame(t, conn, 2*time.Second)
	if pong.Type != v2proto.MsgPong || pong.Data["nonce"] != "hb-check" {
		t.Fatalf("pong = %+v", pong)
	}
	var lease time.Time
	if err := e.m.store.db.QueryRow(`SELECT lease_expires_at FROM bots WHERE id = 'bot-ws-a'`).Scan(&lease); err != nil {
		t.Fatalf("query lease: %v", err)
	}
	if d := time.Until(lease); d < 60*time.Second {
		t.Fatalf("lease after heartbeat = %s (~%s), want ~90s", lease.Format(time.RFC3339), d)
	}

	// 在线解绑 → 收到 bot.revoke。
	if err := e.m.UnassignBot(ctx, "ws-alice", e.nodeID, "bot-ws-a"); err != nil {
		t.Fatalf("unassign online: %v", err)
	}
	revoke := readFrame(t, conn, 2*time.Second)
	if revoke.Type != v2proto.MsgBotRevoke || revoke.BotID != "bot-ws-a" {
		t.Fatalf("revoke frame = %+v", revoke)
	}
	if revoke.Data["reason"] != "unassigned" {
		t.Fatalf("revoke reason = %v", revoke.Data["reason"])
	}
	_ = conn.Close()

	// 节点建立新连接时，已解绑的 bot 不再补发（welcome.assignedBots 为空）。
	waitOffline(t, e.m, e.nodeID)
	conn2, _, err := e.dial(e.token)
	if err != nil {
		t.Fatalf("dial 2: %v", err)
	}
	defer conn2.Close()
	writeFrame(t, conn2, helloEnvelope(e.nodeID, defaultHelloData()))
	welcome2 := readFrame(t, conn2, 2*time.Second)
	if welcome2.Type != v2proto.MsgNodeWelcome {
		t.Fatalf("welcome2 = %+v", welcome2)
	}
	if bots, _ := welcome2.Data["assignedBots"].([]any); len(bots) != 0 {
		t.Fatalf("assignedBots after unassign = %v", welcome2.Data["assignedBots"])
	}
}

func waitOffline(t *testing.T, m *Module, nodeID string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !m.Hub().Online(nodeID) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("node %s still online", nodeID)
}
