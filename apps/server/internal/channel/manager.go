package channel

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	agentlooptools "autoai/agent/internal/agentloop/tools"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/config"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/desktop"
	"autoai/agent/internal/kernel"
	"autoai/agent/internal/linuxhost"
	"autoai/agent/internal/runner"
	sessionsvc "autoai/agent/internal/session"
	"autoai/agent/internal/voice"

	"github.com/google/uuid"
)

// Manager 维护 Go 侧会话上下文、通道连接、runner 进程与会话事件持久化。
type Manager struct {
	store    *store.Store
	config   config.Config
	mu       sync.RWMutex
	sessions map[string]app.SessionAttachResult
	// backends 会话唯一后端登记（Cursor ACP 或 AgentLoop）；句柄在 Backend 内部。
	backends map[string]sessionBackend
	seq      map[string]int
	// turnStreams 本 turn 流式/翻译态；随 turn 清空。
	turnStreams map[string]*turnStreamState
	// promptAssistantText 本轮助手正文快照，与 turnStreams 解耦，供 concludeCursorPrompt。
	promptAssistantText map[string]string
	// channelConns 已登记通道：web 与插件 listen 同表，按 listen 收全量信封。
	channelConns map[string]*channelConnection
	// lastPromptChannel 本会话最近一次入队的通道名，供表单续接与计划续跑继承。
	lastPromptChannel map[string]string
	// acpNextIndex / acpSessionUsage：跨 turn 保留的 ACP transcript 下标与用量。
	acpNextIndex    map[string]int
	acpSessionUsage map[string]*acpSessionUsageState
	// sessionFilePaths：本会话文件编辑工具改过的路径（Cursor Review 口径；与 DB session_code_changes 同步）。
	sessionFilePaths map[string][]string
	// sessionFileChanges：路径 + 增删行累计（与 sessionFilePaths 同源）。
	sessionFileChanges map[string]*sessionFileChangeState
	// sessionRuntime 当前 turn UI 运行态（query.progress / turn.terminal 维护）。
	sessionRuntime map[string]sessionTurnRuntime
	// pendingSessionMode：turn 进行中需补发 set_mode。
	pendingSessionMode map[string]struct{}
	// pendingPlanExecute：Build 批准后 idle 续跑。
	pendingPlanExecute map[string]struct{}
	// promptCancels 当前 CallStream/RunTurn 取消函数。
	promptCancels map[string]context.CancelFunc
	// askEndedTurn：Cursor 因 session.sleep 收口，终态按 resolved。
	askEndedTurn map[string]bool
	// activePromptJobs 每会话最多一个进行中的 prompt 工人（内存门闩，无 DB 队列）。
	activePromptJobs map[string]string
	// pendingSteers 当前轮 Steer 尚未就绪时暂存的空 Beat 开口；泵在可 Steer 后注入，轮结束后改开新轮。
	pendingSteers map[string][]steerQueued
	steerPumping  map[string]bool
	// resumeAttempts 本进程内每会话已自动续跑次数。
	resumeAttempts map[string]int
	// userStopGen 用户点停止的代数；回合开始时记下，停下后只收口。
	userStopGen map[string]int
	// shuttingDown 停机中：不再入队进程内续跑。
	shuttingDown atomic.Bool
	// recallNotes：已撤回的用户消息正文；Cursor 自带上下文，下一轮提示词开头据此告知模型。
	recallNotes map[string][]string
	// compactNotes：Cursor compact 后下一轮注入的摘要续接，用一轮即清。
	compactNotes map[string]string
	desktop      *desktop.Manager
	linuxHost    *linuxhost.Host
	// hostExec：Cursor 会话 autoai-host 工具执行面。
	hostExec map[string]hostExecTarget
	// pluginActionRunner 插件声明动作执行器（组装期注入，避免 channel → runtimepkg 依赖）。
	pluginActionRunner PluginActionRunnerFunc
	// kernel 插件内核。常驻本尊在冷启动和设置变更时解析，不在每轮开口时解析。
	kernel *kernel.Kernel
	// life 助手本尊的生命：session.sleep / turn.ended / 自主 wake。
	life AssistantLife
	// nodeBridge v2 节点桥（M4.2）：bots.owner_node_id 非空的会话走节点路径；nil 时全走本地。
	nodeBridge NodeBridge
	// relayReplies 渠道 relay 的本轮末尾 assistant 文本（key=runId，M4.7）；terminal 后清空。
	relayReplies map[string]string
	// botServers 本尊常驻 agentloop（永远 loop）；key=sessionId。
	botServers map[string]*botServer
	// botRuntimeSync 设置变更触发的运行时刷新；同一会话串行，进行中再来一次会再跑一轮。
	botRuntimeSync map[string]*botRuntimeSyncState
	// voiceHub 会话级全双工语音媒体面。
	voiceHub *voice.Hub
	// live 绑定桌面的实时活会话。
	live LiveStarter
	// pendingLive 快机本轮记下的活会话任务，回合结束后再打开。
	pendingLive map[string]string
}

// AssistantLife 助手会话的醒来登记与认领门闩。
type AssistantLife interface {
	Sleep(ctx context.Context, user, sessionID string, payload map[string]any) error
	StageSleep(ctx context.Context, user, sessionID string, payload map[string]any) error
	CommitSleep(ctx context.Context, user, sessionID string) error
	Duty(ctx context.Context, user, sessionID string, payload map[string]any) error
	Cron(ctx context.Context, user, sessionID string, payload map[string]any) error
	EnsureWake(ctx context.Context, user, sessionID string) error
	AllowWake(ctx context.Context, user, sessionID string) error
	// AllowTurn 迁移中拒绝本尊与长任务开口。
	AllowTurn(ctx context.Context, user, sessionID string) error
	SyncBaseline(ctx context.Context, user, sessionID string) error
	ReportTask(ctx context.Context, user, sessionID, kind string) error
	MaybeCompress(ctx context.Context, user, sessionID string, used int, beat string) error
	// AllowDream 做梦回合只开在长任务上。本尊会话失败返回。
	AllowDream(ctx context.Context, user, sessionID string) error
	// AppendWake 插件追加本通道唤醒词块；非本尊返回 bots.ErrNotAssistantSession。
	AppendWake(ctx context.Context, user, sessionID, channel, text string) error
	// OpenWorker 把一条会话挂到本尊名下。taskID 为空时分配新 id。
	OpenWorker(ctx context.Context, user, assistantSessionID, taskID string) (string, error)
	// ConsumeScheduled 开 wake 回合时合并入队文案与块表、清空块，返回正文与最终 beat；非本尊返回 bots.ErrNotAssistantSession。
	ConsumeScheduled(ctx context.Context, user, sessionID, channel, promptText, enqueueBeat string) (text, beat string, err error)
	// CarryDueWake 用户开口带上已到期的唤醒词；非本尊返回 bots.ErrNotAssistantSession。
	CarryDueWake(ctx context.Context, user, sessionID, userText string) (string, error)
	// NextPark 收工挂起：下一工作钟与到点 beat（wake）。
	NextPark(ctx context.Context, user, sessionID string) (until time.Time, beat string, err error)
	// ClearStagedSleep 用户纠正打断收工：丢掉本回合暂存的 session.sleep，避免 CommitSleep 仍写入闹钟。
	ClearStagedSleep(sessionID string)
}

// SetKernel 组装期注入插件内核。
func (m *Manager) SetKernel(k *kernel.Kernel) {
	m.kernel = k
}

// SetAssistantLife 组装期注入助手生命。
func (m *Manager) SetAssistantLife(life AssistantLife) {
	m.life = life
}

// PluginActionRunnerFunc 执行插件 manifest 声明的 runtime action：
// 组装期由 main.go 注入 runtimepkg 的 ExecutePluginAction，与 WS 通道、onChange 同一入口。
type PluginActionRunnerFunc func(ctx context.Context, user, sessionID string, call agentlooptools.PluginActionCall) (map[string]any, error)

// SetPluginActionRunner 组装期注入插件动作执行器。
func (m *Manager) SetPluginActionRunner(fn PluginActionRunnerFunc) {
	if m == nil {
		return
	}
	m.pluginActionRunner = fn
}

// runPluginAction 是注入执行器的转发点；未注入（如单测环境）时报错而非 panic。
func (m *Manager) runPluginAction(ctx context.Context, user, sessionID string, call agentlooptools.PluginActionCall) (map[string]any, error) {
	if m == nil || m.pluginActionRunner == nil {
		return nil, errors.New("plugin action runtime is not configured")
	}
	return m.pluginActionRunner(ctx, user, sessionID, call)
}

// sessionTurnRuntime 是会话「当前 turn」精确运行态的快照单元。
// Phase 为空表示当前无 turn 在跑（区别于 runner 进程是否存活）。
type sessionTurnRuntime struct {
	Phase    string
	ToolName string
	TurnID   string
	Updated  time.Time
}

type PromptJob struct {
	Source    string
	UserID    string
	SessionID string
	QueueID   string
	Text      string
	Metadata  map[string]any
	Plan      SessionPlan
	OnEvent   func(runner.Event) error
	Beat      string
}

// NewManager 创建主进程运行时管理器。
func NewManager(st *store.Store, cfg config.Config) *Manager {
	m := &Manager{
		store:               st,
		config:              cfg,
		sessions:            make(map[string]app.SessionAttachResult),
		backends:            make(map[string]sessionBackend),
		seq:                 make(map[string]int),
		turnStreams:         make(map[string]*turnStreamState),
		promptAssistantText: make(map[string]string),
		channelConns:        make(map[string]*channelConnection),
		lastPromptChannel:   make(map[string]string),
		acpNextIndex:        make(map[string]int),
		acpSessionUsage:     make(map[string]*acpSessionUsageState),
		sessionFilePaths:    make(map[string][]string),
		sessionFileChanges:  make(map[string]*sessionFileChangeState),
		sessionRuntime:      make(map[string]sessionTurnRuntime),
		pendingSessionMode:  make(map[string]struct{}),
		pendingPlanExecute:  make(map[string]struct{}),
		promptCancels:       make(map[string]context.CancelFunc),
		activePromptJobs:    make(map[string]string),
		pendingSteers:       make(map[string][]steerQueued),
		steerPumping:        make(map[string]bool),
		resumeAttempts:      make(map[string]int),
		userStopGen:         make(map[string]int),
		recallNotes:         make(map[string][]string),
		compactNotes:        make(map[string]string),
		botRuntimeSync:      make(map[string]*botRuntimeSyncState),
		relayReplies:        make(map[string]string),
		desktop:             desktop.NewManager(cfg.AgentsRoot),
	}
	m.voiceHub = voice.NewHub(m)
	m.linuxHost = linuxhost.New(m.desktop, cfg.LoopbackHTTPOrigin())
	m.linuxHost.SetPublishPorts(st)
	m.desktop.SetPlatformUnbind(func(userID, deviceID string) {
		m.linuxHost.Destroy(userID, deviceID)
	})
	return m
}

// AttachSession 注册会话上下文，并按模式标记浏览器连接、后台执行或纯记录创建。
func (m *Manager) AttachSession(ctx context.Context, req app.SessionAttachRequest) (app.SessionAttachResult, error) {
	userID := strings.TrimSpace(req.UserID)
	sessionID := NormalizeSessionID(req.SessionID)
	if userID == "" {
		return app.SessionAttachResult{}, errors.New("userId is required")
	}
	created := false
	if sessionID == "" {
		// 新建会话：归属按 userID 单租户。
		sessionID = uuid.NewString()
		created = true
	} else {
		owner, resolveErr := m.store.ResolveSessionOwnerUser(ctx, sessionID)
		switch {
		case resolveErr == nil:
			owner = strings.TrimSpace(owner)
			if owner != userID {
				return app.SessionAttachResult{}, errors.New("session owner mismatch")
			}
		case errors.Is(resolveErr, sql.ErrNoRows):
			created = true
		default:
			return app.SessionAttachResult{}, resolveErr
		}
	}
	mode := strings.TrimSpace(req.Mode)
	switch mode {
	case app.SessionAttachBrowser:
	case app.SessionAttachHeadless:
	case app.SessionAttachRecord:
	default:
		return app.SessionAttachResult{}, errors.New("invalid session attach mode")
	}
	if err := m.store.EnsureSessionOverrideEnv(ctx, userID, sessionID); err != nil {
		return app.SessionAttachResult{}, err
	}
	if len(req.Env) > 0 {
		if err := m.writeAttachEnv(ctx, userID, sessionID, req.Env); err != nil {
			return app.SessionAttachResult{}, err
		}
	}
	// 绑定仍在列表则保留（含助手选中的本机）；缺失/回收/下架品类换成 Ubuntu 云桌面。
	if err := m.migrateSessionWorkspaceDevice(ctx, userID, sessionID); err != nil {
		if created {
			// 本次新建的会话没能绑定工作环境：删掉刚写入的会话行，避免留下用不了的半成品会话。
			if _, delErr := m.store.DeleteSessionData(context.WithoutCancel(ctx), userID, sessionID); delErr != nil {
				slog.Warn("drop session after workspace bind failure", "session", sessionID, "err", delErr)
			}
		}
		return app.SessionAttachResult{}, err
	}
	result := app.SessionAttachResult{SessionID: sessionID, UserID: userID}
	m.mu.Lock()
	m.sessions[sessionID] = result
	m.mu.Unlock()
	if created {
		_ = m.runLifecycle(ctx, userID, sessionID, kernel.EventSessionCreated, map[string]any{"sessionId": sessionID}, false)
	}
	if mode == app.SessionAttachBrowser {
		m.replayPendingPermissions(sessionID, userID)
	}
	return result, nil
}

// DetachSession 清除 session 附着上下文；切走只断 UI 附着，后台 turn 继续跑，不杀 runner。
// 通道推送按用户登记，本方法不注销 channelConns。
func (m *Manager) DetachSession(ctx context.Context, sessionID string) error {
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" {
		return nil
	}
	_ = ctx
	app.RunSessionDetachHooks(sessionID)
	agentlooptools.BrowserOnSessionDetach(sessionID)
	m.mu.Lock()
	delete(m.sessions, sessionID)
	m.mu.Unlock()
	return nil
}

// SessionContext 实现 RuntimeManager：按 sessionId 返回项目上下文（userId/agent）。
func (m *Manager) SessionContext(sessionID string) (app.SessionAttachResult, bool) {
	return m.sessionInfo(NormalizeSessionID(sessionID))
}

// sessionInfo 返回已注册 session 的 agent 上下文。
func (m *Manager) sessionInfo(sessionID string) (app.SessionAttachResult, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if session, ok := m.sessions[sessionID]; ok {
		return session, true
	}
	return app.SessionAttachResult{}, false
}

// nextSeq 返回当前会话下一条 v3 envelope 序号，保持前端流式事件有序。
func (m *Manager) nextSeq(sessionID string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	seq := m.seq[sessionID] + 1
	m.seq[sessionID] = seq
	return seq
}

// operWorkspaceDir 返回用户工作区根：{agentsRoot}/users/{userId}。
// 对应虚拟机 /home/autoai；CWD 子目录（如 git clone 仓名）落在这棵树下。
func (m *Manager) operWorkspaceDir(userID string) (string, error) {
	workspaceUserID, err := app.NormalizeWorkspaceUserID(userID)
	if err != nil {
		return "", err
	}
	return filepath.Join(m.config.AgentsRoot, "users", workspaceUserID), nil
}

// sessionOverrideEnv 读取 DB 中的 session 级 env 覆盖。
func (m *Manager) sessionOverrideEnv(ctx context.Context, ownerUserID string, sessionID string) (map[string]string, error) {
	ownerUserID = strings.TrimSpace(ownerUserID)
	if ownerUserID == "" {
		return nil, errors.New("session override env requires owner user id")
	}
	sessionID = NormalizeSessionID(sessionID)
	if sessionID == "" {
		return nil, errors.New("session override env requires session id")
	}
	return m.store.GetSessionOverrideEnv(ctx, ownerUserID, sessionID)
}

// prepareRuntimeSpec 并入助手自写技能。名下长任务去掉通道/唤醒插件的技能与目录。
func (m *Manager) prepareRuntimeSpec(ctx context.Context, userID, sessionID string, spec kernel.RuntimeSpec) kernel.RuntimeSpec {
	spec = m.enrichSpecWorkspaceSkills(ctx, userID, spec)
	if m.sessionIsLongTask(userID, sessionID) {
		spec = kernel.OmitChannelTools(spec)
	}
	return spec
}

// enrichSpecWorkspaceSkills 把该助手 .autoai/bots/{botId}/skills 下用户写入的技能并入 RuntimeSpec。
func (m *Manager) enrichSpecWorkspaceSkills(ctx context.Context, userID string, spec kernel.RuntimeSpec) kernel.RuntimeSpec {
	if m == nil || m.desktop == nil {
		return spec
	}
	botID := kernel.BotIDFromMemoryPath(spec.Env[kernel.KeyMemory])
	skillsRoot := kernel.BotSkillsRel(botID)
	if skillsRoot == "" {
		return spec
	}
	target, err := desktop.ResolveWorkspaceDevice(spec.Env)
	if err != nil {
		return spec
	}
	desk, err := m.EnsureWorkspace(ctx, userID, target.Ref)
	if err != nil {
		slog.Debug("workspace skills", "userId", userID, "err", err)
		return spec
	}
	deviceID := desk.DeviceID()
	defer m.ReleaseWorkspace(userID, deviceID)
	discovered := kernel.DiscoverWorkspaceSkills(ctx, desk, spec.Bundle.Terminal.Workspace, skillsRoot)
	if len(discovered) == 0 {
		return spec
	}
	had := make(map[string]struct{}, len(spec.Skills))
	for _, sk := range spec.Skills {
		had[sk.Name] = struct{}{}
	}
	spec.Skills = kernel.AppendWorkspaceSkills(spec.Skills, spec.Bundle.Terminal.Workspace, skillsRoot, discovered)
	if spec.Env == nil {
		spec.Env = map[string]string{}
	}
	for _, sk := range spec.Skills {
		if _, ok := had[sk.Name]; ok {
			continue
		}
		spec.Env[kernel.SkillDirEnvPrefix+kernel.EnvName(sk.Name)] = sk.Path
	}
	return spec
}

func (m *Manager) createRuntimeSnapshot(ctx context.Context, sessionID, userID string, spec kernel.RuntimeSpec) (runner.RuntimeConfigSnapshot, error) {
	history := store.NewSessionHistory(m.store)
	rc, err := history.LoadRuntimeContext(ctx, userID, sessionID)
	if err != nil {
		return runner.RuntimeConfigSnapshot{}, err
	}
	// 业务语义：消息上的 usage 常因流式就地回填未再发 message_updated 而缺失；
	// 冷启动必须以 turn.terminal / session.meta 的累计 sessionUsage 为准。
	var sessionUsage map[string]any
	if usage, usageErr := sessionsvc.ResolveSessionUsage(ctx, history, userID, sessionID); usageErr == nil {
		sessionUsage = usage
	}
	// 展示下标与库内最大 completed 对齐：agentloop↔cursor 切换或压缩后消息变短时，
	// 不能只按 len(Messages) 续写，否则会撞旧槽、岗位轨墙钟冻在过去。
	next := rc.NextIndex
	if max, maxErr := m.store.MaxMainSessionDeltaIndex(ctx, sessionID); maxErr == nil && max+1 > next {
		next = max + 1
	}
	return runner.RuntimeConfigSnapshot{
		Spec:         spec,
		Messages:     rc.Messages,
		NextIndex:    next,
		SessionUsage: sessionUsage,
	}, nil
}
