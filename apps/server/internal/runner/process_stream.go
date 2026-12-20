package runner

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// 本文件只负责 runner 子进程 stdout 帧的解析、stderr 透传与读取失败归类。
// 拆分自 process.go（P57-B）：进程生命周期仍在 process.go，这里保持导出签名不变。

// consumeACPFrame 处理一行 ACP stdout。done=true 表示已收到当前结算 id 的最终 response。
func (p *Process) consumeACPFrame(
	line []byte,
	id any,
	onEvent func(Event) error,
	events []Event,
) (done bool, out []Event, err error) {
	out = events
	var msg map[string]any
	if err := json.Unmarshal(line, &msg); err != nil {
		return false, out, nil
	}
	if method, ok := msg["method"].(string); ok {
		params, ok := msg["params"].(map[string]any)
		if !ok {
			params = map[string]any{}
		}
		switch method {
		case "session/update":
			event := Event{Type: "acp.update", Data: params}
			out = append(out, event)
			if onEvent != nil {
				if err := onEvent(event); err != nil {
					return false, out, err
				}
			}
			return false, out, nil
		default:
			// permission / cursor 扩展方法。
			more, err := p.cursor.HandleAgentMethod(p, method, msg, params, onEvent)
			out = append(out, more...)
			return false, out, err
		}
	}
	if msgID, ok := msg["id"]; ok {
		if !sameJSONID(msgID, p.settlePromptID(id)) {
			return false, out, nil
		}
		if errObj, ok := msg["error"].(map[string]any); ok {
			message := acpErrorMessage(errObj)
			event := Event{Type: "runner.error", Error: message, Data: map[string]any{}}
			out = append(out, event)
			if onEvent != nil {
				if err := onEvent(event); err != nil {
					return false, out, err
				}
			}
			return true, out, errors.New(message)
		} else if result, ok := msg["result"].(map[string]any); ok {
			event := Event{Type: "acp.response", Data: result}
			out = append(out, event)
			if onEvent != nil {
				if err := onEvent(event); err != nil {
					return false, out, err
				}
			}
			if acpStopReasonIsError(result) {
				return true, out, errors.New("stopReason: error")
			}
		}
		out = append(out, Event{Type: "runner.done", Data: map[string]any{}})
		return true, out, nil
	}
	return false, out, nil
}

// scanNext 在独立 goroutine 中读取一行，保证 context 超时能打断等待响应的主循环。
func (p *Process) scanNext(out chan<- scanResult) {
	if !p.out.Scan() {
		if err := p.out.Err(); err != nil {
			out <- scanResult{err: err}
			return
		}
		out <- scanResult{err: io.EOF}
		return
	}
	out <- scanResult{line: append([]byte(nil), p.out.Bytes()...)}
}

func (p *Process) runnerFailureError(readErr error) error {
	p.exitMu.RLock()
	exited := p.exited
	exitErr := p.exitErr
	p.exitMu.RUnlock()

	var err error
	switch {
	case readErr != nil:
		err = normalizeRunnerReadError(readErr, exited, exitErr)
	case exited:
		err = formatRunnerExitError(exitErr)
	default:
		err = errors.New("session runner 已异常退出")
	}
	if p.log != nil {
		detail := err.Error()
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			detail = fmt.Sprintf("%s (read: %v)", detail, readErr)
		}
		p.log.write("failure", detail)
	}
	return err
}

func (p *Process) readStderr(reader io.Reader) {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 16*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r\n")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if p.log != nil {
			p.log.write("stderr", line)
		}
		_, _ = io.WriteString(os.Stderr, line+"\n")
	}
	if err := scanner.Err(); err != nil && p.log != nil {
		p.log.write("stderr", fmt.Sprintf("read error: %v", err))
	}
}

// acpStopReasonIsError 判定 ACP response 的 stopReason 是否表示本轮失败。
func acpStopReasonIsError(result map[string]any) bool {
	if result == nil {
		return false
	}
	stop, _ := result["stopReason"].(string)
	return strings.EqualFold(strings.TrimSpace(stop), "error")
}

// acpErrorMessage 取 ACP error 帧里的可读消息；缺失或空白时给统一兜底文案。
func acpErrorMessage(errObj map[string]any) string {
	message, _ := errObj["message"].(string)
	if strings.TrimSpace(message) == "" {
		return "runner returned ACP error"
	}
	return message
}
