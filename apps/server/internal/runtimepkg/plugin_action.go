package runtimepkg

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"autoai/agent/internal/access"
	"autoai/agent/internal/agentloop/plugins"
	"autoai/agent/internal/auth"
	"autoai/agent/internal/desktop"
	"autoai/agent/internal/kernel"
	"autoai/agent/internal/plugincontract"
)

// desktopEnsurer 保证用户工作空间就绪；生产注入 channel.Manager。
type desktopEnsurer interface {
	Ensure(ctx context.Context, userID, deviceID string) (desktop.Desktop, error)
	Release(userID, deviceID string)
}

// sessionWorkspaceFixer 会话绑定终端失效时换成可用云桌面（channel.Manager 实现）。
type sessionWorkspaceFixer interface {
	FixSessionWorkspace(ctx context.Context, userID, sessionID string) error
}

// PluginActionRequest 一次插件动作调用（与传输无关）：插件页按钮、会话字段 onChange、Agent 工具都走它。
// SessionID 有值时在会话绑定的终端执行，否则在 Terminal 指定的终端执行。
// Caller 是发起调用的插件，空串表示用户或平台；由 Bundle.Allow 判定能否调用 Plugin 的动作。
// Input 是动作入参，原样进入 ActionRequest。
type PluginActionRequest struct {
	SessionID string         `json:"sessionId,omitempty"`
	BotID     string         `json:"botId,omitempty"`
	Terminal  string         `json:"terminal,omitempty"`
	Caller    string         `json:"caller,omitempty"`
	Plugin    string         `json:"plugin"`
	Action    string         `json:"action"`
	Input     map[string]any `json:"input,omitempty"`
	// TerminalEvent 平台按终端投递的事件调用：没有会话，信封里的 envPatch.session 忽略。
	TerminalEvent bool               `json:"-"`
	Progress      func(chunk string) `json:"-"`
}

// PluginActionResult 动作结果：成功时 Data 为信封里的 result。
type PluginActionResult struct {
	Data map[string]any `json:"data,omitempty"`
	Err  string         `json:"error,omitempty"`
}

// ExecutePluginAction 所有动作调用的唯一入口：解析终端上的插件、授权、按 ActionRequest 起动作进程，
// 再以插件身份应用信封里的 envPatch：user 写用户级环境，session 写会话级环境并广播。
// 插件克隆在工作区初始化（EnsureWorkspace）完成；动作使用已对齐的克隆。
func (m *Module) ExecutePluginAction(ctx context.Context, user string, req PluginActionRequest) PluginActionResult {
	data, err := m.executePluginAction(ctx, user, req)
	if err != nil {
		return PluginActionResult{Err: err.Error()}
	}
	return PluginActionResult{Data: data}
}

func (m *Module) executePluginAction(ctx context.Context, user string, req PluginActionRequest) (map[string]any, error) {
	req.Plugin, req.Action = strings.TrimSpace(req.Plugin), strings.TrimSpace(req.Action)
	if !plugins.SafeName(req.Plugin) || req.Action == "" {
		return nil, errors.New("plugin and action required")
	}
	terminal, stored, err := m.actionScope(ctx, user, req.SessionID, req.Terminal)
	if err != nil {
		return nil, err
	}
	botID := strings.TrimSpace(req.BotID)
	if botID == "" && strings.TrimSpace(req.SessionID) != "" && m.ctx != nil && m.ctx.Store != nil {
		botID, err = m.ctx.Store.SessionBotID(ctx, user, req.SessionID)
		if err != nil {
			return nil, err
		}
	}
	b, err := m.kernel.Resolve(ctx, user, botID, terminal)
	if err != nil {
		return nil, err
	}
	if err := b.Allow(req.Caller, kernel.CapInvoke, req.Plugin); err != nil {
		return nil, err
	}
	p, err := b.Find(req.Plugin)
	if err != nil {
		return nil, err
	}
	spec, declared := p.Package.Manifest.AutoAI.Runtime.Actions[req.Action]
	if !declared {
		return nil, fmt.Errorf("插件 %s 未声明动作 %s", req.Plugin, req.Action)
	}
	env, err := m.kernel.PluginEnv(ctx, b, p.Name(), stored)
	if err != nil {
		return nil, err
	}
	env = m.withActionGatewayEnv(user, req.SessionID, env)
	if botID != "" {
		env["AUTOAI_BOT_ID"] = botID
	}
	if terminal != "" {
		if strings.TrimSpace(env[kernel.KeyTerminal]) == "" {
			env[kernel.KeyTerminal] = terminal
		}
		// 无会话的终端级动作靠 WS_WORKSPACE_DEVICE_LABEL 判断「设置里是否选了我」。
		if strings.TrimSpace(env[kernel.KeyTerminalLabel]) == "" {
			env[kernel.KeyTerminalLabel] = m.terminalLabel(user, terminal)
		}
	}

	desk, err := m.desktop.Ensure(ctx, user, terminal)
	if err != nil {
		return nil, fmt.Errorf("ensure workspace: %w", err)
	}
	defer m.desktop.Release(user, desk.Target().Ref)
	cwd, err := desktop.NormalizeWorkspaceRel(env[kernel.KeyCWD])
	if err != nil {
		return nil, err
	}
	root := desk.WorkspaceRoot()

	request := plugincontract.ActionRequest{
		Input: nonNil(req.Input),
		Env:   env,
	}
	request.Session = nil
	if !req.TerminalEvent {
		request.Session = &plugincontract.ActionSession{
			ID:        strings.TrimSpace(req.SessionID),
			Workspace: root,
			Cwd:       desktop.WorkspacePath(root, cwd),
		}
	}
	request.Terminal = plugincontract.ActionTerminal{ID: terminal, Os: b.Terminal.OS, Workspace: root}

	envelope, err := kernel.RunAction(ctx, kernel.ActionExec{
		Terminal: desk,
		OS:       b.Terminal.OS,
		Dir:      p.Dir(),
		Plugin:   p.Name(),
		Action:   req.Action,
		Spec:     spec,
		Request:  request,
		Progress: req.Progress,
	})
	if err != nil {
		return nil, err
	}
	if len(envelope.EnvPatch.User) > 0 {
		if err := m.kernel.WriteUserEnv(ctx, b, p.Name(), envelope.EnvPatch.User); err != nil {
			return nil, fmt.Errorf("插件 %s 动作 %s 写用户级环境: %w", p.Name(), req.Action, err)
		}
		_, mainCatalog := envelope.EnvPatch.User["LLM_PROVIDERS"]
		_, subCatalog := envelope.EnvPatch.User["LLM_SUBTASK_PROVIDERS"]
		if (mainCatalog || subCatalog) && m.ctx != nil {
			notifyBotRuntime(m.ctx.Runtime, ctx, user, botID)
		}
	}
	if len(envelope.EnvPatch.Session) > 0 && !req.TerminalEvent {
		sessionID := ""
		if request.Session != nil {
			sessionID = request.Session.ID
		}
		if sessionID == "" {
			return nil, fmt.Errorf("插件 %s 动作 %s 返回了 envPatch.session，但调用不属于任何会话", p.Name(), req.Action)
		}
		changed, err := m.kernel.WriteSessionEnv(ctx, user, sessionID, p.Name(), envelope.EnvPatch.Session)
		if err != nil {
			return nil, err
		}
		if len(changed) > 0 && m.ctx.Runtime != nil {
			m.ctx.Runtime.BroadcastEnvChanged(sessionID, user, changed)
		}
	}
	if callID := sessionFormCallID(req.Plugin, req.Action, req.Input); callID != "" && m.ctx != nil && m.ctx.Store != nil {
		if err := m.ctx.Store.MarkFormReplyAnswered(ctx, req.SessionID, callID); err != nil {
			slog.Warn("mark form reply answered", "session", req.SessionID, "callId", callID, "err", err)
		}
	}
	return nonNil(envelope.Result), nil
}

// sessionFormCallID 会话表单收口（提交或跳过）带上的 callId。面板上的决定不带 callId。
func sessionFormCallID(plugin, action string, input map[string]any) string {
	if plugin != "decide" || (action != "form_answer" && action != "drop") || input == nil {
		return ""
	}
	callID, _ := input["callId"].(string)
	return strings.TrimSpace(callID)
}

// withActionGatewayEnv 把网关回调键写入动作 stdin env，供脚本拨 /ws、发事件与回调 computer MCP。
// 有用户时签发 AUTOAI_USER_TOKEN（Cookie）；有会话时另带 AUTOAI_SESSION_ID。
func (m *Module) withActionGatewayEnv(user, sessionID string, env map[string]string) map[string]string {
	out := make(map[string]string, len(env)+4)
	for k, v := range env {
		out[k] = v
	}
	if m == nil || m.ctx == nil {
		return out
	}
	if origin := strings.TrimSpace(m.ctx.Config.GuestHTTPOrigin()); origin != "" {
		out["AUTOAI_HTTP_ORIGIN"] = origin
	}
	uid := strings.TrimSpace(user)
	if uid != "" {
		out["AUTOAI_USER_ID"] = uid
		out["AUTOAI_USER_TOKEN"] = auth.CreateWebSessionWithProvider(uid, "action")
	}
	if sid := strings.TrimSpace(sessionID); sid != "" {
		out["AUTOAI_SESSION_ID"] = sid
	}
	return out
}

// actionScope 动作执行所针对的终端与已存会话环境：有会话时取会话绑定的终端，否则用调用方指定的终端。
// 会话绑定终端已删除或回收时，先换成 Ubuntu 云桌面再返回。
func (m *Module) actionScope(ctx context.Context, user, sessionID, terminal string) (string, map[string]string, error) {
	if sessionID = strings.TrimSpace(sessionID); sessionID != "" {
		if fixer, ok := m.desktop.(sessionWorkspaceFixer); ok && fixer != nil {
			if err := fixer.FixSessionWorkspace(ctx, user, sessionID); err != nil {
				return "", nil, err
			}
		}
		env, err := m.ctx.Store.GetSessionOverrideEnv(ctx, user, sessionID)
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil, access.ErrSessionNotFound
		}
		if err != nil {
			return "", nil, fmt.Errorf("load session env: %w", err)
		}
		return kernel.SessionTerminal(env), env, nil
	}
	if terminal = strings.TrimSpace(terminal); terminal == "" {
		return "", nil, errors.New("无会话的动作调用须指定终端")
	}
	return terminal, nil, nil
}

// plugin 按插件名取这个 bot 在该终端上的解析结果。
func (m *Module) plugin(ctx context.Context, user, botID, terminal, name string) (kernel.Plugin, error) {
	b, err := m.kernel.Resolve(ctx, user, botID, terminal)
	if err != nil {
		return kernel.Plugin{}, err
	}
	return b.Find(name)
}

func nonNil(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}
