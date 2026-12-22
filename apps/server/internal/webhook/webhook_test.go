package webhook

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"autoai/agent/internal/common/store"
	"autoai/agent/internal/common/v2proto"
)

// ---- fake store / hub -------------------------------------------------------

type fakeStore struct {
	hooks      map[string]store.BotEventHook
	bots       map[string]store.Bot
	deliveries map[string]store.BotEventDelivery // key: botId + "|" + eventId
	replays    map[string]bool
	nodes      map[string]string
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		hooks:      map[string]store.BotEventHook{},
		bots:       map[string]store.Bot{},
		deliveries: map[string]store.BotEventDelivery{},
		replays:    map[string]bool{},
		nodes:      map[string]string{},
	}
}

func (f *fakeStore) GetBot(_ context.Context, owner, botID string) (store.Bot, error) {
	b, ok := f.bots[botID]
	if !ok || b.OwnerUserID != owner {
		return store.Bot{}, sql.ErrNoRows
	}
	return b, nil
}

func (f *fakeStore) BotOwnerNodeID(_ context.Context, botID string) (string, error) {
	return f.nodes[botID], nil
}

func (f *fakeStore) GetBotEventHook(_ context.Context, botID string) (store.BotEventHook, error) {
	h, ok := f.hooks[botID]
	if !ok {
		return store.BotEventHook{}, sql.ErrNoRows
	}
	return h, nil
}

func (f *fakeStore) UpsertBotEventHook(_ context.Context, owner, botID, secretEnc string, windowSec, ratePerMin int) (store.BotEventHook, error) {
	h := store.BotEventHook{BotID: botID, OwnerUserID: owner, SecretEnc: secretEnc, WindowSec: windowSec, RatePerMin: ratePerMin, Enabled: true, CreatedAt: time.Now().UTC()}
	f.hooks[botID] = h
	return h, nil
}

func (f *fakeStore) SetBotEventHookEnabled(_ context.Context, owner, botID string, enabled bool) (store.BotEventHook, error) {
	h, ok := f.hooks[botID]
	if !ok || h.OwnerUserID != owner {
		return store.BotEventHook{}, sql.ErrNoRows
	}
	h.Enabled = enabled
	f.hooks[botID] = h
	return h, nil
}

func (f *fakeStore) InsertBotEventDelivery(_ context.Context, d store.BotEventDelivery) (store.BotEventDelivery, bool, error) {
	key := d.BotID + "|" + d.EventID
	if existing, ok := f.deliveries[key]; ok {
		return existing, false, nil
	}
	if d.DeliveryID == "" {
		d.DeliveryID = d.BotID + ":" + d.EventID
	}
	d.Status = store.BotEventDeliveryQueued
	f.deliveries[key] = d
	return d, true, nil
}

func (f *fakeStore) UpdateBotEventDelivery(_ context.Context, deliveryID, status, nodeID, lastError string, attempts int) error {
	for k, d := range f.deliveries {
		if d.DeliveryID == deliveryID {
			d.Status, d.NodeID, d.LastError, d.Attempts = status, nodeID, lastError, attempts
			f.deliveries[k] = d
			return nil
		}
	}
	return sql.ErrNoRows
}

func (f *fakeStore) ListPendingBotEventDeliveries(_ context.Context, botID string, _ int) ([]store.BotEventDelivery, error) {
	out := make([]store.BotEventDelivery, 0, len(f.deliveries))
	for _, d := range f.deliveries {
		if d.BotID == botID && d.Status == store.BotEventDeliveryQueued {
			out = append(out, d)
		}
	}
	return out, nil
}

func (f *fakeStore) RecordBotEventReplay(_ context.Context, _ string, fingerprint string, _ time.Time) (bool, error) {
	if f.replays[fingerprint] {
		return false, nil
	}
	f.replays[fingerprint] = true
	return true, nil
}

func (f *fakeStore) PruneBotEventReplays(context.Context, time.Time) (int64, error) { return 0, nil }

type fakeHub struct {
	sent    [][]byte
	nodeIDs []string
	offline bool
}

func (h *fakeHub) Send(nodeID string, frame []byte) error {
	if h.offline {
		return errors.New("node offline")
	}
	h.sent = append(h.sent, frame)
	h.nodeIDs = append(h.nodeIDs, nodeID)
	return nil
}

// ---- helpers ----------------------------------------------------------------

const testSecret = "whsec_test-secret"

func newTestModule(t *testing.T) (*Module, *fakeStore, *fakeHub, time.Time) {
	t.Helper()
	fs := newFakeStore()
	hub := &fakeHub{}
	m := NewModule(Options{Enabled: true, WindowSec: 300, RatePerMin: 3})
	m.store = fs
	m.hub = hub
	now := time.Date(2026, 12, 23, 1, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return now }
	m.seal = func(plaintext, _ string) (string, error) { return "enc::" + plaintext, nil }
	m.open = func(value, _ string) (string, error) { return strings.TrimPrefix(value, "enc::"), nil }
	m.randomSecret = func() (string, error) { return testSecret, nil }
	m.limit = newRateLimiter(3)
	fs.bots["bot-1"] = store.Bot{ID: "bot-1", OwnerUserID: "u1"}
	fs.hooks["bot-1"] = store.BotEventHook{BotID: "bot-1", OwnerUserID: "u1", SecretEnc: "enc::" + testSecret, WindowSec: 300, RatePerMin: 3, Enabled: true}
	fs.nodes["bot-1"] = "node-1"
	return m, fs, hub, now
}

func signedRequest(t *testing.T, botID, body, eventID string, ts time.Time) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v2/webhooks/"+botID, strings.NewReader(body))
	req.Header.Set(HeaderTimestamp, strconvI64(ts.Unix()))
	req.Header.Set(HeaderSignature, "sha256="+signPayload(testSecret, strconvI64(ts.Unix()), body))
	req.Header.Set(HeaderIdempotency, eventID)
	return req
}

func strconvI64(v int64) string { return strconv.FormatInt(v, 10) }

func ingest(t *testing.T, m *Module, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	m.handleIngest(rec, req)
	return rec
}

// ---- tests ------------------------------------------------------------------

func TestIngestAcceptsSignedEventAndDispatchesOnce(t *testing.T) {
	m, fs, hub, now := newTestModule(t)
	body := `{"event":"github.issue","text":"新 issue #42"}`
	req := signedRequest(t, "bot-1", body, "evt-42", now)
	rec := ingest(t, m, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(hub.sent) != 1 || hub.nodeIDs[0] != "node-1" {
		t.Fatalf("expected one dispatch to node-1, got %d %v", len(hub.sent), hub.nodeIDs)
	}
	if !strings.Contains(string(hub.sent[0]), `"trigger":"event"`) || !strings.Contains(string(hub.sent[0]), `"eventId":"evt-42"`) {
		t.Fatalf("frame missing trigger/eventId: %s", hub.sent[0])
	}
	d := fs.deliveries["bot-1|evt-42"]
	if d.Status != store.BotEventDeliveryDelivered {
		t.Fatalf("delivery status=%q", d.Status)
	}
}

func TestIngestRejectsBadSignature(t *testing.T) {
	m, _, _, now := newTestModule(t)
	req := signedRequest(t, "bot-1", `{"text":"x"}`, "e1", now)
	req.Header.Set(HeaderSignature, "sha256=deadbeef")
	rec := ingest(t, m, req)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "签名") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestIngestRejectsStaleTimestamp(t *testing.T) {
	m, _, _, now := newTestModule(t)
	req := signedRequest(t, "bot-1", `{"text":"x"}`, "e2", now.Add(-10*time.Minute))
	rec := ingest(t, m, req)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "时间戳") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	// 未来时间同样拒绝。
	req = signedRequest(t, "bot-1", `{"text":"x"}`, "e2b", now.Add(10*time.Minute))
	rec = ingest(t, m, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("future ts status=%d", rec.Code)
	}
}

func TestIngestDuplicateIdempotencyKeyTriggersOnce(t *testing.T) {
	m, fs, hub, now := newTestModule(t)
	req := signedRequest(t, "bot-1", `{"text":"a"}`, "evt-dup", now)
	if rec := ingest(t, m, req); rec.Code != http.StatusAccepted {
		t.Fatalf("first status=%d", rec.Code)
	}
	// 新时间戳 + 新签名（生产者重试），同一幂等键。
	req2 := signedRequest(t, "bot-1", `{"text":"a"}`, "evt-dup", now.Add(time.Second))
	rec := ingest(t, m, req2)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"duplicate":true`) {
		t.Fatalf("second status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(hub.sent) != 1 {
		t.Fatalf("duplicate must not dispatch again, dispatched=%d", len(hub.sent))
	}
	if d := fs.deliveries["bot-1|evt-dup"]; d.Attempts != 1 {
		t.Fatalf("attempts=%d", d.Attempts)
	}
}

func TestIngestRejectsReplay(t *testing.T) {
	m, _, hub, now := newTestModule(t)
	req := signedRequest(t, "bot-1", `{"text":"r"}`, "evt-r1", now)
	if rec := ingest(t, m, req); rec.Code != http.StatusAccepted {
		t.Fatalf("first status=%d", rec.Code)
	}
	// 完全相同的请求（同 timestamp/签名/正文）→ 重放。
	replay := signedRequest(t, "bot-1", `{"text":"r"}`, "evt-r2", now)
	rec := ingest(t, m, replay)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "重放") {
		t.Fatalf("replay status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(hub.sent) != 1 {
		t.Fatalf("replay must not dispatch")
	}
}

func TestIngestRateLimit(t *testing.T) {
	m, _, _, now := newTestModule(t)
	limits := 3
	for i := 0; i < limits; i++ {
		req := signedRequest(t, "bot-1", `{"text":"x`+strconvI64(int64(i))+`"}`, "evt-rate-"+strconvI64(int64(i)), now.Add(time.Duration(i)*time.Millisecond))
		if rec := ingest(t, m, req); rec.Code != http.StatusAccepted {
			t.Fatalf("request %d status=%d body=%s", i, rec.Code, rec.Body.String())
		}
	}
	req := signedRequest(t, "bot-1", `{"text":"over"}`, "evt-rate-over", now.Add(4*time.Millisecond))
	rec := ingest(t, m, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatalf("missing Retry-After")
	}
	// 窗口过后恢复（把模块时钟推进到窗口外，请求时间戳同步）。
	later := now.Add(time.Minute + time.Second)
	m.now = func() time.Time { return later }
	req = signedRequest(t, "bot-1", `{"text":"next"}`, "evt-rate-next", later)
	if rec := ingest(t, m, req); rec.Code != http.StatusAccepted {
		t.Fatalf("after window status=%d", rec.Code)
	}
}

func TestIngestUnknownBotAndDisabled(t *testing.T) {
	m, fs, _, now := newTestModule(t)
	req := signedRequest(t, "bot-x", `{"text":"x"}`, "e", now)
	if rec := ingest(t, m, req); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown bot status=%d", rec.Code)
	}
	h := fs.hooks["bot-1"]
	h.Enabled = false
	fs.hooks["bot-1"] = h
	req = signedRequest(t, "bot-1", `{"text":"x"}`, "e2", now)
	if rec := ingest(t, m, req); rec.Code != http.StatusForbidden {
		t.Fatalf("disabled status=%d", rec.Code)
	}
}

func TestIngestOfflineNodeQueues(t *testing.T) {
	m, fs, hub, now := newTestModule(t)
	hub.offline = true
	req := signedRequest(t, "bot-1", `{"text":"q"}`, "evt-q", now)
	rec := ingest(t, m, req)
	if rec.Code != http.StatusAccepted || !strings.Contains(rec.Body.String(), `"delivered":false`) {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if d := fs.deliveries["bot-1|evt-q"]; d.Status != store.BotEventDeliveryQueued {
		t.Fatalf("status=%q", d.Status)
	}
	// flush 后 delivered。
	hub.offline = false
	pending, _ := fs.ListPendingBotEventDeliveries(context.Background(), "bot-1", 10)
	if len(pending) != 1 {
		t.Fatalf("pending=%d", len(pending))
	}
	delivered, node, err := m.dispatch(context.Background(), pending[0], "external")
	if !delivered || node != "node-1" || err != nil {
		t.Fatalf("flush dispatch failed: delivered=%v node=%q err=%v", delivered, node, err)
	}
}

func TestIngestBodyTooLarge(t *testing.T) {
	m, _, _, now := newTestModule(t)
	big := strings.Repeat("x", DefaultMaxBody+10)
	req := signedRequest(t, "bot-1", `{"text":"`+big+`"}`, "e-big", now)
	rec := ingest(t, m, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status=%d", rec.Code)
	}
}

func TestSignatureHelpers(t *testing.T) {
	if signPayload(testSecret, "1700000000", `{"a":1}`) == "" {
		t.Fatal("empty signature")
	}
	if verifySignature(testSecret, "1", "b", "sha256=00") {
		t.Fatal("bad signature must fail")
	}
	ts, body := "1700000000", `{"a":1}`
	if !verifySignature(testSecret, ts, body, signPayload(testSecret, ts, body)) {
		t.Fatal("valid signature without prefix should pass")
	}
	if !verifySignature(testSecret, ts, body, "sha256="+signPayload(testSecret, ts, body)) {
		t.Fatal("valid signature with prefix should pass")
	}
	if fingerprint(ts, "sig", body) == fingerprint(ts, "sig2", body) {
		t.Fatal("fingerprint should include signature")
	}
}

func TestRateLimiterPerBotIsolation(t *testing.T) {
	l := newRateLimiter(2)
	now := time.Now()
	if ok, _ := l.Allow("a", 0, now); !ok {
		t.Fatal("first should pass")
	}
	if ok, _ := l.Allow("a", 0, now); !ok {
		t.Fatal("second should pass")
	}
	if ok, retry := l.Allow("a", 0, now); ok || retry <= 0 {
		t.Fatalf("third should be blocked with retry, ok=%v retry=%v", ok, retry)
	}
	if ok, _ := l.Allow("b", 0, now); !ok {
		t.Fatal("other bot should not be limited")
	}
	l.cleanup(now.Add(3 * time.Minute))
}

// TestBuildWakeControlFrame 覆盖 R10 暂停/恢复帧：类型、动作、bot/node 与 id 前缀。
func TestBuildWakeControlFrame(t *testing.T) {
	frame, err := buildWakeControlFrame("node-1", "bot-1", "pause", " 手动暂停 ")
	if err != nil {
		t.Fatalf("build frame: %v", err)
	}
	env, err := v2proto.Decode(frame)
	if err != nil {
		t.Fatalf("decode frame: %v", err)
	}
	if env.Type != v2proto.MsgWakeControl {
		t.Fatalf("type=%s want %s", env.Type, v2proto.MsgWakeControl)
	}
	if env.BotID != "bot-1" || env.NodeID != "node-1" {
		t.Fatalf("bot=%q node=%q", env.BotID, env.NodeID)
	}
	if !strings.HasPrefix(env.ID, "ctl-") {
		t.Fatalf("id=%q want ctl- prefix", env.ID)
	}
	data := env.Data
	if data["action"] != "pause" || data["botId"] != "bot-1" {
		t.Fatalf("data=%v", data)
	}
	if data["reason"] != "手动暂停" {
		t.Fatalf("reason=%v", data["reason"])
	}

	resume, err := buildWakeControlFrame("node-1", "bot-1", "resume", "")
	if err != nil {
		t.Fatalf("build resume: %v", err)
	}
	env2, err := v2proto.Decode(resume)
	if err != nil {
		t.Fatalf("decode resume: %v", err)
	}
	if env2.Data["action"] != "resume" {
		t.Fatalf("resume data=%v", env2.Data)
	}
}

// TestBuildWakeRerunFrame 覆盖 R11：按 wakeId 重跑帧（action=rerun、wakeId 回显、中文 reason 截断）。
func TestBuildWakeRerunFrame(t *testing.T) {
	frame, err := buildWakeRerunFrame("node-1", "bot-1", "bot-1:event:evt-1", " 手动重跑 ")
	if err != nil {
		t.Fatalf("build rerun frame: %v", err)
	}
	env, err := v2proto.Decode(frame)
	if err != nil {
		t.Fatalf("decode frame: %v", err)
	}
	if env.Type != v2proto.MsgWakeControl {
		t.Fatalf("type=%s want %s", env.Type, v2proto.MsgWakeControl)
	}
	if env.BotID != "bot-1" || env.NodeID != "node-1" {
		t.Fatalf("bot=%q node=%q", env.BotID, env.NodeID)
	}
	data := env.Data
	if data["action"] != "rerun" || data["botId"] != "bot-1" {
		t.Fatalf("data=%v", data)
	}
	if data["wakeId"] != "bot-1:event:evt-1" {
		t.Fatalf("wakeId=%v", data["wakeId"])
	}
	if data["reason"] != "手动重跑" {
		t.Fatalf("reason=%v", data["reason"])
	}
	if !strings.HasPrefix(env.ID, "ctl-") {
		t.Fatalf("id=%q want ctl- prefix", env.ID)
	}
}
