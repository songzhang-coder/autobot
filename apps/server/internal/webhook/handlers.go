package webhook

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"autoai/agent/internal/access"
	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/common/v2proto"

	"github.com/google/uuid"
)

// ingestPayload 是公共入口请求体：{event, text, meta?}。
type ingestPayload struct {
	Event string         `json:"event"`
	Text  string         `json:"text"`
	Meta  map[string]any `json:"meta,omitempty"`
}

// ingestResponse 是公共入口响应。
type ingestResponse struct {
	OK         bool   `json:"ok"`
	Duplicate  bool   `json:"duplicate"`
	Delivered  bool   `json:"delivered"`
	DeliveryID string `json:"deliveryId"`
	EventID    string `json:"eventId"`
	Status     string `json:"status"`
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	httpx.JSON(w, status, httpx.ErrorPayload(message))
}

// handleIngest 处理 POST /api/v2/webhooks/{botId}。
//
// 校验顺序：hook 存在 → 启用 → 时间戳 → 签名 → 限流 → 重放 → 幂等 → 下发。
// 任何一步失败都不下发、不写 deliveries；成功后才记录重放指纹。
func (m *Module) handleIngest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	botID := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/v2/webhooks/"))
	if botID == "" || strings.Contains(botID, "/") || len(botID) > 128 {
		writeJSONError(w, http.StatusNotFound, "未知的 webhook 地址")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, DefaultMaxBody+1))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "读取请求体失败")
		return
	}
	if len(body) > DefaultMaxBody {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "请求体超过 64 KiB 上限")
		return
	}

	hook, err := m.store.GetBotEventHook(r.Context(), botID)
	if errors.Is(err, errNotFound()) {
		writeJSONError(w, http.StatusNotFound, "该助手未启用 webhook")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "读取 webhook 配置失败")
		return
	}
	if !hook.Enabled {
		writeJSONError(w, http.StatusForbidden, "该助手的 webhook 已停用")
		return
	}
	secret, err := m.open(hook.SecretEnc, secretAAD(botID))
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "webhook 凭据不可用")
		return
	}

	tsText := strings.TrimSpace(r.Header.Get(HeaderTimestamp))
	ts, err := strconv.ParseInt(tsText, 10, 64)
	if tsText == "" || err != nil {
		writeJSONError(w, http.StatusUnauthorized, "缺少或非法 "+HeaderTimestamp)
		return
	}
	window := hook.WindowSec
	if window <= 0 {
		window = m.opts.WindowSec
	}
	now := m.now()
	if delta := now.Sub(time.Unix(ts, 0)); delta > time.Duration(window)*time.Second || delta < -time.Duration(window)*time.Second {
		writeJSONError(w, http.StatusUnauthorized, "时间戳超出允许窗口（±"+strconv.Itoa(window)+" 秒）")
		return
	}

	sig := r.Header.Get(HeaderSignature)
	if !verifySignature(secret, tsText, string(body), sig) {
		writeJSONError(w, http.StatusUnauthorized, "签名校验失败")
		return
	}

	if ok, retry := m.limit.Allow(botID, hook.RatePerMin, now); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds()+0.5)))
		writeJSONError(w, http.StatusTooManyRequests, "请求过于频繁（每 bot 每分钟上限）")
		return
	}

	fp := fingerprint(tsText, strings.ToLower(strings.TrimPrefix(strings.TrimSpace(sig), "sha256=")), string(body))
	recorded, err := m.store.RecordBotEventReplay(r.Context(), botID, fp, now)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "记录请求指纹失败")
		return
	}
	if !recorded {
		writeJSONError(w, http.StatusConflict, "检测到重放请求（同一签名的请求已处理）")
		return
	}

	var payload ingestPayload
	if err := json.Unmarshal(body, &payload); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	eventID := strings.TrimSpace(r.Header.Get(HeaderIdempotency))
	if eventID == "" {
		if v, ok := payload.Meta["eventId"].(string); ok {
			eventID = strings.TrimSpace(v)
		}
	}
	if eventID == "" {
		writeJSONError(w, http.StatusBadRequest, "缺少 "+HeaderIdempotency+"（幂等键）")
		return
	}
	if len(eventID) > 128 {
		writeJSONError(w, http.StatusBadRequest, "幂等键过长（上限 128 字符）")
		return
	}
	text := strings.TrimSpace(payload.Text)
	event := strings.TrimSpace(payload.Event)
	if event == "" {
		event = strings.TrimSpace(r.Header.Get(HeaderEventName))
	}
	if event == "" {
		event = "external"
	}
	if text == "" {
		text = "外部事件：" + event + "（eventId=" + eventID + "）"
	}

	delivery, inserted, err := m.store.InsertBotEventDelivery(r.Context(), store.BotEventDelivery{
		DeliveryID: botID + ":" + eventID,
		BotID:      botID,
		EventID:    eventID,
		Trigger:    store.BotEventTriggerEvent,
		Text:       text,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "记录事件失败")
		return
	}
	if !inserted {
		// 幂等键重复：不再下发，返回既有记录。
		httpx.JSON(w, http.StatusOK, ingestResponse{
			OK: true, Duplicate: true, Delivered: delivery.Status == store.BotEventDeliveryDelivered,
			DeliveryID: delivery.DeliveryID, EventID: delivery.EventID, Status: delivery.Status,
		})
		return
	}

	delivered, nodeID, sendErr := m.dispatch(r.Context(), delivery, event)
	status := store.BotEventDeliveryDelivered
	lastErr := ""
	if !delivered {
		status = store.BotEventDeliveryQueued
	}
	if sendErr != nil {
		lastErr = sendErr.Error()
	}
	if err := m.store.UpdateBotEventDelivery(r.Context(), delivery.DeliveryID, status, nodeID, lastErr, 1); err != nil && m.ctx != nil && m.ctx.Logger != nil {
		m.ctx.Logger.Warn("update event delivery failed", "botId", botID, "error", err)
	}
	httpx.JSON(w, http.StatusAccepted, ingestResponse{
		OK: true, Duplicate: false, Delivered: delivered,
		DeliveryID: delivery.DeliveryID, EventID: delivery.EventID, Status: status,
	})
}

// dispatch 把事件转成 turn.prompt{trigger:"event"} 发给该 bot 的归属节点。
// 节点离线/未分配时返回 delivered=false（delivery 保持 queued，可手动 flush）。
func (m *Module) dispatch(ctx context.Context, d store.BotEventDelivery, event string) (bool, string, error) {
	if m.hub == nil {
		return false, "", errors.New("node hub unavailable")
	}
	nodeID, err := m.store.BotOwnerNodeID(ctx, d.BotID)
	if err != nil || strings.TrimSpace(nodeID) == "" {
		return false, "", errors.New("bot has no assigned node")
	}
	frame, err := buildEventPromptFrame(nodeID, d, event)
	if err != nil {
		return false, nodeID, err
	}
	if err := m.hub.Send(nodeID, frame); err != nil {
		return false, nodeID, err
	}
	return true, nodeID, nil
}

func buildEventPromptFrame(nodeID string, d store.BotEventDelivery, event string) ([]byte, error) {
	env := &v2proto.Envelope{
		V:              v2proto.ProtocolVersion,
		Type:           v2proto.MsgTurnPrompt,
		ID:             "evt-" + uuid.NewString(),
		TS:             time.Now().UTC().Format(time.RFC3339),
		NodeID:         nodeID,
		BotID:          d.BotID,
		IdempotencyKey: d.EventID,
		Data: map[string]any{
			"botId":    d.BotID,
			"trigger":  store.BotEventTriggerEvent,
			"eventId":  d.EventID,
			"event":    event,
			"text":     d.Text,
			"prompt":   d.Text,
			"source":   "webhook",
			"delivery": d.DeliveryID,
		},
	}
	return v2proto.Encode(env)
}

// handleHooks 处理 POST /api/v2/webhook-hooks（创建或轮转凭据）。
func (m *Module) handleHooks(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	p, ok := access.PrincipalFrom(r.Context())
	if !ok || strings.TrimSpace(p.UserID) == "" {
		writeJSONError(w, http.StatusUnauthorized, "缺少登录态")
		return
	}
	var input struct {
		BotID      string `json:"botId"`
		WindowSec  int    `json:"windowSec"`
		RatePerMin int    `json:"ratePerMin"`
	}
	if err := httpx.DecodeJSON(r, &input); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	botID := strings.TrimSpace(input.BotID)
	if botID == "" {
		writeJSONError(w, http.StatusBadRequest, "botId 不能为空")
		return
	}
	if _, err := m.store.GetBot(r.Context(), p.UserID, botID); err != nil {
		writeJSONError(w, http.StatusNotFound, "助手不存在或不属于当前用户")
		return
	}
	secret, err := m.randomSecret()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "生成 webhook 密钥失败")
		return
	}
	enc, err := m.seal(secret, secretAAD(botID))
	if err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, "服务端未配置加密主密钥（AUTOBOT_SECRET_KEY），无法保存 webhook 凭据")
		return
	}
	hook, err := m.store.UpsertBotEventHook(r.Context(), p.UserID, botID, enc, input.WindowSec, input.RatePerMin)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "创建 webhook 凭据失败（窗口 30–3600 秒、限流 1–600 次/分）")
		return
	}
	// secret 只在创建/轮转响应里出现一次；后续 GET 只返回元信息。
	httpx.JSON(w, http.StatusCreated, map[string]any{
		"botId":      hook.BotID,
		"secret":     secret,
		"windowSec":  hook.WindowSec,
		"ratePerMin": hook.RatePerMin,
		"enabled":    hook.Enabled,
		"path":       "/api/v2/webhooks/" + hook.BotID,
		"signature":  "hex(HMAC-SHA256(secret, X-Autobot-Timestamp + \".\" + rawBody))",
	})
}

// handleHookItem 处理 GET / PATCH /api/v2/webhook-hooks/{botId}。
func (m *Module) handleHookItem(w http.ResponseWriter, r *http.Request) {
	p, ok := access.PrincipalFrom(r.Context())
	if !ok || strings.TrimSpace(p.UserID) == "" {
		writeJSONError(w, http.StatusUnauthorized, "缺少登录态")
		return
	}
	botID := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/v2/webhook-hooks/"))
	if botID == "" || strings.Contains(botID, "/") {
		writeJSONError(w, http.StatusNotFound, "未知的 webhook 凭据")
		return
	}
	switch r.Method {
	case http.MethodGet:
		hook, err := m.store.GetBotEventHook(r.Context(), botID)
		if errors.Is(err, errNotFound()) {
			writeJSONError(w, http.StatusNotFound, "该助手未启用 webhook")
			return
		}
		if err != nil || hook.OwnerUserID != p.UserID {
			writeJSONError(w, http.StatusNotFound, "该助手未启用 webhook")
			return
		}
		httpx.JSON(w, http.StatusOK, map[string]any{
			"botId":      hook.BotID,
			"windowSec":  hook.WindowSec,
			"ratePerMin": hook.RatePerMin,
			"enabled":    hook.Enabled,
			"createdAt":  hook.CreatedAt,
			"rotatedAt":  hook.RotatedAt,
			"path":       "/api/v2/webhooks/" + hook.BotID,
		})
	case http.MethodPatch:
		var input struct {
			Enabled *bool `json:"enabled"`
		}
		if err := httpx.DecodeJSON(r, &input); err != nil || input.Enabled == nil {
			writeJSONError(w, http.StatusBadRequest, "请求体需要 {\"enabled\": true|false}")
			return
		}
		hook, err := m.store.SetBotEventHookEnabled(r.Context(), p.UserID, botID, *input.Enabled)
		if errors.Is(err, errNotFound()) {
			writeJSONError(w, http.StatusNotFound, "该助手未启用 webhook")
			return
		}
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "更新 webhook 配置失败")
			return
		}
		httpx.JSON(w, http.StatusOK, map[string]any{"botId": hook.BotID, "enabled": hook.Enabled})
	default:
		w.Header().Set("Allow", http.MethodGet+", "+http.MethodPatch)
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 GET / PATCH")
	}
}

// handleFlush 处理 POST /api/v2/webhook-deliveries/flush：节点恢复在线后手动补发排队事件。
func (m *Module) handleFlush(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	p, ok := access.PrincipalFrom(r.Context())
	if !ok || strings.TrimSpace(p.UserID) == "" {
		writeJSONError(w, http.StatusUnauthorized, "缺少登录态")
		return
	}
	var input struct {
		BotID string `json:"botId"`
	}
	if err := httpx.DecodeJSON(r, &input); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	botID := strings.TrimSpace(input.BotID)
	if _, err := m.store.GetBot(r.Context(), p.UserID, botID); err != nil {
		writeJSONError(w, http.StatusNotFound, "助手不存在或不属于当前用户")
		return
	}
	pending, err := m.store.ListPendingBotEventDeliveries(r.Context(), botID, 50)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "读取待下发事件失败")
		return
	}
	delivered, failed := 0, 0
	for _, d := range pending {
		okDispatch, nodeID, sendErr := m.dispatch(r.Context(), d, "external")
		if okDispatch {
			delivered++
			_ = m.store.UpdateBotEventDelivery(r.Context(), d.DeliveryID, store.BotEventDeliveryDelivered, nodeID, "", d.Attempts+1)
			continue
		}
		failed++
		msg := "node offline"
		if sendErr != nil {
			msg = sendErr.Error()
		}
		_ = m.store.UpdateBotEventDelivery(r.Context(), d.DeliveryID, store.BotEventDeliveryQueued, nodeID, msg, d.Attempts+1)
	}
	httpx.JSON(w, http.StatusOK, map[string]any{"botId": botID, "pending": len(pending), "delivered": delivered, "stillQueued": failed})
}

// handleWakeControls 处理 POST /api/v2/wake-controls：
// pause/resume 下发 `wake.control`（runtime 本地暂停/恢复调度），rerun 重发排队事件。
func (m *Module) handleWakeControls(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSONError(w, http.StatusMethodNotAllowed, "只支持 POST")
		return
	}
	p, ok := access.PrincipalFrom(r.Context())
	if !ok || strings.TrimSpace(p.UserID) == "" {
		writeJSONError(w, http.StatusUnauthorized, "缺少登录态")
		return
	}
	var input struct {
		BotID   string `json:"botId"`
		Action  string `json:"action"`
		RunID   string `json:"runId"`
		EventID string `json:"eventId"`
		WakeID  string `json:"wakeId"`
		Reason  string `json:"reason"`
	}
	if err := httpx.DecodeJSON(r, &input); err != nil {
		writeJSONError(w, http.StatusBadRequest, "请求体不是合法 JSON")
		return
	}
	botID := strings.TrimSpace(input.BotID)
	if _, err := m.store.GetBot(r.Context(), p.UserID, botID); err != nil {
		writeJSONError(w, http.StatusNotFound, "助手不存在或不属于当前用户")
		return
	}
	nodeID, err := m.store.BotOwnerNodeID(r.Context(), botID)
	if err != nil || strings.TrimSpace(nodeID) == "" {
		writeJSONError(w, http.StatusServiceUnavailable, "该助手未分配到在线节点")
		return
	}
	switch strings.TrimSpace(input.Action) {
	case "pause", "resume":
		frame, err := buildWakeControlFrame(nodeID, botID, strings.TrimSpace(input.Action), input.Reason)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "构造暂停/恢复帧失败")
			return
		}
		if err := m.hub.Send(nodeID, frame); err != nil {
			writeJSONError(w, http.StatusServiceUnavailable, "节点不在线，无法暂停/恢复")
			return
		}
		httpx.JSON(w, http.StatusOK, map[string]any{
			"ok": true, "action": strings.TrimSpace(input.Action), "botId": botID,
		})
	case "rerun":
		// R11：带 wakeId 时按任务历史里的 run 重跑（下发 wake.control{action:"rerun",wakeId}）；
		// 不带 wakeId 保持 R10 行为：重发排队中的事件投递。
		if wakeID := strings.TrimSpace(input.WakeID); wakeID != "" {
			frame, err := buildWakeRerunFrame(nodeID, botID, wakeID, input.Reason)
			if err != nil {
				writeJSONError(w, http.StatusInternalServerError, "构造重跑帧失败")
				return
			}
			if err := m.hub.Send(nodeID, frame); err != nil {
				writeJSONError(w, http.StatusServiceUnavailable, "节点不在线，无法重跑")
				return
			}
			httpx.JSON(w, http.StatusOK, map[string]any{"ok": true, "action": "rerun", "botId": botID, "wakeId": wakeID})
			return
		}
		eventID := strings.TrimSpace(input.EventID)
		pending, err := m.store.ListPendingBotEventDeliveries(r.Context(), botID, 50)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, "读取事件失败")
			return
		}
		var target *store.BotEventDelivery
		for i := range pending {
			if eventID == "" || pending[i].EventID == eventID {
				target = &pending[i]
				break
			}
		}
		if target == nil {
			// 已下发的事件不在 pending 里：按幂等键重发需要事件正文，这里要求显式 eventId + 正文。
			writeJSONError(w, http.StatusNotFound, "找不到可重跑的排队事件（已下发事件请用 CLI 本地重跑）")
			return
		}
		okDispatch, node, sendErr := m.dispatch(r.Context(), *target, "rerun")
		if !okDispatch {
			msg := "node offline"
			if sendErr != nil {
				msg = sendErr.Error()
			}
			writeJSONError(w, http.StatusServiceUnavailable, "重跑下发失败："+msg)
			return
		}
		_ = m.store.UpdateBotEventDelivery(r.Context(), target.DeliveryID, store.BotEventDeliveryDelivered, node, "", target.Attempts+1)
		httpx.JSON(w, http.StatusOK, map[string]any{"ok": true, "action": "rerun", "eventId": target.EventID, "nodeId": node})
	default:
		writeJSONError(w, http.StatusBadRequest, "action 只支持 pause / resume / rerun")
	}
}

func buildTurnCancelFrame(nodeID, botID, runID, reason string) ([]byte, error) {
	if strings.TrimSpace(reason) == "" {
		reason = "paused by user"
	}
	env := &v2proto.Envelope{
		V:      v2proto.ProtocolVersion,
		Type:   v2proto.MsgTurnCancel,
		ID:     "ctl-" + uuid.NewString(),
		TS:     time.Now().UTC().Format(time.RFC3339),
		NodeID: nodeID,
		BotID:  botID,
		Data: map[string]any{
			"botId":  botID,
			"runId":  runID,
			"reason": reason,
		},
	}
	return v2proto.Encode(env)
}

// buildWakeControlFrame 构造 `wake.control`（pause/resume）帧，供 runtime 本地暂停/恢复调度。
func buildWakeControlFrame(nodeID, botID, action, reason string) ([]byte, error) {
	env := &v2proto.Envelope{
		V:      v2proto.ProtocolVersion,
		Type:   v2proto.MsgWakeControl,
		ID:     "ctl-" + uuid.NewString(),
		TS:     time.Now().UTC().Format(time.RFC3339),
		NodeID: nodeID,
		BotID:  botID,
		Data: map[string]any{
			"botId":  botID,
			"action": action,
			"reason": strings.TrimSpace(reason),
		},
	}
	return v2proto.Encode(env)
}

// buildWakeRerunFrame 构造 R11 `wake.control`（按 wakeId 重跑）帧：runtime 把原 run 的 trigger_text 入队。
func buildWakeRerunFrame(nodeID, botID, wakeID, reason string) ([]byte, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "用户按任务历史重跑"
	}
	env := &v2proto.Envelope{
		V:      v2proto.ProtocolVersion,
		Type:   v2proto.MsgWakeControl,
		ID:     "ctl-" + uuid.NewString(),
		TS:     time.Now().UTC().Format(time.RFC3339),
		NodeID: nodeID,
		BotID:  botID,
		Data: map[string]any{
			"botId":  botID,
			"action": "rerun",
			"wakeId": wakeID,
			"reason": reason,
		},
	}
	return v2proto.Encode(env)
}

// errNotFound 归一化 store 的「未找到」错误（sql.ErrNoRows）。
func errNotFound() error { return sql.ErrNoRows }
