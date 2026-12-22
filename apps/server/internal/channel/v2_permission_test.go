package channel

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"autoai/agent/internal/common/v2proto"
	"autoai/agent/internal/common/wsx"
	"autoai/agent/internal/nodes"
)

func findNodeFrame(frames []*v2proto.Envelope, typ v2proto.MessageType) *v2proto.Envelope {
	for _, f := range frames {
		if f.Type == typ {
			return f
		}
	}
	return nil
}

func findBrowserEnv(envs []wsx.Envelope, typ string) *wsx.Envelope {
	for i := range envs {
		if envs[i].Type == typ {
			return &envs[i]
		}
	}
	return nil
}

func TestV2PermissionRequestPushedToBrowser(t *testing.T) {
	env := newV2RouteEnv(t, true)
	ctx := context.Background()
	env.nd.SetPermissionSink(env.mgr)
	t.Cleanup(func() {
		_, _ = env.db.Exec(`DELETE FROM v2_node_permission_requests WHERE node_id = $1`, env.nodeID)
		_, _ = env.db.Exec(`DELETE FROM session_events WHERE session_id = $1`, env.sid)
	})
	expires := time.Now().UTC().Add(45 * time.Second).Truncate(time.Second)

	delivered, err := env.mgr.PushNodePermissionRequest(nodes.NodePermissionRequest{
		RequestID: "perm-chan-1", NodeID: env.nodeID, BotID: env.botID, SessionID: env.sid,
		RunID: "run-chan-1", Tool: "exec", Argv: []string{"echo", "hi"},
		Reason: "ask policy requires browser confirmation", ExpiresAt: expires, CreatedAt: time.Now().UTC(),
	})
	if err != nil || !delivered {
		t.Fatalf("PushNodePermissionRequest delivered=%v err=%v, want true/nil", delivered, err)
	}
	got := findBrowserEnv(env.browser.drain(), TypePermissionRequest)
	if got == nil {
		t.Fatalf("browser did not receive permission.request")
	}
	if got.SessionID != env.sid || got.RunID != "run-chan-1" || got.TurnID != "run-chan-1" {
		t.Fatalf("envelope = %+v", got)
	}
	if got.ProtocolVersion != wsx.ProtocolVersion || got.EventID == "" || got.Kind != "snapshot" {
		t.Fatalf("envelope meta = %+v", got)
	}
	data, ok := got.Data.(map[string]any)
	if !ok {
		t.Fatalf("envelope data type = %T", got.Data)
	}
	if data["requestId"] != "perm-chan-1" || data["toolName"] != "exec" || data["title"] != "exec" {
		t.Fatalf("data = %v", data)
	}
	if data["description"] != "ask policy requires browser confirmation" || data["sessionId"] != env.sid || data["runId"] != "run-chan-1" {
		t.Fatalf("data = %v", data)
	}
	if data["expiresAt"] != expires.Format(time.RFC3339) {
		t.Fatalf("expiresAt = %v, want %s", data["expiresAt"], expires.Format(time.RFC3339))
	}
	input, ok := data["input"].(map[string]any)
	if !ok {
		t.Fatalf("input = %T", data["input"])
	}
	argv, ok := input["argv"].([]string)
	if !ok || len(argv) != 2 || argv[0] != "echo" || argv[1] != "hi" {
		t.Fatalf("input.argv = %#v", input["argv"])
	}
	// 推给浏览器的信封不得包含任何凭据字段。
	raw, _ := json.Marshal(got)
	for _, bad := range []string{"nv1:", "enc:v1:", "sk-", "Bearer "} {
		if strings.Contains(string(raw), bad) {
			t.Fatalf("browser envelope leaks %q: %s", bad, string(raw))
		}
	}

	// 没有浏览器连接时 delivered=false（网关据此立即 deny）。
	if err := env.mgr.UnregisterChannelConnection(ctx, env.connID); err != nil {
		t.Fatalf("unregister: %v", err)
	}
	delivered, err = env.mgr.PushNodePermissionRequest(nodes.NodePermissionRequest{
		RequestID: "perm-chan-2", NodeID: env.nodeID, BotID: env.botID, SessionID: env.sid,
		Tool: "write_file", Argv: []string{"a.txt"}, ExpiresAt: expires,
	})
	if err != nil || delivered {
		t.Fatalf("no-browser delivered=%v err=%v, want false/nil", delivered, err)
	}
	if got := findBrowserEnv(env.browser.drain(), TypePermissionRequest); got != nil {
		t.Fatalf("no-browser must not push: %+v", got)
	}
}

func insertV2PendingPermission(t *testing.T, env *v2RouteEnv, requestID, tool string) {
	t.Helper()
	if _, err := env.db.Exec(`
		INSERT INTO v2_node_permission_requests
			(request_id, node_id, bot_id, session_id, run_id, tool, payload_json, status, expires_at)
		VALUES ($1, $2, $3, $4, 'run-chan', $5, '{"argv":["echo","hi"]}'::jsonb, 'pending', $6)`,
		requestID, env.nodeID, env.botID, env.sid, tool, time.Now().UTC().Add(60*time.Second)); err != nil {
		t.Fatalf("insert pending permission: %v", err)
	}
}

func TestV2PermissionBrowserAllowForwardsToNode(t *testing.T) {
	env := newV2RouteEnv(t, true)
	ctx := context.Background()
	env.nd.SetPermissionSink(env.mgr)
	t.Cleanup(func() {
		_, _ = env.db.Exec(`DELETE FROM v2_node_permission_requests WHERE node_id = $1`, env.nodeID)
		_, _ = env.db.Exec(`DELETE FROM session_events WHERE session_id = $1`, env.sid)
	})
	insertV2PendingPermission(t, env, "perm-chan-allow", "exec")

	payload := []byte(`{"type":"permission.response","sessionId":"` + env.sid + `","requestId":"perm-chan-allow","behavior":"allow","toolName":"exec"}`)
	handled, err := env.mgr.handleControlMessage(ctx, env.sid, payload)
	if err != nil || !handled {
		t.Fatalf("handleControlMessage handled=%v err=%v", handled, err)
	}
	rec, ok, err := env.nd.GetNodePermissionRequest(ctx, "perm-chan-allow")
	if err != nil || !ok {
		t.Fatalf("get record ok=%v err=%v", ok, err)
	}
	if rec.Status != "allowed" || rec.Decision != "allow" || rec.DecidedBy != env.user {
		t.Fatalf("record = %+v", rec)
	}
	frames := env.nodeConn.drain()
	resp := findNodeFrame(frames, v2proto.MsgPermissionResponse)
	if resp == nil {
		t.Fatalf("node did not receive permission.response: %v", frames)
	}
	if resp.Data["requestId"] != "perm-chan-allow" || resp.Data["decision"] != "allow" || resp.Data["by"] != env.user {
		t.Fatalf("response data = %v", resp.Data)
	}
	if resp.BotID != env.botID || resp.SessionID != env.sid {
		t.Fatalf("response envelope = %+v", resp)
	}

	// 重复的浏览器答复：不再向节点发第二帧。
	handled, err = env.mgr.handleControlMessage(ctx, env.sid, payload)
	if err != nil || !handled {
		t.Fatalf("duplicate handled=%v err=%v", handled, err)
	}
	if got := findNodeFrame(env.nodeConn.drain(), v2proto.MsgPermissionResponse); got != nil {
		t.Fatalf("duplicate response sent frame: %+v", got)
	}
}

func TestV2PermissionBrowserDenyForwardsToNode(t *testing.T) {
	env := newV2RouteEnv(t, true)
	ctx := context.Background()
	env.nd.SetPermissionSink(env.mgr)
	t.Cleanup(func() {
		_, _ = env.db.Exec(`DELETE FROM v2_node_permission_requests WHERE node_id = $1`, env.nodeID)
		_, _ = env.db.Exec(`DELETE FROM session_events WHERE session_id = $1`, env.sid)
	})
	insertV2PendingPermission(t, env, "perm-chan-deny", "write_file")

	payload := []byte(`{"type":"permission.response","sessionId":"` + env.sid + `","requestId":"perm-chan-deny","behavior":"deny","toolName":"write_file"}`)
	handled, err := env.mgr.handleControlMessage(ctx, env.sid, payload)
	if err != nil || !handled {
		t.Fatalf("handleControlMessage handled=%v err=%v", handled, err)
	}
	rec, _, _ := env.nd.GetNodePermissionRequest(ctx, "perm-chan-deny")
	if rec.Status != "denied" || rec.Decision != "deny" {
		t.Fatalf("record = %+v", rec)
	}
	resp := findNodeFrame(env.nodeConn.drain(), v2proto.MsgPermissionResponse)
	if resp == nil || resp.Data["decision"] != "deny" {
		t.Fatalf("deny response = %+v", resp)
	}
}

func TestV2PermissionBrowserResponseUnknownFallsThroughToLocal(t *testing.T) {
	env := newV2RouteEnv(t, true)
	ctx := context.Background()
	env.nd.SetPermissionSink(env.mgr)
	payload := []byte(`{"type":"permission.response","sessionId":"` + env.sid + `","requestId":"local-req-1","behavior":"allow","toolName":"exec"}`)
	handled, err := env.mgr.handleControlMessage(ctx, env.sid, payload)
	if !handled {
		t.Fatalf("unknown permission.response must still be treated as control message")
	}
	if err == nil || !strings.Contains(err.Error(), "session backend") {
		t.Fatalf("unknown permission.response err=%v, want local backend not-ready", err)
	}
	if got := findNodeFrame(env.nodeConn.drain(), v2proto.MsgPermissionResponse); got != nil {
		t.Fatalf("unknown request must not send to node: %+v", got)
	}
}
