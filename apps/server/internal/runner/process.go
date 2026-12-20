package runner

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// Request 是主进程投递给 session runner 的 JSON-RPC 风格请求。
type Request struct {
	ID         string          `json:"id"`
	Type       string          `json:"type"`
	SessionID  string          `json:"sessionId"`
	OperDir    string          `json:"operWorkspaceDir,omitempty"`
	AgentsRoot string          `json:"wsAgentsRoot,omitempty"`
	Payload    json.RawMessage `json:"payload"`
}

// Event 是 session runner 返回给主进程的业务事件。
type Event struct {
	RequestID string         `json:"requestId"`
	Type      string         `json:"type"`
	Data      map[string]any `json:"data"`
	Error     string         `json:"error,omitempty"`
}

// ErrProcessGone 表示向 runner 子进程写帧时发现它已经退出（管道已关闭）。
// 首帧写入失败说明这一轮 prompt 根本没送达，上层可以冷启动一个新 runner 重发。
var ErrProcessGone = errors.New("session runner 已异常退出")

// IsProcessGoneError 判断错误是否代表 runner 已不可写。
func IsProcessGoneError(err error) bool {
	return errors.Is(err, ErrProcessGone)
}

// Process 管理单个 session runner 子进程及其 JSON Lines 通道（标准 ACP Client）。
// ACPProc ACP 代理子进程句柄：stdin / stdout 承载 JSON-RPC 帧，stderr 进 runner 日志；进程可能跑在执行目标内。
type ACPProc interface {
	// ID 进程编号，供日志关联。
	ID() string
	// Cmdline 命令行，供日志展示。
	Cmdline() string
	// Dir 进程工作目录（进程所在机器上的绝对路径）。
	Dir() string
	Stdin() io.WriteCloser
	Stdout() io.Reader
	Stderr() io.Reader
	Wait() error
	Kill() error
}

type Process struct {
	proc         ACPProc
	stdin        *bufio.Writer
	out          *bufio.Scanner
	mu           sync.Mutex
	writeMu      sync.Mutex
	done         chan struct{}
	exitMu       sync.RWMutex
	exited       bool
	exitErr      error
	closing      bool // Close/closeRunner 意图关闭时置 true，OnExit 不报意外断开
	promptCancel bool // CallStream 因 ctx 取消主动 Kill 时置 true，由 CallStream 上报原因
	onExit       func(err error)
	initialized  bool
	acpSessionID string
	// acpCwd Cursor 会话目录（工作空间内绝对路径），session/new 与 resume 判定使用。
	acpCwd string
	// writeFile 向工作空间写文件（工作空间内绝对路径）。
	writeFile func(ctx context.Context, path string, data []byte) error
	sessionID string
	userID    string
	log       *runnerLog
	// pendingPermissions: 业务 requestId → ACP JSON-RPC id（标准 permission response）
	pendingPermissions map[string]any
	permMu             sync.Mutex
	// cursor 承接 Cursor ACP 扩展方法、权限与 ask 挂起。
	cursor *cursorDialect
	// mcpServers 每次打开 Cursor 会话时交给 session/new|load|resume 的 ACP mcpServers。
	mcpServers []any
	// mcpFingerprint 当前 MCP 目录指纹；与落盘不一致时跳过 resume，强制 session/new。
	mcpFingerprint string
	// rulesFingerprint 常驻记忆规则指纹；与落盘不一致时跳过 resume，强制 session/new。
	rulesFingerprint string
	// promptID 当前结算的 session/prompt JSON-RPC id；纠正会换成新 id，旧 id 的 response 不收口。
	promptIDMu sync.Mutex
	promptID   any
}

// Kind 返回当前进程对应的执行基座。
func (p *Process) Kind() BackendKind {
	return BackendCursorACP
}

type scanResult struct {
	line []byte
	err  error
}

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

// Call 向原 session runner 发送 ACP 请求，并收集其 session/update 通知。
func (p *Process) Call(ctx context.Context, req Request) ([]Event, error) {
	return p.CallStream(ctx, req, nil)
}

// CallStream 向原 session runner 发送 ACP 请求，并在 stdout 每到达一个业务事件时回调上层。
func (p *Process) CallStream(ctx context.Context, req Request, onEvent func(Event) error) ([]Event, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.initialized {
		initCtx, cancel := context.WithTimeout(ctx, InitializeTimeout())
		err := p.initialize(initCtx, req)
		cancel()
		if err != nil {
			return nil, err
		}
	}
	callCtx, cancel := context.WithTimeout(ctx, PromptTimeout())
	defer cancel()
	id := uuid.NewString()
	sessionID := p.acpSessionID
	if sessionID == "" {
		sessionID = req.SessionID
		p.acpSessionID = sessionID
	}
	turn := TurnRequest{
		SessionID: sessionID,
		Prompt:    promptBlocksFromPayload(req.Payload),
		Meta:      turnMetaFromPayload(req.Payload),
	}
	frame := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "session/prompt",
		"params":  turn,
	}
	p.setPromptID(id)
	defer p.setPromptID(nil)
	if err := p.writeFrame(frame); err != nil {
		return nil, err
	}
	return p.readUntilResponse(callCtx, id, onEvent)
}

func (p *Process) setPromptID(id any) {
	if p == nil {
		return
	}
	p.promptIDMu.Lock()
	p.promptID = id
	p.promptIDMu.Unlock()
}

func (p *Process) currentPromptID() any {
	if p == nil {
		return nil
	}
	p.promptIDMu.Lock()
	defer p.promptIDMu.Unlock()
	return p.promptID
}

// SteerPrompt 在进行中的 session/prompt 上再写一帧纠正，不抢 CallStream 的 p.mu。
func (p *Process) SteerPrompt(text string) error {
	if p == nil || !p.IsAlive() {
		return ErrSteerInactive
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("steer text is required")
	}
	if p.currentPromptID() == nil {
		return ErrSteerInactive
	}
	sessionID := strings.TrimSpace(p.acpSessionID)
	if sessionID == "" {
		sessionID = strings.TrimSpace(p.sessionID)
	}
	if sessionID == "" {
		return ErrSteerInactive
	}
	id := uuid.NewString()
	prev := p.currentPromptID()
	p.setPromptID(id)
	if err := p.writeFrame(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "session/prompt",
		"params": TurnRequest{
			SessionID: sessionID,
			Prompt:    []PromptBlock{{"type": "text", "text": text}},
		},
	}); err != nil {
		p.setPromptID(prev)
		return err
	}
	return nil
}

func (p *Process) initialize(ctx context.Context, req Request) error {
	return p.cursor.Initialize(ctx, p, req)
}

func (p *Process) writeFrame(frame any) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	raw, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	if p.hasExited() {
		return p.goneWriteError(nil)
	}
	if _, err := p.stdin.Write(append(raw, '\n')); err != nil {
		return p.goneWriteError(err)
	}
	if err := p.stdin.Flush(); err != nil {
		return p.goneWriteError(err)
	}
	return nil
}

// hasExited 只依据已落盘的退出状态判断，而不是 IsAlive：
// 测试替身（无 cmd）与「进程尚未 Wait 回来」都仍可写帧，真实断管由 isPipeClosedError 兜住。
func (p *Process) hasExited() bool {
	if p == nil {
		return true
	}
	p.exitMu.RLock()
	defer p.exitMu.RUnlock()
	return p.exited
}

// goneWriteError 把写管道失败归类为 runner 退出（ErrProcessGone），
// 让上层拿到「session runner 已异常退出（...）」而不是 write |1: file already closed 这类底层 I/O 文案。
func (p *Process) goneWriteError(cause error) error {
	p.exitMu.RLock()
	exited := p.exited
	exitErr := p.exitErr
	p.exitMu.RUnlock()
	if !exited && cause != nil && !isPipeClosedError(cause) {
		return cause
	}
	detail := runnerDisconnectedError(exited, exitErr)
	if p.log != nil {
		p.log.write("failure", fmt.Sprintf("write: %v → %v", cause, detail))
	}
	return fmt.Errorf("%w（%v）", ErrProcessGone, detail)
}

// Notify 向 Agent 发送 JSON-RPC 通知（无 id）。
func (p *Process) Notify(method string, params map[string]any) error {
	if params == nil {
		params = map[string]any{}
	}
	if p.acpSessionID != "" {
		if _, ok := params["sessionId"]; !ok {
			params["sessionId"] = p.acpSessionID
		}
	}
	return p.writeFrame(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

// SendPermissionResponse 将前端权限决策回传 Agent。
func (p *Process) SendPermissionResponse(params map[string]any) error {
	return p.cursor.SendPermissionResponse(p, params)
}

// ReplayPendingPermissions 重放仍挂起的 ask/plan permission.request。
func (p *Process) ReplayPendingPermissions(onEvent func(Event) error) {
	if p == nil {
		return
	}
	p.cursor.ReplayPendingPermissions(onEvent)
}

// writeCursorSetModeFireAndForget 只写 session/set_mode，不等待响应。
// 业务逻辑：CallStream 占用 stdout 读循环时不能 readUntilResponse；响应帧会被
// consumeACPFrame 因 id 不匹配而忽略，从而可在 create_plan 批准前先切到 agent。
func (p *Process) writeCursorSetModeFireAndForget(modeID string) error {
	if p == nil {
		return errors.New("nil process")
	}
	modeID = normalizeCursorModeID(modeID)
	if modeID == "" {
		modeID = "agent"
	}
	if strings.TrimSpace(p.acpSessionID) == "" {
		return fmt.Errorf("cursor set_mode: empty sessionId")
	}
	return p.writeFrame(map[string]any{
		"jsonrpc": "2.0",
		"id":      uuid.NewString(),
		"method":  "session/set_mode",
		"params": map[string]any{
			"sessionId": p.acpSessionID,
			"modeId":    modeID,
		},
	})
}

// SetSessionMode 切换会话模式：写 session/set_mode 帧，不等待应答。
// 业务逻辑：不抢 p.mu。CallStream 持 p.mu 时 onEvent→applySessionMode 若再 Lock 会死锁；
// 响应帧由读循环忽略未匹配 id，权威模式以 session_overrides.WS_AGENT_MODE 为准。
func (p *Process) SetSessionMode(ctx context.Context, modeID string) error {
	_ = ctx
	if p == nil {
		return errors.New("nil process")
	}
	if p.Kind() != BackendCursorACP {
		return nil
	}
	if !p.IsAlive() {
		return errors.New("cursor runner not alive")
	}
	return p.writeCursorSetModeFireAndForget(modeID)
}

func (p *Process) rememberPermissionRequest(businessRequestID string, acpID any) {
	businessRequestID = strings.TrimSpace(businessRequestID)
	if businessRequestID == "" || acpID == nil {
		return
	}
	p.permMu.Lock()
	defer p.permMu.Unlock()
	if p.pendingPermissions == nil {
		p.pendingPermissions = map[string]any{}
	}
	p.pendingPermissions[businessRequestID] = acpID
}

func (p *Process) forgetPermissionRequest(businessRequestID string) {
	businessRequestID = strings.TrimSpace(businessRequestID)
	if businessRequestID == "" {
		return
	}
	p.permMu.Lock()
	defer p.permMu.Unlock()
	delete(p.pendingPermissions, businessRequestID)
}

func (p *Process) readUntilResponse(ctx context.Context, id any, onEvent func(Event) error) ([]Event, error) {
	events := []Event{}
	scanCh := make(chan scanResult, 1)
	for {
		go p.scanNext(scanCh)
		select {
		case <-p.done:
			return events, p.runnerFailureError(nil)
		case <-ctx.Done():
			// 软取消：保留进程与 acpSessionId，避免再发消息 session/new 串台。
			if errors.Is(ctx.Err(), context.Canceled) {
				return p.waitCursorSoftCancel(scanCh, id, onEvent, events)
			}
			killReason := "prompt_ctx_canceled"
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				killReason = "prompt_timeout"
			}
			p.killProcess(killReason)
			// 等 Wait 落盘，优先带出真实 exit（如 signal: killed），再回写可读超时文案。
			select {
			case <-p.done:
			case <-time.After(200 * time.Millisecond):
			}
			exitMsg := ""
			if err := p.ExitError(); err != nil {
				exitMsg = strings.TrimSpace(err.Error())
			}
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				if exitMsg != "" {
					return events, fmt.Errorf("prompt 超时，runner 已终止（%s）", exitMsg)
				}
				return events, errors.New("prompt 超时，runner 已终止")
			}
			if exitMsg != "" {
				return events, fmt.Errorf("prompt 已取消，runner 已终止（%s）", exitMsg)
			}
			return events, errors.New("prompt 已取消，runner 已终止")
		case result := <-scanCh:
			if result.err != nil {
				// stdout 先关时短暂等待 Wait，避免「连接意外断开」掩盖 signal: killed。
				select {
				case <-p.done:
				case <-time.After(100 * time.Millisecond):
				}
				return events, p.runnerFailureError(result.err)
			}
			done, nextEvents, err := p.consumeACPFrame(result.line, id, onEvent, events)
			events = nextEvents
			if err != nil {
				return events, err
			}
			if done {
				return events, nil
			}
		}
	}
}

// cursorSoftCancelWait 用户中断后等待 Cursor 返回 stopReason 的最长时间；超时再 Kill。
const cursorSoftCancelWait = 20 * time.Second

// waitCursorSoftCancel 在 Cursor ACP 上等待 session/cancel 收口，成功则保留进程（可继续 prompt）。
// scanCh 上已有一次 in-flight scanNext，本函数负责消费并在需要时继续扫描。
func (p *Process) waitCursorSoftCancel(
	scanCh chan scanResult,
	id any,
	onEvent func(Event) error,
	events []Event,
) ([]Event, error) {
	// 软取消前先收口挂起的 ask_question，避免进程保活后 Cursor 仍等答案。
	p.cursor.CancelPendingAsks(p)
	if strings.TrimSpace(p.acpSessionID) != "" {
		_ = p.writeFrame(map[string]any{
			"jsonrpc": "2.0",
			"method":  "session/cancel",
			"params":  map[string]any{"sessionId": p.acpSessionID},
		})
	}
	timer := time.NewTimer(cursorSoftCancelWait)
	defer timer.Stop()
	for {
		select {
		case <-p.done:
			return events, p.runnerFailureError(nil)
		case <-timer.C:
			p.killProcess("cursor_soft_cancel_timeout")
			select {
			case <-p.done:
			case <-time.After(200 * time.Millisecond):
			}
			exitMsg := ""
			if err := p.ExitError(); err != nil {
				exitMsg = strings.TrimSpace(err.Error())
			}
			if exitMsg != "" {
				return events, fmt.Errorf("prompt 已取消，runner 已终止（%s）", exitMsg)
			}
			return events, errors.New("prompt 已取消，runner 已终止")
		case result := <-scanCh:
			if result.err != nil {
				select {
				case <-p.done:
				case <-time.After(100 * time.Millisecond):
				}
				return events, p.runnerFailureError(result.err)
			}
			done, nextEvents, err := p.consumeACPFrame(result.line, id, onEvent, events)
			events = nextEvents
			if err != nil {
				return events, err
			}
			if done {
				// 软取消成功：进程仍在，CallStream 正常返回，上层勿 closeRunner。
				return events, nil
			}
			go p.scanNext(scanCh)
		}
	}
}

func (p *Process) settlePromptID(fallback any) any {
	if cur := p.currentPromptID(); cur != nil {
		return cur
	}
	return fallback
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
