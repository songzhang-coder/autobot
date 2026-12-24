package store

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"autoai/agent/internal/secretbox"
	"autoai/agent/internal/testdb"
)

// P97：模型设置页与写入 CRUD 已移除，store 只保留既有 DB 行的只读解析（解密/明文兼容）。
// 这里用 raw SQL 造既有数据，验证运行时读取路径（Get/Default）仍能正确解密。

func insertLLMProviderRow(t *testing.T, st *Store, id, apiKey, authToken string, isDefault bool) {
	t.Helper()
	if _, err := st.DB().ExecContext(context.Background(), `INSERT INTO agent.llm_providers (id, name, protocol, base_url, model, api_key, auth_token, is_default)
VALUES ($1, 'legacy', 'openai', 'http://127.0.0.1:9/v1', 'm', $2, $3, FALSE)`, id, apiKey, authToken); err != nil {
		t.Fatalf("insert provider row: %v", err)
	}
	if isDefault {
		tx, err := st.DB().BeginTx(context.Background(), nil)
		if err != nil {
			t.Fatalf("begin set default: %v", err)
		}
		if _, err := tx.ExecContext(context.Background(), `UPDATE agent.llm_providers SET is_default = FALSE WHERE is_default = TRUE`); err != nil {
			_ = tx.Rollback()
			t.Fatalf("clear old default: %v", err)
		}
		if _, err := tx.ExecContext(context.Background(), `UPDATE agent.llm_providers SET is_default = TRUE WHERE id = $1`, id); err != nil {
			_ = tx.Rollback()
			t.Fatalf("set default: %v", err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatalf("commit set default: %v", err)
		}
	}
	t.Cleanup(func() {
		_, _ = st.DB().ExecContext(context.Background(), `DELETE FROM agent.llm_providers WHERE id = $1`, id)
	})
}

func TestLLMProviderSecretsReadAtRest(t *testing.T) {
	t.Setenv("AUTOBOT_SECRET_KEY", base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32))))
	t.Setenv("AUTOBOT_SECRET_KEY_VERSION", "v1")
	secretbox.ResetForTest()
	if err := secretbox.InitFromEnv(); err != nil {
		t.Fatalf("secretbox init: %v", err)
	}
	t.Cleanup(secretbox.ResetForTest)

	st := NewFromDB(testdb.OpenDB(t))
	ctx := context.Background()
	id := "secret-test-" + time.Now().Format("150405.000000")
	const apiKey = "sk-test-redacted-0001"
	const authToken = "token-test-redacted"

	sealedAPI, err := secretbox.Seal(apiKey, secretbox.AAD(id, "api_key"))
	if err != nil {
		t.Fatalf("seal api key: %v", err)
	}
	sealedToken, err := secretbox.Seal(authToken, secretbox.AAD(id, "auth_token"))
	if err != nil {
		t.Fatalf("seal auth token: %v", err)
	}
	insertLLMProviderRow(t, st, id, sealedAPI, sealedToken, true)

	var rawAPI, rawToken string
	if err := st.DB().QueryRowContext(ctx, `SELECT api_key, auth_token FROM agent.llm_providers WHERE id = $1`, id).Scan(&rawAPI, &rawToken); err != nil {
		t.Fatalf("query raw: %v", err)
	}
	if !strings.HasPrefix(rawAPI, "enc:v1:") || !strings.HasPrefix(rawToken, "enc:v1:") {
		t.Fatalf("secrets must be stored encrypted: apiPrefix=%q tokenPrefix=%q", rawAPI[:min(7, len(rawAPI))], rawToken[:min(7, len(rawToken))])
	}
	if rawAPI == apiKey || strings.Contains(rawAPI, apiKey) || rawToken == authToken {
		t.Fatal("raw column must not contain plaintext")
	}

	got, ok, err := st.GetLLMProvider(ctx, id)
	if err != nil || !ok {
		t.Fatalf("get: ok=%v err=%v", ok, err)
	}
	if got.APIKey != apiKey || got.AuthToken != authToken {
		t.Fatal("decrypted values mismatch")
	}
	if got.APIKey == rawAPI {
		t.Fatal("Get must return decrypted key, not ciphertext")
	}

	def, ok, err := st.DefaultLLMProvider(ctx)
	if err != nil || !ok || def.ID != id || def.APIKey != apiKey {
		t.Fatalf("default provider read: ok=%v err=%v id=%q", ok, err, def.ID)
	}

	missing := "missing-" + id
	if _, ok, err := st.GetLLMProvider(ctx, missing); err != nil || ok {
		t.Fatalf("missing provider should be ok=false: ok=%v err=%v", ok, err)
	}
}

func TestLLMProviderLegacyPlaintextStillReadable(t *testing.T) {
	t.Setenv("AUTOBOT_SECRET_KEY", base64.StdEncoding.EncodeToString([]byte(strings.Repeat("l", 32))))
	t.Setenv("AUTOBOT_SECRET_KEY_VERSION", "v1")
	secretbox.ResetForTest()
	if err := secretbox.InitFromEnv(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(secretbox.ResetForTest)
	st := NewFromDB(testdb.OpenDB(t))
	ctx := context.Background()
	id := "legacy-test-" + time.Now().Format("150405.000000")
	insertLLMProviderRow(t, st, id, "legacy-plain-key", "", false)
	got, ok, err := st.GetLLMProvider(ctx, id)
	if err != nil || !ok || got.APIKey != "legacy-plain-key" {
		t.Fatalf("legacy plaintext should be readable: ok=%v err=%v keyLen=%d", ok, err, len(got.APIKey))
	}
}

func TestLLMProviderKeyRotationReadOnly(t *testing.T) {
	k1 := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("a", 32)))
	k2 := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("b", 32)))

	initKeys := func(env map[string]string) {
		t.Helper()
		for _, name := range []string{"AUTOBOT_SECRET_KEY", "AUTOBOT_SECRET_KEYS", "AUTOBOT_SECRET_KEY_VERSION"} {
			t.Setenv(name, env[name])
		}
		secretbox.ResetForTest()
		if err := secretbox.InitFromEnv(); err != nil {
			t.Fatalf("secretbox init: %v", err)
		}
	}
	t.Cleanup(secretbox.ResetForTest)

	// Phase 1: v1 only → 旧版本写入的是 enc:v1:（这里用 secretbox.Seal 造既有密文行）。
	initKeys(map[string]string{"AUTOBOT_SECRET_KEY": k1, "AUTOBOT_SECRET_KEYS": "", "AUTOBOT_SECRET_KEY_VERSION": "v1"})
	st := NewFromDB(testdb.OpenDB(t))
	ctx := context.Background()
	id := "rotate-test-" + time.Now().Format("150405.000000")
	sealedAPI, err := secretbox.Seal("sk-rotate-1", secretbox.AAD(id, "api_key"))
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	sealedToken, err := secretbox.Seal("tok-rotate-1", secretbox.AAD(id, "auth_token"))
	if err != nil {
		t.Fatalf("seal token: %v", err)
	}
	insertLLMProviderRow(t, st, id, sealedAPI, sealedToken, false)
	var rawAPI string
	if err := st.DB().QueryRowContext(ctx, `SELECT api_key FROM agent.llm_providers WHERE id = $1`, id).Scan(&rawAPI); err != nil {
		t.Fatalf("raw query: %v", err)
	}
	if !strings.HasPrefix(rawAPI, "enc:v1:") || strings.Contains(rawAPI, "sk-rotate-1") {
		t.Fatalf("phase1 raw must be v1 ciphertext, prefix=%q", rawAPI[:min(7, len(rawAPI))])
	}

	// Phase 2: 加入 v2 作为当前版本 → 旧 v1 密文仍可读（运行时只读解析）。
	initKeys(map[string]string{"AUTOBOT_SECRET_KEY": "", "AUTOBOT_SECRET_KEYS": "v1:" + k1 + ",v2:" + k2, "AUTOBOT_SECRET_KEY_VERSION": "v2"})
	if stv := secretbox.Status(); !stv.Enabled || stv.KeyVersion == nil || *stv.KeyVersion != 2 || stv.PlaintextCompatible {
		t.Fatalf("status v2=%+v", stv)
	}
	got, ok, err := st.GetLLMProvider(ctx, id)
	if err != nil || !ok || got.APIKey != "sk-rotate-1" || got.AuthToken != "tok-rotate-1" {
		t.Fatalf("old v1 ciphertext must remain readable: ok=%v err=%v", ok, err)
	}

	// Phase 3: 去掉旧 v1 key → fail closed（显式报未知密钥版本，不静默降级/不返回密文）。
	initKeys(map[string]string{"AUTOBOT_SECRET_KEY": "", "AUTOBOT_SECRET_KEYS": "v2:" + k2, "AUTOBOT_SECRET_KEY_VERSION": "v2"})
	if _, _, err := st.GetLLMProvider(ctx, id); err == nil || !strings.Contains(err.Error(), "未知密钥版本") {
		t.Fatalf("after dropping v1 must fail closed with unknown key version, err=%v", err)
	}

	// Phase 4: keyring 不匹配 → 解密显式报错，不静默降级。
	initKeys(map[string]string{"AUTOBOT_SECRET_KEY": k2, "AUTOBOT_SECRET_KEYS": "", "AUTOBOT_SECRET_KEY_VERSION": "v1"})
	if _, _, err := st.GetLLMProvider(ctx, id); err == nil {
		t.Fatal("decrypt with mismatched keyring must fail")
	}
}
