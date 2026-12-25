package channel

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"autoai/agent/internal/access"
	"autoai/agent/internal/agentloop/plugins"
	"autoai/agent/internal/agentloop/tools"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/desktop"
	"autoai/agent/internal/kernel"
)

// ListHostTools 实现 RuntimeManager：列出指定平台 MCP 的工具。
// computer 按用户当前工作环境能力裁剪，会话可空；host / session 须已附着会话。
func (m *Manager) ListHostTools(ctx context.Context, sessionID string, server app.PlatformMCP) ([]app.HostToolInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sessionID = NormalizeSessionID(sessionID)
	userID := m.computerUserID(ctx, sessionID)
	if server != app.PlatformMCPComputer {
		if sessionID == "" {
			return nil, errors.New("sessionId is required")
		}
		if _, ok := m.sessionInfo(sessionID); !ok {
			return nil, errors.New("session is not attached")
		}
	}
	if userID == "" {
		return nil, errors.New("userId is required")
	}
	list, err := m.platformMCPTools(userID, server)
	if err != nil {
		return nil, err
	}
	out := make([]app.HostToolInfo, 0, len(list))
	for _, t := range list {
		out = append(out, app.HostToolInfo{
			Name:        t.Name(),
			Description: t.Description(),
			InputSchema: tools.WithReasonProp(t.InputSchema()),
			ReadOnly:    t.ReadOnly(),
		})
	}
	return out, nil
}

// CallHostTool 实现 RuntimeManager：按名调用指定平台 MCP 的工具。
// computer 按「用户 + 当前工作环境」执行，会话可空；host / session 须已附着会话。
func (m *Manager) CallHostTool(ctx context.Context, sessionID string, server app.PlatformMCP, name string, input map[string]any) (app.HostToolCallResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	sessionID = NormalizeSessionID(sessionID)
	name = strings.TrimSpace(name)
	if name == "" {
		return app.HostToolCallResult{Content: "tool name is required", IsError: true}, nil
	}
	userID := m.computerUserID(ctx, sessionID)

	var tc *tools.Context
	if server == app.PlatformMCPComputer {
		if sessionID != "" {
			if sess, ok := m.sessionInfo(sessionID); ok {
				var err error
				tc, err = m.hostToolContext(ctx, sessionID, sess)
				if err != nil {
					return app.HostToolCallResult{}, err
				}
			}
		}
		if tc == nil {
			if userID == "" {
				return app.HostToolCallResult{}, errors.New("未选择工作环境")
			}
			tc = m.userComputerContext(ctx, userID, input)
		} else {
			m.fillWorkspaceEnv(ctx, tc, userID, sessionID, input)
		}
	} else {
		if sessionID == "" {
			return app.HostToolCallResult{}, errors.New("sessionId is required")
		}
		sess, ok := m.sessionInfo(sessionID)
		if !ok {
			return app.HostToolCallResult{}, errors.New("session is not attached")
		}
		var err error
		tc, err = m.hostToolContext(ctx, sessionID, sess)
		if err != nil {
			return app.HostToolCallResult{}, err
		}
		userID = sess.UserID
	}

	list, err := m.platformMCPTools(userID, server)
	if err != nil {
		return app.HostToolCallResult{}, err
	}
	var t tools.Tool
	for _, cand := range list {
		if strings.EqualFold(cand.Name(), name) {
			t = cand
			break
		}
	}
	if t == nil {
		return app.HostToolCallResult{Content: "unknown " + string(server) + " tool: " + name, IsError: true}, nil
	}
	if input == nil {
		input = map[string]any{}
	}
	run := func() tools.Result { return t.Call(ctx, input, tc) }
	var res tools.Result
	if server == app.PlatformMCPComputer {
		res = tools.CallWithPluginMCPView(tc, plugins.ComputerMCPPath, name, input, run)
	} else {
		res = run()
	}
	out := app.HostToolCallResult{Content: res.Content, IsError: res.IsError}
	for _, img := range res.Images {
		out.Images = append(out.Images, app.HostToolImage{MIME: img.MIME, Base64: img.Base64})
	}
	return out, nil
}

// platformMCPTools 按平台 MCP 返回工具目录。
func (m *Manager) platformMCPTools(userID string, server app.PlatformMCP) ([]tools.Tool, error) {
	switch server {
	case app.PlatformMCPHost:
		return tools.HostTools(), nil
	case app.PlatformMCPComputer:
		return tools.FilterRemoteByCaps(tools.RemoteTools(), m.userRemoteCaps(userID)), nil
	case app.PlatformMCPSession:
		return tools.SessionTools(), nil
	default:
		return nil, errors.New("unknown platform mcp: " + string(server))
	}
}

// computerUserID computer MCP 的登录用户：有会话从会话取，无会话从请求上下文取。
func (m *Manager) computerUserID(ctx context.Context, sessionID string) string {
	if sessionID != "" {
		if sess, ok := m.sessionInfo(sessionID); ok {
			return strings.TrimSpace(sess.UserID)
		}
	}
	if p, ok := access.PrincipalFrom(ctx); ok {
		return strings.TrimSpace(p.UserID)
	}
	return ""
}

func inputDeviceID(input map[string]any) string {
	if input == nil {
		return ""
	}
	s, _ := input["deviceId"].(string)
	return strings.TrimSpace(s)
}

// currentWorkspaceDevice 当前工作环境：调用方 deviceId，否则会话环境，再退最近助手本尊的工作空间。
func (m *Manager) currentWorkspaceDevice(ctx context.Context, userID, sessionID string, input map[string]any) string {
	if id := inputDeviceID(input); id != "" {
		return id
	}
	if sessionID != "" {
		if env, err := m.sessionOverrideEnv(ctx, userID, sessionID); err == nil {
			if id := strings.TrimSpace(env[desktop.EnvWorkspaceDevice]); id != "" && !strings.EqualFold(id, "docker") {
				return id
			}
		}
	}
	if m.store == nil {
		return ""
	}
	device, _, err := m.store.LatestChatWorkspaceDevice(ctx, userID)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(device)
}

// fillWorkspaceEnv 会话上下文缺工作环境时按当前选择补齐。
func (m *Manager) fillWorkspaceEnv(ctx context.Context, tc *tools.Context, userID, sessionID string, input map[string]any) {
	if tc == nil {
		return
	}
	if tc.Env == nil {
		tc.Env = map[string]string{}
	}
	if strings.TrimSpace(tc.Env[desktop.EnvWorkspaceDevice]) != "" {
		return
	}
	if id := m.currentWorkspaceDevice(ctx, userID, sessionID, input); id != "" {
		tc.Env[desktop.EnvWorkspaceDevice] = id
	}
}

// userComputerContext 无附着会话时按登录用户 + 当前工作环境组装 computer 工具上下文。
func (m *Manager) userComputerContext(ctx context.Context, userID string, input map[string]any) *tools.Context {
	env := map[string]string{}
	if id := m.currentWorkspaceDevice(ctx, userID, "", input); id != "" {
		env[desktop.EnvWorkspaceDevice] = id
	}
	return &tools.Context{
		UserID:     userID,
		Env:        env,
		DesktopOps: m.desktopOps(),
	}
}

// userRemoteCaps 用户全部在线工作环境的能力并集（rc2 / cdp），供 computer MCP 目录裁剪。
func (m *Manager) userRemoteCaps(userID string) []string {
	userID = strings.TrimSpace(userID)
	if userID == "" || m.desktop == nil {
		return nil
	}
	views, err := m.desktop.ListTerminals(userID)
	if err != nil {
		return nil
	}
	have := map[string]bool{}
	var out []string
	for _, v := range views {
		if !v.Online {
			continue
		}
		for _, c := range v.Capabilities {
			c = strings.ToLower(strings.TrimSpace(c))
			if c != "rc2" && c != "cdp" {
				continue
			}
			if have[c] {
				continue
			}
			have[c] = true
			out = append(out, c)
		}
	}
	return out
}

// workspaceEnvironmentsPrompt 拼进 Cursor / AgentLoop 系统提示的工作环境段。
func (m *Manager) workspaceEnvironmentsPrompt(userID string, env map[string]string) string {
	userID = strings.TrimSpace(userID)
	var list []tools.TerminalInfo
	botID := kernel.BotIDFromMemoryPath(env[kernel.KeyMemory])
	if userID != "" && m.desktop != nil {
		var views []desktop.TerminalView
		var err error
		if botID != "" {
			views, err = m.desktop.ListBotTerminals(userID, botID)
		} else {
			views, err = m.desktop.ListTerminals(userID)
		}
		if err == nil {
			list = make([]tools.TerminalInfo, 0, len(views))
			for _, v := range views {
				list = append(list, tools.TerminalInfo{
					ID:           v.ID,
					Kind:         v.Kind,
					DisplayName:  v.DisplayName,
					Label:        v.Label,
					Hostname:     v.Hostname,
					OS:           v.OS,
					Online:       v.Online,
					WorkspaceOk:  v.WorkspaceOk,
					Capabilities: v.Capabilities,
				})
			}
		}
	}
	return strings.TrimSpace(tools.FormatEnvironmentsPrompt(env, list))
}

// desktopOps 把终端列表与跨设备 Ensure/Release 接到 computer MCP 工具。
func (m *Manager) desktopOps() tools.DesktopOps {
	return tools.DesktopOps{
		ListTerminals: func(userID, botID string) ([]tools.TerminalInfo, error) {
			if m.desktop == nil {
				return nil, errors.New("runtime manager is required")
			}
			var views []desktop.TerminalView
			var err error
			if botID != "" {
				views, err = m.desktop.ListBotTerminals(userID, botID)
			} else {
				views, err = m.desktop.ListTerminals(userID)
			}
			if err != nil {
				return nil, err
			}
			out := make([]tools.TerminalInfo, 0, len(views))
			for _, v := range views {
				out = append(out, tools.TerminalInfo{
					ID:           v.ID,
					Kind:         v.Kind,
					DisplayName:  v.DisplayName,
					Label:        v.Label,
					Hostname:     v.Hostname,
					OS:           v.OS,
					Online:       v.Online,
					WorkspaceOk:  v.WorkspaceOk,
					Capabilities: v.Capabilities,
				})
			}
			return out, nil
		},
		EnsureDesktop: func(ctx context.Context, userID, deviceID string) (desktop.Desktop, error) {
			return m.EnsureDevice(ctx, userID, deviceID)
		},
		OwnsTerminal: func(userID, botID, deviceID string) bool {
			if m.desktop == nil {
				return false
			}
			return m.desktop.BotOwnsTerminal(userID, botID, deviceID)
		},
		ReleaseDesktop: func(userID, deviceID string) {
			m.ReleaseWorkspace(userID, deviceID)
		},
	}
}

// sessionPackages 会话绑定终端上的插件解析结果。
func (m *Manager) sessionPackages(ctx context.Context, sessionID, userID string) ([]plugins.Package, error) {
	env, err := m.sessionOverrideEnv(ctx, userID, sessionID)
	if err != nil {
		return nil, err
	}
	bundle, err := m.kernel.ResolveSession(ctx, userID, sessionID, env)
	if err != nil {
		return nil, err
	}
	return bundle.Packages(), nil
}

// hostExecTarget 是 Cursor 会话运行期间 autoai-host 工具的执行面：会话占用的工作空间、Agent 所见 CWD 与会话环境。
type hostExecTarget struct {
	desk desktop.Desktop
	cwd  string
	env  map[string]string
}

// bindHostExec 在 Cursor 进程启动时登记会话执行面，供 autoai-host 的 Computer*/OpenUrl 等工具操控同一工作空间。
func (m *Manager) bindHostExec(sessionID string, target hostExecTarget) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hostExec == nil {
		m.hostExec = map[string]hostExecTarget{}
	}
	m.hostExec[sessionID] = target
}

// unbindHostExec 在 Cursor 进程退出、归还工作空间时撤销登记；仅当登记的仍是同一工作空间时删除，避免误删新进程的登记。
func (m *Manager) unbindHostExec(sessionID string, desk desktop.Desktop) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, ok := m.hostExec[sessionID]; ok && cur.desk == desk {
		delete(m.hostExec, sessionID)
	}
}

// assistantSessionForForm 长任务返回本尊 sessionId。本尊未附着时用 headless 挂上，decide.add 才能投递。
func (m *Manager) assistantSessionForForm(ctx context.Context, userID, sessionID string) string {
	sessionID = NormalizeSessionID(sessionID)
	if m == nil || m.store == nil || !m.sessionIsLongTask(userID, sessionID) {
		return sessionID
	}
	botID, err := m.store.SessionBotID(ctx, userID, sessionID)
	if err != nil || strings.TrimSpace(botID) == "" {
		return sessionID
	}
	bot, err := m.store.GetBot(ctx, userID, strings.TrimSpace(botID))
	if err != nil {
		return sessionID
	}
	assistant := NormalizeSessionID(bot.SessionID)
	if assistant == "" || assistant == sessionID {
		return sessionID
	}
	if _, ok := m.sessionInfo(assistant); ok {
		return assistant
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, err := m.AttachSession(ctx, app.SessionAttachRequest{
		UserID: userID, SessionID: assistant, Mode: app.SessionAttachHeadless,
	}); err != nil {
		slog.Warn("form delivery attach", "sessionId", sessionID, "assistant", assistant, "err", err)
		return sessionID
	}
	return assistant
}

// hostToolContext 组装 autoai-host 工具的执行上下文：
// AgentLoop 会话直接复用会话内置工具的上下文；Cursor 会话用启动时登记的执行面。
// 绑定页签的插件工具调用统一经 Manager 推给该会话的页面。
func (m *Manager) hostToolContext(ctx context.Context, sessionID string, sess app.SessionAttachResult) (*tools.Context, error) {
	emit := func(ev tools.PluginCallEvent) { m.pushPluginCall(sessionID, sess.UserID, ev) }
	reply := func(data map[string]any) {
		assistant := ""
		longTask := false
		if strings.EqualFold(strings.TrimSpace(stringValue(data["kind"], "")), tools.ReplyKindForm) {
			assistant = m.assistantSessionForForm(ctx, sess.UserID, sessionID)
			longTask = assistant != sessionID
		}
		m.pushChannelReply(formReplySession(sessionID, assistant, longTask, data), sess.UserID, data)
	}
	emitEvent := func(callCtx context.Context, event string, payload map[string]any, mode string) (tools.EventOutcome, error) {
		assistant := ""
		longTask := false
		if strings.TrimSpace(event) == "decide.add" {
			assistant = m.assistantSessionForForm(callCtx, sess.UserID, sessionID)
			longTask = assistant != sessionID
		}
		target := formEventSession(sessionID, assistant, event, longTask)
		return m.toolEventEmitter(target)(callCtx, event, payload, mode)
	}
	ops := m.sessionOps(sessionID)
	deskOps := m.desktopOps()
	if be := m.backendForSession(sessionID); be != nil && be.Alive() {
		if tc, ok := be.HostToolContext(emit); ok {
			tc.EmitEvent = emitEvent
			tc.EmitChannelReply = reply
			tc.SessionOps = ops
			tc.DesktopOps = deskOps
			return tc, nil
		}
	}
	pkgs, err := m.sessionPackages(ctx, sessionID, sess.UserID)
	if err != nil {
		return nil, err
	}
	tc := &tools.Context{
		SessionID:        sessionID,
		UserID:           sess.UserID,
		EnabledPlugins:   pkgs,
		PluginAction:     m.runPluginAction,
		EmitPluginCall:   emit,
		EmitChannelReply: reply,
		EmitEvent:        emitEvent,
		SessionOps:       ops,
		DesktopOps:       deskOps,
	}
	m.mu.RLock()
	target, ok := m.hostExec[sessionID]
	m.mu.RUnlock()
	if ok {
		tc.Desktop = target.desk
		tc.CWD = target.cwd
		tc.Env = target.env
		return tc, nil
	}
	if env, err := m.sessionOverrideEnv(ctx, sess.UserID, sessionID); err == nil {
		tc.Env = env
	}
	return tc, nil
}
