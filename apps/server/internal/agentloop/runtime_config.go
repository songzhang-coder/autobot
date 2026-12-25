package agentloop

import (
	"strings"

	"autoai/agent/internal/agentloop/llm"
	"autoai/agent/internal/agentloop/mcp"
	"autoai/agent/internal/agentloop/plugins"
	"autoai/agent/internal/agentloop/tools"
	"autoai/agent/internal/kernel"
)

// runtimeConfig 是会话当前生效的运行时配置。发布后只读：轮次、Host 动作与重载各自 Load 一份使用，
// 变更经 Session.updateConfig 复制、修改、重建提示词后整份替换。
type runtimeConfig struct {
	// spec 本轮运行时输入；env 是其 Env 在会话终端上的投影。
	spec           kernel.RuntimeSpec
	env            map[string]string
	model          string
	streamer       llm.Streamer
	enabledPlugins []plugins.Package
	skillNames     []string
	tools          []tools.Tool
	// hostMCP 平台 autoai-host MCP 连接配置（网关回环地址 + runner 凭据），在改写 guest 地址之前取自会话 env。
	hostMCP mcp.ServerConfig
	// gatewayOrigin 网关回环 origin：本进程连接插件 .mcp.json 里引用 ${AUTOAI_HTTP_ORIGIN} 的平台 MCP 时使用
	// （会话 env 里的同名变量已改写为 guest 内可达的地址）。
	gatewayOrigin string
	cwd           string
	// wsFacts 工作目录的 git 概览与 AGENTS.md，随工作目录变更刷新，系统提示词重建时复用。
	wsFacts workspaceFacts
	// memory 助手级 MEMORY.md，按 AUTOAI_MEMORY 读取，换仓仍保留。
	memory       MemoryDoc
	systemPrompt string
}

func (c *runtimeConfig) clone() *runtimeConfig {
	cp := *c
	cp.env = cloneEnv(c.env)
	cp.tools = append([]tools.Tool(nil), c.tools...)
	cp.skillNames = append([]string(nil), c.skillNames...)
	return &cp
}

var emptyRuntimeConfig = &runtimeConfig{}

// config 返回当前配置快照；调用方只读。
func (s *Session) config() *runtimeConfig {
	if c := s.cfg.Load(); c != nil {
		return c
	}
	return emptyRuntimeConfig
}

// updateConfig 串行地复制当前配置、交给 fn 修改、重建系统提示词后发布。
func (s *Session) updateConfig(fn func(c *runtimeConfig) error) error {
	s.cfgMu.Lock()
	defer s.cfgMu.Unlock()
	cur := s.cfg.Load()
	next := &runtimeConfig{}
	if cur != nil {
		next = cur.clone()
	}
	if err := fn(next); err != nil {
		return err
	}
	next.systemPrompt = buildSystemPrompt(next.spec.SessionContext(), next.cwd, next.wsFacts, next.memory, next.tools, next.env, next.spec.Skills, s.terminalsForPrompt())
	s.cfg.Store(next)
	return nil
}

// terminalsForPrompt 取本用户工作环境列表写入系统提示；失败或未注入时返回 nil。
func (s *Session) terminalsForPrompt() []tools.TerminalInfo {
	if s == nil || s.desktopOps.ListTerminals == nil {
		return nil
	}
	userID := strings.TrimSpace(s.userID)
	if userID == "" {
		return nil
	}
	botID := ""
	if cfg := s.config(); cfg != nil && cfg.env != nil {
		botID = kernel.BotIDFromMemoryPath(cfg.env[kernel.KeyMemory])
	}
	list, err := s.desktopOps.ListTerminals(userID, botID)
	if err != nil {
		return nil
	}
	return list
}

func (c *runtimeConfig) skillRefs() []tools.SkillRef {
	out := make([]tools.SkillRef, 0, len(c.spec.Skills))
	for _, sk := range c.spec.Skills {
		out = append(out, tools.SkillRef{Name: sk.Name, Dir: sk.Dir, Path: sk.Path})
	}
	return out
}

func (c *runtimeConfig) llmTools() []llm.ToolSpec {
	list := c.tools
	out := make([]llm.ToolSpec, 0, len(list))
	for _, t := range list {
		out = append(out, llm.ToolSpec{
			Name:        t.Name(),
			Description: t.Description(),
			InputSchema: tools.WithReasonProp(t.InputSchema()),
		})
	}
	return out
}

// pluginMCPEnv 本进程连接插件 MCP 时展开 ${VAR} 的环境：会话环境，平台 origin 用网关回环地址。
func (c *runtimeConfig) pluginMCPEnv() map[string]string {
	env := cloneEnv(c.env)
	env["AUTOAI_HTTP_ORIGIN"] = c.gatewayOrigin
	return env
}
