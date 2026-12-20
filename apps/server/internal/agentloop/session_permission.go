package agentloop

import (
	"sort"
	"strings"

	"autoai/agent/internal/agentloop/perm"
)

// P53-B：从 session.go 抽出的权限挂起载荷与应答处理。
// Session 的 pendingPermData 记录仍挂起的 permission.request，浏览器切回附着后原样重放，
// 避免 listen 丢事件导致弹窗死等。

// clonePermissionData 深拷贝一层载荷（嵌套值按引用共享），与旧内联实现一致。
func clonePermissionData(data map[string]any) map[string]any {
	if data == nil {
		return nil
	}
	cp := make(map[string]any, len(data))
	for k, v := range data {
		cp[k] = v
	}
	return cp
}

// pendingPermissionSnapshot 返回按 requestId 排序的载荷副本；空载荷跳过。
// 排序让重放顺序稳定，便于排查（旧实现是 map 随机序）。
func pendingPermissionSnapshot(pending map[string]map[string]any) []map[string]any {
	if len(pending) == 0 {
		return nil
	}
	ids := pendingPermissionIDs(pending)
	out := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		data := pending[id]
		if len(data) == 0 {
			continue
		}
		out = append(out, clonePermissionData(data))
	}
	return out
}

// pendingPermissionIDs 返回按 id 排序的挂起请求 ID。
func pendingPermissionIDs(pending map[string]map[string]any) []string {
	if len(pending) == 0 {
		return nil
	}
	ids := make([]string, 0, len(pending))
	for id := range pending {
		if strings.TrimSpace(id) == "" {
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// RespondPermission 写入权限应答。
func (s *Session) RespondPermission(resp perm.Response) bool {
	if s == nil || s.broker == nil {
		return false
	}
	ok := s.broker.Respond(resp)
	if ok {
		s.clearPendingPermission(resp.RequestID)
	}
	return ok
}

// ReplayPendingPermissions 把仍挂起的 Ask/工具权限再推一次 permission.request。
// 业务逻辑：浏览器切走时 listen 丢事件；切回附着后重放，恢复弹窗，避免死等。
func (s *Session) ReplayPendingPermissions(emit func(map[string]any) error) {
	if s == nil || emit == nil {
		return
	}
	s.mu.Lock()
	pending := pendingPermissionSnapshot(s.pendingPermData)
	s.mu.Unlock()
	for _, data := range pending {
		_ = emit(data)
	}
}

func (s *Session) rememberPendingPermission(data map[string]any) {
	if s == nil || data == nil {
		return
	}
	id, _ := data["requestId"].(string)
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	cp := clonePermissionData(data)
	s.mu.Lock()
	if s.pendingPermData == nil {
		s.pendingPermData = map[string]map[string]any{}
	}
	s.pendingPermData[id] = cp
	s.mu.Unlock()
}

func (s *Session) clearPendingPermission(requestID string) {
	id := strings.TrimSpace(requestID)
	if s == nil || id == "" {
		return
	}
	s.mu.Lock()
	delete(s.pendingPermData, id)
	s.mu.Unlock()
}

// RespondPermissionMap 从控制面 JSON 字段写入权限应答。
func (s *Session) RespondPermissionMap(params map[string]any) bool {
	if params == nil {
		return false
	}
	input, _ := params["updatedInput"].(map[string]any)
	id, _ := params["requestId"].(string)
	behavior, _ := params["behavior"].(string)
	return s.RespondPermission(perm.Response{
		RequestID:    strings.TrimSpace(id),
		Behavior:     strings.TrimSpace(behavior),
		UpdatedInput: input,
	})
}
