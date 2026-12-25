package desktop

import (
	"context"
	"errors"
	"testing"
)

func claimPlatform(t *testing.T, m *Manager, user, bot, flavor, claimed string) string {
	t.Helper()
	rec, err := m.EnsureBotPlatformDevice(user, bot, flavor)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := m.ClaimUserDevice(user, rec.Token, claimed)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.RememberClientTerminal(DeviceInfo{
		DeviceID: bound.DeviceID, UserID: user, Hostname: "desk", OS: "linux",
		WorkspaceRoot: "/workspace",
	}); err != nil {
		t.Fatal(err)
	}
	return bound.DeviceID
}

func TestBotTerminalsStaySeparate(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root)
	user := "u-bot-desks"
	start := func(id string) func(context.Context, string) (string, error) {
		return func(_ context.Context, userID string) (string, error) {
			return claimPlatform(t, m, userID, "bot-b", PlatformFlavorUbuntu, id), nil
		}
	}
	// 两台都先以未归属设备出现，再按助手绑定。
	a, err := m.CreateBotPlatformTerminal(context.Background(), user, "bot-a", PlatformFlavorUbuntu, func(_ context.Context, userID string) (string, error) {
		return claimPlatform(t, m, userID, "bot-a", PlatformFlavorUbuntu, "rt-aaaaaaaaaaaaaaaa"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.CreateBotPlatformTerminal(context.Background(), user, "bot-b", PlatformFlavorUbuntu, func(_ context.Context, userID string) (string, error) {
		return claimPlatform(t, m, userID, "bot-b", PlatformFlavorUbuntu, "rt-bbbbbbbbbbbbbbbb"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == b.ID {
		t.Fatalf("bots share a desktop: %s", a.ID)
	}
	onlyA, err := m.ListBotTerminals(user, "bot-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(onlyA) != 1 || onlyA[0].ID != a.ID {
		t.Fatalf("bot-a list: %+v", onlyA)
	}
	if err := m.UnbindUserTerminal(user, a.ID); err != nil {
		t.Fatal(err)
	}
	onlyB, err := m.ListBotTerminals(user, "bot-b")
	if err != nil {
		t.Fatal(err)
	}
	if len(onlyB) != 1 || onlyB[0].ID != b.ID {
		t.Fatalf("unbind of bot-a removed bot-b: %+v", onlyB)
	}
	_, err = m.CreateBotPlatformTerminal(context.Background(), user, "bot-b", PlatformFlavorUbuntu, start("rt-cccccccccccccccc"))
	if !errors.Is(err, ErrPlatformDesktopExists) {
		t.Fatalf("same bot second ubuntu: %v", err)
	}
}

func TestAssignLegacyTerminalsGivesSharedMachineToNewerBot(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root)
	user := "u-legacy"
	id := claimPlatform(t, m, user, "legacy-owner", PlatformFlavorUbuntu, "rt-dddddddddddddddd")
	m.terminals.mu.Lock()
	rows, err := m.terminals.load(user)
	if err != nil {
		m.terminals.mu.Unlock()
		t.Fatal(err)
	}
	for i := range rows {
		rows[i].BotID = ""
	}
	if err := m.terminals.save(user, rows); err != nil {
		m.terminals.mu.Unlock()
		t.Fatal(err)
	}
	m.terminals.mu.Unlock()
	m.userDevices.mu.Lock()
	devices, tickets, err := m.userDevices.loadAll(user)
	if err != nil {
		m.userDevices.mu.Unlock()
		t.Fatal(err)
	}
	for i := range devices {
		devices[i].BotID = ""
		devices[i].DeskScope = ""
	}
	if err := m.userDevices.saveAll(user, devices, tickets); err != nil {
		m.userDevices.mu.Unlock()
		t.Fatal(err)
	}
	m.userDevices.mu.Unlock()
	losers, err := m.AssignLegacyTerminals(user, []LegacyBind{
		{BotID: "old", SessionID: "sess-old", UpdatedAt: "2026-12-01T00:00:00Z", DeviceID: id},
		{BotID: "new", SessionID: "sess-new", UpdatedAt: "2026-12-18T00:00:00Z", DeviceID: id},
	})
	if err != nil {
		t.Fatal(err)
	}
	views, err := m.ListBotTerminals(user, "new")
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 1 || views[0].ID != id {
		t.Fatalf("newer bot should own the machine: %+v", views)
	}
	if _, err := m.ListBotTerminals(user, "old"); err != nil {
		t.Fatal(err)
	}
	if m.BotOwnsTerminal(user, "old", id) {
		t.Fatal("older bot still owns the shared machine")
	}
	if len(losers) != 1 || losers[0].BotID != "old" || losers[0].SessionID != "sess-old" {
		t.Fatalf("losers: %+v", losers)
	}
	owned, err := m.GetUserDevice(user, id)
	if err != nil {
		t.Fatal(err)
	}
	if owned.BotID != "new" || owned.DeskScope != DeskScopeKey("new") {
		t.Fatalf("device scope: %+v", owned)
	}
	again, err := m.AssignLegacyTerminals(user, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 0 {
		t.Fatalf("second assign should be a no-op: %+v", again)
	}
}

func TestListTerminalsRestoresBotFromDevice(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root)
	user := "u-restore"
	bot := "bot-restore"
	id := claimPlatform(t, m, user, bot, PlatformFlavorUbuntu, "rt-cccccccccccccccc")
	m.terminals.mu.Lock()
	rows, err := m.terminals.load(user)
	if err != nil {
		m.terminals.mu.Unlock()
		t.Fatal(err)
	}
	for i := range rows {
		rows[i].BotID = ""
	}
	if err := m.terminals.save(user, rows); err != nil {
		m.terminals.mu.Unlock()
		t.Fatal(err)
	}
	m.terminals.mu.Unlock()
	views, err := m.ListBotTerminals(user, bot)
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 1 || views[0].ID != id {
		t.Fatalf("list after stripped terminal bot: %+v", views)
	}
}

func TestEnsureBotPlatformDeviceKeepsSeparateTickets(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root)
	user := "u-scope"
	first, err := m.EnsureBotPlatformDevice(user, "bot-a", PlatformFlavorUbuntu)
	if err != nil {
		t.Fatal(err)
	}
	second, err := m.EnsureBotPlatformDevice(user, "bot-c", PlatformFlavorUbuntu)
	if err != nil {
		t.Fatal(err)
	}
	if second.Token == first.Token {
		t.Fatal("bot desktop reused another assistant ticket")
	}
	if second.BotID != "bot-c" || second.DeskScope == "" {
		t.Fatalf("bot record: %+v", second)
	}
}
