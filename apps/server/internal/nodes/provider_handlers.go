package nodes

import (
	"errors"
	"net/http"
	"time"

	"autoai/agent/internal/common/httpx"
)

// handleProviderRotate 处理 POST /api/runtime/nodes/<ref>/providers/<id>/rotate（M5.4 / S6 手动轮转）。
// 必须带 confirm=true 二次确认；响应只含元信息（providerId/keyVersion/rotatedAt/expiresAt/mode/pushed/queued），
// 不含任何明文凭据或密文。
func (m *Module) handleProviderRotate(w http.ResponseWriter, r *http.Request, user, ref, providerID string) {
	if r.Method != http.MethodPost {
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持"))
		return
	}
	var input struct {
		Confirm   bool   `json:"confirm"`
		APIKey    string `json:"apiKey"`
		AuthToken string `json:"authToken"`
	}
	if r.ContentLength != 0 {
		if err := httpx.DecodeJSON(r, &input); err != nil {
			httpx.Error(w, http.StatusBadRequest, errors.New("请求体不是合法 JSON"))
			return
		}
	}
	if !input.Confirm {
		httpx.Error(w, http.StatusBadRequest, errors.New("轮转模型凭据需要二次确认：请传 confirm=true（确认后旧 key 立即失效，节点会收到新版本）"))
		return
	}
	node, err := m.store.GetNode(r.Context(), user, ref)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	res, err := m.RotateProviderKey(r.Context(), node.NodeID, providerID, ProviderKeyRotationInput{
		APIKey:    input.APIKey,
		AuthToken: input.AuthToken,
	})
	if err != nil {
		if errors.Is(err, ErrProviderNotFound) {
			httpx.Error(w, http.StatusNotFound, err)
			return
		}
		httpx.Error(w, http.StatusInternalServerError, err)
		return
	}
	httpx.Success(w, map[string]any{
		"providerId": res.ProviderID,
		"keyVersion": res.KeyVersion,
		"rotatedAt":  res.RotatedAt.UTC().Format(time.RFC3339),
		"expiresAt":  res.ExpiresAt.UTC().Format(time.RFC3339),
		"mode":       res.Mode,
		"pushed":     res.Pushed,
		"queued":     res.Queued,
	})
}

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
