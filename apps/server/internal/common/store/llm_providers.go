package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"autoai/agent/internal/secretbox"
)

// LLMProvider 是平台默认模型服务商的只读解析记录（P97 起写 CRUD/设置页已移除，仅保留既有 DB 行供 agent 运行路径解析）；api_key/auth_token 仅服务端使用，绝不返回给客户端。
type LLMProvider struct {
	ID        string
	Name      string
	Protocol  string
	BaseURL   string
	Model     string
	APIKey    string
	AuthToken string
	IsDefault bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

const llmProviderColumns = `id, name, protocol, base_url, model, api_key, auth_token, is_default, created_at, updated_at`

func scanLLMProvider(row interface{ Scan(...any) error }) (LLMProvider, error) {
	var p LLMProvider
	err := row.Scan(&p.ID, &p.Name, &p.Protocol, &p.BaseURL, &p.Model, &p.APIKey, &p.AuthToken, &p.IsDefault, &p.CreatedAt, &p.UpdatedAt)
	return p, err
}

// GetLLMProvider 按 id 读取服务商。
func (s *Store) GetLLMProvider(ctx context.Context, id string) (LLMProvider, bool, error) {
	if s == nil {
		return LLMProvider{}, false, sql.ErrConnDone
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return LLMProvider{}, false, nil
	}
	p, err := scanLLMProvider(s.db.QueryRowContext(ctx, `SELECT `+llmProviderColumns+` FROM llm_providers WHERE id = $1`, id))
	if err == sql.ErrNoRows {
		return LLMProvider{}, false, nil
	}
	if err != nil {
		return LLMProvider{}, false, err
	}
	if err := openProviderSecrets(&p); err != nil {
		return LLMProvider{}, false, err
	}
	return p, true, nil
}

// DefaultLLMProvider 返回 is_default 的服务商；没有则 ok=false。
func (s *Store) DefaultLLMProvider(ctx context.Context) (LLMProvider, bool, error) {
	if s == nil {
		return LLMProvider{}, false, nil
	}
	p, err := scanLLMProvider(s.db.QueryRowContext(ctx, `SELECT `+llmProviderColumns+` FROM llm_providers WHERE is_default ORDER BY updated_at DESC LIMIT 1`))
	if err == sql.ErrNoRows {
		return LLMProvider{}, false, nil
	}
	if err != nil {
		return LLMProvider{}, false, err
	}
	if err := openProviderSecrets(&p); err != nil {
		return LLMProvider{}, false, err
	}
	return p, true, nil
}

// openProviderSecrets 解密非空凭据列；旧明文（无 enc: 前缀）原样返回。
func openProviderSecrets(p *LLMProvider) error {
	if p == nil {
		return nil
	}
	var err error
	if p.APIKey, err = secretbox.Open(p.APIKey, secretbox.AAD(p.ID, "api_key")); err != nil {
		return fmt.Errorf("llm provider %s: decrypt api_key: %w", p.ID, err)
	}
	if p.AuthToken, err = secretbox.Open(p.AuthToken, secretbox.AAD(p.ID, "auth_token")); err != nil {
		return fmt.Errorf("llm provider %s: decrypt auth_token: %w", p.ID, err)
	}
	return nil
}
