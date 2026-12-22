package channel

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"autoai/agent/internal/auth"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/config"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/kernel"
	"autoai/agent/internal/testdb"
)

// IM 通道信任链 HTTP 验收（隔离临时库；无 TEST_DATABASE_URL/DATABASE_URL 时 skip）。
// 覆盖：未知发送者→配对码、错误码拒绝、批准后入站派发、重复 messageId 幂等、
// 超频限流、撤销后 403、审计只有哈希且不含正文/原 sender id。

type imTestEnv struct {
	t      *testing.T
	st     *store.Store
	rt     *ingressRuntime
	mod    *IngressModule
	srv    *httptest.Server
	user   string
	botID  string
	sid    string
	cookie string
}

type imEnvelope struct {
	OK            bool           `json:"ok"`
	Data          map[string]any `json:"data"`
	Error         bool           `json:"error"`
	Message       string         `json:"message"`
	Code          string         `json:"code"`
	RetryAfterSec int            `json:"retryAfterSec"`
	raw           string
}

func newIMTestEnv(t *testing.T, cfg IMConfig) *imTestEnv {
	t.Helper()
	st := store.NewFromDB(testdb.OpenDB(t))
	ctx := context.Background()
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	user := "im-alice-" + suffix
	sid := "im-alice-session-" + suffix
	if err := st.EnsureSessionOverrideEnv(ctx, user, sid); err != nil {
		t.Fatal(err)
	}
	bot, err := st.InsertBot(ctx, user, "助手")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.BindBotSession(ctx, user, bot.ID, sid); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSessionBotID(ctx, user, sid, bot.ID); err != nil {
		t.Fatal(err)
	}
	rt := &ingressRuntime{}
	k := kernel.New(st, st, nil, config.Model{})
	mod := NewIngressModule(k)
	if err := mod.Init(&app.AppContext{Store: st, Runtime: rt}); err != nil {
		t.Fatal(err)
	}
	mod.SetIMConfig(cfg)
	mux := http.NewServeMux()
	if err := mod.RegisterRoutes(mux); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &imTestEnv{
		t: t, st: st, rt: rt, mod: mod, srv: srv, user: user, botID: bot.ID, sid: sid,
		cookie: auth.CreateWebSessionWithProvider(user, ""),
	}
}

func (e *imTestEnv) call(method, path string, body any) (int, imEnvelope) {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			e.t.Fatal(err)
		}
		reader = strings.NewReader(string(raw))
	}
	req, err := http.NewRequest(method, e.srv.URL+path, reader)
	if err != nil {
		e.t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: "ws_auth", Value: e.cookie})
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	var env imEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		e.t.Fatalf("%s %s 响应不是 JSON：%s", method, path, strings.TrimSpace(string(raw)))
	}
	env.raw = string(raw)
	return resp.StatusCode, env
}

func (e *imTestEnv) inbound(sender, messageID, text string) (int, imEnvelope) {
	e.t.Helper()
	return e.call(http.MethodPost, "/api/channel/im/inbound", map[string]any{
		"channel":   "telegram",
		"botId":     e.botID,
		"sessionId": e.sid,
		"senderId":  sender,
		"messageId": messageID,
		"chatId":    "chat-" + sender,
		"text":      text,
	})
}

func (e *imTestEnv) approve(code string) (int, imEnvelope) {
	e.t.Helper()
	return e.call(http.MethodPost, "/api/channel/im/pairing/approve", map[string]any{
		"botId": e.botID,
		"code":  code,
	})
}

func (e *imTestEnv) revoke(sender string) (int, imEnvelope) {
	e.t.Helper()
	return e.call(http.MethodPost, "/api/channel/im/pairing/revoke", map[string]any{
		"botId":    e.botID,
		"senderId": sender,
	})
}

func (e *imTestEnv) pair(sender string) {
	e.t.Helper()
	code, env := e.inbound(sender, "pair-"+sender, "你好")
	if code != http.StatusAccepted || env.Data["status"] != "pairing_required" {
		e.t.Fatalf("首次入站应返回配对码：%d %+v", code, env)
	}
	code, env = e.approve(env.Data["pairingCode"].(string))
	if code != http.StatusOK || env.Data["status"] != "approved" {
		e.t.Fatalf("批准配对失败：%d %+v", code, env)
	}
}

func TestIMInboundReturnsPairingCodeForUnknownSender(t *testing.T) {
	e := newIMTestEnv(t, normalizeIMConfig(IMConfig{}))
	code, env := e.inbound("tg-user-9001", "msg-1", "在吗")
	if code != http.StatusAccepted {
		t.Fatalf("未知发送者应 202，got %d %s", code, env.raw)
	}
	if env.Data["status"] != "pairing_required" {
		t.Fatalf("status = %v，want pairing_required", env.Data["status"])
	}
	pairingCode, _ := env.Data["pairingCode"].(string)
	if imNormalizePairingCode(pairingCode) != pairingCode || len(pairingCode) != imPairingCodeLen {
		t.Fatalf("pairingCode = %q 不是期望格式", pairingCode)
	}
	if exp, _ := env.Data["expiresInSec"].(float64); exp <= 0 {
		t.Fatalf("expiresInSec = %v，want > 0", env.Data["expiresInSec"])
	}
	if len(e.rt.prompts) != 0 {
		t.Fatalf("未配对不得触发 turn：%+v", e.rt.prompts)
	}
	senderHash, _ := env.Data["senderHash"].(string)
	if len(senderHash) != imHashHexLen || strings.Contains(env.raw, "tg-user-9001") {
		t.Fatalf("响应不得含原 sender id，且必须带哈希：%s", env.raw)
	}
	// 白名单里是 pending，且不含原 sender id。
	code, list := e.call(http.MethodGet, "/api/channel/im/senders?botId="+e.botID, nil)
	if code != http.StatusOK {
		t.Fatalf("senders 查询失败：%d %s", code, list.raw)
	}
	items, _ := list.Data["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("senders items = %d，want 1：%s", len(items), list.raw)
	}
	item, _ := items[0].(map[string]any)
	if item["status"] != "pending" || item["senderHash"] != senderHash {
		t.Fatalf("sender item = %+v", item)
	}
	if strings.Contains(list.raw, "tg-user-9001") {
		t.Fatalf("白名单响应泄漏原 sender id：%s", list.raw)
	}
}

func TestIMPairingApproveRejectsWrongCode(t *testing.T) {
	e := newIMTestEnv(t, normalizeIMConfig(IMConfig{}))
	code, env := e.inbound("tg-user-9002", "msg-1", "在吗")
	if code != http.StatusAccepted {
		t.Fatalf("未知发送者应 202，got %d", code)
	}
	real, _ := env.Data["pairingCode"].(string)
	wrong := "PAIR0000"
	if imNormalizePairingCode(real) == wrong {
		wrong = "PAIR1111"
	}
	code, denied := e.approve(wrong)
	if code != http.StatusNotFound {
		t.Fatalf("错误配对码应 404，got %d %s", code, denied.raw)
	}
	// 未批准前入站仍要求配对。
	code, again := e.inbound("tg-user-9002", "msg-2", "在吗")
	if code != http.StatusAccepted || again.Data["status"] != "pairing_required" {
		t.Fatalf("未批准前应继续要求配对：%d %+v", code, again)
	}
	if len(e.rt.prompts) != 0 {
		t.Fatalf("未批准不得触发 turn：%+v", e.rt.prompts)
	}
	// 用新码批准成功（每次未配对入站都会换新码）。
	code, ok := e.approve(again.Data["pairingCode"].(string))
	if code != http.StatusOK || ok.Data["status"] != "approved" {
		t.Fatalf("新码批准失败：%d %+v", code, ok)
	}
	// 旧码已失效。
	if code, _ := e.approve(real); code == http.StatusOK {
		t.Fatal("已批准后旧配对码不应再生效")
	}
}

func TestIMInboundAfterApproveDispatchesTurn(t *testing.T) {
	e := newIMTestEnv(t, normalizeIMConfig(IMConfig{}))
	e.pair("tg-user-9003")
	code, env := e.inbound("tg-user-9003", "msg-100", "帮我看看磁盘")
	if code != http.StatusOK {
		t.Fatalf("已配对发送者应 200，got %d %s", code, env.raw)
	}
	if env.Data["status"] != "accepted" {
		t.Fatalf("status = %v，want accepted", env.Data["status"])
	}
	if env.Data["runId"] == "" || env.Data["runId"] == nil {
		t.Fatalf("缺少 runId：%s", env.raw)
	}
	if len(e.rt.prompts) != 1 {
		t.Fatalf("应触发 1 次 turn，got %d", len(e.rt.prompts))
	}
	prompt := e.rt.prompts[0]
	if prompt.ChannelType != "telegram" {
		t.Fatalf("ChannelType = %q", prompt.ChannelType)
	}
	if !strings.Contains(prompt.Text, `<channel channel_type="telegram"`) {
		t.Fatalf("入站正文未按既有口径包 channel：%s", prompt.Text)
	}
	if !strings.Contains(prompt.Text, "帮我看看磁盘") {
		t.Fatalf("正文丢失：%s", prompt.Text)
	}
	for _, want := range []string{`senderId="tg-user-9003"`, `messageId="msg-100"`, `chatId="chat-tg-user-9003"`} {
		if !strings.Contains(prompt.Text, want) {
			t.Fatalf("入站正文缺少 %s：%s", want, prompt.Text)
		}
	}
	if prompt.SessionID != e.sid || prompt.UserID != e.user {
		t.Fatalf("prompt 归属错误：%+v", prompt)
	}
	// 审计：accepted 一条，且不含正文/原 sender id。
	code, audit := e.call(http.MethodGet, "/api/channel/im/audit?botId="+e.botID, nil)
	if code != http.StatusOK {
		t.Fatalf("审计查询失败：%d %s", code, audit.raw)
	}
	if !strings.Contains(audit.raw, `"accepted"`) {
		t.Fatalf("审计缺少 accepted：%s", audit.raw)
	}
	if strings.Contains(audit.raw, "帮我看看磁盘") || strings.Contains(audit.raw, "tg-user-9003") {
		t.Fatalf("审计泄漏正文或原 sender id：%s", audit.raw)
	}
}

func TestIMInboundDeduplicatesMessageID(t *testing.T) {
	e := newIMTestEnv(t, normalizeIMConfig(IMConfig{}))
	e.pair("tg-user-9004")
	code, first := e.inbound("tg-user-9004", "msg-dup", "只跑一次")
	if code != http.StatusOK {
		t.Fatalf("首条入站失败：%d %s", code, first.raw)
	}
	code, second := e.inbound("tg-user-9004", "msg-dup", "只跑一次")
	if code != http.StatusOK {
		t.Fatalf("重复入站应 200（幂等），got %d %s", code, second.raw)
	}
	if second.Data["status"] != "duplicate" {
		t.Fatalf("status = %v，want duplicate", second.Data["status"])
	}
	if second.Data["runId"] != first.Data["runId"] {
		t.Fatalf("重复入站应返回既有 runId：%v vs %v", second.Data["runId"], first.Data["runId"])
	}
	if len(e.rt.prompts) != 1 {
		t.Fatalf("重复 messageId 不得重复触发 turn，got %d", len(e.rt.prompts))
	}
}

func TestIMInboundRateLimitReturnsRetryAfter(t *testing.T) {
	// 配对请求也算同窗口的一条入站（防配对码刷取），故窗口配额 3 = 配对 1 + 正常 2。
	e := newIMTestEnv(t, normalizeIMConfig(IMConfig{RateLimit: 3, RateWindow: time.Minute}))
	e.pair("tg-user-9005")
	for i, id := range []string{"r-1", "r-2"} {
		if code, env := e.inbound("tg-user-9005", id, "第"+strconv.Itoa(i+1)+"条"); code != http.StatusOK {
			t.Fatalf("%s 应 200，got %d %s", id, code, env.raw)
		}
	}
	code, limited := e.inbound("tg-user-9005", "r-3", "第3条超过配额")
	if code != http.StatusTooManyRequests {
		t.Fatalf("超频应 429，got %d %s", code, limited.raw)
	}
	if limited.Code != "rate_limited" || limited.RetryAfterSec <= 0 {
		t.Fatalf("限流响应 = %s", limited.raw)
	}
	if len(e.rt.prompts) != 2 {
		t.Fatalf("超频条目不得触发 turn，prompts = %d", len(e.rt.prompts))
	}
	// 限流命中也要有审计。
	code, audit := e.call(http.MethodGet, "/api/channel/im/audit?botId="+e.botID+"&outcome=rate_limited", nil)
	if code != http.StatusOK || !strings.Contains(audit.raw, "rate_limited") {
		t.Fatalf("审计缺少 rate_limited：%d %s", code, audit.raw)
	}
}

func TestIMRevokedSenderIsBlocked(t *testing.T) {
	e := newIMTestEnv(t, normalizeIMConfig(IMConfig{}))
	e.pair("tg-user-9006")
	code, ok := e.call(http.MethodGet, "/api/channel/im/senders?botId="+e.botID, nil)
	if code != http.StatusOK || !strings.Contains(ok.raw, `"allowed"`) {
		t.Fatalf("配对后应为 allowed：%d %s", code, ok.raw)
	}
	if code, env := e.inbound("tg-user-9006", "msg-before-revoke", "先说一句"); code != http.StatusOK {
		t.Fatalf("撤销前正常入站应 200，got %d %s", code, env.raw)
	}
	code, rev := e.revoke("tg-user-9006")
	if code != http.StatusOK {
		t.Fatalf("撤销失败：%d %s", code, rev.raw)
	}
	code, blocked := e.inbound("tg-user-9006", "msg-after-revoke", "还能说话吗")
	if code != http.StatusForbidden {
		t.Fatalf("撤销后应 403，got %d %s", code, blocked.raw)
	}
	if blocked.Code != "blocked" {
		t.Fatalf("撤销后响应 code = %q，want blocked：%s", blocked.Code, blocked.raw)
	}
	if len(e.rt.prompts) != 1 {
		t.Fatalf("撤销后不得新增 turn（撤销前那条 1 次），prompts = %d", len(e.rt.prompts))
	}
}

func TestIMInboundRequiresSenderAndMessageID(t *testing.T) {
	e := newIMTestEnv(t, normalizeIMConfig(IMConfig{}))
	code, env := e.call(http.MethodPost, "/api/channel/im/inbound", map[string]any{
		"channel": "telegram", "botId": e.botID, "text": "没有 sender",
	})
	if code != http.StatusBadRequest || !strings.Contains(env.Message, "senderId") {
		t.Fatalf("缺 senderId 应 400：%d %s", code, env.raw)
	}
	code, env = e.call(http.MethodPost, "/api/channel/im/inbound", map[string]any{
		"channel": "telegram", "botId": e.botID, "senderId": "x", "text": "没有 messageId",
	})
	if code != http.StatusBadRequest || !strings.Contains(env.Message, "messageId") {
		t.Fatalf("缺 messageId 应 400：%d %s", code, env.raw)
	}
	// 别人的 bot 不可用。
	code, env = e.call(http.MethodPost, "/api/channel/im/inbound", map[string]any{
		"channel": "telegram", "botId": "not-mine", "senderId": "x", "messageId": "m", "text": "hi",
	})
	if code == http.StatusOK || code == http.StatusAccepted {
		t.Fatalf("非本人 bot 不得入站：%d %s", code, env.raw)
	}
}
