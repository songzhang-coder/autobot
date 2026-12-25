package agentloop

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"autoai/agent/internal/agentloop/llm"
	"autoai/agent/internal/agentloop/mcp"
	"autoai/agent/internal/agentloop/tools"
	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/sessionenv"
	"autoai/agent/internal/desktop"
	"autoai/agent/internal/kernel"
	"autoai/agent/internal/runner"
)

// MergeRuntimeEnv 把会话环境的增量写进已生效的运行时，并重建系统提示。
// 不解析插件、不重连 MCP、不更换模型连接。
func (s *Session) MergeRuntimeEnv(patch map[string]string) error {
	if s == nil || !s.Alive() || len(patch) == 0 {
		return nil
	}
	return s.updateConfig(func(c *runtimeConfig) error {
		if c.spec.Env == nil {
			c.spec.Env = map[string]string{}
		}
		applyRuntimeEnvPatch(c.spec.Env, patch)
		env, err := desktop.GuestRuntimeEnv(c.spec.Env, s.desktop)
		if err != nil {
			return err
		}
		c.env = env
		return nil
	})
}

// ApplyRuntimeSnapshot 用一份新的运行时输入替换会话环境、提示词、技能、模型与 MCP（暖会话不重建进程）。
func (s *Session) ApplyRuntimeSnapshot(ctx context.Context, snap runner.RuntimeConfigSnapshot) error {
	if !s.Alive() {
		return nil
	}
	err := s.updateConfig(func(c *runtimeConfig) error {
		if err := s.applySpec(c, snap.Spec); err != nil {
			return err
		}
		if wt := sessionenv.WorkDir(c.env); wt != "" {
			if abs, ok := sessionenv.ResolveCWD(wt, s.operDir); ok {
				s.setGuestCWD(c, abs)
			} else {
				slog.Warn("agentloop reload invalid CWD", "sessionId", s.sessionID, "cwd", wt)
			}
		}
		s.refreshWorkspaceFacts(c)
		s.refreshBotMemory(c)
		return nil
	})
	if err != nil {
		return err
	}
	host := &mcp.Host{}
	s.mu.Lock()
	oldHost := s.mcpHost
	s.mcpHost = host
	s.mu.Unlock()
	if oldHost != nil {
		oldHost.Close()
	}
	if err := s.bootMCP(ctx, host); err != nil {
		return fmt.Errorf("agentloop mcp reload: %w", err)
	}
	return nil
}

// applySpec 把运行时输入投影到配置 c：进程环境换成会话终端上的路径与地址，模型凭据只进 LLM 配置。
func (s *Session) applySpec(c *runtimeConfig, spec kernel.RuntimeSpec) error {
	env, err := desktop.GuestRuntimeEnv(spec.Env, s.desktop)
	if err != nil {
		return err
	}
	c.streamer = s.injected
	if c.streamer == nil {
		st, err := llm.NewStreamer(llmConfig(spec.Model))
		if err != nil {
			return err
		}
		c.streamer = st
	}
	c.spec = spec
	c.env = env
	c.model = spec.Model.Name
	// 本机 host MCP 走回环；终端回调仍用 env 里的 AUTOAI_HTTP_ORIGIN（安装配置）。
	loopOrigin := strings.TrimSpace(spec.Env["AUTOAI_LOOPBACK_HTTP_ORIGIN"])
	if loopOrigin == "" {
		loopOrigin = strings.TrimSpace(spec.Env["AUTOAI_HTTP_ORIGIN"])
	}
	hostEnv := cloneEnv(spec.Env)
	if loopOrigin != "" {
		hostEnv["AUTOAI_HTTP_ORIGIN"] = loopOrigin
	}
	c.hostMCP = app.HostMCPServer(hostEnv)
	c.gatewayOrigin = loopOrigin
	c.enabledPlugins = spec.Bundle.Packages()
	c.skillNames = runtimeSpecSkillNames(spec.Skills)
	if s.schedulerBot {
		c.spec.MCP = filterSchedulerBotMCP(c.spec.MCP)
		c.tools = append(tools.BotTools(), schedulerDesktopTools(s.desktop)...)
	} else {
		c.tools = tools.DefaultTools()
	}
	return nil
}

// schedulerDesktopTools 本尊在绑定桌面上操作画面。设备上报 rc2 时挂 Computer*，上报 cdp 时挂 OpenUrl 与 Browser*。
func schedulerDesktopTools(desk desktop.Desktop) []tools.Tool {
	var caps []string
	if desk != nil {
		caps = desk.Capabilities()
	}
	return tools.FilterRemoteByCaps(tools.RemoteTools(), caps)
}

// loadSkill 经会话工作空间读取技能。
func (s *Session) loadSkill(ctx context.Context, name string) (tools.LoadedSkill, error) {
	return tools.LoadSkill(ctx, s.desktop, s.config().skillRefs(), name)
}

// setGuestCWD 把路径写成工作区相对路径（与 Desktop 契约一致）。
func (s *Session) setGuestCWD(c *runtimeConfig, hostAbs string) {
	hostAbs = strings.TrimSpace(hostAbs)
	if hostAbs == "" {
		return
	}
	if s.desktop != nil {
		guest, err := desktop.GuestCWDForDesktop(s.desktop, hostAbs)
		if err != nil {
			slog.Warn("agentloop setGuestCWD", "sessionId", s.sessionID, "err", err)
			return
		}
		c.cwd = guest
		return
	}
	if rel, err := desktop.NormalizeWorkspaceRel(hostAbs); err == nil {
		c.cwd = rel
		return
	}
	c.cwd = hostAbs
}

// refreshWorkspaceFacts 工作目录确定或变更后，经工作空间重新探测 git 概览与 AGENTS.md，并把 AGENTS.md 记为已读。
func (s *Session) refreshWorkspaceFacts(c *runtimeConfig) {
	c.wsFacts = collectWorkspaceFacts(s.desktop, c.cwd)
	rememberWorkspaceDocs(s.readFiles, c.wsFacts)
}

// refreshBotMemory 按 AUTOAI_MEMORY 读助手笔记，缺文件则写模板，并标已读。
func (s *Session) refreshBotMemory(c *runtimeConfig) {
	c.memory = collectBotMemory(s.desktop, strings.TrimSpace(c.env[kernel.KeyMemory]))
	rememberBotMemory(s.readFiles, c.memory)
}

// runtimeSpecSkillNames 取运行时输入里的技能名（保持原顺序，永不返回 nil）。
func runtimeSpecSkillNames(skills []kernel.RuntimeSkill) []string {
	names := make([]string, 0, len(skills))
	for _, sk := range skills {
		names = append(names, sk.Name)
	}
	return names
}

// applyRuntimeEnvPatch 把会话环境增量合进 env：跳过模型记录键，空白值表示删除；原地修改。
func applyRuntimeEnvPatch(env map[string]string, patch map[string]string) {
	for key, value := range patch {
		if kernel.ModelRecordKey(key) {
			continue
		}
		if strings.TrimSpace(value) == "" {
			delete(env, key)
			continue
		}
		env[key] = value
	}
}
