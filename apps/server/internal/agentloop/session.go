package agentloop

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"autoai/agent/internal/agentloop/llm"
	"autoai/agent/internal/agentloop/mcp"
	"autoai/agent/internal/agentloop/perm"
	"autoai/agent/internal/agentloop/tools"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/sessionenv"
	"autoai/agent/internal/desktop"
	"autoai/agent/internal/kernel"
	"autoai/agent/internal/runner"
)

// OpenOptions 打开进程内会话。
type OpenOptions struct {
	SessionID string
	UserID    string
	OperDir   string
	CWD       string
	// Snapshot.Spec 为本轮运行时输入；会话环境、提示词、技能、MCP 与模型都取自它。
	Snapshot runner.RuntimeConfigSnapshot
	Streamer llm.Streamer
	// Desktop 用户工作环境执行面。
	Desktop desktop.Desktop
	// PluginAction 执行插件 manifest 里 agent:true 声明的 runtime action（工具投影执行器，由宿主注入）。
	PluginAction func(ctx context.Context, user, sessionID string, call tools.PluginActionCall) (map[string]any, error)
	// OnAiTitle 在 turn 成功后回调（source: ai=模型生成，fallback=首条提问清洗截断），
	// 由 channel 层写库+推事件；可空。
	OnAiTitle func(sessionID, title, source string)
	// TitleSettled 会话标题已定（用户改名或合格 AI 标题）：本会话不再发起标题生成。
	TitleSettled bool
	// DesktopOps 跨工作环境列表 / Ensure（computer MCP 按次 deviceId）；可空。
	DesktopOps tools.DesktopOps
	// SchedulerBot 助手本尊主会话：调度机工具面（BotTools + 仅 host/session MCP）。
	SchedulerBot bool
	// StartLive 打开绑定桌面的实时活会话。仅助手本尊使用。
	StartLive func(ctx context.Context, text string) error
}

// Session 是进程内 agent loop 会话（每 session 一份，跨 turn 复用）。
type Session struct {
	mu sync.Mutex

	sessionID string
	userID    string
	operDir   string

	// cfg 当前运行时配置（只读快照）；cfgMu 串行化写方。
	cfg   atomic.Pointer[runtimeConfig]
	cfgMu sync.Mutex

	messages []Message
	desktop  desktop.Desktop
	// pluginAction 插件声明动作执行器（Open 时由宿主注入；nil 时工具投影报未配置）。
	pluginAction func(ctx context.Context, user, sessionID string, call tools.PluginActionCall) (map[string]any, error)
	mcpHost      *mcp.Host
	broker       *perm.Broker
	// injected 测试注入的 Streamer；非空时运行时输入里的模型配置不替换它。
	injected llm.Streamer
	// pendingPermData：仍挂起的 permission.request 载荷，切回会话时原样重放。
	pendingPermData map[string]map[string]any

	sink          Sink
	turnID        string
	runID         string
	sessionUsage  map[string]any
	nextIndex     int
	assistantIdx  int
	assistantOpen bool
	closed        bool
	cancelTurn    context.CancelFunc
	// endTurnAfterTools 为真时，本批工具结果写入后本轮以 resolved 结束，不再调模型（提问等用户作答）。
	endTurnAfterTools  bool
	readFiles          *tools.ReadFileCache
	outputTokenCap     int
	lastAPIInputTokens int
	// lastContextUsage 最近一次模型请求的占用快照（含分项）；投影到 sessions.context_usage。
	lastContextUsage map[string]any
	compactFailures  int
	invokedSkills    []invokedSkill
	onAiTitle        func(sessionID, title, source string)
	titleStarted     bool
	desktopOps       tools.DesktopOps
	// timingStartedAt / timingKind 当前未结算片段（api|tool），供实时展示与中断收口。
	timingStartedAt time.Time
	timingKind      string
	// progressPhase / progressAt：thinking token 级进度只节流推阶段，避免全文打爆 WS。
	progressPhase string
	progressAt    time.Time
	// steerPending：运行中纠正（Codex Enter/steer），在下一轮 streamAssistant 前注入。
	steerPending []string
	// toolCancel：本批工具波次的取消；Steer 时触发，打断长 Bash，立刻带纠正续模型（对齐 Cursor ACP）。
	toolCancel context.CancelFunc
	// lastTerminalStatus / lastTerminalReason 最近一次 turn.terminal，供网关按终态回报长任务。
	lastTerminalStatus string
	lastTerminalReason string
	// compactPolicy 由宿主按会话类型注入；压缩模块内部用它算天花板，不识别 Cursor/AgentLoop。
	compactPolicy kernel.CompactPolicy
	// schedulerBot 助手本尊主会话：调度机工具面。
	schedulerBot bool
	startLive    func(ctx context.Context, text string) error
	// textReplies 本回合已送达的文字 Reply。助手本尊一回合一条。
	textReplies int
}

// Open 冷启动会话：加载工具、MCP、prompt。不读 os.Setenv。
func Open(ctx context.Context, opt OpenOptions) (*Session, error) {
	if strings.TrimSpace(opt.SessionID) == "" {
		return nil, errors.New("sessionId is required")
	}
	cwd := strings.TrimSpace(opt.CWD)
	if cwd == "" {
		cwd = sessionenv.WorkDir(opt.Snapshot.Spec.Env)
	}
	if cwd == "" {
		cwd = strings.TrimSpace(opt.OperDir)
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	s := &Session{
		sessionID:       opt.SessionID,
		userID:          opt.UserID,
		operDir:         opt.OperDir,
		messages:        messagesFromSnapshot(opt.Snapshot.Messages),
		broker:          perm.NewBroker(),
		mcpHost:         &mcp.Host{},
		runID:           "main",
		desktop:         opt.Desktop,
		sessionUsage:    cloneUsage(opt.Snapshot.SessionUsage),
		nextIndex:       len(opt.Snapshot.Messages),
		injected:        opt.Streamer,
		readFiles:       tools.NewReadFileCache(),
		onAiTitle:       opt.OnAiTitle,
		titleStarted:    opt.TitleSettled,
		pendingPermData: map[string]map[string]any{},
		pluginAction:    opt.PluginAction,
		desktopOps:      opt.DesktopOps,
		schedulerBot:    opt.SchedulerBot,
		startLive:       opt.StartLive,
	}
	if opt.Snapshot.NextIndex > 0 {
		s.nextIndex = opt.Snapshot.NextIndex
	}
	if s.nextIndex < 0 {
		s.nextIndex = 0
	}
	err := s.updateConfig(func(c *runtimeConfig) error {
		if err := s.applySpec(c, opt.Snapshot.Spec); err != nil {
			return err
		}
		// 工作区对 Agent 呈现为工作区相对路径，读写与探测都经 Desktop。
		s.setGuestCWD(c, cwd)
		s.refreshWorkspaceFacts(c)
		s.refreshBotMemory(c)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := s.bootMCP(ctx, s.mcpHost); err != nil {
		return nil, fmt.Errorf("agentloop mcp boot: %w", err)
	}
	// 冷启动：重建上下文超自动压缩阈值时先压（阈值由 compactPolicy 决定）。
	s.ensureCompactBudget(ctx)
	return s, nil
}

// SetCompactPolicy 宿主按普通/bot 会话注入压缩策略。
func (s *Session) SetCompactPolicy(p kernel.CompactPolicy) {
	if s == nil {
		return
	}
	s.compactPolicy = p
}

// CompactPolicy 当前会话压缩策略。
func (s *Session) CompactPolicy() kernel.CompactPolicy {
	if s == nil {
		return kernel.CompactNormal
	}
	return s.compactPolicy
}

// bootMCP 连接会话的 MCP 工具：先接平台 autoai-host（裸名、串行执行），再接已启用插件 .mcp.json 声明的远程 server（mcp__ 前缀）。
// autoai-host URL 为空时跳过（单测无平台 env）；URL 非空但连不上则失败，禁止无 Emit 静默开跑。
func (s *Session) bootMCP(ctx context.Context, host *mcp.Host) error {
	cfg := s.config()
	extra := cfg.pluginMCPEnv()
	var added []tools.Tool
	if u := strings.TrimSpace(cfg.hostMCP.URL); u != "" {
		hostTools, err := host.Connect(ctx, cfg.hostMCP, nil)
		if err != nil {
			return fmt.Errorf("connect %s: %w", app.HostMCPServerName, err)
		}
		for _, rt := range hostTools {
			added = append(added, tools.NewMCPTool(rt, true))
		}
	}
	for _, c := range cfg.spec.MCP {
		c := c
		// 与 Cursor ACP 一致：插件 MCP 名加 autoai- 前缀，工具名为 mcp__autoai-<plugin>__<tool>。
		if n := strings.TrimSpace(c.Name); n != "" && !strings.HasPrefix(n, "autoai-") {
			c.Name = "autoai-" + n
		}
		remote, err := host.Connect(ctx, c, extra)
		if err != nil {
			slog.Warn("agentloop mcp connect", "server", c.Name, "err", err)
			continue
		}
		for _, rt := range remote {
			added = append(added, tools.NewMCPTool(rt, false))
		}
	}
	return s.updateConfig(func(c *runtimeConfig) error {
		c.tools = append(c.tools, added...)
		return nil
	})
}

// RuntimeView 会话当前生效的运行时投影。
type RuntimeView struct {
	Env          map[string]string
	SystemPrompt string
	Skills       []string
	// MCP 平台 autoai-host 与插件 MCP，${VAR} 已按本进程连接时的环境展开。
	MCP   []mcp.ServerConfig
	Model llm.Config
}

// RuntimeView 返回会话当前的进程环境、系统提示词、技能、MCP 与模型配置。
func (s *Session) RuntimeView() RuntimeView {
	cfg := s.config()
	extra := cfg.pluginMCPEnv()
	servers := []mcp.ServerConfig{cfg.hostMCP}
	for _, c := range cfg.spec.MCP {
		servers = append(servers, mcp.ExpandConfig(c, extra))
	}
	return RuntimeView{
		Env:          cloneEnv(cfg.env),
		SystemPrompt: cfg.systemPrompt,
		Skills:       append([]string(nil), cfg.skillNames...),
		MCP:          servers,
		Model:        llmConfig(cfg.spec.Model),
	}
}

// Alive 会话未关闭。
func (s *Session) Alive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s != nil && !s.closed
}

// UserID 返回会话归属用户（工作环境 Ensure/Release 配对用）。
func (s *Session) UserID() string {
	if s == nil {
		return ""
	}
	return strings.TrimSpace(s.userID)
}

// HostToolContext 返回 autoai-host MCP 执行工具用的上下文：与会话内置工具共享同一工作空间、CWD、环境与启用插件。
func (s *Session) HostToolContext() *tools.Context {
	return s.toolContext()
}

// ContextUsedTokens 最近一次模型请求的 input token，作为当前上下文占用。
func (s *Session) ContextUsedTokens() int {
	if s == nil {
		return 0
	}
	return s.lastAPIInputTokens
}

// LastTurnTerminal 最近一次 turn.terminal 的 status / reason。
func (s *Session) LastTurnTerminal() (status, reason string) {
	if s == nil {
		return "", ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastTerminalStatus, s.lastTerminalReason
}

// ForceCompact 强制走现有 compact：摘要 + 近期消息 + checkpoint。条数不够时静默返回。
func (s *Session) ForceCompact(ctx context.Context) error {
	if s == nil {
		return nil
	}
	err := s.applyCompactCycle(ctx, compactOpts{force: true, isAuto: true})
	if err != nil && strings.Contains(err.Error(), errNotEnoughMessages) {
		return nil
	}
	return err
}

// ForceCompactHard wake 路径：ForceCompact 后再硬砍到自动压缩门闩下，保证超限本尊可续跑。
func (s *Session) ForceCompactHard(ctx context.Context) error {
	err := s.ForceCompact(ctx)
	s.ClampToCompactCeiling()
	if estimateMessageTokens(s.messages) <= s.autoCompactThreshold() {
		s.lastAPIInputTokens = 0
		s.lastContextUsage = ZeroContextUsage(s.contextRawMaxTokens())
		return nil
	}
	return err
}

// Close 释放 MCP、取消当前 turn，并清掉会话残留进程。
func (s *Session) Close() {
	s.mu.Lock()
	s.closed = true
	cancel := s.cancelTurn
	s.cancelTurn = nil
	sessionID := s.sessionID
	host := s.mcpHost
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.killSessionProcs(sessionID)
	if host != nil {
		host.Close()
	}
}

// killSessionProcs 结束工作空间里本会话拉起、仍在运行的进程（按会话 env 标记 AUTOAI_SESSION_ID 识别，含 nohup 后台进程）。
func (s *Session) killSessionProcs(sessionID string) {
	if s.desktop == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	if err := s.desktop.KillTagged("AUTOAI_SESSION_ID", sessionID); err != nil {
		slog.Warn("agentloop kill session procs", "sessionId", sessionID, "err", err)
	}
}

// Cancel 打断当前 turn，并清掉该会话 cmdline 里仍挂着的 Bash 子孙（含 nohup 残留）。
func (s *Session) Cancel() {
	s.mu.Lock()
	cancel := s.cancelTurn
	sessionID := s.sessionID
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.killSessionProcs(sessionID)
}

// AbortHard 用户停止：取消 turn、拒绝挂起权限/Host 动作、拆 CDP、杀残留进程。
func (s *Session) AbortHard() {
	if s == nil {
		return
	}
	s.clearSteers()
	s.clearToolCancel()
	s.Cancel()
	if s.broker != nil {
		s.broker.DenyAll()
	}
	s.mu.Lock()
	sessionID := s.sessionID
	pendingIDs := pendingPermissionIDs(s.pendingPermData)
	s.mu.Unlock()
	for _, id := range pendingIDs {
		s.clearPendingPermission(id)
	}
	tools.BrowserOnSessionDetach(sessionID)
	s.killSessionProcs(sessionID)
}

// ErrSteerInactive 当前没有活跃 turn，纠正无法注入。
var ErrSteerInactive = errors.New("no active turn to steer")

// errSteerInterrupted 工具波次被 Steer 打断，主循环应注入纠正后继续，不当 cancelled。
var errSteerInterrupted = errors.New("steer interrupted tools")

// TurnActive 是否正在 RunTurn（cancel 已登记）。
func (s *Session) TurnActive() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.closed && s.cancelTurn != nil
}

// Steer 把纠正追加进当前 turn；若正在跑工具则取消本批工具波，立刻续模型（对齐 Cursor）。
// 无活跃 turn 时返回 ErrSteerInactive。
func (s *Session) Steer(text string) error {
	if s == nil {
		return ErrSteerInactive
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("steer text is required")
	}
	s.mu.Lock()
	if s.closed || s.cancelTurn == nil {
		s.mu.Unlock()
		return ErrSteerInactive
	}
	s.steerPending = append(s.steerPending, text)
	cancelTools := s.toolCancel
	s.mu.Unlock()
	if cancelTools != nil {
		cancelTools()
	}
	return nil
}

func (s *Session) setToolCancel(fn context.CancelFunc) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.toolCancel = fn
	s.mu.Unlock()
}

func (s *Session) clearToolCancel() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.toolCancel = nil
	s.mu.Unlock()
}

func (s *Session) clearSteers() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.steerPending = nil
	s.mu.Unlock()
}

func (s *Session) takeSteers() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.steerPending) == 0 {
		return nil
	}
	out := s.steerPending
	s.steerPending = nil
	return out
}

// drainSteers 把已接受的纠正写成可见用户消息，供下一轮模型调用带上。
func (s *Session) drainSteers() error {
	for _, text := range s.takeSteers() {
		if err := s.emitUserText(text); err != nil {
			return err
		}
	}
	return nil
}

// EndTurnAfterTools 让本轮在当前这批工具结果写入后结束：提问表单超时或被新消息取代时由网关调用。
func (s *Session) EndTurnAfterTools() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.endTurnAfterTools = true
	s.mu.Unlock()
}

func (s *Session) takeEndTurnAfterTools() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	end := s.endTurnAfterTools
	s.endTurnAfterTools = false
	return end
}

func (s *Session) setCancel(fn context.CancelFunc) {
	s.mu.Lock()
	s.cancelTurn = fn
	s.mu.Unlock()
}

func (s *Session) toolContext() *tools.Context {
	cfg := s.config()
	tc := &tools.Context{
		SessionID:      s.sessionID,
		UserID:         s.userID,
		CWD:            cfg.cwd,
		Env:            cfg.env,
		EnabledPlugins: cfg.enabledPlugins,
		Desktop:        s.desktop,
		Skills:         cfg.skillRefs(),
		ReadFiles:      s.readFiles,
		DesktopOps:     s.desktopOps,
		Worker:         !s.schedulerBot && strings.TrimSpace(cfg.env[kernel.KeyMemory]) != "",
	}
	if s.schedulerBot {
		tc.TakeTextReply = s.takeTextReply
		tc.StartLive = s.startLive
	}
	tc.PluginAction = func(ctx context.Context, user, sessionID string, call tools.PluginActionCall) (map[string]any, error) {
		if s.pluginAction == nil {
			return nil, errors.New("plugin action runtime is not configured")
		}
		return s.pluginAction(ctx, s.userID, s.sessionID, call)
	}
	return tc
}

// takeTextReply 助手本尊本回合只送达第一条文字 Reply。
func (s *Session) takeTextReply() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.textReplies >= 1 {
		return false
	}
	s.textReplies++
	return true
}

// toLLMMessages 投影出发给模型的消息：超长工具结果只在投影里截断，会话消息保持原样。
func (s *Session) toLLMMessages() []llm.Message {
	projected := s.budgetedMessages()
	s.forgetClearedReads(projected)
	return messagesToLLM(projected)
}
