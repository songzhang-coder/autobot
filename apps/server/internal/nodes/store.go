package nodes

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	nodeTokenPrefix   = "nt_"
	nodeTokenEntropy  = 32
	nodeTokenPrefixLn = 8
)

var (
	// ErrNotFound 节点或令牌不存在，或不属于当前用户（对外不可区分）。
	ErrNotFound = errors.New("node not found")
	// ErrNodeExists 同一 nodeId 已存在（全局唯一）。
	ErrNodeExists = errors.New("node already exists")
	// ErrInvalidNodeID nodeId 不符合 runtime 稳定 deviceId 规则（rt- + 16 hex）。
	ErrInvalidNodeID = errors.New("nodeId must be rt- + 16 lowercase hex")
	// ErrInvalidToken 令牌未知（不存在/格式错误）。
	ErrInvalidToken = errors.New("invalid node token")
	// ErrTokenRevoked 令牌已吊销。
	ErrTokenRevoked = errors.New("node token revoked")
	// ErrTokenExpired 令牌已过期。
	ErrTokenExpired = errors.New("node token expired")
	// ErrInvalidNodeName 节点名称必须为 1..64 个字符（去首尾空白后）。
	ErrInvalidNodeName = errors.New("node name must be 1..64 characters")
)

// Node 是 runtime_nodes 的一行（含令牌视图，不含任何明文/哈希）。
type Node struct {
	ID              string
	NodeID          string
	OwnerUserID     string
	Name            string
	Platform        string
	Version         string
	ProtocolVersion int
	Capabilities    []string
	Status          string
	LastSeenAt      *time.Time
	ConnectedAt     *time.Time
	CreatedAt       time.Time
	UpdatedAt       time.Time
	Tokens          []Token
}

// Token 是 runtime_node_tokens 的一行（不含 token_hash/明文）。
type Token struct {
	ID          string
	NodeID      string
	TokenPrefix string
	CreatedAt   time.Time
	LastUsedAt  *time.Time
	RevokedAt   *time.Time
	ExpiresAt   *time.Time
	RotatedFrom string
}

// IssuedToken 签发结果：Token 元数据 + 仅本次返回的 Secret 明文。
type IssuedToken struct {
	Token     Token
	Secret    string
	ExpiresAt *time.Time
}

// TokenAuth 令牌校验通过后的调用方身份。
type TokenAuth struct {
	TokenID     string
	NodeID      string
	OwnerUserID string
	TokenPrefix string
}

// IssueTokenOptions 签发选项：默认不过期；Rotate=true 先吊销该节点全部活跃令牌。
type IssueTokenOptions struct {
	Rotate    bool
	ExpiresAt *time.Time
}

// HelloInfo 是 node.hello 带来的节点元数据。
type HelloInfo struct {
	Platform        string
	Version         string
	ProtocolVersion int
	Capabilities    []string
}

// Store 读写 runtime_nodes / runtime_node_tokens。
type Store struct {
	db *sql.DB
}

// NewStore 基于已有连接池构造节点存储。
func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

func validNodeID(nodeID string) bool {
	if len(nodeID) != 19 || !strings.HasPrefix(nodeID, "rt-") {
		return false
	}
	for _, r := range nodeID[3:] {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func tokenHashHex(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func newTokenSecret() (string, error) {
	buf := make([]byte, nodeTokenEntropy)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate node token: %w", err)
	}
	return nodeTokenPrefix + base64.RawURLEncoding.EncodeToString(buf), nil
}

// CreateNode 创建节点（status=offline）。nodeId 必须是 runtime 稳定 deviceId。
func (s *Store) CreateNode(ctx context.Context, ownerUserID, nodeID, name string) (Node, error) {
	ownerUserID = strings.TrimSpace(ownerUserID)
	nodeID = strings.TrimSpace(nodeID)
	name = strings.TrimSpace(name)
	if ownerUserID == "" {
		return Node{}, ErrNotFound
	}
	if !validNodeID(nodeID) {
		return Node{}, ErrInvalidNodeID
	}
	var exists bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM runtime_nodes WHERE node_id = $1)`, nodeID).Scan(&exists); err != nil {
		return Node{}, err
	}
	if exists {
		return Node{}, ErrNodeExists
	}
	id := uuid.NewString()
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO runtime_nodes (id, node_id, owner_user_id, name, platform, version, protocol_version, capabilities, status)
		VALUES ($1, $2, $3, $4, '', '', 2, '[]', 'offline')`,
		id, nodeID, ownerUserID, name)
	if err != nil {
		if strings.Contains(err.Error(), "23505") || strings.Contains(err.Error(), "duplicate key") {
			return Node{}, ErrNodeExists
		}
		return Node{}, err
	}
	return s.GetNode(ctx, ownerUserID, id)
}

// GetNode 按 UUID 或 node_id 取节点（仅限 owner），附带令牌列表。
func (s *Store) GetNode(ctx context.Context, ownerUserID, ref string) (Node, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, node_id, owner_user_id, name, platform, version, protocol_version, capabilities,
		       status, last_seen_at, connected_at, created_at, updated_at
		FROM runtime_nodes
		WHERE owner_user_id = $1 AND (id = $2 OR node_id = $2)`,
		strings.TrimSpace(ownerUserID), strings.TrimSpace(ref))
	node, err := scanNode(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Node{}, ErrNotFound
	}
	if err != nil {
		return Node{}, err
	}
	tokens, err := s.listTokens(ctx, node.NodeID)
	if err != nil {
		return Node{}, err
	}
	node.Tokens = tokens
	return node, nil
}

// ListNodes 列出当前用户的全部节点（最近更新在前），每个节点附带令牌列表。
func (s *Store) ListNodes(ctx context.Context, ownerUserID string) ([]Node, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, node_id, owner_user_id, name, platform, version, protocol_version, capabilities,
		       status, last_seen_at, connected_at, created_at, updated_at
		FROM runtime_nodes
		WHERE owner_user_id = $1
		ORDER BY updated_at DESC, id DESC`, strings.TrimSpace(ownerUserID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Node, 0)
	for rows.Next() {
		node, err := scanNode(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, node)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		tokens, err := s.listTokens(ctx, out[i].NodeID)
		if err != nil {
			return nil, err
		}
		out[i].Tokens = tokens
	}
	return out, nil
}

// DeleteNode 删除节点（令牌随外键级联删除）。返回被删节点（供调用方踢连接）。
func (s *Store) DeleteNode(ctx context.Context, ownerUserID, ref string) (Node, error) {
	node, err := s.GetNode(ctx, ownerUserID, ref)
	if err != nil {
		return Node{}, err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM runtime_nodes WHERE id = $1 AND owner_user_id = $2`, node.ID, node.OwnerUserID); err != nil {
		return Node{}, err
	}
	return node, nil
}

// RenameNode 修改节点展示名（仅 owner）。名称去首尾空白后必须为 1..64 个字符。
func (s *Store) RenameNode(ctx context.Context, ownerUserID, ref, name string) (Node, error) {
	node, err := s.GetNode(ctx, ownerUserID, ref)
	if err != nil {
		return Node{}, err
	}
	name = strings.TrimSpace(name)
	runeCount := len([]rune(name))
	if runeCount == 0 || runeCount > maxNodeNameRunes {
		return Node{}, ErrInvalidNodeName
	}
	if _, err := s.db.ExecContext(ctx, `
		UPDATE runtime_nodes SET name = $2, updated_at = NOW()
		WHERE id = $1 AND owner_user_id = $3`, node.ID, name, node.OwnerUserID); err != nil {
		return Node{}, err
	}
	return s.GetNode(ctx, ownerUserID, node.ID)
}

// CountAssignedBots 统计当前用户各节点名下的 bot 数量（key 为节点稳定 nodeId）。
func (s *Store) CountAssignedBots(ctx context.Context, ownerUserID string) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT COALESCE(owner_node_id, ''), COUNT(*)
		FROM bots
		WHERE owner_user_id = $1 AND COALESCE(owner_node_id, '') <> ''
		GROUP BY COALESCE(owner_node_id, '')`, strings.TrimSpace(ownerUserID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]int)
	for rows.Next() {
		var (
			nodeID string
			count  int
		)
		if err := rows.Scan(&nodeID, &count); err != nil {
			return nil, err
		}
		if nodeID == "" {
			continue
		}
		out[nodeID] = count
	}
	return out, rows.Err()
}

func (s *Store) listTokens(ctx context.Context, nodeID string) ([]Token, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, node_id, token_prefix, created_at, last_used_at, revoked_at, expires_at, rotated_from
		FROM runtime_node_tokens
		WHERE node_id = $1
		ORDER BY created_at DESC, id DESC`, nodeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Token, 0)
	for rows.Next() {
		var tok Token
		if err := rows.Scan(&tok.ID, &tok.NodeID, &tok.TokenPrefix, &tok.CreatedAt, &tok.LastUsedAt, &tok.RevokedAt, &tok.ExpiresAt, &tok.RotatedFrom); err != nil {
			return nil, err
		}
		out = append(out, tok)
	}
	return out, rows.Err()
}

// IssueToken 为节点签发新令牌：明文只返回一次，库内只存 SHA-256 与前 8 字符前缀。
func (s *Store) IssueToken(ctx context.Context, ownerUserID, ref string, opts IssueTokenOptions) (IssuedToken, error) {
	node, err := s.GetNode(ctx, ownerUserID, ref)
	if err != nil {
		return IssuedToken{}, err
	}
	rotatedFrom := ""
	if opts.Rotate {
		_ = s.db.QueryRowContext(ctx, `
			SELECT id FROM runtime_node_tokens
			WHERE node_id = $1 AND revoked_at IS NULL
			ORDER BY created_at DESC, id DESC LIMIT 1`, node.NodeID).Scan(&rotatedFrom)
		if _, err := s.db.ExecContext(ctx, `
			UPDATE runtime_node_tokens SET revoked_at = NOW()
			WHERE node_id = $1 AND revoked_at IS NULL`, node.NodeID); err != nil {
			return IssuedToken{}, err
		}
	}
	secret, err := newTokenSecret()
	if err != nil {
		return IssuedToken{}, err
	}
	id := uuid.NewString()
	prefix := secret[:nodeTokenPrefixLn]
	hash := tokenHashHex(secret)
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO runtime_node_tokens (id, node_id, token_hash, token_prefix, expires_at, rotated_from)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		id, node.NodeID, hash, prefix, opts.ExpiresAt, rotatedFrom)
	if err != nil {
		return IssuedToken{}, err
	}
	tokens, err := s.listTokens(ctx, node.NodeID)
	if err != nil {
		return IssuedToken{}, err
	}
	var issued Token
	for _, tok := range tokens {
		if tok.ID == id {
			issued = tok
			break
		}
	}
	return IssuedToken{Token: issued, Secret: secret, ExpiresAt: opts.ExpiresAt}, nil
}

// VerifyToken 校验 Bearer 令牌：未知/吊销/过期分别返回对应错误；成功后刷新 last_used_at。
func (s *Store) VerifyToken(ctx context.Context, raw string) (TokenAuth, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return TokenAuth{}, ErrInvalidToken
	}
	hash := tokenHashHex(raw)
	var (
		auth       TokenAuth
		storedHash string
		revokedAt  *time.Time
		expiresAt  *time.Time
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT t.id, t.node_id, t.token_hash, t.token_prefix, t.revoked_at, t.expires_at, n.owner_user_id
		FROM runtime_node_tokens t
		JOIN runtime_nodes n ON n.node_id = t.node_id
		WHERE t.token_hash = $1`, hash).Scan(
		&auth.TokenID, &auth.NodeID, &storedHash, &auth.TokenPrefix, &revokedAt, &expiresAt, &auth.OwnerUserID)
	if errors.Is(err, sql.ErrNoRows) {
		return TokenAuth{}, ErrInvalidToken
	}
	if err != nil {
		return TokenAuth{}, err
	}
	if subtle.ConstantTimeCompare([]byte(storedHash), []byte(hash)) != 1 {
		return TokenAuth{}, ErrInvalidToken
	}
	if revokedAt != nil {
		return TokenAuth{}, ErrTokenRevoked
	}
	if expiresAt != nil && !time.Now().Before(*expiresAt) {
		return TokenAuth{}, ErrTokenExpired
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE runtime_node_tokens SET last_used_at = NOW() WHERE id = $1`, auth.TokenID); err != nil {
		return TokenAuth{}, err
	}
	return auth, nil
}

// ExpiredToken 是一个到期待吊销的节点令牌（只含 id 与 nodeId，不含明文）。
type ExpiredToken struct {
	TokenID string
	NodeID  string
}

// RevokeExpiredTokens 把已过期且未吊销的令牌置 revoked_at 并返回受影响令牌，
// 供后台 sweep 踢掉使用该令牌的连接（4002 auth_revoked）。
func (s *Store) RevokeExpiredTokens(ctx context.Context) ([]ExpiredToken, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("nodes store is not initialized")
	}
	rows, err := s.db.QueryContext(ctx, `
		UPDATE runtime_node_tokens
		SET revoked_at = NOW()
		WHERE expires_at IS NOT NULL AND expires_at < NOW() AND revoked_at IS NULL
		RETURNING id, node_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ExpiredToken, 0)
	for rows.Next() {
		var tok ExpiredToken
		if err := rows.Scan(&tok.TokenID, &tok.NodeID); err != nil {
			return nil, err
		}
		out = append(out, tok)
	}
	return out, rows.Err()
}

// RevokeToken 吊销指定令牌（幂等：已吊销返回原记录）；其他用户/不存在返回 ErrNotFound。
func (s *Store) RevokeToken(ctx context.Context, ownerUserID, ref, tokenID string) (Token, error) {
	node, err := s.GetNode(ctx, ownerUserID, ref)
	if err != nil {
		return Token{}, err
	}
	for _, tok := range node.Tokens {
		if tok.ID != tokenID {
			continue
		}
		if tok.RevokedAt == nil {
			if _, err := s.db.ExecContext(ctx, `
				UPDATE runtime_node_tokens SET revoked_at = NOW()
				WHERE id = $1 AND node_id = $2 AND revoked_at IS NULL`, tokenID, node.NodeID); err != nil {
				return Token{}, err
			}
			now := time.Now()
			tok.RevokedAt = &now
		}
		return tok, nil
	}
	return Token{}, ErrNotFound
}

// UpsertOnHello 在握手成功时更新节点元数据并标记在线。
func (s *Store) UpsertOnHello(ctx context.Context, nodeID string, info HelloInfo) error {
	caps := info.Capabilities
	if caps == nil {
		caps = []string{}
	}
	rawCaps, err := json.Marshal(caps)
	if err != nil {
		return err
	}
	version := info.Version
	if len(version) > 128 {
		version = version[:128]
	}
	platform := info.Platform
	if len(platform) > 128 {
		platform = platform[:128]
	}
	protocolVersion := info.ProtocolVersion
	if protocolVersion <= 0 {
		protocolVersion = 2
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE runtime_nodes
		SET platform = $2, version = $3, protocol_version = $4, capabilities = $5,
		    status = 'online', last_seen_at = NOW(), connected_at = NOW(), updated_at = NOW()
		WHERE node_id = $1`,
		nodeID, platform, version, protocolVersion, string(rawCaps))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// TouchHeartbeat 刷新心跳时间戳。
func (s *Store) TouchHeartbeat(ctx context.Context, nodeID string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE runtime_nodes SET last_seen_at = NOW(), updated_at = NOW(), status = 'online'
		WHERE node_id = $1`, nodeID)
	return err
}

// SetOnline 更新节点在线状态。
func (s *Store) SetOnline(ctx context.Context, nodeID string, online bool) error {
	status := "offline"
	if online {
		status = "online"
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE runtime_nodes SET status = $2, updated_at = NOW() WHERE node_id = $1`, nodeID, status)
	return err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanNode(sc rowScanner) (Node, error) {
	var (
		node     Node
		rawCaps  string
		lastSeen sql.NullTime
		connAt   sql.NullTime
	)
	if err := sc.Scan(
		&node.ID, &node.NodeID, &node.OwnerUserID, &node.Name, &node.Platform, &node.Version,
		&node.ProtocolVersion, &rawCaps, &node.Status, &lastSeen, &connAt, &node.CreatedAt, &node.UpdatedAt,
	); err != nil {
		return Node{}, err
	}
	if lastSeen.Valid {
		t := lastSeen.Time
		node.LastSeenAt = &t
	}
	if connAt.Valid {
		t := connAt.Time
		node.ConnectedAt = &t
	}
	if err := json.Unmarshal([]byte(rawCaps), &node.Capabilities); err != nil || node.Capabilities == nil {
		node.Capabilities = []string{}
	}
	return node, nil
}
