package nodes

import (
	"errors"
	"net/http"
	"strings"

	"autoai/agent/internal/common/httpx"
)

// handleNodeBots 处理 GET/POST /api/runtime/nodes/<ref>/bots。
func (m *Module) handleNodeBots(w http.ResponseWriter, r *http.Request, user, ref string) {
	switch r.Method {
	case http.MethodGet:
		if _, err := m.ReclaimExpiredLeases(r.Context()); err != nil && m.ctx != nil && m.ctx.Logger != nil {
			m.ctx.Logger.Warn("reclaim expired bot leases failed", "error", err)
		}
		items, err := m.ListNodeBots(r.Context(), user, ref)
		if err != nil {
			writeStoreError(w, err)
			return
		}
		total := len(items)
		httpx.List(w, items, httpx.ListMeta{Total: &total})
	case http.MethodPost:
		var input struct {
			BotID  string   `json:"botId"`
			BotIDs []string `json:"botIds"`
		}
		if err := httpx.DecodeJSON(r, &input); err != nil {
			httpx.Error(w, http.StatusBadRequest, errors.New("请求体不是合法 JSON"))
			return
		}
		ids := make([]string, 0, len(input.BotIDs)+1)
		if strings.TrimSpace(input.BotID) != "" {
			ids = append(ids, strings.TrimSpace(input.BotID))
		}
		for _, id := range input.BotIDs {
			if id = strings.TrimSpace(id); id != "" {
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 {
			httpx.Error(w, http.StatusBadRequest, errors.New("botIds 不能为空"))
			return
		}
		seen := map[string]struct{}{}
		out := make([]AssignedBot, 0, len(ids))
		for _, id := range ids {
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			assigned, err := m.AssignBot(r.Context(), user, ref, id)
			if err != nil {
				writeStoreError(w, err)
				return
			}
			out = append(out, assigned)
		}
		httpx.Success(w, map[string]any{"assigned": out})
	default:
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持"))
	}
}

// handleNodeBotItem 处理 DELETE /api/runtime/nodes/<ref>/bots/<botId>。
func (m *Module) handleNodeBotItem(w http.ResponseWriter, r *http.Request, user, ref, botID string) {
	if r.Method != http.MethodDelete {
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持"))
		return
	}
	if err := m.UnassignBot(r.Context(), user, ref, botID); err != nil {
		writeStoreError(w, err)
		return
	}
	httpx.Success(w, map[string]any{"unassigned": true, "botId": botID})
}
