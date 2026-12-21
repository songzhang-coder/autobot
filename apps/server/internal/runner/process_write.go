package runner

import (
	"encoding/json"
	"fmt"
)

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
