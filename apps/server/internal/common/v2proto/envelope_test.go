package v2proto

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixturesDir(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for i := 0; i < 8; i++ {
		cand := filepath.Join(dir, "docs", "v2-node-fixtures")
		if st, err := os.Stat(cand); err == nil && st.IsDir() {
			return cand
		}
		dir = filepath.Dir(dir)
	}
	t.Fatalf("docs/v2-node-fixtures not found")
	return ""
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(fixturesDir(t), name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

func TestFixturesDecode(t *testing.T) {
	entries, err := os.ReadDir(fixturesDir(t))
	if err != nil {
		t.Fatalf("read fixtures dir: %v", err)
	}
	n := 0
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
			continue
		}
		n++
		raw := readFixture(t, ent.Name())
		env, err := Decode(raw)
		if err != nil {
			t.Fatalf("%s: %v", ent.Name(), err)
		}
		if env.V != ProtocolVersion {
			t.Fatalf("%s: v=%d", ent.Name(), env.V)
		}
		if env.ID == "" || env.NodeID != "rt-6c2112a44e224a4e" {
			t.Fatalf("%s: id/nodeId=%q/%q", ent.Name(), env.ID, env.NodeID)
		}
		if !IsKnownType(env.Type) {
			t.Fatalf("%s: unknown type %q", ent.Name(), env.Type)
		}
		if env.Data == nil {
			t.Fatalf("%s: nil data", ent.Name())
		}
	}
	if n != 16 {
		t.Fatalf("expected 16 fixtures, got %d", n)
	}
}

func TestFixtureDetails(t *testing.T) {
	hello, err := Decode(readFixture(t, "hello_ok.json"))
	if err != nil {
		t.Fatal(err)
	}
	if hello.Type != MsgNodeHello {
		t.Fatalf("hello type=%q", hello.Type)
	}
	if got := hello.Data["protocolVersion"].(float64); got != 2 {
		t.Fatalf("hello protocolVersion=%v", got)
	}
	if caps, ok := hello.Data["capabilities"].([]any); !ok || len(caps) != 3 || caps[0] != "bot.host" {
		t.Fatalf("hello capabilities=%v", hello.Data["capabilities"])
	}

	welcome, err := Decode(readFixture(t, "welcome_ok.json"))
	if err != nil {
		t.Fatal(err)
	}
	if welcome.Type != MsgNodeWelcome || welcome.Data["heartbeatSec"].(float64) != 20 {
		t.Fatalf("welcome type=%q data=%v", welcome.Type, welcome.Data)
	}

	reject, err := Decode(readFixture(t, "reject_version.json"))
	if err != nil {
		t.Fatal(err)
	}
	if reject.Type != MsgNodeReject || reject.Data["reason"] != "unsupported_version" {
		t.Fatalf("reject type=%q data=%v", reject.Type, reject.Data)
	}

	assign, err := Decode(readFixture(t, "bot_assign.json"))
	if err != nil {
		t.Fatal(err)
	}
	if assign.Type != MsgBotAssign || assign.BotID != "bot-1" || assign.Data["configVersion"].(float64) != 1 {
		t.Fatalf("assign type=%q botId=%q data=%v", assign.Type, assign.BotID, assign.Data)
	}
	if _, ok := assign.Data["bot"].(map[string]any); !ok {
		t.Fatalf("assign bot payload missing")
	}

	cfg, err := Decode(readFixture(t, "bot_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Type != MsgBotConfig || cfg.Data["configVersion"].(float64) != 2 {
		t.Fatalf("config type=%q data=%v", cfg.Type, cfg.Data)
	}

	prov, err := Decode(readFixture(t, "provider_config.json"))
	if err != nil {
		t.Fatal(err)
	}
	sealed, ok := prov.Data["sealed"].(map[string]any)
	if !ok {
		t.Fatalf("provider sealed missing")
	}
	for _, k := range []string{"apiKey", "authToken"} {
		s, _ := sealed[k].(string)
		if !strings.HasPrefix(s, "nv1:") {
			t.Fatalf("provider sealed.%s=%q not nv1:", k, s)
		}
	}

	prompt, err := Decode(readFixture(t, "turn_prompt.json"))
	if err != nil {
		t.Fatal(err)
	}
	if prompt.Type != MsgTurnPrompt || prompt.IdempotencyKey != "bot-1:s-1:0001" || prompt.BotID != "bot-1" {
		t.Fatalf("prompt type=%q idem=%q bot=%q", prompt.Type, prompt.IdempotencyKey, prompt.BotID)
	}

	ev, err := Decode(readFixture(t, "turn_event_item.json"))
	if err != nil {
		t.Fatal(err)
	}
	if ev.Type != MsgTurnEvent || ev.Seq == nil || *ev.Seq != 1 || ev.Data["kind"] != "delta" || ev.Data["eventId"] != "evt-0001" {
		t.Fatalf("event seq=%v data=%v", ev.Seq, ev.Data)
	}

	term, err := Decode(readFixture(t, "turn_terminal.json"))
	if err != nil {
		t.Fatal(err)
	}
	if term.Type != MsgTurnEvent || term.Data["kind"] != "terminal" || term.Data["type"] != "turn.terminal" {
		t.Fatalf("terminal data=%v", term.Data)
	}

	perm, err := Decode(readFixture(t, "permission_request.json"))
	if err != nil {
		t.Fatal(err)
	}
	if perm.Type != MsgPermissionRequest || perm.Data["tool"] != "exec" {
		t.Fatalf("permission type=%q data=%v", perm.Type, perm.Data)
	}
	// M4.4：可选 expiresAt / runId 参与解码。
	if perm.Data["expiresAt"] != "2026-12-21T15:01:00Z" || perm.Data["runId"] != "gw-run-fixture-1" {
		t.Fatalf("permission expiry/runId data=%v", perm.Data)
	}

	resp, err := Decode(readFixture(t, "permission_response.json"))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Type != MsgPermissionResponse || resp.Data["requestId"] != "perm-1" || resp.Data["decision"] != "allow" {
		t.Fatalf("permission response type=%q data=%v", resp.Type, resp.Data)
	}

	push, err := Decode(readFixture(t, "sync_push.json"))
	if err != nil {
		t.Fatal(err)
	}
	events, ok := push.Data["events"].([]any)
	if push.Type != MsgSyncPush || !ok || len(events) != 2 {
		t.Fatalf("sync.push type=%q events=%v", push.Type, push.Data["events"])
	}

	ack, err := Decode(readFixture(t, "sync_ack.json"))
	if err != nil {
		t.Fatal(err)
	}
	if ack.Type != MsgSyncAck || ack.Data["cursor"].(float64) != 2 {
		t.Fatalf("sync.ack type=%q data=%v", ack.Type, ack.Data)
	}

	memReq, err := Decode(readFixture(t, "memory_request.json"))
	if err != nil {
		t.Fatal(err)
	}
	if memReq.Type != MsgMemoryRequest || memReq.BotID != "bot-1" || memReq.Data["requestId"] != "mem-req-1" || memReq.Data["action"] != "add" {
		t.Fatalf("memory.request type=%q botId=%q data=%v", memReq.Type, memReq.BotID, memReq.Data)
	}

	memResp, err := Decode(readFixture(t, "memory_response.json"))
	if err != nil {
		t.Fatal(err)
	}
	item, ok := memResp.Data["item"].(map[string]any)
	if memResp.Type != MsgMemoryResponse || memResp.Data["requestId"] != "mem-req-1" || memResp.Data["ok"] != true || !ok || item["source"] != "web" {
		t.Fatalf("memory.response type=%q data=%v", memResp.Type, memResp.Data)
	}
}

func TestDecodeRejects(t *testing.T) {
	long := strings.Repeat("x", MaxFrameBytes+16)
	cases := []struct {
		name string
		raw  string
		code string
	}{
		{"too_large", `{"v":2,"type":"node.hello","id":"1","ts":"2026-12-21T15:00:00Z","nodeId":"rt-1","data":{"pad":"` + long + `"}}`, "frame_too_large"},
		{"invalid_json", `{not json`, "invalid_json"},
		{"bad_version", `{"v":1,"type":"node.hello","id":"1","ts":"2026-12-21T15:00:00Z","nodeId":"rt-1","data":{}}`, "unsupported_version"},
		{"unknown_type", `{"v":2,"type":"node.bogus","id":"1","ts":"2026-12-21T15:00:00Z","nodeId":"rt-1","data":{}}`, "unknown_type"},
		{"missing_id", `{"v":2,"type":"node.hello","id":"","ts":"2026-12-21T15:00:00Z","nodeId":"rt-1","data":{}}`, "missing_id"},
		{"missing_node", `{"v":2,"type":"node.hello","id":"1","ts":"2026-12-21T15:00:00Z","data":{}}`, "missing_node_id"},
		{"missing_data", `{"v":2,"type":"node.hello","id":"1","ts":"2026-12-21T15:00:00Z","nodeId":"rt-1"}`, "invalid_data"},
		{"array_data", `{"v":2,"type":"node.hello","id":"1","ts":"2026-12-21T15:00:00Z","nodeId":"rt-1","data":[]}`, "invalid_data"},
		{"bad_ts", `{"v":2,"type":"node.hello","id":"1","ts":"yesterday","nodeId":"rt-1","data":{}}`, "invalid_ts"},
		{"negative_seq", `{"v":2,"type":"turn.event","id":"1","ts":"2026-12-21T15:00:00Z","nodeId":"rt-1","seq":-1,"data":{}}`, "invalid_seq"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Decode([]byte(tc.raw))
			if err == nil {
				t.Fatalf("expected error %s", tc.code)
			}
			var ve *ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("error type %T not ValidationError: %v", err, err)
			}
			if ve.Code != tc.code {
				t.Fatalf("code=%q want %q", ve.Code, tc.code)
			}
		})
	}
}

func TestRoundTripStable(t *testing.T) {
	raw := readFixture(t, "sync_ack.json")
	env, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	out1, err := Encode(env)
	if err != nil {
		t.Fatal(err)
	}
	env2, err := Decode(out1)
	if err != nil {
		t.Fatal(err)
	}
	out2, err := Encode(env2)
	if err != nil {
		t.Fatal(err)
	}
	if string(out1) != string(out2) {
		t.Fatalf("encode not stable:\n%s\n%s", out1, out2)
	}
	if env2.Type != env.Type || env2.Data["cursor"] != env.Data["cursor"] {
		t.Fatalf("round trip mismatch: %+v vs %+v", env, env2)
	}
	// Optional fields stay absent rather than emitted as empty strings.
	for _, key := range []string{`"sessionId"`, `"idempotencyKey"`, `"ack":true`} {
		if strings.Contains(string(out1), key) {
			t.Fatalf("%s should be omitted when absent/false: %s", key, out1)
		}
	}
}

func TestNegotiateCapabilities(t *testing.T) {
	got, err := NegotiateCapabilities(
		[]string{"bot.host", "bot.offline", "provider.push", "session.sync"},
		[]string{"session.sync", "bot.host", "provider.push", "unknown.feature"},
	)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"bot.host", "provider.push", "session.sync"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("negotiated=%v want %v", got, want)
	}
	_, err = NegotiateCapabilities([]string{"provider.push"}, []string{"bot.host"})
	if ErrorCode(err) != "missing_capability" {
		t.Fatalf("missing bot.host err=%v code=%q", err, ErrorCode(err))
	}
}

func TestRedact(t *testing.T) {
	raw := readFixture(t, "provider_config.json")
	env, err := Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	red := RedactEnvelope(env)
	b, _ := json.Marshal(red)
	s := string(b)
	if strings.Contains(s, "test-key") {
		t.Fatalf("plaintext key leaked: %s", s)
	}
	if !strings.Contains(s, "nv1:AAAAAAAAAAAAAAAA:") {
		t.Fatalf("sealed nv1 value should be preserved (redact only masks plaintext): %s", s)
	}
	// Plaintext values under sensitive keys are masked, nested arrays too.
	value := map[string]any{
		"apiKey":    "test-key",
		"authToken": "Bearer abcdef",
		"nested":    []any{map[string]any{"token": "abc", "sealed": "nv1:x:y", "ok": "hello"}},
	}
	out, _ := json.Marshal(RedactValue(value))
	for _, bad := range []string{"test-key", "Bearer abcdef", `"abc"`} {
		if strings.Contains(string(out), bad) {
			t.Fatalf("redaction missed %q in %s", bad, out)
		}
	}
	if !strings.Contains(string(out), "hello") || !strings.Contains(string(out), "nv1:x:y") {
		t.Fatalf("redaction removed non-sensitive data: %s", out)
	}
}
