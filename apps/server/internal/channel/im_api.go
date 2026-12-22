package channel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"autoai/agent/internal/access"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/kernel"
)

// 第一方 IM 通道（Telegram / 企微 / mock）的网关侧入口。
//
// 与既有 `POST /api/channel/ingress` 的分工：
//   - `/api/channel/ingress` 保持原语义（插件安装门 + 用户 UI 通道豁免），本批不改；
//   - `/api/channel/im/inbound` 是**带信任链**的 IM 专用入口：调用方必须是 Web/Runner 身份、
//     bot 属于该用户、发送者已经 owner 批准（`status=allowed`），否则只回配对码。
//     授权由「owner 逐 sender 配对」承担，因此不再要求插件安装门（插件安装 ≠ 允许陌生人对话）。
//
// 回复仍走既有 `channel.reply`（插件 WS 绑定），本模块只负责入站信任链与派发。

// imInboundBody 是 IM 入站请求体（插件从 Telegram update 映射而来）。
type imInboundBody struct {
	Channel   string `json:"channel"`   // telegram | wecom | mock-im ...
	BotID     string `json:"botId"`     // 必填：助手 id（决定白名单与审计归属）
	SessionID string `json:"sessionId"` // 可选：指定会话；空则用助手绑定的会话
	SenderID  string `json:"senderId"`  // 必填：外部发送者 id（只落哈希）
	MessageID string `json:"messageId"` // 必填：外部消息 id（幂等键）
	ChatID    string `json:"chatId"`    // 可选：回复目标
	Label     string `json:"label"`     // 可选：展示名（用户自己填，不含外部 id）
	Text      string `json:"text"`      // 必填：正文
}

// writeIMError 写出带机器可读 code 的错误（插件据此决定「发配对提示 / 等一会儿 / 放弃」）。
func writeIMError(w http.ResponseWriter, status int, code, message string, extra map[string]any) {
	payload := map[string]any{"error": true, "code": code, "message": message}
	for k, v := range extra {
		payload[k] = v
	}
	httpx.JSON(w, status, payload)
}

// imAudit 追加一条 IM 信任链审计（失败只记日志，不影响主流程）。
func (m *IngressModule) imAudit(ctx context.Context, channel, botID, senderHash, messageHash, outcome, detail string) {
	if m == nil || m.ctx == nil || m.ctx.Store == nil {
		return
	}
	channel = strings.TrimSpace(channel)
	if channel == "" {
		// 审批接口按 botId+code 定位发送者，失败时拿不到原 channel；统一记 im，避免审计丢失。
		channel = "im"
	}
	_ = m.ctx.Store.InsertIMChannelAudit(ctx, store.IMChannelAudit{
		Channel: channel, BotID: botID, SenderHash: senderHash,
		MessageHash: messageHash, Outcome: outcome, Detail: detail,
	})
}

// requireIMBot 校验 botId 必填且属于当前用户。
func (m *IngressModule) requireIMBot(w http.ResponseWriter, r *http.Request, user, botID string) (store.Bot, bool) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		writeIMError(w, http.StatusBadRequest, "bot_required", "botId 是必填（IM 插件必须指明助手）", nil)
		return store.Bot{}, false
	}
	bot, err := m.ctx.Store.GetBot(r.Context(), user, botID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeIMError(w, http.StatusNotFound, "bot_not_found", "助手不存在或不属于当前用户", nil)
			return store.Bot{}, false
		}
		httpx.Error(w, http.StatusInternalServerError, err)
		return store.Bot{}, false
	}
	return bot, true
}

// handleIMInbound 处理 POST /api/channel/im/inbound（Web/Runner 身份）。
func (m *IngressModule) handleIMInbound(w http.ResponseWriter, r *http.Request) {
	p, ok := access.Require(m.ctx, w, r, access.Web, access.Runner)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持"))
		return
	}
	var body imInboundBody
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.Error(w, http.StatusBadRequest, errors.New("请求体不是合法 JSON"))
		return
	}
	channel := strings.TrimSpace(body.Channel)
	body.SenderID = strings.TrimSpace(body.SenderID)
	body.MessageID = strings.TrimSpace(body.MessageID)
	if channel == "" {
		writeIMError(w, http.StatusBadRequest, "channel_required", "channel 是必填", nil)
		return
	}
	if body.SenderID == "" {
		writeIMError(w, http.StatusBadRequest, "sender_required", "senderId 是必填（用于配对/白名单）", nil)
		return
	}
	if body.MessageID == "" {
		writeIMError(w, http.StatusBadRequest, "message_required", "messageId 是必填（用于幂等去重）", nil)
		return
	}
	if strings.TrimSpace(body.Text) == "" {
		writeIMError(w, http.StatusBadRequest, "text_required", "text 是必填", nil)
		return
	}
	if utf8.RuneCountInString(body.SenderID) > imMaxIDRunes || utf8.RuneCountInString(body.MessageID) > imMaxIDRunes {
		writeIMError(w, http.StatusBadRequest, "id_too_long", fmt.Sprintf("senderId/messageId 不得超过 %d 个字符", imMaxIDRunes), nil)
		return
	}
	if utf8.RuneCountInString(body.Text) > imMaxTextRunes {
		writeIMError(w, http.StatusRequestEntityTooLarge, "text_too_long", fmt.Sprintf("单条消息不得超过 %d 个字符", imMaxTextRunes), nil)
		return
	}
	bot, ok := m.requireIMBot(w, r, p.UserID, body.BotID)
	if !ok {
		return
	}
	ctx := r.Context()
	senderHash := imSenderHash(channel, body.SenderID)
	messageHash := imMessageHash(channel, bot.ID, body.MessageID)
	cfg := m.imConfig()

	// 1) 幂等：同一 (channel, bot, messageId) 只触发一次 turn。
	msg, inserted, err := m.ctx.Store.InsertIMChannelMessageIfAbsent(ctx, channel, bot.ID, body.MessageID, senderHash)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !inserted && msg.Status != "rate_limited" && msg.Status != "failed" {
		m.imAudit(ctx, channel, bot.ID, senderHash, messageHash, "duplicate", "dedupe")
		httpx.Success(w, map[string]any{"status": "duplicate", "runId": msg.RunID, "senderHash": senderHash})
		return
	}

	// 2) 限流：按 (bot, sender) 滑窗；超频不改发送者状态，只回 retryAfterSec。
	if allow, retry := m.imLimiterFor(cfg).allow(imRateKey(bot.ID, senderHash), time.Now()); !allow {
		sec := int(math.Ceil(retry.Seconds()))
		if sec < 1 {
			sec = 1
		}
		_ = m.ctx.Store.SetIMChannelMessageState(ctx, channel, bot.ID, body.MessageID, "rate_limited", "")
		m.imAudit(ctx, channel, bot.ID, senderHash, messageHash, "rate_limited",
			fmt.Sprintf("limit=%d/%s", cfg.RateLimit, cfg.RateWindow))
		writeIMError(w, http.StatusTooManyRequests, "rate_limited",
			fmt.Sprintf("发送过于频繁，请 %d 秒后再试", sec), map[string]any{"retryAfterSec": sec})
		return
	}

	// 3) 发送者状态：白名单放行；未知/待批返回配对码；已撤销 403。
	sender, err := m.ctx.Store.EnsureIMChannelSender(ctx, channel, bot.ID, senderHash, body.Label)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	switch sender.Status {
	case "allowed":
		// 继续派发。
	case "blocked":
		_ = m.ctx.Store.SetIMChannelMessageState(ctx, channel, bot.ID, body.MessageID, "failed", "")
		m.imAudit(ctx, channel, bot.ID, senderHash, messageHash, "blocked", "revoked")
		writeIMError(w, http.StatusForbidden, "blocked", "该发送者已被移除白名单，请联系助手 owner 重新配对", nil)
		return
	default:
		code, err := newIMPairingCode()
		if err != nil {
			httpx.Error(w, http.StatusInternalServerError, errors.New("生成配对码失败"))
			return
		}
		expiresAt := time.Now().Add(cfg.PairingTTL)
		if _, err := m.ctx.Store.SetIMChannelSenderPairing(ctx, channel, bot.ID, senderHash, imPairingHash(code), expiresAt); err != nil {
			httpx.Error(w, http.StatusInternalServerError, err)
			return
		}
		_ = m.ctx.Store.SetIMChannelMessageState(ctx, channel, bot.ID, body.MessageID, "failed", "")
		m.imAudit(ctx, channel, bot.ID, senderHash, messageHash, "pairing_required", "code_issued")
		httpx.JSON(w, http.StatusAccepted, map[string]any{
			"ok": true,
			"data": map[string]any{
				"status":       "pairing_required",
				"pairingCode":  code,
				"expiresInSec": int(cfg.PairingTTL.Seconds()),
				"senderHash":   senderHash,
				"hint":         "请把配对码转告助手 owner，由 owner 在网页「通道」设置里批准一次；批准后即可正常对话。",
			},
		})
		return
	}

	// 4) 派发：走既有 relay / 本地 EnqueuePrompt（channel 包内共用 resolveIngressSession 等）。
	runID, sessionID, err := m.dispatchIMIngress(ctx, p, bot.ID, channel, body)
	if err != nil {
		_ = m.ctx.Store.SetIMChannelMessageState(ctx, channel, bot.ID, body.MessageID, "failed", "")
		m.imAudit(ctx, channel, bot.ID, senderHash, messageHash, "failed", "dispatch")
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if err := m.ctx.Store.SetIMChannelMessageState(ctx, channel, bot.ID, body.MessageID, "dispatched", runID); err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	m.imAudit(ctx, channel, bot.ID, senderHash, messageHash, "accepted", "dispatched")
	httpx.Success(w, map[string]any{
		"status":     "accepted",
		"runId":      runID,
		"sessionId":  sessionID,
		"senderHash": senderHash,
	})
}

// dispatchIMIngress 把已通过信任链的 IM 入站派发成一轮 turn。
//
// 与 IngressModule.ingest 的差别只有一处：不调用 allowIngress（插件安装门），
// 授权由 IM 信任链（owner 逐 sender 配对）承担；其余（会话解析、relay、包裹、入队）完全复用既有口径。
func (m *IngressModule) dispatchIMIngress(ctx context.Context, p access.Principal, botID, channel string, body imInboundBody) (string, string, error) {
	sessionID, err := m.resolveIngressSession(ctx, p, strings.TrimSpace(body.SessionID), botID)
	if err != nil {
		return "", "", err
	}
	attrs := map[string]string{"senderId": body.SenderID, "messageId": body.MessageID}
	if chat := strings.TrimSpace(body.ChatID); chat != "" {
		attrs["chatId"] = chat
	}
	text := wrapInbound(channel, body.Text, attrs)
	if relayed, runID, err := m.relayIngress(ctx, p.UserID, sessionID, channel, text, attrs); relayed {
		return runID, sessionID, err
	}
	if mgr, ok := m.ctx.Runtime.(*Manager); ok && !mgr.botEternalEligible(ctx, p.UserID, sessionID) {
		_ = mgr.runLifecycle(ctx, p.UserID, sessionID, kernel.EventSessionUserMessage, map[string]any{"text": text}, false)
	}
	runID, err := m.ctx.Runtime.EnqueuePrompt(ctx, app.PromptEnqueueRequest{
		UserID:      p.UserID,
		SessionID:   sessionID,
		ChannelType: channel,
		Text:        text,
		Meta:        map[string]any{"channel": channel},
	})
	if err != nil {
		return "", "", err
	}
	return runID, sessionID, nil
}

// handleIMSenders 处理 GET /api/channel/im/senders?botId=&status=&limit=（Web，owner only）。
func (m *IngressModule) handleIMSenders(w http.ResponseWriter, r *http.Request) {
	p, ok := access.Require(m.ctx, w, r, access.Web)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持"))
		return
	}
	q := r.URL.Query()
	bot, ok := m.requireIMBot(w, r, p.UserID, q.Get("botId"))
	if !ok {
		return
	}
	limit, err := imQueryInt(q.Get("limit"), 50, 200)
	if err != nil {
		writeIMError(w, http.StatusBadRequest, "bad_limit", "limit 必须是整数", nil)
		return
	}
	items, err := m.ctx.Store.ListIMChannelSenders(r.Context(), bot.ID, q.Get("status"), limit)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]map[string]any, 0, len(items))
	for _, s := range items {
		item := map[string]any{
			"senderHash":   s.SenderHash,
			"channel":      s.Channel,
			"status":       s.Status,
			"label":        s.Label,
			"createdAt":    s.CreatedAt,
			"lastSeenAt":   s.LastSeenAt,
			"pairingState": "none",
		}
		if s.PairingCodeActive {
			item["pairingState"] = "active"
			item["pairingExpiresAt"] = s.PairingExpiresAt
		}
		if !s.ApprovedAt.IsZero() {
			item["approvedAt"] = s.ApprovedAt
		}
		out = append(out, item)
	}
	httpx.Success(w, map[string]any{"items": out})
}

// handleIMPairingApprove 处理 POST /api/channel/im/pairing/approve {botId, code}（Web，owner only）。
func (m *IngressModule) handleIMPairingApprove(w http.ResponseWriter, r *http.Request) {
	p, ok := access.Require(m.ctx, w, r, access.Web)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持"))
		return
	}
	var body struct {
		BotID string `json:"botId"`
		Code  string `json:"code"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.Error(w, http.StatusBadRequest, errors.New("请求体不是合法 JSON"))
		return
	}
	bot, ok := m.requireIMBot(w, r, p.UserID, body.BotID)
	if !ok {
		return
	}
	code := imNormalizePairingCode(body.Code)
	if code == "" {
		writeIMError(w, http.StatusBadRequest, "code_required", "配对码是必填", nil)
		return
	}
	sender, err := m.ctx.Store.ApproveIMChannelSender(r.Context(), bot.ID, imPairingHash(code))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			_ = m.ctx.Store.BumpIMChannelPairingAttempts(r.Context(), bot.ID)
			m.imAudit(r.Context(), "", bot.ID, "", "", "pairing_denied", "bad_or_expired_code")
			writeIMError(w, http.StatusNotFound, "pairing_not_found", "配对码不存在或已过期（每来一条未配对消息都会换发新码）", nil)
			return
		}
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	m.imAudit(r.Context(), sender.Channel, bot.ID, sender.SenderHash, "", "pairing_approved", "owner_approved")
	httpx.Success(w, map[string]any{
		"status":     "approved",
		"senderHash": sender.SenderHash,
		"channel":    sender.Channel,
		"approvedAt": sender.ApprovedAt,
	})
}

// handleIMPairingRevoke 处理 POST /api/channel/im/pairing/revoke {botId, senderId|senderHash}（Web，owner only）。
func (m *IngressModule) handleIMPairingRevoke(w http.ResponseWriter, r *http.Request) {
	p, ok := access.Require(m.ctx, w, r, access.Web)
	if !ok {
		return
	}
	if r.Method != http.MethodPost {
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持"))
		return
	}
	var body struct {
		BotID      string `json:"botId"`
		Channel    string `json:"channel"`
		SenderID   string `json:"senderId"`
		SenderHash string `json:"senderHash"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.Error(w, http.StatusBadRequest, errors.New("请求体不是合法 JSON"))
		return
	}
	bot, ok := m.requireIMBot(w, r, p.UserID, body.BotID)
	if !ok {
		return
	}
	channel := strings.TrimSpace(body.Channel)
	if channel == "" {
		channel = "telegram"
	}
	senderHash := strings.TrimSpace(body.SenderHash)
	if senderHash == "" {
		senderHash = imSenderHash(channel, body.SenderID)
	}
	if senderHash == "" || len(senderHash) != imHashHexLen {
		writeIMError(w, http.StatusBadRequest, "sender_required", "senderId 或 senderHash 是必填", nil)
		return
	}
	hit, err := m.ctx.Store.RevokeIMChannelSender(r.Context(), channel, bot.ID, senderHash)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	if !hit {
		writeIMError(w, http.StatusNotFound, "sender_not_found", "该发送者不在白名单里", nil)
		return
	}
	m.imAudit(r.Context(), channel, bot.ID, senderHash, "", "pairing_revoked", "owner_revoked")
	httpx.Success(w, map[string]any{"status": "blocked", "senderHash": senderHash, "channel": channel})
}

// handleIMAudit 处理 GET /api/channel/im/audit?botId=&outcome=&limit=&beforeId=（Web，owner only）。
func (m *IngressModule) handleIMAudit(w http.ResponseWriter, r *http.Request) {
	p, ok := access.Require(m.ctx, w, r, access.Web)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持"))
		return
	}
	q := r.URL.Query()
	bot, ok := m.requireIMBot(w, r, p.UserID, q.Get("botId"))
	if !ok {
		return
	}
	limit, err := imQueryInt(q.Get("limit"), 50, 200)
	if err != nil {
		writeIMError(w, http.StatusBadRequest, "bad_limit", "limit 必须是整数", nil)
		return
	}
	beforeID, err := imQueryInt64(q.Get("beforeId"))
	if err != nil {
		writeIMError(w, http.StatusBadRequest, "bad_before_id", "beforeId 必须是整数", nil)
		return
	}
	rows, next, err := m.ctx.Store.ListIMChannelAudit(r.Context(), bot.ID, q.Get("outcome"), beforeID, limit)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	items := make([]map[string]any, 0, len(rows))
	for _, a := range rows {
		items = append(items, map[string]any{
			"id":          a.ID,
			"channel":     a.Channel,
			"botId":       a.BotID,
			"senderHash":  a.SenderHash,
			"messageHash": a.MessageHash,
			"outcome":     a.Outcome,
			"detail":      a.Detail,
			"createdAt":   a.CreatedAt,
		})
	}
	httpx.Success(w, map[string]any{"items": items, "nextBeforeId": next})
}

func imQueryInt(raw string, def, max int) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, err
	}
	if n > max {
		return max, nil
	}
	if n < 1 {
		return 1, nil
	}
	return n, nil
}

func imQueryInt64(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, err
	}
	if n < 0 {
		return 0, nil
	}
	return n, nil
}
