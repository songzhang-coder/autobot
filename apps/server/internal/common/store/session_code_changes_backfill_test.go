package store

import (
	"context"
	"strconv"
	"testing"
	"time"

	"autoai/agent/internal/testdb"
)

func TestBackfillTargetsSkipArchivedAndNonBotSessions(t *testing.T) {
	ctx := context.Background()
	s := NewFromDB(testdb.OpenDB(t))
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	owner := "user-backfill-" + suffix
	live := "bf-live-" + suffix
	archived := "bf-arch-" + suffix
	chat := "bf-chat-" + suffix
	for _, id := range []string{live, archived, chat} {
		if err := s.MarkSessionTurnRunning(ctx, id, owner); err != nil {
			t.Fatalf("mark %s: %v", id, err)
		}
	}
	botID := "bot-" + suffix
	if _, err := s.exec(ctx, `UPDATE sessions SET bot_id = $2 WHERE id = $1`, live, botID); err != nil {
		t.Fatalf("set live bot: %v", err)
	}
	if _, err := s.exec(ctx, `UPDATE sessions SET bot_id = $2, archived_at = $3 WHERE id = $1`, archived, botID, time.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatalf("set archived bot: %v", err)
	}

	targets, err := s.listWorkStatBackfillTargets(ctx)
	if err != nil {
		t.Fatalf("list targets: %v", err)
	}
	seen := map[string]bool{}
	for _, tg := range targets {
		if tg.ownerID == owner {
			seen[tg.sessionID] = true
		}
	}
	if !seen[live] {
		t.Fatalf("live bot session missing from targets: %v", seen)
	}
	if seen[archived] {
		t.Fatalf("archived bot session included in targets: %v", seen)
	}
	if seen[chat] {
		t.Fatalf("non-bot chat session included in targets: %v", seen)
	}
}
