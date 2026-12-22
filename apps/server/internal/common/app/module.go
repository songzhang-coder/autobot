package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"autoai/agent/internal/common/config"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/common/wsx"
)

// NormalizeWorkspaceUserID 校验并返回当前登录账号对应的工作区目录名。
// 业务逻辑：工作区按项目和用户隔离，用户维度必须直接来自登录账号；非法账号直接报错，
// 避免把不同账号改写、兜底或归并到非账号目录。
func NormalizeWorkspaceUserID(raw string) (string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", errors.New("userId is required")
	}
	if text == "." || text == ".." || len(text) > 128 || !isWorkspaceUserIDCharSet(text) {
		return "", errors.New("invalid userId")
	}
	return text, nil
}

func isWorkspaceUserIDCharSet(text string) bool {
	for _, r := range text {
		if r >= 'a' && r <= 'z' {
			continue
		}
		if r >= 'A' && r <= 'Z' {
			continue
		}
		if r >= '0' && r <= '9' {
			continue
		}
		if r == '_' || r == '-' {
			continue
		}
		return false
	}
	return len(text) > 0
}

// ErrV2NotAssigned 表示助手未分配到 v2 节点，不能走节点路径（浏览器入口据此回 v2_not_assigned）。
var ErrV2NotAssigned = errors.New("v2 node not assigned")

// BotRuntimeSyncer 已装插件或用户级模型目录变化时，刷新这个 bot 的常驻运行时。
type BotRuntimeSyncer interface {
	SyncBotRuntime(ctx context.Context, user, botID string)
}

// RuntimeManager 定义 HTTP 模块访问会话运行时所需的业务能力。
type RuntimeManager interface {
	AttachSession(ctx context.Context, req SessionAttachRequest) (SessionAttachResult, error)
	HandleSessionMessage(ctx context.Context, sessionID, channel string, payload []byte) error
	EnqueuePrompt(ctx context.Context, req PromptEnqueueRequest) (runID string, err error)
	// StopBotServe 暂停/删除助手时拆掉常驻 loop。
	StopBotServe(sessionID string)
	DetachSession(ctx context.Context, sessionID string) error
	// RegisterChannelConnection 登记一条通道连接。事件按该连接的 listen 投递。
	RegisterChannelConnection(ctx context.Context, req ChannelConnectionRequest) (connectionID string, err error)
	// UnregisterChannelConnection 注销通道连接；不杀 runner、不删 session 上下文。
	UnregisterChannelConnection(ctx context.Context, connectionID string) error
	// FocusChannelSession 这条连接此后只收这一个 session。
	FocusChannelSession(sessionID, connectionID string)
	// ListenChannelSession 订阅 session 的全部事件，不取消已有订阅；sessionID 为 * 时收该用户全部会话。
	ListenChannelSession(sessionID, connectionID string)
	// UnlistenChannelSession 取消订阅；sessionID 为 * 时取消全量订阅。
	UnlistenChannelSession(sessionID, connectionID string)
	// IsSessionTurnRunning 判断会话当前是否确有 turn 在执行。
	IsSessionTurnRunning(sessionID string) bool
	// SessionTurnRuntimeSnapshot 返回当前 turn 的运行态、阶段、工具名与阶段起点，供附着首包还原状态行计时。
	SessionTurnRuntimeSnapshot(sessionID string) (running bool, phase, toolName, turnID string, startedAt time.Time)
	// SessionContext 返回已附着会话的项目上下文（userId）。
	SessionContext(sessionID string) (SessionAttachResult, bool)
	// NotifyBrowserSessionMeta 向浏览器推一条 session.meta（如 Ensure 绑仓后让页面立刻重投影）。
	NotifyBrowserSessionMeta(sessionID string, data map[string]any)
	// BroadcastEnvChanged 向该用户全部通道连接广播 session.env.changed（按 key 级别）。
	// changed 为本次变更的 key→新值（空串表示清空）；仅推在线连接，不落库。
	// 常驻本尊据此把变更写进已生效的运行时；模型服务商变化时重解析插件。
	BroadcastEnvChanged(sessionID, userID string, changed map[string]string)
	// BroadcastUserEvent 向该用户全部通道连接推送用户级事件。
	BroadcastUserEvent(userID, eventType string, data map[string]any)
	// ListHostTools 返回指定平台 MCP 对当前会话提供的工具。
	ListHostTools(ctx context.Context, sessionID string, server PlatformMCP) ([]HostToolInfo, error)
	// CallHostTool 按工具名调用指定平台 MCP 的工具，在会话工作空间与页签上执行。
	CallHostTool(ctx context.Context, sessionID string, server PlatformMCP, name string, input map[string]any) (HostToolCallResult, error)
	// EmitEvent 在会话里发出事件，按订阅匹配投递给插件动作。
	EmitEvent(ctx context.Context, sessionID string, req EventRequest) (EventResult, error)
	// RecallUserMessage 撤回 main run 从 index 起的消息并停下本会话的 turn；index < 0 只停 turn。
	RecallUserMessage(ctx context.Context, userID, sessionID string, index int) error
	// CompressSessionContext 按会话策略压缩模型侧上下文；Cursor/AgentLoop 适配在压缩模块内部。
	CompressSessionContext(ctx context.Context, user, sessionID string, used int) error
}

const (
	// SessionAttachBrowser 表示浏览器 WebSocket 正在连接这个会话。
	SessionAttachBrowser = "browser"
	// SessionAttachHeadless 表示 Go 后台调度器正在执行这个会话。
	SessionAttachHeadless = "headless"
	// SessionAttachRecord 表示只创建或刷新会话记录，不代表连接或执行。
	SessionAttachRecord = "record"
)

// SessionAttachRequest 描述 Go 侧创建或附着会话时携带的业务上下文。
type SessionAttachRequest struct {
	UserID    string
	SessionID string
	Mode      string
	// Env 可选：新建或附着时写入的会话级环境（如 SESSION_*）。
	Env map[string]string
}

// ChannelWeb 网页通道名。
const ChannelWeb = "web"

// ChannelMobile Flutter 客户端通道名（Cookie 鉴权，帧语义与 web 相同）。
const ChannelMobile = "mobile"

// ChannelListenAll 订阅该用户全部会话。
const ChannelListenAll = "*"

// IsUserUIChannel 是否为人机 UI 通道（正文原文进助手，不包 <channel>）。
func IsUserUIChannel(channel string) bool {
	switch strings.TrimSpace(channel) {
	case "", ChannelWeb, ChannelMobile:
		return true
	default:
		return false
	}
}

// ChannelConnectionRequest 登记一条通道 WebSocket。
type ChannelConnectionRequest struct {
	UserID    string
	Channel   string
	ListenAll bool
	Push      func(wsx.Envelope) error
}

// PromptEnqueueRequest 统一 prompt 启动请求（WS / bot 等）。
type PromptEnqueueRequest struct {
	UserID      string
	SessionID   string
	ChannelType string
	EventID     string
	Text        string
	RawPayload  []byte
	Meta        map[string]any
	// Beat 时间线标题：intro 开工、wake 醒来、dream 做梦长任务、resume 恢复；空串是你开口。
	Beat string
}

// SessionAttachResult 描述会话附着后网关需要写回浏览器的元信息。
type SessionAttachResult struct {
	SessionID string
	UserID    string
}

// AppContext 是所有模块共享的显式依赖集合。
type AppContext struct {
	Config  config.Config
	Logger  *slog.Logger
	Store   *store.Store
	Runtime RuntimeManager
}

// ModuleHealth 描述单个模块的健康状态。
type ModuleHealth struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// AppModule 定义领域模块的生命周期和路由注册能力。
type AppModule interface {
	Name() string
	Init(ctx *AppContext) error
	RegisterRoutes(mux *http.ServeMux) error
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
	Health(ctx context.Context) ModuleHealth
}

// BaseModule 提供无后台任务模块可复用的生命周期默认行为。
type BaseModule struct {
	ModuleName string
}

// Name 返回模块名称，用于日志、健康检查和启动顺序识别。
func (m BaseModule) Name() string {
	return m.ModuleName
}

// Start 启动模块后台任务；默认模块没有后台任务。
func (m BaseModule) Start(ctx context.Context) error {
	return nil
}

// Stop 停止模块后台任务；默认模块没有后台任务。
func (m BaseModule) Stop(ctx context.Context) error {
	return nil
}

// Health 返回模块健康状态；默认模块只要进程存活即认为健康。
func (m BaseModule) Health(ctx context.Context) ModuleHealth {
	return ModuleHealth{Name: m.ModuleName, OK: true}
}
