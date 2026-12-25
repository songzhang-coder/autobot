package store

import (
	"context"
	"strconv"
	"testing"
	"time"

	"autoai/agent/internal/common/wsx"
	"autoai/agent/internal/testdb"
)

func TestStatusFromEnvelopeKeepsRunningOnDeltas(t *testing.T) {
	t.Parallel()
	if got := statusFromEnvelope(wsx.Envelope{Type: "conversation.delta"}); got != "" {
		t.Fatalf("delta status=%q", got)
	}
	if got := statusFromEnvelope(wsx.Envelope{Type: "session.error"}); got != SessionStatusFailed {
		t.Fatalf("error status=%q", got)
	}
	if got := statusFromEnvelope(wsx.Envelope{Type: "turn.terminal", Data: map[string]any{"status": "resolved"}}); got != SessionStatusIdle {
		t.Fatalf("resolved status=%q", got)
	}
	if got := statusFromEnvelope(wsx.Envelope{Type: "turn.terminal", Data: map[string]any{"status": "failed"}}); got != SessionStatusFailed {
		t.Fatalf("failed status=%q", got)
	}
	if got := statusFromEnvelope(wsx.Envelope{Type: "turn.terminal", Data: map[string]any{"status": "cancelled"}}); got != "" {
		t.Fatalf("cancelled status=%q", got)
	}
}

func TestMarkRunningSurvivesDeltaAndLists(t *testing.T) {
	ctx := context.Background()
	s := NewFromDB(testdb.OpenDB(t))
	owner := "resume-owner"
	sid := "sess-running-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	if err := s.MarkSessionTurnRunning(ctx, sid, owner); err != nil {
		t.Fatalf("mark running: %v", err)
	}
	if err := s.UpsertSessionSummaryFromEnvelope(ctx, wsx.Envelope{
		SessionID:   sid,
		OwnerUserID: owner,
		Type:        "conversation.delta",
		Timestamp:   time.Now().UTC(),
		Data: map[string]any{
			"message": map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "hi"}},
		},
	}); err != nil {
		t.Fatalf("delta: %v", err)
	}
	rows, err := s.ListRunningSessions(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	found := false
	for _, row := range rows {
		if row.SessionID == sid {
			found = true
			if row.OwnerUserID != owner {
				t.Fatalf("owner=%q", row.OwnerUserID)
			}
		}
	}
	if !found {
		t.Fatalf("running session %s missing from %v", sid, rows)
	}
	if err := s.MarkSessionTurnIdle(ctx, sid); err != nil {
		t.Fatalf("idle: %v", err)
	}
	rows, err = s.ListRunningSessions(ctx)
	if err != nil {
		t.Fatalf("list after idle: %v", err)
	}
	for _, row := range rows {
		if row.SessionID == sid {
			t.Fatal("idle session still listed as running")
		}
	}
}

func TestSessionHasTurnNeedsPromptOrEvents(t *testing.T) {
	ctx := context.Background()
	s := NewFromDB(testdb.OpenDB(t))
	owner := "resume-empty"
	sid := "sess-empty-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	if err := s.MarkSessionTurnRunning(ctx, sid, owner); err != nil {
		t.Fatalf("mark: %v", err)
	}
	has, err := s.SessionHasTurn(ctx, sid)
	if err != nil {
		t.Fatalf("has: %v", err)
	}
	if has {
		t.Fatal("fresh running row has no turn yet")
	}
	if err := s.UpsertSessionSummaryFromEnvelope(ctx, wsx.Envelope{
		SessionID:   sid,
		OwnerUserID: owner,
		Type:        "conversation.delta",
		Timestamp:   time.Now().UTC(),
		Data: map[string]any{
			"message": map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": "hi"}},
		},
	}); err != nil {
		t.Fatalf("delta: %v", err)
	}
	has, err = s.SessionHasTurn(ctx, sid)
	if err != nil || !has {
		t.Fatalf("after delta has=%v err=%v", has, err)
	}
}

func TestListRunningSessionsSkipsArchived(t *testing.T) {
	ctx := context.Background()
	s := NewFromDB(testdb.OpenDB(t))
	owner := "resume-arch"
	sid := "sess-arch-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	if err := s.MarkSessionTurnRunning(ctx, sid, owner); err != nil {
		t.Fatalf("mark: %v", err)
	}
	if _, err := s.exec(ctx, `UPDATE sessions SET archived_at = $2 WHERE id = $1`, sid, time.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatalf("archive: %v", err)
	}
	rows, err := s.ListRunningSessions(ctx)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	for _, row := range rows {
		if row.SessionID == sid {
			t.Fatal("archived running session must not be resumed")
		}
	}
}
