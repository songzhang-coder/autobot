package channel

import (
	"context"
	"testing"

	"autoai/agent/internal/kernel"
)

func TestReviewWakeTextPassesThroughWithoutText(t *testing.T) {
	m := &Manager{}
	payload := map[string]any{"peer": "u1"}
	out, err := m.reviewWakeText(context.Background(), "s1", payload)
	if err != nil {
		t.Fatalf("err=%v", err)
	}
	if out["peer"] != "u1" || out["text"] != nil {
		t.Fatalf("out=%+v", out)
	}
}

func TestReplyLifecycleEventsRegistered(t *testing.T) {
	if kernel.EventReplySent != "reply.sent" || kernel.EventWakeReplyBefore != "wake.reply.before" {
		t.Fatalf("events=%q %q", kernel.EventReplySent, kernel.EventWakeReplyBefore)
	}
}
