package channel

import (
	"testing"
	"time"

	"autoai/agent/internal/common/wsx"
)

func TestPromptWaiterReceivesTurnResult(t *testing.T) {
	m := &Manager{}
	w := m.registerPromptWaiter("s1")
	if !m.hasPromptWaiter("s1") {
		t.Fatal("waiter must be visible to hasPromptWaiter")
	}
	m.recordTurnResult("s1", wsx.Envelope{Type: "turn.terminal", Data: map[string]any{"resultText": "  hello  "}})
	m.completePromptWaiter("s1", "")
	select {
	case res := <-w.ch:
		if res.Err != "" || res.Text != "hello" {
			t.Fatalf("res=%+v", res)
		}
	case <-time.After(time.Second):
		t.Fatal("waiter was not completed")
	}
	if m.hasPromptWaiter("s1") {
		t.Fatal("waiter must be removed after completion")
	}
	if got := m.takeTurnResult("s1"); got != "" {
		t.Fatalf("turn result must be consumed once, got %q", got)
	}
}

func TestPromptWaiterCauseDeliversError(t *testing.T) {
	m := &Manager{}
	w := m.registerPromptWaiter("s2")
	m.completePromptWaiter("s2", "turn stopped")
	select {
	case res := <-w.ch:
		if res.Err != "turn stopped" || res.Text != "" {
			t.Fatalf("res=%+v", res)
		}
	case <-time.After(time.Second):
		t.Fatal("waiter was not completed")
	}
}

func TestPromptWaiterEmptyTextIsError(t *testing.T) {
	m := &Manager{}
	w := m.registerPromptWaiter("s3")
	m.recordTurnResult("s3", wsx.Envelope{Type: "turn.terminal", Data: map[string]any{"resultText": "   "}})
	m.completePromptWaiter("s3", "")
	select {
	case res := <-w.ch:
		if res.Err == "" || res.Text != "" {
			t.Fatalf("res=%+v", res)
		}
	case <-time.After(time.Second):
		t.Fatal("waiter was not completed")
	}
}

func TestPromptWaiterQueueAndCancel(t *testing.T) {
	m := &Manager{}
	first := m.registerPromptWaiter("s4")
	second := m.registerPromptWaiter("s4")
	m.cancelPromptWaiter("s4", first)
	m.recordTurnResult("s4", wsx.Envelope{Type: "turn.terminal", Data: map[string]any{"resultText": "second"}})
	m.completePromptWaiter("s4", "")
	select {
	case res := <-second.ch:
		if res.Text != "second" {
			t.Fatalf("res=%+v", res)
		}
	case <-time.After(time.Second):
		t.Fatal("second waiter was not completed")
	}
	select {
	case res := <-first.ch:
		t.Fatalf("cancelled waiter must not receive result: %+v", res)
	default:
	}
	if m.hasPromptWaiter("s4") {
		t.Fatal("all waiters must be cleared")
	}
}
