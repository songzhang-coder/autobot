package channel

import (
	"context"
	"testing"

	"autoai/agent/internal/common/config"
	"autoai/agent/internal/desktop"
)

func claimBotPlatform(t *testing.T, m *desktop.Manager, user, bot, flavor, claimed string) string {
	t.Helper()
	rec, err := m.EnsureBotPlatformDevice(user, bot, flavor)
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

func TestProvisionBotDesktopReturnsExistingBotDesk(t *testing.T) {
	root := t.TempDir()
	dm := desktop.NewManager(root)
	m := NewManager(nil, config.Config{})
	m.desktop = dm
	user := "u-chan-bot"
	bot := "bot-chan1"
	ctx := context.Background()

	first, err := dm.CreateBotPlatformTerminal(ctx, user, bot, desktop.PlatformFlavorUbuntu, func(_ context.Context, userID string) (string, error) {
		return claimBotPlatform(t, dm, userID, bot, desktop.PlatformFlavorUbuntu, "rt-eeeeeeeeeeeeeeee"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	gotID, gotLabel, err := m.ProvisionBotDesktop(ctx, user, bot, desktop.PlatformFlavorUbuntu)
	if err != nil {
		t.Fatal(err)
	}
	if gotID != first.ID {
		t.Fatalf("ProvisionBotDesktop id = %q want %q", gotID, first.ID)
	}
	if gotLabel == "" {
		t.Fatal("ProvisionBotDesktop label is empty")
	}
}

func TestDestroyBotDesktopUnbindsOnlyThatBot(t *testing.T) {
	root := t.TempDir()
	dm := desktop.NewManager(root)
	m := NewManager(nil, config.Config{})
	m.desktop = dm
	user := "u-chan-destroy"
	ctx := context.Background()

	viewA, err := dm.CreateBotPlatformTerminal(ctx, user, "bot-a", desktop.PlatformFlavorUbuntu, func(_ context.Context, userID string) (string, error) {
		return claimBotPlatform(t, dm, userID, "bot-a", desktop.PlatformFlavorUbuntu, "rt-ffffffffffffffff"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	viewB, err := dm.CreateBotPlatformTerminal(ctx, user, "bot-b", desktop.PlatformFlavorUbuntu, func(_ context.Context, userID string) (string, error) {
		return claimBotPlatform(t, dm, userID, "bot-b", desktop.PlatformFlavorUbuntu, "rt-1111111111111111"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.DestroyBotDesktop(user, "bot-a"); err != nil {
		t.Fatal(err)
	}
	listA, err := dm.ListBotTerminals(user, "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(listA) != 0 {
		t.Fatalf("bot-a terminals after destroy: %+v (was %s)", listA, viewA.ID)
	}
	listB, err := dm.ListBotTerminals(user, "bot-b")
	if err != nil {
		t.Fatal(err)
	}
	if len(listB) != 1 || listB[0].ID != viewB.ID {
		t.Fatalf("bot-b terminals after destroying bot-a: %+v", listB)
	}
}
