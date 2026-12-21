package llmconfig

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"autoai/agent/internal/access"
	"autoai/agent/internal/auth"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/config"
	"autoai/agent/internal/common/httpx"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/kernel"
	"autoai/agent/internal/secretbox"

	"github.com/google/uuid"
)

// ChangeHook 是服务商变更的可选回调；event ∈ created / updated / deleted / default。
// 回调不阻塞主流程：出错或 panic 被吞掉，不影响 API 响应。
type ChangeHook func(userID, providerID, event string)

// Module 提供平台默认模型服务商的 CRUD、默认切换、连通性测试与状态 API。
type Module struct {
	app.BaseModule
	ctx        *app.AppContext
	changeHook ChangeHook
}

// SetChangeHook 设置服务商变更回调（供 v2-node 等模块订阅；传 nil 取消）。
func (m *Module) SetChangeHook(hook ChangeHook) {
	m.changeHook = hook
}

func (m *Module) notifyChange(r *http.Request, providerID, event string) {
	if m == nil || m.changeHook == nil {
		return
	}
	user, _ := auth.ResolveWebUser(r)
	func() {
		defer func() { _ = recover() }()
		m.changeHook(strings.TrimSpace(user), providerID, event)
	}()
}

// NewModule 构造模型配置模块。
func NewModule() *Module {
	return &Module{BaseModule: app.BaseModule{ModuleName: "llmconfig"}}
}

func (m *Module) Init(ctx *app.AppContext) error {
	m.ctx = ctx
	return nil
}

func (m *Module) RegisterRoutes(mux *http.ServeMux) error {
	access.Handle(m.ctx, mux, "/api/llm/providers", access.Kinds(access.Web), m.handleProviders)
	access.Handle(m.ctx, mux, "/api/llm/providers/", access.Kinds(access.Web), m.handleProviderByID)
	access.Handle(m.ctx, mux, "/api/llm/status", access.Kinds(access.Web), m.handleStatus)
	return nil
}

type providerView struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	Protocol     string    `json:"protocol"`
	BaseURL      string    `json:"baseUrl"`
	Model        string    `json:"model"`
	IsDefault    bool      `json:"isDefault"`
	HasAPIKey    bool      `json:"hasApiKey"`
	HasAuthToken bool      `json:"hasAuthToken"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

func viewOf(p store.LLMProvider) providerView {
	return providerView{
		ID: p.ID, Name: p.Name, Protocol: p.Protocol, BaseURL: p.BaseURL, Model: p.Model,
		IsDefault: p.IsDefault, HasAPIKey: strings.TrimSpace(p.APIKey) != "",
		HasAuthToken: strings.TrimSpace(p.AuthToken) != "",
		CreatedAt:    p.CreatedAt, UpdatedAt: p.UpdatedAt,
	}
}

type createInput struct {
	Name      string `json:"name"`
	Protocol  string `json:"protocol"`
	BaseURL   string `json:"baseUrl"`
	Model     string `json:"model"`
	APIKey    string `json:"apiKey"`
	AuthToken string `json:"authToken"`
}

type updateInput struct {
	Name           *string `json:"name"`
	Protocol       *string `json:"protocol"`
	BaseURL        *string `json:"baseUrl"`
	Model          *string `json:"model"`
	APIKey         *string `json:"apiKey"`
	AuthToken      *string `json:"authToken"`
	ClearAPIKey    bool    `json:"clearApiKey"`
	ClearAuthToken bool    `json:"clearAuthToken"`
}

func (m *Module) requireUser(w http.ResponseWriter, r *http.Request) (string, bool) {
	user, err := auth.ResolveWebUser(r)
	if err != nil || strings.TrimSpace(user) == "" {
		httpx.Error(w, http.StatusUnauthorized, errors.New("未登录"))
		return "", false
	}
	return user, true
}

func (m *Module) handleProviders(w http.ResponseWriter, r *http.Request) {
	if _, ok := m.requireUser(w, r); !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		rows, err := m.ctx.Store.ListLLMProviders(r.Context())
		if err != nil {
			httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("读取模型服务商失败: %w", err))
			return
		}
		out := make([]providerView, 0, len(rows))
		for _, row := range rows {
			out = append(out, viewOf(row))
		}
		httpx.List(w, out, httpx.ListMeta{Total: intPtr(len(out))})
	case http.MethodPost:
		m.createProvider(w, r)
	default:
		httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持"))
	}
}

func (m *Module) handleProviderByID(w http.ResponseWriter, r *http.Request) {
	if _, ok := m.requireUser(w, r); !ok {
		return
	}
	rest := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/llm/providers/"), "/")
	parts := strings.Split(rest, "/")
	if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
		httpx.Error(w, http.StatusNotFound, errors.New("服务商不存在"))
		return
	}
	id := strings.TrimSpace(parts[0])
	action := ""
	if len(parts) == 2 {
		action = strings.TrimSpace(parts[1])
	} else if len(parts) > 2 {
		httpx.Error(w, http.StatusNotFound, errors.New("服务商路径无效"))
		return
	}
	if action == "" {
		switch r.Method {
		case http.MethodGet:
			m.getProvider(w, r, id)
		case http.MethodPut:
			m.updateProvider(w, r, id)
		case http.MethodDelete:
			m.deleteProvider(w, r, id)
		default:
			httpx.Error(w, http.StatusMethodNotAllowed, errors.New("方法不支持"))
		}
		return
	}
	if action == "default" && r.Method == http.MethodPost {
		m.setDefault(w, r, id)
		return
	}
	if action == "test" && r.Method == http.MethodPost {
		m.testProvider(w, r, id)
		return
	}
	httpx.Error(w, http.StatusNotFound, errors.New("服务商路径无效"))
}

func (m *Module) getProvider(w http.ResponseWriter, r *http.Request, id string) {
	p, ok, err := m.ctx.Store.GetLLMProvider(r.Context(), id)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("读取模型服务商失败: %w", err))
		return
	}
	if !ok {
		httpx.Error(w, http.StatusNotFound, errors.New("服务商不存在"))
		return
	}
	httpx.Success(w, viewOf(p))
}

func (m *Module) createProvider(w http.ResponseWriter, r *http.Request) {
	var in createInput
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.Error(w, http.StatusBadRequest, errors.New("请求体不是合法 JSON"))
		return
	}
	p := store.LLMProvider{
		ID: uuid.NewString(), Name: strings.TrimSpace(in.Name), Protocol: normalizeProtocol(in.Protocol),
		BaseURL: strings.TrimRight(strings.TrimSpace(in.BaseURL), "/"), Model: strings.TrimSpace(in.Model),
		APIKey: strings.TrimSpace(in.APIKey), AuthToken: strings.TrimSpace(in.AuthToken),
	}
	if err := validateProvider(p, false); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if err := m.ctx.Store.CreateLLMProvider(r.Context(), p); err != nil {
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("创建模型服务商失败: %w", err))
		return
	}
	created, ok, err := m.ctx.Store.GetLLMProvider(r.Context(), p.ID)
	if err != nil || !ok {
		httpx.Error(w, http.StatusInternalServerError, errors.New("创建后读取模型服务商失败"))
		return
	}
	m.notifyChange(r, created.ID, "created")
	httpx.Created(w, viewOf(created))
}

func (m *Module) updateProvider(w http.ResponseWriter, r *http.Request, id string) {
	old, ok, err := m.ctx.Store.GetLLMProvider(r.Context(), id)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("读取模型服务商失败: %w", err))
		return
	}
	if !ok {
		httpx.Error(w, http.StatusNotFound, errors.New("服务商不存在"))
		return
	}
	var in updateInput
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.Error(w, http.StatusBadRequest, errors.New("请求体不是合法 JSON"))
		return
	}
	next := old
	if in.Name != nil {
		next.Name = strings.TrimSpace(*in.Name)
	}
	if in.Protocol != nil {
		next.Protocol = normalizeProtocol(*in.Protocol)
	}
	if in.BaseURL != nil {
		next.BaseURL = strings.TrimRight(strings.TrimSpace(*in.BaseURL), "/")
	}
	if in.Model != nil {
		next.Model = strings.TrimSpace(*in.Model)
	}
	if in.ClearAPIKey {
		next.APIKey = ""
	} else if in.APIKey != nil && strings.TrimSpace(*in.APIKey) != "" {
		next.APIKey = strings.TrimSpace(*in.APIKey)
	}
	if in.ClearAuthToken {
		next.AuthToken = ""
	} else if in.AuthToken != nil && strings.TrimSpace(*in.AuthToken) != "" {
		next.AuthToken = strings.TrimSpace(*in.AuthToken)
	}
	if err := validateProvider(next, next.IsDefault); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if err := m.ctx.Store.UpdateLLMProvider(r.Context(), next); err != nil {
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("更新模型服务商失败: %w", err))
		return
	}
	updated, ok, err := m.ctx.Store.GetLLMProvider(r.Context(), id)
	if err != nil || !ok {
		httpx.Error(w, http.StatusInternalServerError, errors.New("更新后读取模型服务商失败"))
		return
	}
	m.notifyChange(r, updated.ID, "updated")
	httpx.Success(w, viewOf(updated))
}

func (m *Module) deleteProvider(w http.ResponseWriter, r *http.Request, id string) {
	p, ok, err := m.ctx.Store.GetLLMProvider(r.Context(), id)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("读取模型服务商失败: %w", err))
		return
	}
	if !ok {
		httpx.Error(w, http.StatusNotFound, errors.New("服务商不存在"))
		return
	}
	if p.IsDefault {
		// 唯一服务商允许删除：删完就没有默认模型，用户可重新添加或改用 LLM_* 环境变量。
		// 还有其它服务商时必须先切换默认，避免静默丢配置。
		rows, err := m.ctx.Store.ListLLMProviders(r.Context())
		if err != nil {
			httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("读取模型服务商失败: %w", err))
			return
		}
		if len(rows) > 1 {
			httpx.Error(w, http.StatusBadRequest, errors.New("默认服务商不能直接删除：请先在列表中把其它服务商「设为默认」，再删除它"))
			return
		}
	}
	if err := m.ctx.Store.DeleteLLMProvider(r.Context(), id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httpx.Error(w, http.StatusNotFound, errors.New("服务商不存在"))
			return
		}
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("删除模型服务商失败: %w", err))
		return
	}
	m.notifyChange(r, id, "deleted")
	httpx.NoContent(w)
}

func (m *Module) setDefault(w http.ResponseWriter, r *http.Request, id string) {
	p, ok, err := m.ctx.Store.GetLLMProvider(r.Context(), id)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("读取模型服务商失败: %w", err))
		return
	}
	if !ok {
		httpx.Error(w, http.StatusNotFound, errors.New("服务商不存在"))
		return
	}
	if err := validateProvider(p, true); err != nil {
		httpx.Error(w, http.StatusBadRequest, err)
		return
	}
	if err := m.ctx.Store.SetDefaultLLMProvider(r.Context(), id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			httpx.Error(w, http.StatusNotFound, errors.New("服务商不存在"))
			return
		}
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("设置默认模型服务商失败: %w", err))
		return
	}
	updated, _, _ := m.ctx.Store.GetLLMProvider(r.Context(), id)
	m.notifyChange(r, id, "default")
	httpx.Success(w, viewOf(updated))
}

func (m *Module) testProvider(w http.ResponseWriter, r *http.Request, id string) {
	p, ok, err := m.ctx.Store.GetLLMProvider(r.Context(), id)
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("读取模型服务商失败: %w", err))
		return
	}
	if !ok {
		httpx.Error(w, http.StatusNotFound, errors.New("服务商不存在"))
		return
	}
	result := probeProvider(p)
	// 连通性结果直接返回 {ok,status,latencyMs,message}（不套 ok/data 信封，避免外层 ok 与探测结果混淆）。
	httpx.JSON(w, http.StatusOK, result)
}

type statusView struct {
	Configured bool                       `json:"configured"`
	Source     string                     `json:"source"`
	Provider   *providerView              `json:"provider,omitempty"`
	Count      int                        `json:"count"`
	Encryption secretbox.EncryptionStatus `json:"encryption"`
}

func (m *Module) handleStatus(w http.ResponseWriter, r *http.Request) {
	if _, ok := m.requireUser(w, r); !ok {
		return
	}
	rows, err := m.ctx.Store.ListLLMProviders(r.Context())
	if err != nil {
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("读取模型服务商失败: %w", err))
		return
	}
	out := statusView{Source: "none", Count: len(rows), Encryption: secretbox.Status()}
	if p, ok, err := m.ctx.Store.DefaultLLMProvider(r.Context()); err == nil && ok {
		v := viewOf(p)
		out.Configured = true
		out.Source = "db"
		out.Provider = &v
		httpx.Success(w, out)
		return
	} else if err != nil {
		httpx.Error(w, http.StatusInternalServerError, fmt.Errorf("读取默认模型服务商失败: %w", err))
		return
	}
	env := m.ctx.Config.DefaultModel
	if env != (config.Model{}) {
		v := providerView{
			ID: "env", Name: "环境变量 LLM_*", Protocol: normalizeProtocol(env.Protocol), BaseURL: strings.TrimRight(env.BaseURL, "/"),
			Model: env.Model, IsDefault: true, HasAPIKey: strings.TrimSpace(env.APIKey) != "", HasAuthToken: strings.TrimSpace(env.AuthToken) != "",
		}
		out.Configured = true
		out.Source = "env"
		out.Provider = &v
	}
	httpx.Success(w, out)
}

func normalizeProtocol(p string) string {
	return strings.ToLower(strings.TrimSpace(p))
}

func validateProvider(p store.LLMProvider, requireCredentials bool) error {
	if strings.TrimSpace(p.Name) == "" {
		return errors.New("name 不能为空")
	}
	if strings.TrimSpace(p.Protocol) == "" {
		return errors.New("protocol 不能为空（openai / anthropic / cursor / realtime）")
	}
	if p.Protocol != "openai" && p.Protocol != "anthropic" && p.Protocol != "cursor" && !kernel.IsRealtimeModelProtocol(p.Protocol) {
		return fmt.Errorf("不支持的 protocol %q（可选 openai / anthropic / cursor / realtime）", p.Protocol)
	}
	if strings.TrimSpace(p.Model) == "" {
		return errors.New("model 不能为空")
	}
	if p.Protocol != "cursor" && strings.TrimSpace(p.BaseURL) == "" {
		return errors.New("baseUrl 不能为空（cursor 协议除外）")
	}
	if requireCredentials && p.Protocol != "cursor" && strings.TrimSpace(p.APIKey) == "" && strings.TrimSpace(p.AuthToken) == "" {
		return errors.New("默认模型需要 apiKey 或 authToken，请先补全凭据")
	}
	return nil
}

func intPtr(v int) *int { return &v }
