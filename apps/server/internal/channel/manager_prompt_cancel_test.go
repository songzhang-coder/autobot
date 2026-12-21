package channel

import (
	"context"
	"testing"
)

// P72-B：prompt 取消登记拆分到 manager_prompt_cancel.go 后，行为保持：
// 空/空白 sessionId 不登记；取消函数可被 cancelActivePrompt 触发；注销后不再触发。
func TestManagerPromptCancelLifecycle(t *testing.T) {
	m := &Manager{promptCancels: map[string]context.CancelFunc{}}
	m.registerPromptCancel("", func() {})
	m.registerPromptCancel("   ", nil)
	if len(m.promptCancels) != 0 {
		t.Fatalf("blank session id must not register cancel, got %d", len(m.promptCancels))
	}

	called := 0
	ctx, cancel := context.WithCancel(context.Background())
	m.promptCancels["sess-1"] = func() {
		called++
		cancel()
	}
	m.cancelActivePrompt("", "blank")
	if called != 0 {
		t.Fatalf("blank session id must not cancel, called=%d", called)
	}
	m.cancelActivePrompt("sess-1", "user abort")
	if called != 1 {
		t.Fatalf("cancelActivePrompt called=%d, want 1", called)
	}
	select {
	case <-ctx.Done():
	default:
		t.Fatal("cancel function did not cancel context")
	}

	m.unregisterPromptCancel("sess-1")
	if _, ok := m.promptCancels["sess-1"]; ok {
		t.Fatal("unregisterPromptCancel left entry behind")
	}
	m.unregisterPromptCancel("")
	m.cancelActivePrompt("sess-1", "after unregister")
	if called != 1 {
		t.Fatalf("cancel after unregister called=%d, want 1", called)
	}
}
