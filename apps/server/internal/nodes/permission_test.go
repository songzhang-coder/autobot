package nodes

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"autoai/agent/internal/common/v2proto"
)

// permSinkRecorder 记录推给浏览器的权限请求（模拟 channel.Manager）。
type permSinkRecorder struct {
	mu        sync.Mutex
	delivered bool
	reqs      []NodePermissionRequest
}

func (s *permSinkRecorder) PushNodePermissionRequest(req NodePermissionRequest) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reqs = append(s.reqs, req)
	return s.delivered, nil
}

func (s *permSinkRecorder) snapshot() []NodePermissionRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]NodePermissionRequest, len(s.reqs))
	copy(out, s.reqs)
	return out
}

type permTestEnv struct {
	e     *apiTestEnv
	sink  *permSinkRecorder
	conn  *recordingConn
	node  string
	bot   string
	sid   string
	owner string
}

func newPermTestEnv(t *testing.T, delivered bool) *permTestEnv {
	t.Helper()
	e := newAPITestEnv(t)
	suffix := time.Now().UTC().Format("150405.000000")
	nodeID := fmt.Sprintf("rt-%016x", time.Now().UnixNano()&0xffffffffffff)
	for i := 0; i < 16; i++ {
		if i < len(nodeID)-3 {
			c := nodeID[3+i]
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
				nodeID = fmt.Sprintf("rt-%016x", uint64(time.Now().UnixNano())+uint64(i)*7919)
			}
		}
	}
	botID := "bot-perm-" + suffix
	sid := "s-perm-" + suffix
	_, conn := e.setupPromptNode(t, nodeID, botID)
	db := e.m.Store().db
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := db.Exec(`INSERT INTO sessions (id, owner_user_id, status, title, event_count, created_at, updated_at, bot_id)
		VALUES ($1, 'node-api-alice', 'active', 'perm', 0, $2, $2, $3)`, sid, now, botID); err != nil {
		t.Fatalf("insert session: %v", err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM v2_node_permission_requests WHERE node_id = $1`, nodeID)
		_, _ = db.Exec(`DELETE FROM node_audit WHERE node_id = $1`, nodeID)
		_, _ = db.Exec(`DELETE FROM sessions WHERE id = $1`, sid)
	})
	sink := &permSinkRecorder{delivered: delivered}
	e.m.SetPermissionSink(sink)
	return &permTestEnv{e: e, sink: sink, conn: conn, node: nodeID, bot: botID, sid: sid, owner: "node-api-alice"}
}

func (p *permTestEnv) requestEnv(requestID, tool string, extra map[string]any) *v2proto.Envelope {
	data := map[string]any{
		"requestId": requestID,
		"tool":      tool,
		"reason":    "ask policy requires browser confirmation",
		"expiresAt": time.Now().UTC().Add(60 * time.Second).Format(time.RFC3339),
	}
	for k, v := range extra {
		data[k] = v
	}
	env := newEnvelope(v2proto.MsgPermissionRequest, p.node, p.bot, data)
	env.SessionID = p.sid
	return env
}

func (p *permTestEnv) auditCount(t *testing.T, eventType string) int {
	t.Helper()
	var n int
	if err := p.e.m.Store().db.QueryRow(`SELECT COUNT(*) FROM node_audit WHERE node_id = $1 AND event_type = $2`, p.node, eventType).Scan(&n); err != nil {
		t.Fatalf("count audit %s: %v", eventType, err)
	}
	return n
}

func (p *permTestEnv) auditDetails(t *testing.T, eventType string) []string {
	t.Helper()
	rows, err := p.e.m.Store().db.Query(`SELECT detail FROM node_audit WHERE node_id = $1 AND event_type = $2 ORDER BY id`, p.node, eventType)
	if err != nil {
		t.Fatalf("query audit %s: %v", eventType, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			t.Fatalf("scan audit: %v", err)
		}
		out = append(out, d)
	}
	return out
}

// takeFrames 取走并清空节点连接上已记录的帧（recordingConn.drain 只读不清）。
func (p *permTestEnv) takeFrames(t *testing.T) []*v2proto.Envelope {
	t.Helper()
	frames := p.conn.drain(t)
	p.conn.mu.Lock()
	p.conn.frames = nil
	p.conn.mu.Unlock()
	return frames
}

func TestPermissionRequestDeliveredAndAllow(t *testing.T) {
	p := newPermTestEnv(t, true)
	ctx := context.Background()

	if err := p.e.m.handlePermissionRequestFrame(ctx, p.node, p.requestEnv("perm-allow-1", "exec",
		map[string]any{"argv": []string{"echo", "hi"}, "runId": "run-1"})); err != nil {
		t.Fatalf("handle permission.request: %v", err)
	}
	if p.auditCount(t, "permission.request") != 1 {
		t.Fatalf("audit permission.request = %d, want 1", p.auditCount(t, "permission.request"))
	}
	// 审计不得写入 argv。
	for _, d := range p.auditDetails(t, "permission.request") {
		if strings.Contains(d, "echo") || strings.Contains(strings.ToLower(d), "argv") {
			t.Fatalf("audit detail leaks argv: %s", d)
		}
	}
	reqs := p.sink.snapshot()
	if len(reqs) != 1 {
		t.Fatalf("browser pushes = %d, want 1", len(reqs))
	}
	req := reqs[0]
	if req.RequestID != "perm-allow-1" || req.Tool != "exec" || req.RunID != "run-1" || req.SessionID != p.sid {
		t.Fatalf("pushed request = %+v", req)
	}
	if len(req.Argv) != 2 || req.Argv[0] != "echo" || req.Argv[1] != "hi" {
		t.Fatalf("pushed argv = %v", req.Argv)
	}

	rec, ok, err := p.e.m.GetNodePermissionRequest(ctx, "perm-allow-1")
	if err != nil || !ok {
		t.Fatalf("get pending: ok=%v err=%v", ok, err)
	}
	if rec.Status != permStatusPending || rec.Decision != "" || rec.DecidedAt != nil {
		t.Fatalf("pending record = %+v", rec)
	}
	if len(rec.Argv) != 2 || rec.Argv[0] != "echo" || rec.Reason == "" {
		t.Fatalf("stored payload = %+v", rec)
	}
	pend, err := p.e.m.PendingNodePermissions(ctx, p.sid)
	if err != nil || len(pend) != 1 || pend[0].RequestID != "perm-allow-1" {
		t.Fatalf("pending list = %+v err=%v", pend, err)
	}

	handled, err := p.e.m.RespondNodePermission(ctx, p.owner, p.sid, "perm-allow-1", "allow")
	if err != nil || !handled {
		t.Fatalf("respond allow: handled=%v err=%v", handled, err)
	}
	rec, _, _ = p.e.m.GetNodePermissionRequest(ctx, "perm-allow-1")
	if rec.Status != permStatusAllowed || rec.Decision != permDecisionAllow || rec.DecidedBy != p.owner || rec.DecidedAt == nil {
		t.Fatalf("decided record = %+v", rec)
	}
	all := p.takeFrames(t)
	resp := findFrame(all, v2proto.MsgPermissionResponse)
	if resp == nil {
		t.Fatalf("no permission.response sent to node: %v", all)
	}
	if resp.Data["requestId"] != "perm-allow-1" || resp.Data["decision"] != "allow" || resp.Data["by"] != p.owner {
		t.Fatalf("response data = %v", resp.Data)
	}
	if resp.BotID != p.bot || resp.SessionID != p.sid {
		t.Fatalf("response envelope = %+v", resp)
	}
	if p.auditCount(t, "permission.request") != 1 {
		t.Fatalf("audit permission.request after allow = %d", p.auditCount(t, "permission.request"))
	}
}

func TestPermissionRequestNoBrowserImmediateDeny(t *testing.T) {
	p := newPermTestEnv(t, false)
	ctx := context.Background()

	if err := p.e.m.handlePermissionRequestFrame(ctx, p.node, p.requestEnv("perm-nobrowser-1", "write_file",
		map[string]any{"argv": []string{"a.txt"}})); err != nil {
		t.Fatalf("handle permission.request: %v", err)
	}
	rec, ok, err := p.e.m.GetNodePermissionRequest(ctx, "perm-nobrowser-1")
	if err != nil || !ok {
		t.Fatalf("get record: ok=%v err=%v", ok, err)
	}
	if rec.Status != permStatusDenied || rec.Decision != permDecisionDeny || rec.DecidedBy != permByNoBrowser || rec.DecidedAt == nil {
		t.Fatalf("record = %+v", rec)
	}
	resp := findFrame(p.takeFrames(t), v2proto.MsgPermissionResponse)
	if resp == nil {
		t.Fatalf("no permission.response sent for no_browser deny")
	}
	if resp.Data["decision"] != "deny" || resp.Data["by"] != permByNoBrowser {
		t.Fatalf("response data = %v", resp.Data)
	}
	if p.auditCount(t, "permission.denied") != 1 {
		t.Fatalf("audit permission.denied = %d", p.auditCount(t, "permission.denied"))
	}
	// 浏览器迟到答复：已决行忽略，不重复回帧。
	handled, err := p.e.m.RespondNodePermission(ctx, p.owner, p.sid, "perm-nobrowser-1", "allow")
	if err != nil || !handled {
		t.Fatalf("late respond: handled=%v err=%v", handled, err)
	}
	if got := findFrame(p.takeFrames(t), v2proto.MsgPermissionResponse); got != nil {
		t.Fatalf("late respond must not send second frame: %+v", got)
	}
	if p.auditCount(t, "permission.response.ignored") != 1 {
		t.Fatalf("audit ignored = %d", p.auditCount(t, "permission.response.ignored"))
	}
	rec, _, _ = p.e.m.GetNodePermissionRequest(ctx, "perm-nobrowser-1")
	if rec.Status != permStatusDenied {
		t.Fatalf("late allow changed status: %+v", rec)
	}
}

func TestPermissionRequestDuplicateIgnored(t *testing.T) {
	p := newPermTestEnv(t, true)
	ctx := context.Background()
	env := p.requestEnv("perm-dup-1", "exec", nil)
	if err := p.e.m.handlePermissionRequestFrame(ctx, p.node, env); err != nil {
		t.Fatalf("first request: %v", err)
	}
	if err := p.e.m.handlePermissionRequestFrame(ctx, p.node, env); err != nil {
		t.Fatalf("duplicate request: %v", err)
	}
	if len(p.sink.snapshot()) != 1 {
		t.Fatalf("duplicate pushed %d times, want 1", len(p.sink.snapshot()))
	}
	if p.auditCount(t, "permission.request") != 1 || p.auditCount(t, "permission.request.duplicate") != 1 {
		t.Fatalf("audit request=%d duplicate=%d", p.auditCount(t, "permission.request"), p.auditCount(t, "permission.request.duplicate"))
	}
}

func TestPermissionResponseOwnerIsolation(t *testing.T) {
	p := newPermTestEnv(t, true)
	ctx := context.Background()
	if err := p.e.m.handlePermissionRequestFrame(ctx, p.node, p.requestEnv("perm-iso-1", "exec", nil)); err != nil {
		t.Fatalf("request: %v", err)
	}
	// 其他用户不能答复，且不暴露细节。
	handled, err := p.e.m.RespondNodePermission(ctx, "node-api-bob", p.sid, "perm-iso-1", "allow")
	if !errors.Is(err, ErrPermissionForbidden) {
		t.Fatalf("bob respond err=%v handled=%v, want forbidden", err, handled)
	}
	rec, _, _ := p.e.m.GetNodePermissionRequest(ctx, "perm-iso-1")
	if rec.Status != permStatusPending {
		t.Fatalf("bob changed status: %+v", rec)
	}
	if got := findFrame(p.takeFrames(t), v2proto.MsgPermissionResponse); got != nil {
		t.Fatalf("forbidden respond must not send frame: %+v", got)
	}
	if p.auditCount(t, "permission.response.forbidden") != 1 {
		t.Fatalf("audit forbidden = %d", p.auditCount(t, "permission.response.forbidden"))
	}
	// 非待决 requestId：handled=false 交回调用方走本地路径。
	handled, err = p.e.m.RespondNodePermission(ctx, p.owner, p.sid, "perm-unknown", "allow")
	if handled || err != nil {
		t.Fatalf("unknown request handled=%v err=%v, want false/nil", handled, err)
	}
	// 非法 behavior。
	if _, err := p.e.m.RespondNodePermission(ctx, p.owner, p.sid, "perm-iso-1", "maybe"); err == nil {
		t.Fatalf("invalid behavior must error")
	}
}

func TestPermissionExpireScanAndLateResponse(t *testing.T) {
	p := newPermTestEnv(t, true)
	ctx := context.Background()
	env := p.requestEnv("perm-exp-1", "exec", map[string]any{
		"expiresAt": time.Now().UTC().Add(1 * time.Second).Format(time.RFC3339),
	})
	if err := p.e.m.handlePermissionRequestFrame(ctx, p.node, env); err != nil {
		t.Fatalf("request: %v", err)
	}
	rec, _, _ := p.e.m.GetNodePermissionRequest(ctx, "perm-exp-1")
	if rec.Status != permStatusPending {
		t.Fatalf("record should be pending before expiry: %+v", rec)
	}
	// 未到期的扫描：不动。
	if n, err := p.e.m.ExpireNodePermissions(ctx, time.Now().UTC()); err != nil || n != 0 {
		t.Fatalf("early expire n=%d err=%v, want 0", n, err)
	}
	future := time.Now().UTC().Add(5 * time.Second)
	n, err := p.e.m.ExpireNodePermissions(ctx, future)
	if err != nil || n != 1 {
		t.Fatalf("expire n=%d err=%v, want 1", n, err)
	}
	rec, _, _ = p.e.m.GetNodePermissionRequest(ctx, "perm-exp-1")
	if rec.Status != permStatusExpired || rec.Decision != permDecisionDeny || rec.DecidedBy != permByTimeout {
		t.Fatalf("expired record = %+v", rec)
	}
	resp := findFrame(p.takeFrames(t), v2proto.MsgPermissionResponse)
	if resp == nil || resp.Data["decision"] != "deny" || resp.Data["by"] != permByTimeout {
		t.Fatalf("timeout response = %+v", resp)
	}
	if p.auditCount(t, "permission.expired") != 1 {
		t.Fatalf("audit expired = %d", p.auditCount(t, "permission.expired"))
	}
	// 再扫一次不重复回帧。
	if n, _ := p.e.m.ExpireNodePermissions(ctx, future); n != 0 {
		t.Fatalf("second expire n=%d, want 0", n)
	}
	// 迟到的浏览器 allow 被忽略。
	handled, err := p.e.m.RespondNodePermission(ctx, p.owner, p.sid, "perm-exp-1", "allow")
	if err != nil || !handled {
		t.Fatalf("late respond handled=%v err=%v", handled, err)
	}
	if got := findFrame(p.takeFrames(t), v2proto.MsgPermissionResponse); got != nil {
		t.Fatalf("late allow after expire sent frame: %+v", got)
	}
	rec, _, _ = p.e.m.GetNodePermissionRequest(ctx, "perm-exp-1")
	if rec.Status != permStatusExpired || rec.Decision != permDecisionDeny {
		t.Fatalf("late allow changed record: %+v", rec)
	}
}

func TestPermissionResponseOnExpiredRowSweepsBeforeReply(t *testing.T) {
	p := newPermTestEnv(t, true)
	ctx := context.Background()
	env := p.requestEnv("perm-exp-2", "exec", map[string]any{
		"expiresAt": time.Now().UTC().Add(1 * time.Second).Format(time.RFC3339),
	})
	if err := p.e.m.handlePermissionRequestFrame(ctx, p.node, env); err != nil {
		t.Fatalf("request: %v", err)
	}
	time.Sleep(1100 * time.Millisecond)
	// 不跑扫描，浏览器此刻才点 allow：按超时拒绝并回 deny(by=timeout)。
	handled, err := p.e.m.RespondNodePermission(ctx, p.owner, p.sid, "perm-exp-2", "allow")
	if err != nil || !handled {
		t.Fatalf("respond handled=%v err=%v", handled, err)
	}
	rec, _, _ := p.e.m.GetNodePermissionRequest(ctx, "perm-exp-2")
	if rec.Status != permStatusExpired || rec.Decision != permDecisionDeny || rec.DecidedBy != permByTimeout {
		t.Fatalf("record after late allow = %+v", rec)
	}
	resp := findFrame(p.takeFrames(t), v2proto.MsgPermissionResponse)
	if resp == nil || resp.Data["decision"] != "deny" || resp.Data["by"] != permByTimeout {
		t.Fatalf("response after late allow = %+v", resp)
	}
}

func TestPermissionWrongDirectionAndInvalidFrames(t *testing.T) {
	p := newPermTestEnv(t, true)
	ctx := context.Background()
	// runtime 误发入站 permission.response：只审计，不建行、不回帧。
	respEnv := newEnvelope(v2proto.MsgPermissionResponse, p.node, p.bot, map[string]any{"requestId": "perm-wrong-1", "decision": "allow"})
	p.e.m.handlePermissionResponseFrame(ctx, p.node, respEnv)
	if _, ok, _ := p.e.m.GetNodePermissionRequest(ctx, "perm-wrong-1"); ok {
		t.Fatalf("wrong-direction frame must not create pending row")
	}
	if p.auditCount(t, "permission.response.ignored") != 1 {
		t.Fatalf("audit wrong-direction = %d", p.auditCount(t, "permission.response.ignored"))
	}
	details := p.auditDetails(t, "permission.response.ignored")
	if len(details) != 1 || !strings.Contains(details[0], "wrong_direction") {
		t.Fatalf("wrong-direction audit = %v", details)
	}
	// 缺 requestId / tool → 报错，不推送。
	bad := newEnvelope(v2proto.MsgPermissionRequest, p.node, p.bot, map[string]any{"tool": "exec"})
	if err := p.e.m.handlePermissionRequestFrame(ctx, p.node, bad); err == nil {
		t.Fatalf("missing requestId must error")
	}
	bad2 := newEnvelope(v2proto.MsgPermissionRequest, p.node, p.bot, map[string]any{"requestId": "perm-bad-2"})
	if err := p.e.m.handlePermissionRequestFrame(ctx, p.node, bad2); err == nil {
		t.Fatalf("missing tool must error")
	}
	if len(p.sink.snapshot()) != 0 {
		t.Fatalf("invalid frames pushed to browser: %d", len(p.sink.snapshot()))
	}
}

func TestPermissionArgvNormalizationBounds(t *testing.T) {
	p := newPermTestEnv(t, true)
	ctx := context.Background()
	long := strings.Repeat("x", 600)
	argv := make([]any, 0, 30)
	argv = append(argv, long)
	for i := 0; i < 29; i++ {
		argv = append(argv, "arg")
	}
	env := p.requestEnv("perm-argv-1", "exec", map[string]any{"argv": argv})
	if err := p.e.m.handlePermissionRequestFrame(ctx, p.node, env); err != nil {
		t.Fatalf("request: %v", err)
	}
	rec, _, _ := p.e.m.GetNodePermissionRequest(ctx, "perm-argv-1")
	if len(rec.Argv) != maxPermissionArgvItems {
		t.Fatalf("argv items = %d, want %d", len(rec.Argv), maxPermissionArgvItems)
	}
	if len(rec.Argv[0]) != maxPermissionArgvLen {
		t.Fatalf("argv[0] len = %d, want %d", len(rec.Argv[0]), maxPermissionArgvLen)
	}
}
