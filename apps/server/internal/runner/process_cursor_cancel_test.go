package runner

import (
	"errors"
	"strings"
	"testing"
)

// P77-B：Cursor 软取消的收口文案与 prompt id 结算原先埋在 626 行的 process.go 里，
// 超时时「带原因的终止」和「无原因的终止」两条分支没有测试。拆出 process_cursor_cancel.go
// 后把这两段纯逻辑固定下来，避免以后改超时逻辑时把用户文案改坏。
func TestSoftCancelExitMessage(t *testing.T) {
	if got := softCancelExitMessage(nil); got != "prompt 已取消，runner 已终止" {
		t.Fatalf("nil error = %q", got)
	}
	if got := softCancelExitMessage(errors.New("  ")); got != "prompt 已取消，runner 已终止" {
		t.Fatalf("blank error = %q", got)
	}
	got := softCancelExitMessage(errors.New("signal: killed"))
	if !strings.Contains(got, "prompt 已取消，runner 已终止") || !strings.Contains(got, "signal: killed") {
		t.Fatalf("error text = %q", got)
	}
}

func TestSettlePromptIDPrefersInflightAndFallsBack(t *testing.T) {
	p := &Process{}
	p.setPromptID("req-1")
	if got := p.settlePromptID("fallback"); got != "req-1" {
		t.Fatalf("inflight prompt id = %v, want req-1", got)
	}
	p.setPromptID(nil)
	if got := p.settlePromptID("fallback"); got != "fallback" {
		t.Fatalf("settled prompt id = %v, want fallback", got)
	}
	var nilProc *Process
	if got := nilProc.settlePromptID("fallback"); got != "fallback" {
		t.Fatalf("nil process = %v, want fallback", got)
	}
}
