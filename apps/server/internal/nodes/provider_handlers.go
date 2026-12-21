package nodes

import (
	"errors"
	"net/http"

	"autoai/agent/internal/common/httpx"
)

// handleProviderSync 处理 POST /api/runtime/nodes/<ref>/provider-sync（Web 手动触发重推）。
func (m *Module) handleProviderSync(w http.ResponseWriter, r *http.Request, user, ref string) {
	if r.Method != http.MethodPost {
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持"))
		return
	}
	node, err := m.store.GetNode(r.Context(), user, ref)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	res, err := m.PushProvidersToNode(r.Context(), node.NodeID)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	httpx.Success(w, map[string]any{
		"nodeId":  node.NodeID,
		"pushed":  res.Pushed,
		"queued":  res.Queued,
		"skipped": res.Skipped,
	})
}
