package desktop

import (
	"encoding/base64"
	"fmt"
	"strings"
)

func (r *DeviceRegistry) registerPty(p *relayPty) {
	if r == nil || p == nil {
		return
	}
	r.mu.Lock()
	r.ptys[p.id] = p
	r.mu.Unlock()
}

func (r *DeviceRegistry) unregisterPty(id string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	delete(r.ptys, strings.TrimSpace(id))
	r.mu.Unlock()
}

func (r *DeviceRegistry) ptyByID(id string) *relayPty {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ptys[strings.TrimSpace(id)]
}

// HandlePtyOutput 客户端上报的 PTY 输出（base64）。
func (r *DeviceRegistry) HandlePtyOutput(ptyID, b64 string) {
	p := r.ptyByID(ptyID)
	if p == nil {
		return
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil || len(raw) == 0 {
		return
	}
	p.writeOut(raw)
}

// HandlePtyExit 客户端上报 PTY 退出。
func (r *DeviceRegistry) HandlePtyExit(ptyID string) {
	p := r.ptyByID(ptyID)
	if p == nil {
		return
	}
	p.markExit()
}

// HandlePtyOpened 客户端确认 PTY 已起。
func (r *DeviceRegistry) HandlePtyOpened(ptyID string) {
	p := r.ptyByID(ptyID)
	if p == nil {
		return
	}
	p.signalOpened(nil)
}

// ptyOpenErrorMessage 客户端上报的错误说明归一：空说明给可读默认值。
func ptyOpenErrorMessage(message string) string {
	if strings.TrimSpace(message) == "" {
		return "客户端打开 PTY 失败"
	}
	return message
}

// HandlePtyOpenError 客户端开 PTY 失败。
func (r *DeviceRegistry) HandlePtyOpenError(ptyID, message string) {
	p := r.ptyByID(ptyID)
	if p == nil {
		return
	}
	p.signalOpened(fmt.Errorf("%s", ptyOpenErrorMessage(message)))
}
