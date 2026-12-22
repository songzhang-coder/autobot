package nodes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"autoai/agent/internal/common/v2proto"
	"autoai/agent/internal/testdb"
)

const testNodeID = "rt-0123456789abcdef"

func testStore(t *testing.T) *Store {
	t.Helper()
	st := NewStore(testdb.OpenDB(t))
	if _, err := st.db.Exec(`DELETE FROM runtime_node_tokens; DELETE FROM runtime_nodes`); err != nil {
		t.Fatalf("reset nodes tables: %v", err)
	}
	return st
}

func sha256Hex(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func TestCreateNodeValidationAndOwnership(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()

	if _, err := st.CreateNode(ctx, "alice", "not-a-node-id", "x"); !errors.Is(err, ErrInvalidNodeID) {
		t.Fatalf("invalid nodeId error = %v, want ErrInvalidNodeID", err)
	}
	if _, err := st.CreateNode(ctx, "alice", "rt-XYZ", "x"); !errors.Is(err, ErrInvalidNodeID) {
		t.Fatalf("short nodeId error = %v, want ErrInvalidNodeID", err)
	}

	node, err := st.CreateNode(ctx, "alice", testNodeID, "office-mac")
	if err != nil {
		t.Fatalf("create node: %v", err)
	}
	if node.ID == "" || node.ID == node.NodeID {
		t.Fatalf("runtime_nodes.id should be UUID, got %q", node.ID)
	}
	if node.OwnerUserID != "alice" || node.Status != "offline" || node.ProtocolVersion != 2 {
		t.Fatalf("unexpected node: %+v", node)
	}
	if _, err := st.CreateNode(ctx, "alice", testNodeID, "again"); !errors.Is(err, ErrNodeExists) {
		t.Fatalf("duplicate node error = %v, want ErrNodeExists", err)
	}

	// 归属隔离：其他用户按 UUID 或 nodeId 都查不到。
	for _, ref := range []string{node.ID, node.NodeID} {
		if _, err := st.GetNode(ctx, "bob", ref); !errors.Is(err, ErrNotFound) {
			t.Fatalf("bob get %s: %v, want ErrNotFound", ref, err)
		}
		if _, err := st.DeleteNode(ctx, "bob", ref); !errors.Is(err, ErrNotFound) {
			t.Fatalf("bob delete %s: %v, want ErrNotFound", ref, err)
		}
	}
	got, err := st.GetNode(ctx, "alice", node.NodeID)
	if err != nil || got.ID != node.ID {
		t.Fatalf("get by nodeId: %+v err=%v", got, err)
	}
	list, err := st.ListNodes(ctx, "alice")
	if err != nil || len(list) != 1 || list[0].NodeID != testNodeID {
		t.Fatalf("list alice: %+v err=%v", list, err)
	}
	if bobList, err := st.ListNodes(ctx, "bob"); err != nil || len(bobList) != 0 {
		t.Fatalf("list bob: %+v err=%v", bobList, err)
	}
}

func TestIssueTokenStoresOnlyHashAndReturnsSecretOnce(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	node, err := st.CreateNode(ctx, "alice", testNodeID, "office")
	if err != nil {
		t.Fatalf("create node: %v", err)
	}

	issued, err := st.IssueToken(ctx, "alice", node.ID, IssueTokenOptions{})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	if !strings.HasPrefix(issued.Secret, "nt_") || len(issued.Secret) < 40 {
		t.Fatalf("unexpected secret shape (len=%d)", len(issued.Secret))
	}
	if issued.Token.TokenPrefix != issued.Secret[:8] {
		t.Fatalf("prefix %q should be first 8 chars of secret", issued.Token.TokenPrefix)
	}
	if issued.Token.NodeID != testNodeID || issued.Token.ID == "" {
		t.Fatalf("unexpected token: %+v", issued.Token)
	}

	var hash, prefix string
	if err := st.db.QueryRowContext(ctx,
		`SELECT token_hash, token_prefix FROM runtime_node_tokens WHERE id = $1`,
		issued.Token.ID).Scan(&hash, &prefix); err != nil {
		t.Fatalf("read token row: %v", err)
	}
	if hash == issued.Secret || strings.Contains(hash, issued.Secret) {
		t.Fatal("token_hash must not contain plaintext")
	}
	if hash != sha256Hex(issued.Secret) {
		t.Fatalf("token_hash = %s, want sha256(secret)", hash)
	}
	if prefix != issued.Secret[:8] {
		t.Fatalf("stored prefix = %q", prefix)
	}
	var plainHits int
	if err := st.db.QueryRowContext(ctx,
		`SELECT count(*) FROM runtime_node_tokens WHERE token_hash LIKE '%' || $1 || '%' OR token_prefix = $1`,
		issued.Secret).Scan(&plainHits); err != nil {
		t.Fatalf("scan plaintext: %v", err)
	}
	if plainHits != 0 {
		t.Fatalf("plaintext token found in %d rows", plainHits)
	}

	// GetNode 返回令牌列表，但不包含明文/哈希。
	got, err := st.GetNode(ctx, "alice", node.ID)
	if err != nil || len(got.Tokens) != 1 {
		t.Fatalf("get node tokens: %+v err=%v", got.Tokens, err)
	}
	if got.Tokens[0].TokenPrefix != issued.Token.TokenPrefix || got.Tokens[0].ID != issued.Token.ID {
		t.Fatalf("unexpected token view: %+v", got.Tokens[0])
	}

	// 校验：正确令牌通过并刷新 last_used_at。
	auth, err := st.VerifyToken(ctx, issued.Secret)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if auth.TokenID != issued.Token.ID || auth.NodeID != testNodeID || auth.OwnerUserID != "alice" {
		t.Fatalf("unexpected auth: %+v", auth)
	}
	if auth.TokenPrefix != issued.Secret[:8] {
		t.Fatalf("auth prefix = %q", auth.TokenPrefix)
	}
	var lastUsed *time.Time
	if err := st.db.QueryRowContext(ctx,
		`SELECT last_used_at FROM runtime_node_tokens WHERE id = $1`, issued.Token.ID).Scan(&lastUsed); err != nil {
		t.Fatalf("read last_used_at: %v", err)
	}
	if lastUsed == nil {
		t.Fatal("last_used_at should be set after verify")
	}

	// 错误/空令牌一律 ErrInvalidToken。
	for _, bad := range []string{"", "nt_bogus", issued.Secret + "x", issued.Secret[:len(issued.Secret)-1]} {
		if _, err := st.VerifyToken(ctx, bad); !errors.Is(err, ErrInvalidToken) {
			t.Fatalf("verify %q: %v, want ErrInvalidToken", bad, err)
		}
	}
}

func TestVerifyTokenRevokedAndExpired(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	node, err := st.CreateNode(ctx, "alice", testNodeID, "office")
	if err != nil {
		t.Fatalf("create node: %v", err)
	}

	revoked, err := st.IssueToken(ctx, "alice", node.ID, IssueTokenOptions{})
	if err != nil {
		t.Fatalf("issue revoked: %v", err)
	}
	if _, err := st.RevokeToken(ctx, "alice", node.ID, revoked.Token.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, err := st.VerifyToken(ctx, revoked.Secret); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("verify revoked: %v, want ErrTokenRevoked", err)
	}

	past := time.Now().Add(-time.Minute)
	expired, err := st.IssueToken(ctx, "alice", node.NodeID, IssueTokenOptions{ExpiresAt: &past})
	if err != nil {
		t.Fatalf("issue expired: %v", err)
	}
	if _, err := st.VerifyToken(ctx, expired.Secret); !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("verify expired: %v, want ErrTokenExpired", err)
	}

	future := time.Now().Add(time.Hour)
	okTok, err := st.IssueToken(ctx, "alice", node.NodeID, IssueTokenOptions{ExpiresAt: &future})
	if err != nil {
		t.Fatalf("issue future: %v", err)
	}
	if _, err := st.VerifyToken(ctx, okTok.Secret); err != nil {
		t.Fatalf("verify future: %v", err)
	}
}

func TestRotateRevokesPreviousTokensAndRecordsSource(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	node, _ := st.CreateNode(ctx, "alice", testNodeID, "office")
	first, err := st.IssueToken(ctx, "alice", node.ID, IssueTokenOptions{})
	if err != nil {
		t.Fatalf("issue first: %v", err)
	}
	rotated, err := st.IssueToken(ctx, "alice", node.ID, IssueTokenOptions{Rotate: true})
	if err != nil {
		t.Fatalf("rotate: %v", err)
	}
	if rotated.Token.RotatedFrom != first.Token.ID {
		t.Fatalf("rotated_from = %q, want %q", rotated.Token.RotatedFrom, first.Token.ID)
	}
	if _, err := st.VerifyToken(ctx, first.Secret); !errors.Is(err, ErrTokenRevoked) {
		t.Fatalf("old token after rotate: %v, want ErrTokenRevoked", err)
	}
	if _, err := st.VerifyToken(ctx, rotated.Secret); err != nil {
		t.Fatalf("new token after rotate: %v", err)
	}
	got, _ := st.GetNode(ctx, "alice", node.ID)
	if len(got.Tokens) != 2 {
		t.Fatalf("tokens = %d, want 2 (history kept)", len(got.Tokens))
	}
	for _, tok := range got.Tokens {
		switch tok.ID {
		case first.Token.ID:
			if tok.RevokedAt == nil {
				t.Fatalf("old token should be revoked: %+v", tok)
			}
		case rotated.Token.ID:
			if tok.RevokedAt != nil {
				t.Fatalf("new token should be active: %+v", tok)
			}
		default:
			t.Fatalf("unexpected token id %s", tok.ID)
		}
	}

	// 其他用户不能吊销 alice 的令牌。
	if _, err := st.RevokeToken(ctx, "bob", node.ID, rotated.Token.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bob revoke: %v, want ErrNotFound", err)
	}
}

func TestDeleteNodeCascadesTokens(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	node, _ := st.CreateNode(ctx, "alice", testNodeID, "office")
	issued, err := st.IssueToken(ctx, "alice", node.ID, IssueTokenOptions{})
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if _, err := st.DeleteNode(ctx, "alice", node.ID); err != nil {
		t.Fatalf("delete node: %v", err)
	}
	var tokens int
	if err := st.db.QueryRowContext(ctx, `SELECT count(*) FROM runtime_node_tokens WHERE node_id = $1`, node.NodeID).Scan(&tokens); err != nil {
		t.Fatalf("count tokens: %v", err)
	}
	if tokens != 0 {
		t.Fatalf("tokens remaining = %d, want 0 (cascade)", tokens)
	}
	if _, err := st.VerifyToken(ctx, issued.Secret); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("verify after delete: %v, want ErrInvalidToken", err)
	}
}

func TestUpsertOnHelloAndHeartbeat(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	node, _ := st.CreateNode(ctx, "alice", testNodeID, "office")
	if err := st.UpsertOnHello(ctx, node.NodeID, HelloInfo{
		Platform:        "linux-x64",
		Version:         "0.9.9",
		ProtocolVersion: 2,
		Capabilities:    []string{"bot.host", "provider.push"},
	}); err != nil {
		t.Fatalf("upsert hello: %v", err)
	}
	got, err := st.GetNode(ctx, "alice", node.ID)
	if err != nil {
		t.Fatalf("get node: %v", err)
	}
	if got.Status != "online" || got.Platform != "linux-x64" || got.Version != "0.9.9" {
		t.Fatalf("unexpected node after hello: %+v", got)
	}
	if got.LastSeenAt == nil || got.ConnectedAt == nil {
		t.Fatalf("hello should set last_seen_at/connected_at: %+v", got)
	}
	if len(got.Capabilities) != 2 || got.Capabilities[0] != "bot.host" {
		t.Fatalf("capabilities = %v", got.Capabilities)
	}

	firstSeen := *got.LastSeenAt
	time.Sleep(20 * time.Millisecond)
	if err := st.TouchHeartbeat(ctx, node.NodeID); err != nil {
		t.Fatalf("touch heartbeat: %v", err)
	}
	got, _ = st.GetNode(ctx, "alice", node.ID)
	if got.LastSeenAt == nil || !got.LastSeenAt.After(firstSeen) {
		t.Fatalf("last_seen_at not advanced: %v vs %v", got.LastSeenAt, firstSeen)
	}
	if err := st.SetOnline(ctx, node.NodeID, false); err != nil {
		t.Fatalf("set offline: %v", err)
	}
	got, _ = st.GetNode(ctx, "alice", node.ID)
	if got.Status != "offline" {
		t.Fatalf("status = %q, want offline", got.Status)
	}
}

// TestExpiredTokenSweepKicksConnection 校验过期 token 定时吊销：连接被 4002 踢掉、
// DB revoked_at 非空、重连在 Upgrade 前返回 401。
func TestExpiredTokenSweepKicksConnection(t *testing.T) {
	e := newWSTestEnv(t, Options{Enabled: true, HeartbeatSec: 20, TokenSweepSec: 1})
	ctx := context.Background()

	expires := time.Now().Add(1 * time.Second)
	issued, err := e.m.Store().IssueToken(ctx, "ws-alice", e.nodeID, IssueTokenOptions{ExpiresAt: &expires})
	if err != nil {
		t.Fatalf("issue expiring token: %v", err)
	}
	tokenID := issued.Token.ID

	conn, resp, err := e.dial(issued.Secret)
	if err != nil {
		t.Fatalf("dial: %v (resp=%v)", err, resp)
	}
	defer conn.Close()
	writeFrame(t, conn, helloEnvelope(e.nodeID, defaultHelloData()))
	if welcome := readFrame(t, conn, 2*time.Second); welcome.Type != v2proto.MsgNodeWelcome {
		t.Fatalf("type = %s, want node.welcome", welcome.Type)
	}

	time.Sleep(1500 * time.Millisecond)
	if n := e.m.sweepExpiredTokens(ctx); n != 1 {
		t.Fatalf("swept tokens = %d, want 1", n)
	}
	closeErr := readClose(t, conn, 5*time.Second)
	if closeErr.Code != closeAuthRevoked {
		t.Fatalf("close code = %d, want %d", closeErr.Code, closeAuthRevoked)
	}

	var revokedAt any
	if err := e.m.store.db.QueryRowContext(ctx, `
		SELECT revoked_at FROM runtime_node_tokens WHERE id = $1`, tokenID).Scan(&revokedAt); err != nil {
		t.Fatalf("read revoked_at: %v", err)
	}
	if revokedAt == nil {
		t.Fatal("revoked_at is NULL, want non-null")
	}

	reconn, resp2, err2 := e.dial(issued.Secret)
	if err2 == nil {
		_ = reconn.Close()
		t.Fatal("reconnect with expired token should fail")
	}
	if resp2 == nil || resp2.StatusCode != http.StatusUnauthorized {
		code := 0
		if resp2 != nil {
			code = resp2.StatusCode
		}
		t.Fatalf("reconnect status = %d, want 401", code)
	}
}
