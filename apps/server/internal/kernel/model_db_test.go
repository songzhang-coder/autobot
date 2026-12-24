package kernel

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"autoai/agent/internal/common/config"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/testdb"
)

func insertDBProvider(t *testing.T, st *store.Store, id, model, apiKey, authToken string, isDefault bool) {
	t.Helper()
	if _, err := st.DB().ExecContext(context.Background(), `INSERT INTO agent.llm_providers (id, name, protocol, base_url, model, api_key, auth_token, is_default)
VALUES ($1, 'db default', 'openai', 'https://db.example/v1', $2, $3, $4, FALSE)`, id, model, apiKey, authToken); err != nil {
		t.Fatalf("insert provider: %v", err)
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

func TestDefaultBindingPrefersDBAndHotReloads(t *testing.T) {
	st := store.NewFromDB(testdb.OpenDB(t))
	ctx := context.Background()
	id := fmt.Sprintf("test-llm-%d", time.Now().UnixNano())
	insertDBProvider(t, st, id, "db-model-1", "db-key", "", true)

	env := config.Model{Protocol: "anthropic", BaseURL: "https://env.example/v1", Model: "env-model", APIKey: "env-key"}
	k := New(st, nil, testTerminals, env)
	b, err := k.defaultBinding()
	if err != nil {
		t.Fatalf("default binding with db provider: %v", err)
	}
	if b.Protocol != "openai" || b.Model != "db-model-1" || b.APIKey != "db-key" {
		t.Fatalf("db default should win over env: %+v", b)
	}
	if err := k.CheckDefaultModel(); err != nil {
		t.Fatalf("check default model with db provider: %v", err)
	}

	// 既有 DB 行更新后重新解析无需重启（只读热生效）。
	if _, err := st.DB().ExecContext(ctx, `UPDATE agent.llm_providers SET model = 'db-model-2' WHERE id = $1`, id); err != nil {
		t.Fatalf("update provider: %v", err)
	}
	b, err = k.defaultBinding()
	if err != nil || b.Model != "db-model-2" {
		t.Fatalf("db default should reload without restart: binding=%+v err=%v", b, err)
	}

	// 删除 DB 默认行后回落到环境变量默认。
	if _, err := st.DB().ExecContext(ctx, `DELETE FROM agent.llm_providers WHERE id = $1`, id); err != nil {
		t.Fatalf("delete provider: %v", err)
	}
	b, err = k.defaultBinding()
	if err != nil || b.Protocol != "anthropic" || b.Model != "env-model" {
		t.Fatalf("env fallback after deleting db default: binding=%+v err=%v", b, err)
	}
}

func TestCheckDefaultModelAllowsDBDefaultWithoutEnv(t *testing.T) {
	st := store.NewFromDB(testdb.OpenDB(t))
	ctx := context.Background()
	id := fmt.Sprintf("test-llm-nokey-%d", time.Now().UnixNano())
	insertDBProvider(t, st, id, "db-model", "db-key", "", true)
	k := New(st, nil, testTerminals, config.Model{})
	if err := k.CheckDefaultModel(); err != nil {
		t.Fatalf("db-only default should be accepted: %v", err)
	}
	if _, err := k.defaultBinding(); err != nil {
		t.Fatalf("db-only default binding: %v", err)
	}

	// DB 默认行缺凭据时给出部署环境变量指引（不再指向已移除的设置页）。
	if _, err := st.DB().ExecContext(ctx, `UPDATE agent.llm_providers SET api_key = '', auth_token = '' WHERE id = $1`, id); err != nil {
		t.Fatalf("clear provider credentials: %v", err)
	}
	_, err := k.defaultBinding()
	if err == nil || !strings.Contains(err.Error(), "网关环境变量") {
		t.Fatalf("missing env hint for credentialless default: %v", err)
	}
}
