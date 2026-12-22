package nodes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/common/v2proto"

	"github.com/google/uuid"
)

const (
	maxTurnPromptBytes = 64 * 1024
	turnEventKindDelta = "delta"
	turnEventKindTerm  = "terminal"
	turnEventKindSnap  = "snapshot"
)

// errTurnEventInvalid 表示 turn.event 字段缺失或非法（调用方记录审计并拒绝）。
var errTurnEventInvalid = errors.New("invalid turn.event")

// turnEventFields 是 turn.event.data 中参与校验/幂等的字段（不含正文）。
type turnEventFields struct {
	EventID   string
	RunID     string
	Seq       int
	Kind      string
	Type      string
	BotID     string
	SessionID string
	PromptKey string
	// Data 是 turn.event.data.data（事件正文），用于持久化/回放；审计不写正文。
	Data map[string]any
}

// parseTurnEventData 校验 turn.event.data：`{eventId, runId, seq, kind, type, data}`。
func parseTurnEventData(data map[string]any, botID, sessionID, promptKey string) (turnEventFields, error) {
	eventID, _ := data["eventId"].(string)
	eventID = strings.TrimSpace(eventID)
	runID, _ := data["runId"].(string)
	runID = strings.TrimSpace(runID)
	kind, _ := data["kind"].(string)
	typ, _ := data["type"].(string)
	seq, ok := numberToInt(data["seq"])
	if eventID == "" || runID == "" || typ == "" || !ok || seq < 1 {
		return turnEventFields{}, errTurnEventInvalid
	}
	switch kind {
	case turnEventKindSnap, turnEventKindDelta, turnEventKindTerm:
	default:
		return turnEventFields{}, errTurnEventInvalid
	}
	// terminal 事件可以把 prompt 的幂等键放在 data.data.promptIdempotencyKey（sync.push 路径）。
	var eventData map[string]any
	if inner, ok := data["data"].(map[string]any); ok {
		eventData = inner
		if key, ok := inner["promptIdempotencyKey"].(string); ok && strings.TrimSpace(key) != "" {
			promptKey = strings.TrimSpace(key)
		}
	}
	return turnEventFields{
		EventID:   eventID,
		RunID:     runID,
		Seq:       seq,
		Kind:      kind,
		Type:      typ,
		BotID:     botID,
		SessionID: sessionID,
		PromptKey: promptKey,
		Data:      eventData,
	}, nil
}

// recordTurnEvent 记录一条 turn.event：DB 幂等（跨重启）/seq 单调/审计；
// terminal 带 prompt 幂等键时把对应 node_outbox 行标记 acked。
func (m *Module) recordTurnEvent(ctx context.Context, nodeID string, f turnEventFields) error {
	if nodeID == "" || f.EventID == "" {
		return errTurnEventInvalid
	}
	out, err := m.ingestTurnEvent(ctx, nodeID, f, f.Data)
	if err != nil {
		return err
	}
	owner := m.nodeOwner(ctx, nodeID)
	switch {
	case out.Duplicate:
		m.recordAudit(ctx, nodeID, owner, "turn.event.duplicate", map[string]any{
			"eventId": f.EventID, "runId": f.RunID, "seq": f.Seq,
		})
		return nil
	case out.OutOfOrder:
		m.recordAudit(ctx, nodeID, owner, "turn.event.rejected", map[string]any{
			"eventId": f.EventID, "runId": f.RunID, "seq": f.Seq, "reason": "seq_out_of_order",
		})
		return fmt.Errorf("turn.event seq not monotonic: run=%s seq=%d", f.RunID, f.Seq)
	}
	detail := map[string]any{
		"eventId": f.EventID, "runId": f.RunID, "seq": f.Seq,
		"kind": f.Kind, "type": f.Type,
	}
	if f.BotID != "" {
		detail["botId"] = f.BotID
	}
	if out.SessionID != "" && out.SessionID != "-" {
		detail["sessionId"] = out.SessionID
	}
	m.recordAudit(ctx, nodeID, owner, "turn.event", detail)
	if f.Kind == turnEventKindTerm && f.PromptKey != "" {
		if n := m.ackNodeOutboxByKey(ctx, nodeID, f.PromptKey); n > 0 {
			m.recordAudit(ctx, nodeID, owner, "turn.prompt.ack", map[string]any{
				"idempotencyKey": f.PromptKey, "acked": n,
			})
		}
	}
	return nil
}

// handleTurnEventFrame 处理运行时直接发来的 turn.event 帧。
func (m *Module) handleTurnEventFrame(ctx context.Context, nodeID string, env *v2proto.Envelope) error {
	promptKey := strings.TrimSpace(env.IdempotencyKey)
	botID := strings.TrimSpace(env.BotID)
	if botID == "" {
		botID, _ = env.Data["botId"].(string)
	}
	sessionID := strings.TrimSpace(env.SessionID)
	if sessionID == "" {
		sessionID, _ = env.Data["sessionId"].(string)
	}
	f, err := parseTurnEventData(env.Data, botID, sessionID, promptKey)
	if err != nil {
		return err
	}
	if f.BotID == "" {
		f.BotID = botID
	}
	return m.recordTurnEvent(ctx, nodeID, f)
}

// handlePermissionResponse 记录人工/本地权限答复（M4 之前只审计，不转发给浏览器）。
func (m *Module) handlePermissionResponse(ctx context.Context, nodeID string, env *v2proto.Envelope) {
	requestID, _ := env.Data["requestId"].(string)
	decision, _ := env.Data["decision"].(string)
	m.recordAudit(ctx, nodeID, m.nodeOwner(ctx, nodeID), "permission.response", map[string]any{
		"requestId": strings.TrimSpace(requestID),
		"decision":  strings.TrimSpace(decision),
	})
}

// handlePermissionRequest 记录 runtime 发来的权限请求（M4 由浏览器答复，M3 先审计）。
func (m *Module) handlePermissionRequest(ctx context.Context, nodeID string, env *v2proto.Envelope) {
	requestID, _ := env.Data["requestId"].(string)
	tool, _ := env.Data["tool"].(string)
	m.recordAudit(ctx, nodeID, m.nodeOwner(ctx, nodeID), "permission.request", map[string]any{
		"requestId": strings.TrimSpace(requestID),
		"tool":      strings.TrimSpace(tool),
	})
}

// PromptNodeResult 是调试端点 /prompt 的返回（只含幂等键与投递状态）。
type PromptNodeResult struct {
	IdempotencyKey string `json:"idempotencyKey"`
	Queued         bool   `json:"queued"`
	Duplicate      bool   `json:"duplicate,omitempty"`
}

// PromptNodeBot 触发一轮在线 turn.prompt：先按幂等键占位 node_outbox，
// 在线直发成功标 delivered，离线/失败保持 pending 等重连补发；重复幂等键直接返回 duplicate。
func (m *Module) PromptNodeBot(ctx context.Context, nodeID, botID, sessionID, text, idempotencyKey string) (PromptNodeResult, error) {
	sessionID = strings.TrimSpace(sessionID)
	nodeID = strings.TrimSpace(nodeID)
	botID = strings.TrimSpace(botID)
	var ownerNode string
	err := m.store.db.QueryRowContext(ctx, `
		SELECT COALESCE(owner_node_id, '') FROM bots WHERE id = $1`, botID).Scan(&ownerNode)
	if errors.Is(err, sql.ErrNoRows) {
		return PromptNodeResult{}, ErrBotNotFound
	}
	if err != nil {
		return PromptNodeResult{}, err
	}
	if nodeID == "" || strings.TrimSpace(ownerNode) != nodeID {
		return PromptNodeResult{}, app.ErrV2NotAssigned
	}
	key := strings.TrimSpace(idempotencyKey)
	if key == "" {
		sess := sessionID
		if sess == "" {
			sess = "-"
		}
		key = fmt.Sprintf("%s:%s:%s", botID, sess, uuid.NewString())
	}
	if err := m.ensureV2Session(ctx, nodeID, botID, sessionID, text); err != nil {
		return PromptNodeResult{}, err
	}
	// runId 由网关生成并随 turn.prompt 下发：浏览器 abort 只知道会话，网关据此精确发 turn.cancel。
	// 与 outbox 同一行持久化，重投/重试 runId 不变；runtime 未收到该字段时仍自行生成。
	runID := "gw-" + uuid.NewString()
	data := map[string]any{
		"botId":          botID,
		"runId":          runID,
		"text":           text,
		"trigger":        "web",
		"idempotencyKey": key,
	}
	if sessionID != "" {
		data["sessionId"] = sessionID
	}
	outboxID, inserted, err := m.queueTurnPrompt(ctx, nodeID, botID, key, data)
	if err != nil {
		return PromptNodeResult{}, err
	}
	res := PromptNodeResult{IdempotencyKey: key}
	if !inserted {
		res.Duplicate = true
		// 已存在行：若此前未送达且节点现在在线，尝试立即补发一次。
		if m.hub != nil && m.hub.Online(nodeID) {
			if _, ferr := m.FlushTurnOutbox(ctx, nodeID); ferr == nil {
				_ = outboxID
			}
		}
		return res, nil
	}
	owner := m.nodeOwner(ctx, nodeID)
	if m.hub != nil && m.hub.Online(nodeID) {
		env := newEnvelope(v2proto.MsgTurnPrompt, nodeID, botID, data)
		env.SessionID = sessionID
		env.IdempotencyKey = key
		if raw, encErr := encodeEnvelope(env); encErr == nil {
			if sendErr := m.hub.Send(nodeID, raw); sendErr == nil {
				m.markTurnPromptDelivered(ctx, outboxID)
				m.recordAudit(ctx, nodeID, owner, "turn.prompt", map[string]any{
					"botId": botID, "sessionId": sessionID, "idempotencyKey": key, "runId": runID, "mode": "online",
				})
				return res, nil
			}
		}
	}
	res.Queued = true
	m.recordAudit(ctx, nodeID, owner, "turn.prompt", map[string]any{
		"botId": botID, "sessionId": sessionID, "idempotencyKey": key, "runId": runID, "mode": "queued",
	})
	return res, nil
}

// handleNodePrompt 处理 POST /api/runtime/nodes/<ref>/prompt（Web 鉴权，M3 调试入口）。
func (m *Module) handleNodePrompt(w http.ResponseWriter, r *http.Request, user, ref string) {
	if r.Method != http.MethodPost {
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持"))
		return
	}
	node, err := m.store.GetNode(r.Context(), user, ref)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	var input struct {
		BotID          string `json:"botId"`
		SessionID      string `json:"sessionId"`
		Text           string `json:"text"`
		IdempotencyKey string `json:"idempotencyKey"`
	}
	if err := httpx.DecodeJSON(r, &input); err != nil {
		httpx.Error(w, http.StatusBadRequest, errors.New("请求体不是合法 JSON"))
		return
	}
	input.BotID = strings.TrimSpace(input.BotID)
	if input.BotID == "" {
		httpx.Error(w, http.StatusBadRequest, errors.New("botId 不能为空"))
		return
	}
	if strings.TrimSpace(input.Text) == "" {
		httpx.Error(w, http.StatusBadRequest, errors.New("text 不能为空"))
		return
	}
	if len(input.Text) > maxTurnPromptBytes {
		httpx.Error(w, http.StatusBadRequest, errors.New("text 过长"))
		return
	}
	bot, err := m.requireOwnedBot(r.Context(), user, input.BotID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if bot.OwnerNodeID != node.NodeID {
		writeStoreError(w, ErrBotNotAssigned)
		return
	}
	sessionID := strings.TrimSpace(input.SessionID)
	if sessionID == "" {
		sessionID = bot.SessionID
	}
	res, err := m.PromptNodeBot(r.Context(), node.NodeID, bot.ID, sessionID, input.Text, input.IdempotencyKey)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	httpx.Success(w, res)
}

// handleNodeCancel 处理 POST /api/runtime/nodes/<ref>/cancel（转发 turn.cancel；不落 outbox）。
func (m *Module) handleNodeCancel(w http.ResponseWriter, r *http.Request, user, ref string) {
	if r.Method != http.MethodPost {
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持"))
		return
	}
	node, err := m.store.GetNode(r.Context(), user, ref)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	var input struct {
		BotID     string `json:"botId"`
		SessionID string `json:"sessionId"`
		RunID     string `json:"runId"`
	}
	if err := httpx.DecodeJSON(r, &input); err != nil {
		httpx.Error(w, http.StatusBadRequest, errors.New("请求体不是合法 JSON"))
		return
	}
	input.BotID = strings.TrimSpace(input.BotID)
	if input.BotID == "" || strings.TrimSpace(input.RunID) == "" {
		httpx.Error(w, http.StatusBadRequest, errors.New("botId 与 runId 不能为空"))
		return
	}
	bot, err := m.requireOwnedBot(r.Context(), user, input.BotID)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	if bot.OwnerNodeID != node.NodeID {
		writeStoreError(w, ErrBotNotAssigned)
		return
	}
	sent := false
	if m.hub != nil && m.hub.Online(node.NodeID) {
		data := map[string]any{
			"botId": input.BotID,
			"runId": strings.TrimSpace(input.RunID),
		}
		if strings.TrimSpace(input.SessionID) != "" {
			data["sessionId"] = strings.TrimSpace(input.SessionID)
		}
		env := newEnvelope(v2proto.MsgTurnCancel, node.NodeID, input.BotID, data)
		if raw, encErr := encodeEnvelope(env); encErr == nil {
			sent = m.hub.Send(node.NodeID, raw) == nil
		}
	}
	m.recordAudit(r.Context(), node.NodeID, user, "turn.cancel", map[string]any{
		"botId": input.BotID, "runId": strings.TrimSpace(input.RunID), "sent": sent,
	})
	httpx.Success(w, map[string]any{"sent": sent, "runId": strings.TrimSpace(input.RunID)})
}
