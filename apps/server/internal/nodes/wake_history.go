package nodes

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/common/v2proto"

	"github.com/google/uuid"
)

// R11 / O4b：Web 任务历史页的网关代理（docs/v2.md §31）。
//
// 架构 D4：runtime 不监听入站 HTTP；浏览器 → 网关 Web 鉴权 API →
// v2-node `wake.history.request` / `wake.history.response`（live-only，不写 outbox）→ runtime 本地 SQLite。
// 安全边界：会话用户必须拥有该节点、助手属于该用户且 `owner_node_id` 正是该节点；
// 任务文案/错误只在响应中返回，不进审计与日志；参数在网关与 runtime 双侧校验。
const (
	wakeHistoryCallTimeout  = 8 * time.Second
	wakeHistoryDefaultLimit = 50
	wakeHistoryMaxLimit     = 200
)

var (
	// errWakeHistoryTimeout 是 runtime 未在时限内回 wake.history.response。
	errWakeHistoryTimeout = errors.New("任务历史请求超时：节点未在时限内响应，请稍后重试；若持续超时请检查该设备上的 AutoAI runtime 日志")
)

var (
	wakeRunStatuses   = []string{"running", "ok", "failed", "cancelled"}
	wakeQueueStatuses = []string{"pending", "paused", "consumed", "done", "failed"}
)

// wakeHistoryRuntimeError 是 runtime 以 ok=false 返回的业务错误（code 与 Rust 侧稳定码一致）。
type wakeHistoryRuntimeError struct {
	Code    string
	Message string
}

func (e *wakeHistoryRuntimeError) Error() string {
	if strings.TrimSpace(e.Message) != "" {
		return e.Message
	}
	return "读取任务历史失败（runtime 返回 " + e.Code + "），请稍后重试"
}

// callWakeHistory 发送一帧 wake.history.request 并等待同请求的 wake.history.response，超时返回 errWakeHistoryTimeout。
func (m *Module) callWakeHistory(ctx context.Context, nodeID string, data map[string]any, timeout time.Duration) (map[string]any, error) {
	requestID := uuid.NewString()
	payload := make(map[string]any, len(data)+1)
	for k, v := range data {
		payload[k] = v
	}
	payload["requestId"] = requestID
	env := &v2proto.Envelope{
		V:      v2proto.ProtocolVersion,
		Type:   v2proto.MsgWakeHistoryRequest,
		ID:     uuid.NewString(),
		TS:     time.Now().UTC().Format(time.RFC3339),
		NodeID: nodeID,
		Data:   payload,
	}
	if botID, ok := payload["botId"].(string); ok && strings.TrimSpace(botID) != "" {
		env.BotID = strings.TrimSpace(botID)
	}
	raw, err := v2proto.Encode(env)
	if err != nil {
		return nil, errors.New("构造任务历史请求失败，请稍后重试")
	}
	key := wakePendingMapKey(nodeID, requestID)
	ch := make(chan *v2proto.Envelope, 1)
	m.wakeMu.Lock()
	if m.wakePending == nil {
		m.wakePending = map[string]chan *v2proto.Envelope{}
	}
	m.wakePending[key] = ch
	m.wakeMu.Unlock()
	defer func() {
		m.wakeMu.Lock()
		delete(m.wakePending, key)
		m.wakeMu.Unlock()
	}()
	if err := m.hub.Send(nodeID, raw); err != nil {
		if errors.Is(err, ErrNodeOffline) {
			return nil, errors.New("节点当前离线（没有到该节点的连接），请确认设备上的 AutoAI runtime 已启动并保持在线后重试")
		}
		return nil, errors.New("发送任务历史请求到节点失败，请确认设备上的 runtime 在线后重试")
	}
	if timeout <= 0 {
		timeout = wakeHistoryCallTimeout
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case resp := <-ch:
		if resp == nil || resp.Data == nil {
			return nil, errors.New("节点返回了空的任务历史响应，请稍后重试")
		}
		if ok, _ := resp.Data["ok"].(bool); ok {
			return resp.Data, nil
		}
		re := &wakeHistoryRuntimeError{}
		if errObj, ok := resp.Data["error"].(map[string]any); ok {
			re.Code, _ = errObj["code"].(string)
			re.Message, _ = errObj["message"].(string)
		}
		if re.Code == "" {
			re.Code = "internal"
		}
		return resp.Data, re
	case <-timer.C:
		return nil, errWakeHistoryTimeout
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func wakePendingMapKey(nodeID, requestID string) string {
	return nodeID + "\x00" + requestID
}

// deliverWakeHistoryResponse 在 ws 读循环里把 wake.history.response 交给等待中的 HTTP 请求（未知 requestId 忽略）。
func (m *Module) deliverWakeHistoryResponse(nodeID string, env *v2proto.Envelope) {
	if env == nil || env.Data == nil {
		return
	}
	requestID, _ := env.Data["requestId"].(string)
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return
	}
	m.wakeMu.Lock()
	ch := m.wakePending[wakePendingMapKey(nodeID, requestID)]
	m.wakeMu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- env:
	default:
	}
}

func validWakeStatus(raw string, allowed []string) bool {
	for _, v := range allowed {
		if raw == v {
			return true
		}
	}
	return false
}

func parseWakeHistoryLimit(raw string) (int, *memoryFail) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return wakeHistoryDefaultLimit, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > wakeHistoryMaxLimit {
		return 0, &memoryFail{http.StatusBadRequest, "limit 必须是 1–200 的整数"}
	}
	return n, nil
}

func writeWakeHistoryFailure(w http.ResponseWriter, err error) {
	var re *wakeHistoryRuntimeError
	switch {
	case errors.Is(err, errWakeHistoryTimeout):
		httpx.Error(w, http.StatusGatewayTimeout, err)
	case errors.Is(err, ErrNodeOffline):
		httpx.Error(w, http.StatusServiceUnavailable, err)
	case errors.As(err, &re):
		status := http.StatusBadGateway
		switch re.Code {
		case "not_found", "bot_not_found":
			status = http.StatusNotFound
		case "invalid_args":
			status = http.StatusBadRequest
		case "conflict":
			status = http.StatusConflict
		case "forbidden":
			status = http.StatusForbidden
		}
		httpx.Error(w, status, re)
	default:
		httpx.Error(w, http.StatusInternalServerError, errors.New("读取任务历史失败，请稍后重试（网关内部错误）"))
	}
}

// handleNodeWakeHistory 处理 GET /api/runtime/nodes/<ref>/wake-history?botId=&status=&queueStatus=&limit=。
func (m *Module) handleNodeWakeHistory(w http.ResponseWriter, r *http.Request, user, ref string) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持（任务历史只支持 GET）"))
		return
	}
	q := r.URL.Query()
	botID := strings.TrimSpace(q.Get("botId"))
	status := strings.TrimSpace(q.Get("status"))
	queueStatus := strings.TrimSpace(q.Get("queueStatus"))
	if status != "" && !validWakeStatus(status, wakeRunStatuses) {
		httpx.Error(w, http.StatusBadRequest, errors.New("status 非法（只支持 running|ok|failed|cancelled）"))
		return
	}
	if queueStatus != "" && !validWakeStatus(queueStatus, wakeQueueStatuses) {
		httpx.Error(w, http.StatusBadRequest, errors.New("queueStatus 非法（只支持 pending|paused|consumed|done|failed）"))
		return
	}
	limit, lf := parseWakeHistoryLimit(q.Get("limit"))
	if lf != nil {
		httpx.Error(w, lf.status, errors.New(lf.msg))
		return
	}
	nodeID, fail := m.prepareBotNodeRequest(r.Context(), user, ref, botID)
	if fail != nil {
		httpx.Error(w, fail.status, errors.New(fail.msg))
		return
	}
	data := map[string]any{"botId": botID, "limit": limit}
	detail := map[string]any{"botId": botID}
	if status != "" {
		data["status"] = status
		detail["status"] = status
	}
	if queueStatus != "" {
		data["queueStatus"] = queueStatus
	}
	resp, err := m.callWakeHistory(r.Context(), nodeID, data, wakeHistoryCallTimeout)
	if err != nil {
		writeWakeHistoryFailure(w, err)
		return
	}
	runs, _ := resp["runs"].([]any)
	queue, _ := resp["queue"].([]any)
	if runs == nil {
		runs = []any{}
	}
	if queue == nil {
		queue = []any{}
	}
	counts, _ := resp["counts"].(map[string]any)
	if counts == nil {
		counts = map[string]any{"runs": len(runs), "queue": len(queue), "failed": 0}
	}
	detail["count"] = len(runs)
	m.recordAudit(r.Context(), nodeID, user, "wake.history", detail)
	httpx.Success(w, map[string]any{
		"botId":      botID,
		"paused":     resp["paused"] == true,
		"pausedAt":   resp["pausedAt"],
		"nextWakeAt": resp["nextWakeAt"],
		"runs":       runs,
		"queue":      queue,
		"counts":     counts,
	})
}

// prepareBotNodeRequest 校验节点归属、助手归属/已分配/节点在线；与 R9 记忆代理共用同一套鉴权。
func (m *Module) prepareBotNodeRequest(ctx context.Context, user, ref, botID string) (string, *memoryFail) {
	return m.prepareMemoryRequest(ctx, user, ref, botID)
}
