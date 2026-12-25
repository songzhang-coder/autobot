package channel

import (
	"context"
	"strings"
	"testing"
)

func TestStartRunningBotRequiresSession(t *testing.T) {
	var nilManager *Manager
	if err := nilManager.StartRunningBot(context.Background(), "u", "s"); err == nil {
		t.Fatal("nil manager should fail")
	}
	m := &Manager{}
	if err := m.StartRunningBot(context.Background(), "u", ""); err == nil || !strings.Contains(err.Error(), "session id") {
		t.Fatalf("empty session err=%v", err)
	}
	if err := m.StartRunningBot(context.Background(), "", "s"); err == nil {
		t.Fatal("empty user should fail")
	}
}
