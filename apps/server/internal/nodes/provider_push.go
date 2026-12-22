package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"autoai/agent/internal/common/store"
	"autoai/agent/internal/common/v2proto"
)

// ErrProviderUnsupported 表示服务商协议不在 M3 v2-node 支持范围（仅 OpenAI 兼容）。
var ErrProviderUnsupported = errors.New("provider protocol not supported by node")

// ErrProviderNotFound 表示轮转/下发的服务商不存在（M5.4 / S6）。
var ErrProviderNotFound = errors.New("provider not found")

// M5.4 / S6：凭据轮转周期与到期告警窗口（拍板 S6-D2 90 天；与 S1 证书 14 天告警一致）。
const (
	ProviderKeyValidity       = 90 * 24 * time.Hour
	ProviderKeyExpiryWarnDays = 14
)

// ProviderKeyRotationInput 是手动轮转时可选的替换凭据；留空表示用当前 secretbox 主密钥重新封装原凭据。
type ProviderKeyRotationInput struct {
	APIKey    string
	AuthToken string
}

// ProviderRotateResult 是一次凭据轮转的结果（只含元信息，不含明文/密文）。
type ProviderRotateResult struct {
	ProviderID string
	KeyVersion int64
	RotatedAt  time.Time
	ExpiresAt  time.Time
	Mode       string
	Pushed     bool
	Queued     bool
}

func providerKeyVersion(p store.LLMProvider) int64 {
	if p.KeyVersion > 0 {
		return p.KeyVersion
	}
	return 1
}

func providerKeyTimeString(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// ProviderPushResult 是一次 provider 下发/补发的结果（只含 provider id，不含任何密文/明文）。
type ProviderPushResult struct {
	Pushed  []string `json:"pushed"`
	Queued  []string `json:"queued"`
	Skipped []string `json:"skipped"`
}

func newProviderPushResult() ProviderPushResult {
	return ProviderPushResult{
		Pushed:  make([]string, 0),
		Queued:  make([]string, 0),
		Skipped: make([]string, 0),
	}
}

// providerProtocolForNode 把网关存储的 protocol 映射到 v2-node 协议值；M3 只支持 OpenAI 兼容。
func providerProtocolForNode(protocol string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "openai":
		return "openai-chat", true
	default:
		return "", false
	}
}

// buildProviderConfigData 构造 provider.config.data；凭据用会话密钥加密，明文不入帧。
func buildProviderConfigData(p store.LLMProvider, nodeID string, key []byte) (map[string]any, error) {
	proto, ok := providerProtocolForNode(p.Protocol)
	if !ok {
		return nil, ErrProviderUnsupported
	}
	apiKeySealed, err := sealWithKeyNonce(key, ProviderAAD(nodeID, p.ID, "apiKey"), p.APIKey, randomNonce())
	if err != nil {
		return nil, err
	}
	authTokenSealed, err := sealWithKeyNonce(key, ProviderAAD(nodeID, p.ID, "authToken"), p.AuthToken, randomNonce())
	if err != nil {
		return nil, err
	}
	data := map[string]any{
		"providerId":    p.ID,
		"configVersion": 1,
		"protocol":      proto,
		"baseUrl":       p.BaseURL,
		"model":         p.Model,
		"authScheme":    "bearer",
		"keyVersion":    providerKeyVersion(p),
		"sealed": map[string]any{
			"apiKey":    apiKeySealed,
			"authToken": authTokenSealed,
		},
	}
	if p.KeyRotatedAt != nil {
		data["keyRotatedAt"] = providerKeyTimeString(p.KeyRotatedAt)
	}
	if p.KeyExpiresAt != nil {
		data["keyExpiresAt"] = providerKeyTimeString(p.KeyExpiresAt)
	}
	return data, nil
}

// pushProviderFrameOnline 用当前连接的会话密钥加密并发送 provider.config。
func (m *Module) pushProviderFrameOnline(ctx context.Context, nodeID string, p store.LLMProvider, res *ProviderPushResult, ownerUserID string) {
	key, ok := m.hub.SessionKey(nodeID)
	if !ok {
		m.queueProviderConfig(ctx, nodeID, p, res)
		return
	}
	data, err := buildProviderConfigData(p, nodeID, key)
	if err != nil {
		return
	}
	raw, err := encodeEnvelope(newEnvelope(v2proto.MsgProviderConfig, nodeID, "", data))
	if err != nil {
		return
	}
	if err := m.hub.Send(nodeID, raw); err != nil {
		m.queueProviderConfig(ctx, nodeID, p, res)
		return
	}
	res.Pushed = append(res.Pushed, p.ID)
	m.recordAudit(ctx, nodeID, ownerUserID, "provider.push", map[string]any{
		"providerId": p.ID,
		"protocol":   p.Protocol,
		"keyVersion": providerKeyVersion(p),
		"mode":       "online",
	})
}

func (m *Module) queueProviderConfig(ctx context.Context, nodeID string, p store.LLMProvider, res *ProviderPushResult) {
	payload := map[string]any{
		"providerId":    p.ID,
		"protocol":      p.Protocol,
		"model":         p.Model,
		"configVersion": 1,
		"keyVersion":    providerKeyVersion(p),
	}
	if p.KeyExpiresAt != nil {
		payload["keyExpiresAt"] = providerKeyTimeString(p.KeyExpiresAt)
	}
	if err := m.queueNodeOutbox(ctx, nodeID, "", "provider.config", "provider.config:"+p.ID, payload); err != nil {
		return
	}
	res.Queued = append(res.Queued, p.ID)
}

// PushProvidersToNode 选择默认 provider + 该节点名下 bot 引用的 provider 下发。
// 在线：直接发 provider.config（凭据现加密）；离线：只把元信息入 node_outbox，重连补发时再加密。
func (m *Module) PushProvidersToNode(ctx context.Context, nodeID string) (ProviderPushResult, error) {
	res := newProviderPushResult()
	if m == nil || m.store == nil || m.ctx == nil || m.ctx.Store == nil {
		return res, nil
	}
	providers, err := m.ctx.Store.ListLLMProviders(ctx)
	if err != nil {
		return res, err
	}
	ownerUserID := m.nodeOwner(ctx, nodeID)
	selected := map[string]bool{}
	for _, p := range providers {
		if p.IsDefault {
			selected[p.ID] = true
		}
	}
	// 该节点名下 bot 的会话若引用 LLM_PROVIDER_ID，也一并下发。
	if bots, berr := m.botsAssignedToNode(ctx, nodeID); berr == nil {
		for _, bot := range bots {
			if pid := m.botModelProvider(ctx, bot); pid != "" {
				selected[pid] = true
			}
		}
	}
	online := m.hub != nil && m.hub.Online(nodeID)
	for _, p := range providers {
		if _, ok := providerProtocolForNode(p.Protocol); !ok {
			res.Skipped = append(res.Skipped, p.ID)
			continue
		}
		if !selected[p.ID] {
			continue
		}
		if online {
			m.pushProviderFrameOnline(ctx, nodeID, p, &res, ownerUserID)
		} else {
			m.queueProviderConfig(ctx, nodeID, p, &res)
			m.recordAudit(ctx, nodeID, ownerUserID, "provider.push", map[string]any{
				"providerId": p.ID,
				"protocol":   p.Protocol,
				"keyVersion": providerKeyVersion(p),
				"mode":       "queued",
			})
		}
	}
	return res, nil
}

// RotateProviderKey 手动轮转模型凭据（M5.4 / S6）：
//   - 用当前 secretbox 主密钥版本重新封装凭据（或采用 input 传入的新凭据），key_version+1；
//   - 写入 key_rotated_at=now、key_expires_at=now+90 天；
//   - 给目标节点推 provider.config（在线直发；离线入 outbox 以新版本补发）；
//   - 记 node_audit{event_type:"provider.rotate", detail:{providerId,keyVersion}}（只含元信息）。
func (m *Module) RotateProviderKey(ctx context.Context, nodeID, providerID string, input ProviderKeyRotationInput) (ProviderRotateResult, error) {
	var out ProviderRotateResult
	if m == nil || m.store == nil || m.ctx == nil || m.ctx.Store == nil {
		return out, errors.New("nodes module not ready")
	}
	nodeID = strings.TrimSpace(nodeID)
	providerID = strings.TrimSpace(providerID)
	if nodeID == "" {
		return out, ErrNotFound
	}
	if providerID == "" {
		return out, ErrProviderNotFound
	}
	p, ok, err := m.ctx.Store.GetLLMProvider(ctx, providerID)
	if err != nil {
		return out, err
	}
	if !ok {
		return out, ErrProviderNotFound
	}
	now := time.Now().UTC()
	nextVersion := providerKeyVersion(p) + 1
	apiKey := strings.TrimSpace(input.APIKey)
	if apiKey == "" {
		apiKey = p.APIKey
	}
	authToken := strings.TrimSpace(input.AuthToken)
	if authToken == "" {
		authToken = p.AuthToken
	}
	expiresAt := now.Add(ProviderKeyValidity)
	p.APIKey = apiKey
	p.AuthToken = authToken
	p.KeyVersion = nextVersion
	p.KeyRotatedAt = &now
	p.KeyExpiresAt = &expiresAt
	// 先落库（重新 secretbox.Seal，AAD 不变），再做下发；失败直接返回且不改审计。
	if err := m.ctx.Store.UpdateLLMProviderKeyRotation(ctx, p); err != nil {
		return out, err
	}
	ownerUserID := m.nodeOwner(ctx, nodeID)
	res := newProviderPushResult()
	if _, supported := providerProtocolForNode(p.Protocol); supported {
		if m.hub != nil && m.hub.Online(nodeID) {
			m.pushProviderFrameOnline(ctx, nodeID, p, &res, ownerUserID)
		} else {
			m.queueProviderConfig(ctx, nodeID, p, &res)
			m.recordAudit(ctx, nodeID, ownerUserID, "provider.push", map[string]any{
				"providerId": p.ID,
				"protocol":   p.Protocol,
				"keyVersion": p.KeyVersion,
				"mode":       "queued",
			})
		}
	}
	m.recordAudit(ctx, nodeID, ownerUserID, "provider.rotate", map[string]any{
		"providerId": p.ID,
		"keyVersion": p.KeyVersion,
	})
	out = ProviderRotateResult{
		ProviderID: p.ID,
		KeyVersion: p.KeyVersion,
		RotatedAt:  now,
		ExpiresAt:  expiresAt,
		Mode:       "skipped",
	}
	if len(res.Pushed) > 0 {
		out.Mode = "online"
		out.Pushed = true
	} else if len(res.Queued) > 0 {
		out.Mode = "queued"
		out.Queued = true
	}
	return out, nil
}

func (m *Module) botsAssignedToNode(ctx context.Context, nodeID string) ([]leasedBot, error) {
	rows, err := m.store.db.QueryContext(ctx, `SELECT `+leasedBotCols+` FROM bots WHERE owner_node_id = $1 ORDER BY id ASC`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]leasedBot, 0)
	for rows.Next() {
		bot, err := scanLeasedBot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, bot)
	}
	return out, rows.Err()
}

func (m *Module) nodeOwner(ctx context.Context, nodeID string) string {
	var owner string
	_ = m.store.db.QueryRowContext(ctx, `SELECT owner_user_id FROM runtime_nodes WHERE node_id = $1`, nodeID).Scan(&owner)
	return strings.TrimSpace(owner)
}

func (m *Module) queueNodeOutbox(ctx context.Context, nodeID, botID, kind, idempotencyKey string, payload map[string]any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if kind == "provider.revoke" {
		_, err = m.store.db.ExecContext(ctx, `
			INSERT INTO node_outbox (node_id, bot_id, kind, idempotency_key, payload_json)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (node_id, idempotency_key) DO NOTHING`,
			nodeID, botID, kind, idempotencyKey, string(raw))
		return err
	}
	_, err = m.store.db.ExecContext(ctx, `
		INSERT INTO node_outbox (node_id, bot_id, kind, idempotency_key, payload_json)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (node_id, idempotency_key)
		DO UPDATE SET payload_json = EXCLUDED.payload_json, status = 'pending', delivered_at = NULL`,
		nodeID, botID, kind, idempotencyKey, string(raw))
	return err
}

func (m *Module) recordAudit(ctx context.Context, nodeID, userID, eventType string, detail map[string]any) {
	// M4.6：写侧统一脱敏 + 截断（敏感键、nv1: 密文、单值 >512、总长 >4096）。
	raw, err := json.Marshal(sanitizeAuditDetailForWrite(detail))
	if err != nil {
		return
	}
	// detail 只含元信息：调用方不得放入明文凭据或 nv1: 密文（写侧已兜底）。
	_, _ = m.store.db.ExecContext(ctx, `
		INSERT INTO node_audit (node_id, user_id, event_type, detail)
		VALUES ($1, $2, $3, $4)`, nodeID, userID, eventType, string(raw))
}

// FlushProviderOutbox 在节点重连后用当前 token 现算密文，补发 provider 相关离线队列。
func (m *Module) FlushProviderOutbox(ctx context.Context, nodeID, token string) (ProviderPushResult, error) {
	res := newProviderPushResult()
	if m == nil || m.store == nil || m.ctx == nil || m.ctx.Store == nil || m.hub == nil {
		return res, nil
	}
	key, err := deriveNodeSessionKey(token, nodeID)
	if err != nil {
		return res, err
	}
	rows, err := m.store.db.QueryContext(ctx, `
		SELECT id, kind, payload_json FROM node_outbox
		WHERE node_id = $1 AND status = 'pending' AND kind IN ('provider.config', 'provider.revoke')
		ORDER BY id ASC`, nodeID)
	if err != nil {
		return res, err
	}
	type outboxRow struct {
		id      int64
		kind    string
		payload string
	}
	pending := make([]outboxRow, 0)
	for rows.Next() {
		var r outboxRow
		if err := rows.Scan(&r.id, &r.kind, &r.payload); err != nil {
			rows.Close()
			return res, err
		}
		pending = append(pending, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return res, err
	}
	for _, row := range pending {
		var payload map[string]any
		if err := json.Unmarshal([]byte(row.payload), &payload); err != nil {
			continue
		}
		providerID, _ := payload["providerId"].(string)
		if strings.TrimSpace(providerID) == "" {
			continue
		}
		var raw []byte
		var sendErr error
		switch row.kind {
		case "provider.config":
			p, ok, perr := m.ctx.Store.GetLLMProvider(ctx, providerID)
			if perr != nil || !ok {
				// 服务商已删除：标记投递以免重连反复重试（revoke 事件单独处理）。
				m.markOutboxDelivered(ctx, row.id)
				continue
			}
			data, berr := buildProviderConfigData(p, nodeID, key)
			if berr != nil {
				continue
			}
			raw, sendErr = encodeEnvelope(newEnvelope(v2proto.MsgProviderConfig, nodeID, "", data))
		case "provider.revoke":
			reason, _ := payload["reason"].(string)
			if reason == "" {
				reason = "revoked"
			}
			raw, sendErr = encodeEnvelope(newEnvelope(v2proto.MsgProviderRevoke, nodeID, "", map[string]any{
				"providerId": providerID,
				"reason":     reason,
			}))
		default:
			continue
		}
		if sendErr != nil {
			res.Queued = append(res.Queued, providerID)
			continue
		}
		if err := m.hub.Send(nodeID, raw); err != nil {
			res.Queued = append(res.Queued, providerID)
			continue
		}
		m.markOutboxDelivered(ctx, row.id)
		res.Pushed = append(res.Pushed, providerID)
	}
	return res, nil
}

func (m *Module) markOutboxDelivered(ctx context.Context, id int64) {
	_, _ = m.store.db.ExecContext(ctx, `
		UPDATE node_outbox SET status = 'delivered', delivered_at = NOW()
		WHERE id = $1 AND status = 'pending'`, id)
}

// RevokeProviderForNode 通知节点撤销某 provider（在线直发；离线入 node_outbox 幂等补发）。
func (m *Module) RevokeProviderForNode(ctx context.Context, nodeID, providerID, reason string) error {
	if m == nil || m.store == nil {
		return nil
	}
	if strings.TrimSpace(nodeID) == "" || strings.TrimSpace(providerID) == "" {
		return nil
	}
	if reason == "" {
		reason = "revoked"
	}
	ownerUserID := m.nodeOwner(ctx, nodeID)
	online := m.hub != nil && m.hub.Online(nodeID)
	if online {
		raw, err := encodeEnvelope(newEnvelope(v2proto.MsgProviderRevoke, nodeID, "", map[string]any{
			"providerId": providerID,
			"reason":     reason,
		}))
		if err == nil && m.hub.Send(nodeID, raw) == nil {
			m.markProviderRevokeDelivered(ctx, nodeID, providerID)
			m.recordAudit(ctx, nodeID, ownerUserID, "provider.revoke", map[string]any{
				"providerId": providerID,
				"reason":     reason,
				"mode":       "online",
			})
			return nil
		}
	}
	if err := m.queueNodeOutbox(ctx, nodeID, "", "provider.revoke", "provider.revoke:"+providerID, map[string]any{
		"providerId": providerID,
		"reason":     reason,
	}); err != nil {
		return err
	}
	m.recordAudit(ctx, nodeID, ownerUserID, "provider.revoke", map[string]any{
		"providerId": providerID,
		"reason":     reason,
		"mode":       "queued",
	})
	return nil
}

func (m *Module) markProviderRevokeDelivered(ctx context.Context, nodeID, providerID string) {
	_, _ = m.store.db.ExecContext(ctx, `
		UPDATE node_outbox SET status = 'delivered', delivered_at = NOW()
		WHERE node_id = $1 AND kind = 'provider.revoke' AND idempotency_key = $2 AND status = 'pending'`,
		nodeID, "provider.revoke:"+providerID)
}

// OnProviderChange 是 llmconfig 模块的可选回调（不阻塞主流程、出错不冒泡）。
// ownerUserID 名下的节点：created/updated 重推 provider.config，deleted 下发 provider.revoke。
func (m *Module) OnProviderChange(ownerUserID, providerID, event string) {
	if m == nil || m.store == nil || m.ctx == nil || m.hub == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := m.store.db.QueryContext(ctx, `SELECT node_id FROM runtime_nodes WHERE owner_user_id = $1`, strings.TrimSpace(ownerUserID))
	if err != nil {
		return
	}
	nodeIDs := make([]string, 0)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil && id != "" {
			nodeIDs = append(nodeIDs, id)
		}
	}
	rows.Close()
	for _, nodeID := range nodeIDs {
		if event == "deleted" {
			_ = m.RevokeProviderForNode(ctx, nodeID, providerID, "deleted")
			continue
		}
		_, _ = m.PushProvidersToNode(ctx, nodeID)
	}
}
