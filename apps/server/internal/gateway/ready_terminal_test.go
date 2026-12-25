package gateway

import (
	"context"
	"testing"

	"autoai/agent/internal/desktop"
)

func claimGatewayPlatform(t *testing.T, m *desktop.Manager, user, bot, claimed string) string {
	t.Helper()
	rec, err := m.EnsureBotPlatformDevice(user, bot, desktop.PlatformFlavorUbuntu)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := m.ClaimUserDevice(user, rec.Token, claimed)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.RememberClientTerminal(desktop.DeviceInfo{
		DeviceID: bound.DeviceID, UserID: user, Hostname: "desk", OS: "linux",
		WorkspaceRoot: "/workspace",
	}); err != nil {
		t.Fatal(err)
	}
	return bound.DeviceID
}

func TestResolveReadyTerminalIDChecksBotOwnership(t *testing.T) {
	dm := desktop.NewManager(t.TempDir())
	user := "u-ready"
	botID := "bot-ready1"
	ctx := context.Background()
	view, err := dm.CreateBotPlatformTerminal(ctx, user, botID, desktop.PlatformFlavorUbuntu, func(_ context.Context, userID string) (string, error) {
		return claimGatewayPlatform(t, dm, userID, botID, "rt-2222222222222222"), nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if got := resolveReadyTerminalID(dm, user, botID, view.ID); got != view.ID {
		t.Fatalf("same bot terminal = %q want %q", got, view.ID)
	}
	if got := resolveReadyTerminalID(dm, user, "bot-other", view.ID); got != "" {
		t.Fatalf("foreign bot terminal must be cleared, got %q", got)
	}
	if got := resolveReadyTerminalID(dm, user, "", view.ID); got != view.ID {
		t.Fatalf("no focus bot keeps terminal, got %q", got)
	}
}
