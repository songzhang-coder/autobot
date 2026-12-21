package nodes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"autoai/agent/internal/common/store"
	"autoai/agent/internal/common/v2proto"

	"github.com/google/uuid"
)

const (
	defaultLeaseSec = 90
	// kernel.KeyModelProviderID 的取值（避免 nodes 反向依赖 kernel 包）。
	sessionEnvModelProviderID = "LLM_PROVIDER_ID"
	botStatusPaused           = "paused"
)

var (
	// ErrBotNotFound bot 不存在。
	ErrBotNotFound = errors.New("bot not found")
	// ErrBotForbidden bot 不属于当前用户。
	ErrBotForbidden = errors.New("bot does not belong to current user")
	// ErrBotAssigned bot 已绑定到其它节点且租约未过期。
	ErrBotAssigned = errors.New("bot is assigned to another node")
	// ErrBotNotAssigned bot 当前未分配给该节点。
	ErrBotNotAssigned = errors.New("bot is not assigned to this node")
)

// leasedBot 是 bots 表在节点分配视角下的一行。
type leasedBot struct {
	ID             string
	OwnerUserID    string
	Title          string
	SessionID      string
	Status         string
	WakeText       string
	WakeCron       string
	ConfigVersion  int64
	OwnerNodeID    string
	LeaseExpiresAt *time.Time
}

// AssignedBot 是节点 bot 列表/分配结果视图。
type AssignedBot struct {
	BotID          string     `json:"botId"`
	Title          string     `json:"title"`
	OwnerNodeID    string     `json:"ownerNodeId"`
	ConfigVersion  int64      `json:"configVersion"`
	LeaseExpiresAt *time.Time `json:"leaseExpiresAt"`
}

func (m *Module) leaseSec() int {
	if m.opts.LeaseSec > 0 {
		return m.opts.LeaseSec
	}
	return defaultLeaseSec
}

func (m *Module) leaseDuration() time.Duration {
	return time.Duration(m.leaseSec()) * time.Second
}

const leasedBotCols = `id, owner_user_id, title, session_id, status, wake_text, COALESCE(wake_cron, ''), config_version, COALESCE(owner_node_id, ''), lease_expires_at`

type rowScannerBot interface {
	Scan(dest ...any) error
}

func scanLeasedBot(sc rowScannerBot) (leasedBot, error) {
	var (
		b     leasedBot
		lease sql.NullTime
	)
	if err := sc.Scan(&b.ID, &b.OwnerUserID, &b.Title, &b.SessionID, &b.Status, &b.WakeText, &b.WakeCron, &b.ConfigVersion, &b.OwnerNodeID, &lease); err != nil {
		return leasedBot{}, err
	}
	if lease.Valid {
		t := lease.Time
		b.LeaseExpiresAt = &t
	}
	return b, nil
}

func (m *Module) loadLeasedBot(ctx context.Context, botID string) (leasedBot, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return leasedBot{}, ErrBotNotFound
	}
	row := m.store.db.QueryRowContext(ctx, `SELECT `+leasedBotCols+` FROM bots WHERE id = $1`, botID)
	bot, err := scanLeasedBot(row)
	if errors.Is(err, sql.ErrNoRows) {
		return leasedBot{}, ErrBotNotFound
	}
	if err != nil {
		return leasedBot{}, err
	}
	return bot, nil
}

func (m *Module) requireOwnedBot(ctx context.Context, userID, botID string) (leasedBot, error) {
	bot, err := m.loadLeasedBot(ctx, botID)
	if err != nil {
		return leasedBot{}, err
	}
	if bot.OwnerUserID != strings.TrimSpace(userID) {
		return leasedBot{}, ErrBotForbidden
	}
	return bot, nil
}

func (m *Module) botModelProvider(ctx context.Context, bot leasedBot) string {
	if m.ctx == nil || m.ctx.Store == nil || strings.TrimSpace(bot.SessionID) == "" {
		return ""
	}
	env, err := m.ctx.Store.GetSessionOverrideEnv(ctx, bot.OwnerUserID, bot.SessionID)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(env[sessionEnvModelProviderID])
}

// buildBotFields 生成下发载荷里的 bot 配置对象（字段对齐 docs/ws-v2-node-protocol.md §6）。
func (m *Module) buildBotFields(ctx context.Context, bot leasedBot) map[string]any {
	entries := store.ParseWakeCron(bot.WakeCron)
	if entries == nil {
		entries = []store.WakeCronEntry{}
	}
	enabled := bot.Status != botStatusPaused
	model := m.botModelProvider(ctx, bot)
	return map[string]any{
		"name":     bot.Title,
		"enabled":  enabled,
		"model":    model,
		"wakeText": bot.WakeText,
		"wakeCron": entries,
		"tools": map[string]any{
			"allowWrite":   true,
			"allowListDir": true,
			"allowStat":    true,
			"exec": map[string]any{
				"enabled": false,
				"allow":   []string{},
			},
		},
		"context": map[string]any{
			"maxChars":        24000,
			"toolResultChars": 4000,
			"memoryMaxChars":  4000,
			"titleMaxChars":   24,
		},
	}
}

func (m *Module) botAssignData(ctx context.Context, bot leasedBot) map[string]any {
	return map[string]any{
		"botId":         bot.ID,
		"configVersion": bot.ConfigVersion,
		"leaseSec":      m.leaseSec(),
		"bot":           m.buildBotFields(ctx, bot),
	}
}

func (m *Module) botConfigData(ctx context.Context, bot leasedBot) map[string]any {
	return map[string]any{
		"botId":         bot.ID,
		"configVersion": bot.ConfigVersion,
		"leaseSec":      m.leaseSec(),
		"patch":         m.buildBotFields(ctx, bot),
	}
}

func newEnvelope(msgType v2proto.MessageType, nodeID, botID string, data map[string]any) *v2proto.Envelope {
	env := &v2proto.Envelope{
		V:      v2proto.ProtocolVersion,
		Type:   msgType,
		ID:     uuid.NewString(),
		TS:     time.Now().UTC().Format(time.RFC3339),
		NodeID: nodeID,
		Data:   data,
	}
	env.BotID = botID
	return env
}

func encodeEnvelope(env *v2proto.Envelope) ([]byte, error) {
	return v2proto.Encode(env)
}

// pushBotFrames 向在线节点发送 bot.assign + bot.config（离线则留给重连时补发）。
func (m *Module) pushBotFrames(ctx context.Context, nodeID string, bot leasedBot) {
	if m.hub == nil || !m.hub.Online(nodeID) {
		return
	}
	frames := []*v2proto.Envelope{
		newEnvelope(v2proto.MsgBotAssign, nodeID, bot.ID, m.botAssignData(ctx, bot)),
		newEnvelope(v2proto.MsgBotConfig, nodeID, bot.ID, m.botConfigData(ctx, bot)),
	}
	for _, env := range frames {
		raw, err := encodeEnvelope(env)
		if err != nil {
			continue
		}
		_ = m.hub.Send(nodeID, raw)
	}
}

func (m *Module) sendBotRevoke(nodeID, botID, reason string) {
	if m.hub == nil || !m.hub.Online(nodeID) {
		return
	}
	env := newEnvelope(v2proto.MsgBotRevoke, nodeID, botID, map[string]any{
		"botId":  botID,
		"reason": reason,
	})
	if raw, err := encodeEnvelope(env); err == nil {
		_ = m.hub.Send(nodeID, raw)
	}
}

// AssignBot 把 bot 分配给节点。一个 bot 同时只属于一个节点：
// 已分配给其它节点且租约未过期时返回 ErrBotAssigned；租约已过期允许重指派（旧节点不再收到该 bot）。
func (m *Module) AssignBot(ctx context.Context, userID, nodeRef, botID string) (AssignedBot, error) {
	node, err := m.store.GetNode(ctx, userID, nodeRef)
	if err != nil {
		return AssignedBot{}, err
	}
	bot, err := m.requireOwnedBot(ctx, userID, botID)
	if err != nil {
		return AssignedBot{}, err
	}
	now := time.Now()
	if bot.OwnerNodeID != "" && bot.OwnerNodeID != node.NodeID && bot.LeaseExpiresAt != nil && bot.LeaseExpiresAt.After(now) {
		return AssignedBot{}, ErrBotAssigned
	}
	var (
		version int64
		lease   time.Time
	)
	err = m.store.db.QueryRowContext(ctx, `
		UPDATE bots
		SET owner_node_id = $2,
		    lease_expires_at = NOW() + make_interval(secs => $3),
		    config_version = config_version + 1,
		    updated_at = $4
		WHERE id = $1
		RETURNING config_version, lease_expires_at`,
		bot.ID, node.NodeID, m.leaseSec(), time.Now().UTC().Format(time.RFC3339)).Scan(&version, &lease)
	if err != nil {
		return AssignedBot{}, err
	}
	bot.OwnerNodeID = node.NodeID
	bot.ConfigVersion = version
	bot.LeaseExpiresAt = &lease
	m.pushBotFrames(ctx, node.NodeID, bot)
	return AssignedBot{
		BotID:          bot.ID,
		Title:          bot.Title,
		OwnerNodeID:    node.NodeID,
		ConfigVersion:  version,
		LeaseExpiresAt: &lease,
	}, nil
}

// UnassignBot 解绑 bot 并通知节点 revoke；bot 未分配给该节点时返回 ErrBotNotAssigned。
func (m *Module) UnassignBot(ctx context.Context, userID, nodeRef, botID string) error {
	node, err := m.store.GetNode(ctx, userID, nodeRef)
	if err != nil {
		return err
	}
	bot, err := m.requireOwnedBot(ctx, userID, botID)
	if err != nil {
		return err
	}
	if bot.OwnerNodeID != node.NodeID {
		return ErrBotNotAssigned
	}
	if _, err := m.store.db.ExecContext(ctx, `
		UPDATE bots
		SET owner_node_id = '', lease_expires_at = NULL, config_version = config_version + 1, updated_at = $2
		WHERE id = $1`, bot.ID, time.Now().UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	m.sendBotRevoke(node.NodeID, bot.ID, "unassigned")
	return nil
}

// ListNodeBots 列出节点当前绑定的 bot（按 botId 升序）。
func (m *Module) ListNodeBots(ctx context.Context, userID, nodeRef string) ([]AssignedBot, error) {
	node, err := m.store.GetNode(ctx, userID, nodeRef)
	if err != nil {
		return nil, err
	}
	rows, err := m.store.db.QueryContext(ctx, `SELECT `+leasedBotCols+` FROM bots WHERE owner_node_id = $1 ORDER BY id ASC`, node.NodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AssignedBot, 0)
	for rows.Next() {
		bot, err := scanLeasedBot(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, AssignedBot{
			BotID:          bot.ID,
			Title:          bot.Title,
			OwnerNodeID:    bot.OwnerNodeID,
			ConfigVersion:  bot.ConfigVersion,
			LeaseExpiresAt: bot.LeaseExpiresAt,
		})
	}
	return out, rows.Err()
}

// ReclaimExpiredLeases 回收租约已过期的 bot 绑定（owner_node_id 清空，可重新指派；
// 不自动下发其它节点，直到显式指派）。
func (m *Module) ReclaimExpiredLeases(ctx context.Context) (int64, error) {
	res, err := m.store.db.ExecContext(ctx, `
		UPDATE bots
		SET owner_node_id = '', lease_expires_at = NULL, config_version = config_version + 1, updated_at = $1
		WHERE owner_node_id <> '' AND lease_expires_at IS NOT NULL AND lease_expires_at < NOW()`,
		time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// releaseNodeBots 清空某节点名下的全部 bot 绑定（删除节点时调用）。
func (m *Module) releaseNodeBots(ctx context.Context, nodeID string) {
	_, _ = m.store.db.ExecContext(ctx, `
		UPDATE bots
		SET owner_node_id = '', lease_expires_at = NULL, config_version = config_version + 1, updated_at = $2
		WHERE owner_node_id = $1`, nodeID, time.Now().UTC().Format(time.RFC3339))
}

// renewNodeLeases 心跳续租：把该节点名下 bot 的租约续到 now + leaseSec。
func (m *Module) renewNodeLeases(ctx context.Context, nodeID string) error {
	_, err := m.store.db.ExecContext(ctx, `
		UPDATE bots SET lease_expires_at = NOW() + make_interval(secs => $2)
		WHERE owner_node_id = $1`, nodeID, m.leaseSec())
	return err
}

// botsOwnedByNode 返回某节点名下租约未过期的 bot（供握手 welcome/重连补发）。
func (m *Module) botsOwnedByNode(ctx context.Context, nodeID string) ([]leasedBot, error) {
	rows, err := m.store.db.QueryContext(ctx, `
		SELECT `+leasedBotCols+` FROM bots
		WHERE owner_node_id = $1 AND (lease_expires_at IS NULL OR lease_expires_at > NOW())
		ORDER BY id ASC`, nodeID)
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

// encodeBotFrames 生成 bot.assign + bot.config 帧（供握手补发与测试使用）。
func (m *Module) encodeBotFrames(ctx context.Context, nodeID string, bot leasedBot) ([][]byte, error) {
	frames := make([][]byte, 0, 2)
	for _, env := range []*v2proto.Envelope{
		newEnvelope(v2proto.MsgBotAssign, nodeID, bot.ID, m.botAssignData(ctx, bot)),
		newEnvelope(v2proto.MsgBotConfig, nodeID, bot.ID, m.botConfigData(ctx, bot)),
	} {
		raw, err := encodeEnvelope(env)
		if err != nil {
			return nil, fmt.Errorf("encode bot frame: %w", err)
		}
		frames = append(frames, raw)
	}
	return frames, nil
}
