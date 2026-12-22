package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"autoai/agent/internal/common/httpx"
)

const (
	// defaultNodeAuditLimit 是审计查询默认页大小。
	defaultNodeAuditLimit = 50
	// maxNodeAuditLimit 是审计查询单页上限。
	maxNodeAuditLimit = 200
	// auditStringMaxRunes 是单个字符串值的最大字符数，超出截断并追加省略号。
	auditStringMaxRunes = 512
	// auditDetailMaxBytes 是 detail 整体序列化后的最大字节数，超出只回截断预览。
	auditDetailMaxBytes = 4096
	// auditRedacted 是敏感值的替换占位。
	auditRedacted = "***"
	// maxNodeNameRunes 是节点名称最大字符数（M4.3 PATCH 改名）。
	maxNodeNameRunes = 64
)

var (
	// auditSensitiveKey 命中即整值替换（键名大小写不敏感）。
	auditSensitiveKey = regexp.MustCompile(`(?i)(token|secret|password|api_?key|auth_?token|authorization|nv1)`)
	// auditTokenLiteral 兜底匹配 node token 明文（`nt_` + 长随机串）。
	auditTokenLiteral = regexp.MustCompile(`nt_[A-Za-z0-9_\-]{16,}`)
	// auditSealedLiteral 兜底匹配网关下发的凭据密文（`nv1:` 前缀）。
	auditSealedLiteral = regexp.MustCompile(`nv1:[A-Za-z0-9+/=_\-]+`)
)

// nodeAuditView 是审计查询 API 的行视图（detail 已脱敏/截断）。
type nodeAuditView struct {
	ID        int64          `json:"id"`
	NodeID    string         `json:"nodeId"`
	UserID    string         `json:"userId"`
	EventType string         `json:"eventType"`
	Detail    map[string]any `json:"detail"`
	CreatedAt time.Time      `json:"createdAt"`
}

// redactAuditString 对非敏感键的字符串值做兜底脱敏（token / nv1: 密文）与长度截断。
func redactAuditString(value string) string {
	if auditTokenLiteral.MatchString(value) {
		value = auditTokenLiteral.ReplaceAllString(value, auditRedacted)
	}
	if auditSealedLiteral.MatchString(value) {
		value = auditSealedLiteral.ReplaceAllString(value, auditRedacted)
	}
	runes := []rune(value)
	if len(runes) > auditStringMaxRunes {
		return string(runes[:auditStringMaxRunes]) + "…"
	}
	return value
}

// sanitizeAuditValue 递归脱敏：敏感键整值替换，其余字符串兜底脱敏并截断。
func sanitizeAuditValue(key string, value any) any {
	if key != "" && auditSensitiveKey.MatchString(key) {
		return auditRedacted
	}
	switch typed := value.(type) {
	case nil:
		return nil
	case string:
		return redactAuditString(typed)
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, item := range typed {
			out[k] = sanitizeAuditValue(k, item)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = sanitizeAuditValue("", item)
		}
		return out
	default:
		return typed
	}
}

// sanitizeAuditDetail 反序列化历史 detail 并脱敏；非法 JSON 走 raw 兜底，整体超限只回截断预览。
func sanitizeAuditDetail(raw string) map[string]any {
	fallback := func() map[string]any {
		return map[string]any{"raw": redactAuditString(raw)}
	}
	// 整段 detail 超过上限时只回截断预览（预览本身也脱敏），避免大字段把响应撑爆。
	if len(raw) > auditDetailMaxBytes {
		runes := []rune(raw)
		keep := auditDetailMaxBytes / 4
		if keep > len(runes) {
			keep = len(runes)
		}
		return map[string]any{"truncated": true, "preview": redactAuditString(string(runes[:keep]))}
	}
	var decoded any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return fallback()
	}
	obj, ok := decoded.(map[string]any)
	if !ok {
		return fallback()
	}
	sanitized, ok := sanitizeAuditValue("", obj).(map[string]any)
	if !ok {
		return fallback()
	}
	return sanitized
}

// sanitizeAuditDetailForWrite 在写库前统一脱敏与截断（M4.6 双做，读取侧仍兜底）：
// 敏感键整值替换、`nv1:` 前缀整值替换、单值 >512 字符截断；序列化后 >4096 字节时
// 只保留截断预览并标记 truncated。
func sanitizeAuditDetailForWrite(detail map[string]any) map[string]any {
	if detail == nil {
		return map[string]any{}
	}
	sanitized, ok := sanitizeAuditValue("", detail).(map[string]any)
	if !ok {
		return map[string]any{}
	}
	raw, err := json.Marshal(sanitized)
	if err != nil || len(raw) <= auditDetailMaxBytes {
		return sanitized
	}
	runes := []rune(string(raw))
	keep := auditDetailMaxBytes / 4
	if keep > len(runes) {
		keep = len(runes)
	}
	return map[string]any{"truncated": true, "preview": redactAuditString(string(runes[:keep]))}
}

// listNodeAudit 按 id DESC 分页读取节点审计；nextBeforeID 为 0 表示没有更多。
func (m *Module) listNodeAudit(ctx context.Context, nodeID string, limit int, beforeID int64, eventType string) ([]nodeAuditView, int64, error) {
	args := []any{nodeID}
	conds := []string{"node_id = $1"}
	if beforeID > 0 {
		args = append(args, beforeID)
		conds = append(conds, fmt.Sprintf("id < $%d", len(args)))
	}
	if eventType != "" {
		args = append(args, eventType)
		conds = append(conds, fmt.Sprintf("event_type = $%d", len(args)))
	}
	args = append(args, limit)
	query := `SELECT id, node_id, user_id, event_type, detail, created_at FROM node_audit WHERE ` +
		strings.Join(conds, " AND ") + fmt.Sprintf(` ORDER BY id DESC LIMIT $%d`, len(args))
	rows, err := m.store.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := make([]nodeAuditView, 0, limit)
	for rows.Next() {
		var (
			item   nodeAuditView
			detail string
		)
		if err := rows.Scan(&item.ID, &item.NodeID, &item.UserID, &item.EventType, &detail, &item.CreatedAt); err != nil {
			return nil, 0, err
		}
		item.Detail = sanitizeAuditDetail(detail)
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var next int64
	if len(items) == limit && len(items) > 0 {
		next = items[len(items)-1].ID
	}
	return items, next, nil
}

// handleNodeAudit 处理 GET /api/runtime/nodes/<ref>/audit（Web 鉴权，owner only）。
func (m *Module) handleNodeAudit(w http.ResponseWriter, r *http.Request, user, ref string) {
	if r.Method != http.MethodGet {
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持"))
		return
	}
	node, err := m.store.GetNode(r.Context(), user, ref)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	q := r.URL.Query()
	limit := defaultNodeAuditLimit
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, errors.New("limit 必须是整数"))
			return
		}
		if parsed > 0 {
			limit = parsed
		}
	}
	if limit > maxNodeAuditLimit {
		limit = maxNodeAuditLimit
	}
	if limit < 1 {
		limit = 1
	}
	var beforeID int64
	if raw := strings.TrimSpace(q.Get("beforeId")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			httpx.Error(w, http.StatusBadRequest, errors.New("beforeId 必须是整数"))
			return
		}
		if parsed > 0 {
			beforeID = parsed
		}
	}
	eventType := strings.TrimSpace(q.Get("eventType"))
	items, next, err := m.listNodeAudit(r.Context(), node.NodeID, limit, beforeID, eventType)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	httpx.Success(w, map[string]any{
		"items":        items,
		"nextBeforeId": next,
	})
}

// handleNodePatch 处理 PATCH /api/runtime/nodes/<ref>：仅 owner 可改名（≤64 字符）。
func (m *Module) handleNodePatch(w http.ResponseWriter, r *http.Request, user, ref string) {
	var input struct {
		Name *string `json:"name"`
	}
	if err := httpx.DecodeJSON(r, &input); err != nil {
		httpx.Error(w, http.StatusBadRequest, errors.New("请求体不是合法 JSON"))
		return
	}
	if input.Name == nil {
		httpx.Error(w, http.StatusBadRequest, ErrInvalidNodeName)
		return
	}
	node, err := m.store.RenameNode(r.Context(), user, ref, *input.Name)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	view := m.viewNode(node)
	view.AssignedBotCount = m.assignedBotCount(r.Context(), user, node.NodeID)
	httpx.Success(w, view)
}

// assignedBotCount 返回某节点名下已分配的 bot 数（仅统计当前用户的 bot）。
func (m *Module) assignedBotCount(ctx context.Context, ownerUserID, nodeID string) int {
	counts, err := m.store.CountAssignedBots(ctx, ownerUserID)
	if err != nil {
		return 0
	}
	return counts[nodeID]
}
