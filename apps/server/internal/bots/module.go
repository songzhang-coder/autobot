package bots

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"autoai/agent/internal/access"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/desktop"
	"autoai/agent/internal/kernel"

	"github.com/google/uuid"
)

// Module 用户的多条助手：岗位职责、生命、全套工具。每条绑定自己的会话。
type Module struct {
	app.BaseModule
	ctx *app.AppContext

	workspace    WorkspaceEnsurer
	desktops     BotDesktopProvisioner
	pluginAction PluginActionFunc

	sleepMu      sync.Mutex
	pendingSleep map[string]pendingSleep

	wakeMu sync.Mutex
	waking map[string]struct{} // botID：定时/有事 kick 进行中，避免 tick 与 Append 双投

	migrateMu sync.Mutex
	migrating map[string]struct{}
}

// PluginActionFunc 在指定会话上执行插件动作；保存模型插槽与长任务创建走这一入口。
type PluginActionFunc func(ctx context.Context, user, sessionID, plugin, action string, input map[string]any) (map[string]any, error)

// SetPluginActionRunner 注入插件动作执行器，与 WS 通道、turn.started 同一套 ExecutePluginAction。
func (m *Module) SetPluginActionRunner(fn PluginActionFunc) {
	m.pluginAction = fn
}

// NewModule 构造助手模块。
func NewModule() *Module {
	return &Module{BaseModule: app.BaseModule{ModuleName: "bots"}}
}

func (m *Module) Init(ctx *app.AppContext) error {
	m.ctx = ctx
	return nil
}

func (m *Module) RegisterRoutes(mux *http.ServeMux) error {
	// Runner：bot 插件 listen / listMessages 用 runner token 解析本尊 session→botId。
	access.Handle(m.ctx, mux, "/api/bots", access.Kinds(access.Web, access.Runner), m.handleRoot)
	access.Handle(m.ctx, mux, "/api/bots/", access.Kinds(access.Web, access.Runner), m.handleOne)
	return nil
}

func (m *Module) createBot(
	ctx context.Context,
	user, title, duty, avatarURL, modelProviderID string,
	subtaskModelProviderIDs []string,
	workspaceDevice, workspaceDeviceLabel string,
) (store.Bot, error) {
	return m.createBotWithSlots(ctx, user, title, duty, avatarURL, "", nil, modelProviderID, subtaskModelProviderIDs, workspaceDevice, workspaceDeviceLabel, "")
}

// createBotWithSlots 创建助手并绑定工作环境；模型插槽（llmSlot/subtaskLlmSlots）由归属插件 syncModel 展开。
// provisionFlavor 非空表示没选现成机器时，直接为这个助手拉起它自己的云桌面（当前仅 ubuntu）。
func (m *Module) createBotWithSlots(
	ctx context.Context,
	user, title, duty, avatarURL, llmSlot string,
	subtaskLlmSlots []string,
	modelProviderID string,
	subtaskModelProviderIDs []string,
	workspaceDevice, workspaceDeviceLabel, provisionFlavor string,
) (b store.Bot, err error) {
	device := strings.TrimSpace(workspaceDevice)
	label := strings.TrimSpace(workspaceDeviceLabel)
	flavor := ""
	if strings.TrimSpace(provisionFlavor) != "" {
		flavor = desktop.NormalizePlatformFlavor(provisionFlavor)
	}
	if flavor != "" && flavor != desktop.PlatformFlavorUbuntu {
		return store.Bot{}, errors.New("flavor must be ubuntu")
	}
	if (device == "" && flavor == "") || strings.EqualFold(device, "docker") {
		return store.Bot{}, errWorkspaceRequired
	}
	if label == "" {
		label = device
	}
	b, err = m.ctx.Store.InsertBot(ctx, user, firstNonEmpty(title, defaultTitle))
	if err != nil {
		return b, err
	}
	defer func() {
		if err != nil {
			m.discardCreatedBot(ctx, user, b.ID)
		}
	}()
	if _, err = m.ctx.Store.InheritLegacyPlugins(ctx, user, b.ID); err != nil {
		return b, err
	}
	if strings.TrimSpace(avatarURL) != "" {
		b, err = m.ctx.Store.UpdateBotAvatar(ctx, user, b.ID, avatarURL)
		if err != nil {
			return b, err
		}
	}
	if device == "" {
		if m.desktops == nil {
			err = errors.New("云桌面暂不可用")
			return b, err
		}
		device, label, err = m.desktops.ProvisionBotDesktop(ctx, user, b.ID, flavor)
		if err != nil {
			return b, err
		}
		if strings.TrimSpace(label) == "" {
			label = device
		}
	}
	b, err = m.ensureBound(ctx, user, b, map[string]string{
		kernel.KeyTerminal:      device,
		kernel.KeyTerminalLabel: label,
	})
	if err != nil {
		return b, err
	}
	if err := m.writeDuty(ctx, user, b.SessionID, duty); err != nil {
		return b, err
	}
	if strings.TrimSpace(modelProviderID) != "" {
		if err := m.writeModelProvider(ctx, user, b.ID, b.SessionID, modelProviderID); err != nil {
			return b, err
		}
	}
	if len(subtaskModelProviderIDs) > 0 {
		if err := m.writeSubtaskModelProviders(ctx, user, b.ID, b.SessionID, subtaskModelProviderIDs); err != nil {
			return b, err
		}
	}
	// 选定机就绪后再绑模型插槽并 intro，插件动作跑在已对齐的克隆上。
	if err = m.ensureBotWorkspaceDirs(ctx, user, b.ID, device); err != nil {
		return b, err
	}
	if strings.TrimSpace(llmSlot) != "" {
		b, err = m.bindLlmSlot(ctx, user, b.ID, b.SessionID, llmSlot)
		if err != nil {
			return b, err
		}
	}
	if len(subtaskLlmSlots) > 0 {
		b, err = m.bindSubtaskLlmSlots(ctx, user, b.ID, subtaskLlmSlots)
		if err != nil {
			return b, err
		}
	}
	m.startIntroTurn(ctx, user, b.SessionID)
	return b, nil
}

// discardCreatedBot 创建没有走完时拆掉这台助手的云桌面，并删掉助手行。
func (m *Module) discardCreatedBot(ctx context.Context, user, botID string) {
	if m.desktops != nil {
		_ = m.desktops.DestroyBotDesktop(user, botID)
	}
	sessionID, _, _ := m.ctx.Store.DeleteBot(ctx, user, botID)
	if m.ctx.Runtime != nil && strings.TrimSpace(sessionID) != "" {
		m.ctx.Runtime.StopBotServe(sessionID)
	}
}

// ensureBotWorkspaceDirs 就绪工作区并创建助手 CWD 与技能目录，让 AGENTS.md / skills 落在 bot 隔离路径。
func (m *Module) ensureBotWorkspaceDirs(ctx context.Context, user, botID, device string) error {
	device = strings.TrimSpace(device)
	if device == "" || m.workspace == nil {
		return nil
	}
	if _, err := m.workspace.AllocateBotPublishPort(ctx, user, botID); err != nil {
		return fmt.Errorf("申请看板预览口: %w", err)
	}
	desk, err := m.workspace.EnsureWorkspace(ctx, user, device)
	if err != nil {
		return fmt.Errorf("工作环境未就绪: %w", err)
	}
	defer m.workspace.ReleaseWorkspace(user, desk.DeviceID())
	if cwd := kernel.AssistantCWD(botID); cwd != "" {
		_ = desk.Mkdir(ctx, cwd)
	}
	if skills := kernel.BotSkillsRel(botID); skills != "" {
		_ = desk.Mkdir(ctx, skills)
	}
	return nil
}

func (m *Module) listedBots(ctx context.Context, user string) ([]map[string]any, error) {
	rows, err := m.ctx.Store.ListBots(ctx, user)
	if err != nil {
		return nil, err
	}
	rows, err = m.bindListedBots(ctx, user, rows)
	if err != nil {
		return nil, err
	}
	return m.botsJSON(ctx, rows)
}

func (m *Module) bindListedBots(ctx context.Context, user string, rows []store.Bot) ([]store.Bot, error) {
	sessionIDs := make([]string, 0, len(rows))
	for _, b := range rows {
		if sid := strings.TrimSpace(b.SessionID); sid != "" {
			sessionIDs = append(sessionIDs, sid)
		}
	}
	live, err := m.ctx.Store.ListLiveSessionIDSet(ctx, user, sessionIDs)
	if err != nil {
		return nil, err
	}
	out := make([]store.Bot, 0, len(rows))
	for _, b := range rows {
		if _, ok := live[strings.TrimSpace(b.SessionID)]; ok {
			out = append(out, b)
			continue
		}
		bound, err := m.ensureBound(ctx, user, b)
		if err != nil {
			return nil, err
		}
		out = append(out, bound)
	}
	return out, nil
}

func (m *Module) botsJSON(ctx context.Context, rows []store.Bot) ([]map[string]any, error) {
	sessionIDs := make([]string, 0, len(rows))
	mains := map[string]string{}
	for _, b := range rows {
		if sid := strings.TrimSpace(b.SessionID); sid != "" {
			sessionIDs = append(sessionIDs, sid)
		}
		mains[b.ID] = strings.TrimSpace(b.SessionID)
	}
	envs, err := m.ctx.Store.ListSessionOverrideEnvsBatch(ctx, sessionIDs)
	if err != nil {
		return nil, err
	}
	works, err := m.ctx.Store.ListLiveBotWorkSessions(ctx, rowsOwner(rows))
	if err != nil {
		return nil, err
	}
	stats := m.storedWorkStats(ctx, rowsOwner(rows), workSessionIDs(works))
	items := make([]map[string]any, 0, len(rows))
	for _, b := range rows {
		env := envs[b.SessionID]
		if env == nil {
			env = map[string]string{}
		}
		items = append(items, m.botJSONTasks(ctx, b, env, m.workTasksJSON(works[b.ID], mains[b.ID], stats)))
	}
	return items, nil
}

func (m *Module) ensureBound(ctx context.Context, user string, b store.Bot, seedEnv ...map[string]string) (store.Bot, error) {
	var seed map[string]string
	if len(seedEnv) > 0 {
		seed = seedEnv[0]
	}
	b, err := m.ensureMainSession(ctx, user, b, seed)
	if err != nil {
		return b, err
	}
	if err := m.writeAssistantTags(ctx, user, b); err != nil {
		return b, err
	}
	if err := m.writeAssistantBaseline(ctx, user, b.SessionID); err != nil {
		return b, err
	}
	env := m.readSessionEnv(ctx, user, b.SessionID)
	device := strings.TrimSpace(env[kernel.KeyTerminal])
	label := strings.TrimSpace(env[kernel.KeyTerminalLabel])
	if device == "" && seed != nil {
		device = strings.TrimSpace(seed[kernel.KeyTerminal])
		if l := strings.TrimSpace(seed[kernel.KeyTerminalLabel]); l != "" {
			label = l
		}
	}
	// 还没有工作环境的助手（含旧占位 docker）：配置了云桌面供给就为它准备一台自己的；未配置时保持旧行为。
	if (device == "" || strings.EqualFold(device, "docker")) && m.desktops != nil {
		var err error
		device, label, err = m.desktops.ProvisionBotDesktop(ctx, user, b.ID, desktop.PlatformFlavorUbuntu)
		if err != nil {
			return b, err
		}
		if strings.TrimSpace(label) == "" {
			label = device
		}
		if err := m.writeSessionEnv(ctx, user, b.SessionID, map[string]string{
			kernel.KeyTerminal:      device,
			kernel.KeyTerminalLabel: label,
		}); err != nil {
			return b, err
		}
	}
	// 旧行为：列表/修复绑定时不因工作区暂不可用而失败；创建助手时由 createBotWithSlots 再严格校验。
	_ = m.ensureBotWorkspaceDirs(ctx, user, b.ID, device)
	return b, nil
}

func (m *Module) ensureMainSession(ctx context.Context, user string, b store.Bot, seedEnv map[string]string) (store.Bot, error) {
	if b.SessionID != "" {
		if _, err := m.ctx.Store.LiveSessionID(ctx, user, b.SessionID); err == nil {
			return b, nil
		} else if !errors.Is(err, sql.ErrNoRows) {
			return b, err
		}
	}
	if m.ctx == nil || m.ctx.Runtime == nil {
		return b, errors.New("runtime is required")
	}
	result, err := m.ctx.Runtime.AttachSession(ctx, app.SessionAttachRequest{
		UserID: user,
		Mode:   app.SessionAttachRecord,
		Env:    assistantEnv(b.ID, seedEnv),
	})
	if err != nil {
		return b, err
	}
	return m.ctx.Store.BindBotSession(ctx, user, b.ID, result.SessionID)
}

func (m *Module) startIntroTurn(ctx context.Context, user, sessionID string) {
	sessionID = strings.TrimSpace(sessionID)
	if m.ctx == nil || m.ctx.Runtime == nil || sessionID == "" {
		return
	}
	if _, err := m.ctx.Runtime.EnqueuePrompt(ctx, app.PromptEnqueueRequest{
		UserID:      user,
		SessionID:   sessionID,
		ChannelType: introChannel,
		EventID:     uuid.NewString(),
		Text:        introPrompt,
		Beat:        "intro",
		Meta:        map[string]any{"kind": "intro"},
	}); err != nil {
		slog.Warn("assistant intro turn", "sessionId", sessionID, "err", err)
	}
}
