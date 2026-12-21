package runner

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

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
			return events, errors.New(softCancelExitMessage(p.ExitError()))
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

// softCancelExitMessage 统一软取消超时后的终止文案；有退出原因时附在括号里，
// 让用户能区分「被信号杀掉」和「无声退出」。
func softCancelExitMessage(err error) string {
	exitMsg := ""
	if err != nil {
		exitMsg = strings.TrimSpace(err.Error())
	}
	if exitMsg != "" {
		return fmt.Sprintf("prompt 已取消，runner 已终止（%s）", exitMsg)
	}
	return "prompt 已取消，runner 已终止"
}
