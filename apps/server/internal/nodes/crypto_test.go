package nodes

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	// 测试用固定 token（假值，仅离线测试；不是任何真实节点令牌）。
	fixtureToken    = "test-node-token"
	fixtureNodeID   = "rt-6c2112a44e224a4e"
	fixtureProvider = "prov-1"
	fixtureAPIKey   = "test-key"
	fixtureAuth     = "test-auth"
)

// fixtureNonce 是跨语言 fixture 使用的固定 nonce（仅测试/文档用途，绝不在运行时复用）。
var fixtureNonce = make([]byte, 12)

func fixturePath(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "..", "..", "..", "docs", "v2-node-fixtures", "provider_config.json")
}

func TestProviderAADBindsNodeProviderAndField(t *testing.T) {
	if got, want := ProviderAAD("rt-aa", "prov-1", "apiKey"), "node:rt-aa:provider:prov-1:apiKey"; got != want {
		t.Fatalf("ProviderAAD = %q, want %q", got, want)
	}
	if got, want := ProviderAAD("rt-aa", "prov-1", "authToken"), "node:rt-aa:provider:prov-1:authToken"; got != want {
		t.Fatalf("ProviderAAD = %q, want %q", got, want)
	}
}

func TestSealForNodeRoundTrip(t *testing.T) {
	sealed, err := SealForNode(fixtureToken, fixtureNodeID, fixtureProvider, "apiKey", fixtureAPIKey)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if !strings.HasPrefix(sealed, SealedPrefix) {
		t.Fatalf("sealed = %q, want prefix %q", sealed, SealedPrefix)
	}
	parts := strings.Split(strings.TrimPrefix(sealed, SealedPrefix), ":")
	if len(parts) != 2 {
		t.Fatalf("sealed parts = %d (%q), want 2", len(parts), sealed)
	}
	if len(parts[0]) != base64NonceLen {
		t.Fatalf("nonce b64 len = %d (%q), want %d", len(parts[0]), parts[0], base64NonceLen)
	}
	open, err := OpenForNode(fixtureToken, fixtureNodeID, fixtureProvider, "apiKey", sealed)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if open != fixtureAPIKey {
		t.Fatalf("open = %q, want %q", open, fixtureAPIKey)
	}
	// 同一明文的两次加密 nonce 不同（随机）。
	second, err := SealForNode(fixtureToken, fixtureNodeID, fixtureProvider, "apiKey", fixtureAPIKey)
	if err != nil {
		t.Fatalf("seal again: %v", err)
	}
	if second == sealed {
		t.Fatal("two seals produced identical ciphertext (nonce reuse)")
	}
}

func TestSealForNodeEmptyPlaintext(t *testing.T) {
	sealed, err := SealForNode(fixtureToken, fixtureNodeID, fixtureProvider, "authToken", "")
	if err != nil {
		t.Fatalf("seal empty: %v", err)
	}
	if sealed != "" {
		t.Fatalf("sealed empty plaintext = %q, want empty", sealed)
	}
}

func TestOpenForNodeRejectsWrongBinding(t *testing.T) {
	sealed, err := SealForNode(fixtureToken, fixtureNodeID, fixtureProvider, "apiKey", fixtureAPIKey)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	cases := []struct {
		name  string
		token string
		node  string
		prov  string
		field string
	}{
		{"wrong_token", "other-token", fixtureNodeID, fixtureProvider, "apiKey"},
		{"wrong_node", fixtureToken, "rt-0000000000000000", fixtureProvider, "apiKey"},
		{"wrong_provider", fixtureToken, fixtureNodeID, "prov-2", "apiKey"},
		{"wrong_field", fixtureToken, fixtureNodeID, fixtureProvider, "authToken"},
	}
	for _, tc := range cases {
		if _, err := OpenForNode(tc.token, tc.node, tc.prov, tc.field, sealed); err == nil {
			t.Fatalf("%s: open should fail (AAD binding)", tc.name)
		}
	}
}

func TestOpenForNodeRejectsTamperedCiphertext(t *testing.T) {
	sealed, err := SealForNodeWithNonce(fixtureToken, fixtureNodeID, fixtureProvider, "apiKey", fixtureAPIKey, fixtureNonce)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	parts := strings.Split(strings.TrimPrefix(sealed, SealedPrefix), ":")
	ct := []byte(parts[1])
	// 翻转密文首字符（保持 base64 字母表内）。
	if ct[0] == 'A' {
		ct[0] = 'B'
	} else {
		ct[0] = 'A'
	}
	tampered := SealedPrefix + parts[0] + ":" + string(ct)
	if _, err := OpenForNode(fixtureToken, fixtureNodeID, fixtureProvider, "apiKey", tampered); err == nil {
		t.Fatal("tampered ciphertext should be rejected")
	}
	for _, bad := range []string{"", "nv1:", "nv1:only-nonce", "plain-text-key"} {
		if _, err := OpenForNode(fixtureToken, fixtureNodeID, fixtureProvider, "apiKey", bad); err == nil {
			t.Fatalf("malformed sealed %q should be rejected", bad)
		}
	}
}

func TestSealErrorDoesNotLeakTokenOrPlaintext(t *testing.T) {
	// 空 token 直接报错；错误文本不得包含 token/明文。
	_, err := SealForNode("", fixtureNodeID, fixtureProvider, "apiKey", fixtureAPIKey)
	if err == nil {
		t.Fatal("seal with empty token should fail")
	}
	if strings.Contains(err.Error(), fixtureAPIKey) {
		t.Fatalf("error leaks plaintext: %v", err)
	}
	_, err = OpenForNode(fixtureToken, fixtureNodeID, fixtureProvider, "apiKey", "nv1:bad:bad")
	if err == nil {
		t.Fatal("open malformed should fail")
	}
	if strings.Contains(err.Error(), fixtureToken) || strings.Contains(err.Error(), fixtureAPIKey) {
		t.Fatalf("error leaks token/plaintext: %v", err)
	}
}

// TestProviderFixtureDecrypts 校验跨语言 fixture：Go 用固定 token/nonce 生成的密文
// 必须与 docs/v2-node-fixtures/provider_config.json 完全一致，且能被解开为固定假明文。
func TestProviderFixtureDecrypts(t *testing.T) {
	path := fixturePath(t)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s: %v", path, err)
	}
	var env struct {
		Type   string `json:"type"`
		NodeID string `json:"nodeId"`
		Data   struct {
			ProviderID string `json:"providerId"`
			Protocol   string `json:"protocol"`
			BaseURL    string `json:"baseUrl"`
			Model      string `json:"model"`
			AuthScheme string `json:"authScheme"`
			KeyVersion int64  `json:"keyVersion"`
			Sealed     struct {
				APIKey    string `json:"apiKey"`
				AuthToken string `json:"authToken"`
			} `json:"sealed"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("parse fixture: %v", err)
	}
	if env.Type != "provider.config" {
		t.Fatalf("fixture type = %q", env.Type)
	}
	if env.NodeID != fixtureNodeID || env.Data.ProviderID != fixtureProvider {
		t.Fatalf("fixture node/provider = %q/%q", env.NodeID, env.Data.ProviderID)
	}
	if env.Data.AuthScheme != "bearer" || env.Data.Protocol != "openai-chat" {
		t.Fatalf("fixture authScheme/protocol = %q/%q", env.Data.AuthScheme, env.Data.Protocol)
	}

	wantAPIKey, err := SealForNodeWithNonce(fixtureToken, env.NodeID, env.Data.ProviderID, "apiKey", fixtureAPIKey, fixtureNonce)
	if err != nil {
		t.Fatalf("seal expected apiKey: %v", err)
	}
	wantAuth, err := SealForNodeWithNonce(fixtureToken, env.NodeID, env.Data.ProviderID, "authToken", fixtureAuth, fixtureNonce)
	if err != nil {
		t.Fatalf("seal expected authToken: %v", err)
	}
	if env.Data.Sealed.APIKey != wantAPIKey {
		t.Fatalf("fixture sealed.apiKey = %q, want %q (Go/Rust 派生必须一致)", env.Data.Sealed.APIKey, wantAPIKey)
	}
	if env.Data.Sealed.AuthToken != wantAuth {
		t.Fatalf("fixture sealed.authToken = %q, want %q", env.Data.Sealed.AuthToken, wantAuth)
	}

	if got, err := OpenForNode(fixtureToken, env.NodeID, env.Data.ProviderID, "apiKey", env.Data.Sealed.APIKey); err != nil || got != fixtureAPIKey {
		t.Fatalf("open fixture apiKey = %q err=%v", got, err)
	}
	if got, err := OpenForNode(fixtureToken, env.NodeID, env.Data.ProviderID, "authToken", env.Data.Sealed.AuthToken); err != nil || got != fixtureAuth {
		t.Fatalf("open fixture authToken = %q err=%v", got, err)
	}
}

// TestWriteProviderFixture 仅在 WRITE_V2_PROVIDER_FIXTURE=1 时运行：用固定 token/nonce
// 重写共享 fixture（M3.4 一次性生成用）。
func TestWriteProviderFixture(t *testing.T) {
	if os.Getenv("WRITE_V2_PROVIDER_FIXTURE") != "1" {
		t.Skip("set WRITE_V2_PROVIDER_FIXTURE=1 to regenerate docs/v2-node-fixtures/provider_config.json")
	}
	sealedKey, err := SealForNodeWithNonce(fixtureToken, fixtureNodeID, fixtureProvider, "apiKey", fixtureAPIKey, fixtureNonce)
	if err != nil {
		t.Fatalf("seal apiKey: %v", err)
	}
	sealedAuth, err := SealForNodeWithNonce(fixtureToken, fixtureNodeID, fixtureProvider, "authToken", fixtureAuth, fixtureNonce)
	if err != nil {
		t.Fatalf("seal authToken: %v", err)
	}
	doc := map[string]any{
		"v":      2,
		"type":   "provider.config",
		"id":     "00000000-0000-4000-8000-000000000006",
		"ts":     "2026-12-21T15:00:00Z",
		"nodeId": fixtureNodeID,
		"data": map[string]any{
			"providerId":    fixtureProvider,
			"configVersion": 1,
			"protocol":      "openai-chat",
			"baseUrl":       "http://127.0.0.1:18090/v1",
			"model":         "mock-b1",
			"authScheme":    "bearer",
			"keyVersion":    1,
			"sealed": map[string]any{
				"apiKey":    sealedKey,
				"authToken": sealedAuth,
			},
		},
	}
	body, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	path := fixturePath(t)
	if err := os.WriteFile(path, append(body, '\n'), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	t.Logf("wrote %s", path)
}
