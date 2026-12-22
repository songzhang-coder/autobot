package nodes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/common/v2proto"

	"github.com/google/uuid"
)

// R9 / O3c：Web 记忆页的网关代理（docs/v2.md §28）。
//
// 架构 D4：runtime 不监听入站 HTTP；浏览器 → 网关 Web 鉴权 API →
// v2-node `memory.request` / `memory.response`（live-only，不写 outbox）→ runtime 本地 SQLite。
// 安全边界：会话用户必须拥有该节点、助手属于该用户且 `owner_node_id` 正是该节点；
// 正文/搜索词不进审计与日志；请求参数在网关与 runtime 双侧校验。
const (
	memoryCallTimeout     = 8 * time.Second
	memoryMaxContentRunes = 64 * 1024
	memoryMaxKeyRunes     = 200
	memoryMaxQueryRunes   = 200
	memoryDefaultLimit    = 50
	memoryMaxLimit        = 200
)

var (
	// errMemoryTimeout 是 runtime 未在时限内回 memory.response。
	errMemoryTimeout = errors.New("记忆请求超时：节点未在时限内响应，请稍后重试；若持续超时请检查该设备上的 AutoAI runtime 日志")
)

// memoryRuntimeError 是 runtime 以 ok=false 返回的业务错误（code 与 Rust 侧稳定码一致）。
type memoryRuntimeError struct {
	Code    string
	Message string
}

func (e *memoryRuntimeError) Error() string {
	if strings.TrimSpace(e.Message) != "" {
		return e.Message
	}
	return "记忆操作失败（runtime 返回 " + e.Code + "），请稍后重试"
}

// memoryFail 是网关本地校验失败（HTTP 状态 + 中文可执行提示）。
type memoryFail struct {
	status int
	msg    string
}

type memoryPendingKey struct {
	nodeID    string
	requestID string
}

// callMemory 发送一帧 memory.request 并等待同请求的 memory.response，超时返回 errMemoryTimeout。
func (m *Module) callMemory(ctx context.Context, nodeID string, data map[string]any, timeout time.Duration) (map[string]any, error) {
	requestID := uuid.NewString()
	payload := make(map[string]any, len(data)+1)
	for k, v := range data {
		payload[k] = v
	}
	payload["requestId"] = requestID
	env := &v2proto.Envelope{
		V:      v2proto.ProtocolVersion,
		Type:   v2proto.MsgMemoryRequest,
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
		return nil, fmt.Errorf("编码记忆请求失败：%w", err)
	}
	key := memoryPendingKey{nodeID: nodeID, requestID: requestID}
	ch := make(chan *v2proto.Envelope, 1)
	m.memoryMu.Lock()
	if m.memoryPending == nil {
		m.memoryPending = map[string]chan *v2proto.Envelope{}
	}
	m.memoryPending[pendingMapKey(key)] = ch
	m.memoryMu.Unlock()
	defer func() {
		m.memoryMu.Lock()
		delete(m.memoryPending, pendingMapKey(key))
		m.memoryMu.Unlock()
	}()
	if err := m.hub.Send(nodeID, raw); err != nil {
		if errors.Is(err, ErrNodeOffline) {
			return nil, fmt.Errorf("节点当前离线（没有到该节点的连接），请确认设备上的 AutoAI runtime 已启动并保持在线后重试：%w", err)
		}
		return nil, fmt.Errorf("发送记忆请求到节点失败，请确认设备上的 runtime 在线后重试：%w", err)
	}
	if timeout <= 0 {
		timeout = memoryCallTimeout
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case resp := <-ch:
		if resp == nil || resp.Data == nil {
			return nil, errors.New("节点返回了空的记忆响应，请稍后重试")
		}
		if ok, _ := resp.Data["ok"].(bool); ok {
			return resp.Data, nil
		}
		re := &memoryRuntimeError{}
		if errObj, ok := resp.Data["error"].(map[string]any); ok {
			re.Code, _ = errObj["code"].(string)
			re.Message, _ = errObj["message"].(string)
		}
		if re.Code == "" {
			re.Code = "internal"
		}
		return resp.Data, re
	case <-timer.C:
		return nil, errMemoryTimeout
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func pendingMapKey(key memoryPendingKey) string {
	return key.nodeID + "\x00" + key.requestID
}

// deliverMemoryResponse 在 ws 读循环里把 memory.response 交给等待中的 HTTP 请求（未知 requestId 忽略）。
func (m *Module) deliverMemoryResponse(nodeID string, env *v2proto.Envelope) {
	if env == nil || env.Data == nil {
		return
	}
	requestID, _ := env.Data["requestId"].(string)
	requestID = strings.TrimSpace(requestID)
	if requestID == "" {
		return
	}
	m.memoryMu.Lock()
	ch := m.memoryPending[pendingMapKey(memoryPendingKey{nodeID: nodeID, requestID: requestID})]
	if ch == nil && strings.TrimSpace(env.NodeID) != "" && env.NodeID != nodeID {
		ch = m.memoryPending[pendingMapKey(memoryPendingKey{nodeID: env.NodeID, requestID: requestID})]
	}
	m.memoryMu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- env:
	default:
	}
}

// prepareMemoryRequest 校验节点归属、助手归属/已分配/节点在线；失败时返回 HTTP 状态与中文提示。
func (m *Module) prepareMemoryRequest(ctx context.Context, user, ref, botID string) (string, *memoryFail) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return "", &memoryFail{http.StatusBadRequest, "缺少 botId（需要助手 ID）"}
	}
	if utf8.RuneCountInString(botID) > 200 {
		return "", &memoryFail{http.StatusBadRequest, "botId 过长（上限 200 字符）"}
	}
	node, err := m.store.GetNode(ctx, user, ref)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return "", &memoryFail{http.StatusNotFound, "节点不存在或无权限访问（请刷新节点列表后重试）"}
		}
		return "", &memoryFail{http.StatusInternalServerError, "读取节点失败，请稍后重试"}
	}
	var ownerUserID, ownerNodeID string
	err = m.store.db.QueryRowContext(ctx, `SELECT owner_user_id, COALESCE(owner_node_id, '') FROM bots WHERE id = $1`, botID).Scan(&ownerUserID, &ownerNodeID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", &memoryFail{http.StatusNotFound, "未找到该助手（可能已被删除），请刷新助手列表后重试"}
		}
		return "", &memoryFail{http.StatusInternalServerError, "读取助手失败，请稍后重试"}
	}
	if strings.TrimSpace(ownerUserID) != strings.TrimSpace(node.OwnerUserID) {
		return "", &memoryFail{http.StatusNotFound, "未找到该助手（可能已被删除），请刷新助手列表后重试"}
	}
	if strings.TrimSpace(ownerNodeID) != strings.TrimSpace(node.NodeID) {
		return "", &memoryFail{http.StatusConflict, "该助手未分配给该节点，节点无法访问其记忆；请在节点页把该助手分配给此节点后重试"}
	}
	if m.hub == nil || !m.hub.Online(node.NodeID) {
		return "", &memoryFail{http.StatusServiceUnavailable, "节点当前离线（没有到该节点的连接），请确认设备上的 AutoAI runtime 已启动并保持在线后重试"}
	}
	return node.NodeID, nil
}

func memoryLayerValid(layer string) bool {
	switch layer {
	case "profile", "projects", "episodic":
		return true
	default:
		return false
	}
}

func validateMemoryLayer(raw string, required bool) (string, *memoryFail) {
	layer := strings.TrimSpace(raw)
	if layer == "" {
		if required {
			return "", &memoryFail{http.StatusBadRequest, "缺少 layer（记忆层只支持 profile|projects|episodic）"}
		}
		return "", nil
	}
	if !memoryLayerValid(layer) {
		return "", &memoryFail{http.StatusBadRequest, "记忆层非法：" + layer + "（只支持 profile|projects|episodic）"}
	}
	return layer, nil
}

func validateMemoryContent(raw string) (string, *memoryFail) {
	if strings.TrimSpace(raw) == "" {
		return "", &memoryFail{http.StatusBadRequest, "记忆内容不能为空（请填写要记住的内容）"}
	}
	if utf8.RuneCountInString(raw) > memoryMaxContentRunes {
		return "", &memoryFail{http.StatusBadRequest, "记忆内容过长（上限 65536 字符），请拆分或精简后重试"}
	}
	return raw, nil
}

func validateMemoryKey(raw string) (string, *memoryFail) {
	key := strings.TrimSpace(raw)
	if utf8.RuneCountInString(key) > memoryMaxKeyRunes {
		return "", &memoryFail{http.StatusBadRequest, "记忆 key 过长（上限 200 字符），请缩短后重试"}
	}
	return key, nil
}

func parseMemoryLimit(raw string) (int, *memoryFail) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return memoryDefaultLimit, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0, &memoryFail{http.StatusBadRequest, "limit 必须是 1–200 的整数"}
	}
	if n > memoryMaxLimit {
		n = memoryMaxLimit
	}
	return n, nil
}

func writeMemoryFailure(w http.ResponseWriter, err error) {
	var re *memoryRuntimeError
	switch {
	case errors.Is(err, errMemoryTimeout):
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
		httpx.Error(w, http.StatusInternalServerError, errors.New("记忆操作失败，请稍后重试（网关内部错误）"))
	}
}

// handleNodeMemories 处理 GET（list/search）与 POST（add）`/api/runtime/nodes/<ref>/memories`。
func (m *Module) handleNodeMemories(w http.ResponseWriter, r *http.Request, user, ref string) {
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		botID := strings.TrimSpace(q.Get("botId"))
		layer, lf := validateMemoryLayer(q.Get("layer"), false)
		if lf != nil {
			httpx.Error(w, lf.status, errors.New(lf.msg))
			return
		}
		limit, lf := parseMemoryLimit(q.Get("limit"))
		if lf != nil {
			httpx.Error(w, lf.status, errors.New(lf.msg))
			return
		}
		query := strings.TrimSpace(q.Get("q"))
		if query == "" {
			query = strings.TrimSpace(q.Get("query"))
		}
		if utf8.RuneCountInString(query) > memoryMaxQueryRunes {
			httpx.Error(w, http.StatusBadRequest, errors.New("搜索词过长（上限 200 字符），请缩短关键词后重试"))
			return
		}
		nodeID, fail := m.prepareMemoryRequest(r.Context(), user, ref, botID)
		if fail != nil {
			httpx.Error(w, fail.status, errors.New(fail.msg))
			return
		}
		action := "list"
		data := map[string]any{"botId": botID, "action": action, "limit": limit}
		if layer != "" {
			data["layer"] = layer
		}
		if query != "" {
			action = "search"
			data["action"] = action
			data["query"] = query
		}
		resp, err := m.callMemory(r.Context(), nodeID, data, memoryCallTimeout)
		if err != nil {
			writeMemoryFailure(w, err)
			return
		}
		items, _ := resp["items"].([]any)
		if items == nil {
			items = []any{}
		}
		detail := map[string]any{"botId": botID, "count": len(items)}
		if layer != "" {
			detail["layer"] = layer
		}
		m.recordAudit(r.Context(), nodeID, user, "memory."+action, detail)
		httpx.Success(w, map[string]any{"items": items, "count": len(items)})
	case http.MethodPost:
		var input struct {
			BotID   string `json:"botId"`
			Layer   string `json:"layer"`
			Key     string `json:"key"`
			Content string `json:"content"`
		}
		if err := httpx.DecodeJSON(r, &input); err != nil {
			httpx.Error(w, http.StatusBadRequest, errors.New("请求体不是合法 JSON（需要 botId/layer/content）"))
			return
		}
		botID := strings.TrimSpace(input.BotID)
		layer, lf := validateMemoryLayer(input.Layer, true)
		if lf != nil {
			httpx.Error(w, lf.status, errors.New(lf.msg))
			return
		}
		content, lf := validateMemoryContent(input.Content)
		if lf != nil {
			httpx.Error(w, lf.status, errors.New(lf.msg))
			return
		}
		key, lf := validateMemoryKey(input.Key)
		if lf != nil {
			httpx.Error(w, lf.status, errors.New(lf.msg))
			return
		}
		nodeID, fail := m.prepareMemoryRequest(r.Context(), user, ref, botID)
		if fail != nil {
			httpx.Error(w, fail.status, errors.New(fail.msg))
			return
		}
		data := map[string]any{"botId": botID, "action": "add", "layer": layer, "key": key, "content": content}
		resp, err := m.callMemory(r.Context(), nodeID, data, memoryCallTimeout)
		if err != nil {
			writeMemoryFailure(w, err)
			return
		}
		item := resp["item"]
		m.recordAudit(r.Context(), nodeID, user, "memory.add", map[string]any{"botId": botID, "layer": layer})
		httpx.Created(w, map[string]any{"item": item})
	default:
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持（记忆列表/搜索用 GET，新建用 POST）"))
	}
}

// handleNodeMemoryItem 处理 PATCH（update）/ DELETE（forget）`/api/runtime/nodes/<ref>/memories/<id>`。
func (m *Module) handleNodeMemoryItem(w http.ResponseWriter, r *http.Request, user, ref, id string) {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 200 {
		httpx.Error(w, http.StatusBadRequest, errors.New("记忆 id 非法（请刷新记忆列表后重试）"))
		return
	}
	switch r.Method {
	case http.MethodPatch:
		var input struct {
			BotID   string  `json:"botId"`
			Layer   *string `json:"layer"`
			Key     *string `json:"key"`
			Content *string `json:"content"`
		}
		if err := httpx.DecodeJSON(r, &input); err != nil {
			httpx.Error(w, http.StatusBadRequest, errors.New("请求体不是合法 JSON（需要 botId 与至少一个可改字段）"))
			return
		}
		if input.Layer == nil && input.Key == nil && input.Content == nil {
			httpx.Error(w, http.StatusBadRequest, errors.New("更新记忆至少需要 content/layer/key 之一"))
			return
		}
		botID := strings.TrimSpace(input.BotID)
		data := map[string]any{"botId": botID, "action": "update", "id": id}
		detail := map[string]any{"botId": botID, "id": id}
		if input.Layer != nil {
			layer, lf := validateMemoryLayer(*input.Layer, true)
			if lf != nil {
				httpx.Error(w, lf.status, errors.New(lf.msg))
				return
			}
			data["layer"] = layer
			detail["layer"] = layer
		}
		if input.Key != nil {
			key, lf := validateMemoryKey(*input.Key)
			if lf != nil {
				httpx.Error(w, lf.status, errors.New(lf.msg))
				return
			}
			data["key"] = key
		}
		if input.Content != nil {
			content, lf := validateMemoryContent(*input.Content)
			if lf != nil {
				httpx.Error(w, lf.status, errors.New(lf.msg))
				return
			}
			data["content"] = content
		}
		nodeID, fail := m.prepareMemoryRequest(r.Context(), user, ref, botID)
		if fail != nil {
			httpx.Error(w, fail.status, errors.New(fail.msg))
			return
		}
		resp, err := m.callMemory(r.Context(), nodeID, data, memoryCallTimeout)
		if err != nil {
			writeMemoryFailure(w, err)
			return
		}
		m.recordAudit(r.Context(), nodeID, user, "memory.update", detail)
		httpx.Success(w, map[string]any{"item": resp["item"], "updated": true})
	case http.MethodDelete:
		botID := strings.TrimSpace(r.URL.Query().Get("botId"))
		nodeID, fail := m.prepareMemoryRequest(r.Context(), user, ref, botID)
		if fail != nil {
			httpx.Error(w, fail.status, errors.New(fail.msg))
			return
		}
		data := map[string]any{"botId": botID, "action": "forget", "id": id}
		resp, err := m.callMemory(r.Context(), nodeID, data, memoryCallTimeout)
		if err != nil {
			writeMemoryFailure(w, err)
			return
		}
		forgotten, _ := resp["forgotten"].(bool)
		m.recordAudit(r.Context(), nodeID, user, "memory.forget", map[string]any{"botId": botID, "id": id})
		httpx.Success(w, map[string]any{"forgotten": forgotten, "id": id})
	default:
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持（编辑用 PATCH，忘记用 DELETE）"))
	}
}
