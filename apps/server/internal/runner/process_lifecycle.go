package runner

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
)

// SetOnExit 注册 runner 意外退出回调；Close 意图关闭时不会触发。
func (p *Process) SetOnExit(fn func(err error)) {
	if p == nil {
		return
	}
	p.exitMu.Lock()
	defer p.exitMu.Unlock()
	p.onExit = fn
}

// markClosing 标记为意图关闭，后续 Wait/OnExit 不再当作意外断开。
func (p *Process) markClosing() {
	if p == nil {
		return
	}
	p.exitMu.Lock()
	p.closing = true
	p.exitMu.Unlock()
}

// IsClosing 判断当前是否处于意图关闭流程。
func (p *Process) IsClosing() bool {
	if p == nil {
		return false
	}
	p.exitMu.RLock()
	defer p.exitMu.RUnlock()
	return p.closing
}

// SetLogContext 为 runner 子进程启用持久化 stderr/退出日志（{agentsRoot}/debug/runner/<sessionId>.log）。
func (p *Process) SetLogContext(sessionID, userID, agentsRoot string) {
	if p == nil {
		return
	}
	p.sessionID = strings.TrimSpace(sessionID)
	p.userID = strings.TrimSpace(userID)
	p.log = openRunnerLog(agentsRoot, p.sessionID)
	if p.log == nil {
		return
	}
	cmdline := ""
	if p.proc != nil {
		cmdline = p.proc.Cmdline()
	}
	p.log.write("runner", fmt.Sprintf("started session=%s user=%s kind=%s proc=%s cmd=%s", p.sessionID, p.userID, p.Kind(), p.processID(), cmdline))
}

// IsAlive 判断受管 runner 子进程是否仍可作为会话桥接目标。
func (p *Process) IsAlive() bool {
	if p == nil || p.proc == nil {
		return false
	}
	p.exitMu.RLock()
	defer p.exitMu.RUnlock()
	return !p.exited
}

// ExitError 返回 runner 子进程退出原因，供上层把死进程从 session 表清理掉。
func (p *Process) ExitError() error {
	if p == nil {
		return errors.New("runner process is nil")
	}
	p.exitMu.RLock()
	defer p.exitMu.RUnlock()
	return p.exitErr
}

// killProcess 结束无响应 runner，释放 stdout 读取阻塞，下一次会话消息会新建子进程。
func (p *Process) killProcess(reason string) {
	proc := p.processID()
	slog.Warn("runner killProcess",
		"sessionId", p.sessionID,
		"userId", p.userID,
		"kind", string(p.Kind()),
		"proc", proc,
		"reason", reason,
	)
	if p.log != nil {
		p.log.write("kill", fmt.Sprintf("reason=%s proc=%s kind=%s", reason, proc, p.Kind()))
	}
	p.exitMu.Lock()
	p.promptCancel = true
	p.exitMu.Unlock()
	if p.proc != nil {
		_ = p.proc.Kill()
	}
}

// Close 优雅关闭 runner 进程，超时后强制结束。
func (p *Process) Close() error {
	proc := p.processID()
	slog.Warn("runner Close begin",
		"sessionId", p.sessionID,
		"userId", p.userID,
		"kind", string(p.Kind()),
		"proc", proc,
		"acpSessionId", p.acpSessionID,
	)
	if p.log != nil {
		p.log.write("close", fmt.Sprintf("begin proc=%s kind=%s acpSessionId=%s", proc, p.Kind(), p.acpSessionID))
	}
	p.markClosing()
	p.cursor.CancelPendingAsks(p)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = p.writeFrame(map[string]any{"jsonrpc": "2.0", "id": uuid.NewString(), "method": "session/close", "params": map[string]any{"sessionId": p.acpSessionID}})
	select {
	case <-p.done:
		slog.Warn("runner Close done",
			"sessionId", p.sessionID,
			"userId", p.userID,
			"kind", string(p.Kind()),
			"proc", proc,
			"forceKill", false,
			"exit", formatProcessExit(p.ExitError()),
		)
		if p.log != nil {
			p.log.write("close", "done forceKill=false exit="+formatProcessExit(p.ExitError()))
		}
		return p.ExitError()
	case <-ctx.Done():
		slog.Warn("runner Close force Kill after timeout",
			"sessionId", p.sessionID,
			"userId", p.userID,
			"kind", string(p.Kind()),
			"proc", proc,
			"reason", "session_close_timeout",
		)
		if p.log != nil {
			p.log.write("close", fmt.Sprintf("forceKill proc=%s reason=session_close_timeout", proc))
		}
		if p.proc != nil {
			_ = p.proc.Kill()
		}
		select {
		case <-p.done:
		case <-time.After(200 * time.Millisecond):
		}
		return p.ExitError()
	}
}

// processID 受管进程编号，供日志关联。
func (p *Process) processID() string {
	if p == nil || p.proc == nil {
		return ""
	}
	return p.proc.ID()
}
