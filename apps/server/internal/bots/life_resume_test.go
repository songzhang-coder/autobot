package bots

import (
	"context"
	"strconv"
	"sync"
	"testing"
	"time"

	"autoai/agent/internal/common/app"
	"autoai/agent/internal/common/store"
	"autoai/agent/internal/testdb"
)

type resumeStub struct {
	promptStub
	mu    sync.Mutex
	calls []string
}

func (r *resumeStub) StartRunningBot(_ context.Context, userID, sessionID string) error {
	r.mu.Lock()
	r.calls = append(r.calls, userID+"/"+sessionID)
	r.mu.Unlock()
	return nil
}

func (r *resumeStub) seen() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.calls...)
}

func TestStartResumesRunningBotsOnly(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := store.NewFromDB(testdb.OpenDB(t))
	rt := &resumeStub{}
	m := NewModule()
	m.ctx = &app.AppContext{Store: s, Runtime: rt}
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	owner := "user-resume-" + suffix
	running, err := s.InsertBot(ctx, owner, "Running")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.BindBotSession(ctx, owner, running.ID, "sess-running-"+suffix); err != nil {
		t.Fatal(err)
	}
	paused, err := s.InsertBot(ctx, owner, "Paused")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.BindBotSession(ctx, owner, paused.ID, "sess-paused-"+suffix); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetBotStatus(ctx, owner, paused.ID, store.BotStatusPaused); err != nil {
		t.Fatal(err)
	}

	if err := m.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	want := owner + "/sess-running-" + suffix
	pausedCall := owner + "/sess-paused-" + suffix
	deadline := time.Now().Add(3 * time.Second)
	for {
		for _, c := range rt.seen() {
			if c == want {
				for _, c2 := range rt.seen() {
					if c2 == pausedCall {
						t.Fatalf("paused bot resumed: %v", rt.seen())
					}
				}
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("running bot not resumed: %v", rt.seen())
		}
		time.Sleep(20 * time.Millisecond)
	}
}
