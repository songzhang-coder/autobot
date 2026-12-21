package desktop

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

// P73-B：PTY 中继与远控/语音挂接从 devices.go 拆到独立文件后补的回归测试。
// 这些处理函数过去没有直接测试，只在端到端里间接触发。

func TestPtyOpenErrorMessageDefault(t *testing.T) {
	// 客户端上报空错误时，网关要给出可读原因，不能把空串透传给「打开失败」提示。
	if got := ptyOpenErrorMessage("   "); got != "客户端打开 PTY 失败" {
		t.Fatalf("blank message => %q", got)
	}
	if got := ptyOpenErrorMessage("权限不足"); got != "权限不足" {
		t.Fatalf("message => %q", got)
	}
}

func TestPtyRegistryRegisterLookupUnregister(t *testing.T) {
	reg := NewDeviceRegistry()
	p := newRelayPty("pty-1", "device-1", reg, nil)
	reg.registerPty(p)
	if got := reg.ptyByID(" pty-1 "); got != p {
		t.Fatalf("ptyByID = %v", got)
	}
	reg.unregisterPty("pty-1")
	if got := reg.ptyByID("pty-1"); got != nil {
		t.Fatalf("after unregister ptyByID = %v", got)
	}
}

func TestHandlePtyOutputDecodesAndIgnoresBadBase64(t *testing.T) {
	reg := NewDeviceRegistry()
	p := newRelayPty("pty-2", "device-2", reg, nil)
	reg.registerPty(p)
	defer reg.unregisterPty("pty-2")

	reg.HandlePtyOutput("pty-2", "!!!not-base64!!!") // 不应 panic，也不应写入
	done := make(chan []byte, 1)
	go func() {
		buf := make([]byte, 5)
		n, _ := p.Read(buf)
		done <- buf[:n]
	}()
	reg.HandlePtyOutput("pty-2", base64.StdEncoding.EncodeToString([]byte("hello")))
	got := <-done
	if !bytes.Equal(got, []byte("hello")) {
		t.Fatalf("pty output = %q", got)
	}
}

func TestHandlePtyOpenAndExitSignals(t *testing.T) {
	reg := NewDeviceRegistry()
	p := newRelayPty("pty-3", "device-3", reg, nil)
	reg.registerPty(p)

	reg.HandlePtyOpened("pty-3")
	if err := p.waitOpened(50 * time.Millisecond); err != nil {
		t.Fatalf("waitOpened = %v", err)
	}
	reg.HandlePtyExit("pty-3")
	select {
	case <-p.exitCh:
	case <-time.After(200 * time.Millisecond):
		t.Fatalf("exit not signaled")
	}
	// forceClose 会自己注销；这里的断言防止拆分后丢掉注销路径。
	if got := reg.ptyByID("pty-3"); got != nil {
		t.Fatalf("pty still registered after exit")
	}
}

func TestHandlePtyOpenErrorCarriesMessage(t *testing.T) {
	reg := NewDeviceRegistry()
	p := newRelayPty("pty-4", "device-4", reg, nil)
	reg.registerPty(p)
	defer reg.unregisterPty("pty-4")

	reg.HandlePtyOpenError("pty-4", "")
	err := p.waitOpened(50 * time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "客户端打开 PTY 失败") {
		t.Fatalf("open error = %v", err)
	}
}
