package linuxhost

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"autoai/agent/internal/desktop"
)

// 切片 5D-ii 先红用例：助手级云桌面拉起、销毁、迁移、看板预览口都按助手范围走。

type fakeBotDevices struct {
	rec         desktop.UserDeviceRecord
	botErr      error
	legacyErr   error
	botCalls    int
	legacyCalls int
	agentsRoot  string
}

func (f *fakeBotDevices) EnsurePlatformLinuxDevice(userID string, flavor ...string) (desktop.UserDeviceRecord, error) {
	f.legacyCalls++
	return desktop.UserDeviceRecord{}, f.legacyErr
}

func (f *fakeBotDevices) ReissuePlatformLinuxDevice(userID string, flavor ...string) (desktop.UserDeviceRecord, error) {
	return desktop.UserDeviceRecord{}, nil
}

func (f *fakeBotDevices) EnsureBotPlatformDevice(userID, botID, flavor string) (desktop.UserDeviceRecord, error) {
	f.botCalls++
	return desktop.UserDeviceRecord{}, f.botErr
}

func (f *fakeBotDevices) KeepDesktopToken(userID, botID, flavor, token string) error { return nil }

func (f *fakeBotDevices) GetUserDevice(userID, deviceID string) (desktop.UserDeviceRecord, error) {
	return f.rec, nil
}

func (f *fakeBotDevices) GetUserDeviceByToken(userID, token string) (desktop.UserDeviceRecord, error) {
	return desktop.UserDeviceRecord{}, errors.New("not found")
}

func (f *fakeBotDevices) ListUserDevices(userID string) ([]desktop.UserDeviceRecord, error) {
	return nil, nil
}

func (f *fakeBotDevices) Devices() *desktop.DeviceRegistry { return nil }

func (f *fakeBotDevices) AgentsRoot() string { return f.agentsRoot }

func TestEnsureIfOwnedBotDeviceRoutesToBotScope(t *testing.T) {
	sentinel := errors.New("bot scope sentinel")
	fake := &fakeBotDevices{
		rec: desktop.UserDeviceRecord{
			DeviceID:          "rt-botdev0000000001",
			ManagedByPlatform: true,
			PlatformFlavor:    desktop.PlatformFlavorUbuntu,
			BotID:             "bot-abc123",
			DeskScope:         "botabc123",
		},
		botErr: sentinel,
	}
	host := New(fake, "http://127.0.0.1:8765")
	live, handled, err := host.EnsureIfOwned(context.Background(), "u-bot", "rt-botdev0000000001")
	if !handled {
		t.Fatal("bot-owned device must be handled by host")
	}
	if live != "" {
		t.Fatalf("live=%q on error", live)
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("want bot scope sentinel, got %v", err)
	}
	if fake.botCalls != 1 || fake.legacyCalls != 0 {
		t.Fatalf("botCalls=%d legacyCalls=%d want 1/0", fake.botCalls, fake.legacyCalls)
	}
}

func TestEnsureIfOwnedLegacyDeviceKeepsLegacyPath(t *testing.T) {
	sentinel := errors.New("legacy sentinel")
	fake := &fakeBotDevices{
		rec: desktop.UserDeviceRecord{
			DeviceID:          "rt-legacy000000001",
			ManagedByPlatform: true,
			PlatformFlavor:    desktop.PlatformFlavorUbuntu,
		},
		legacyErr: sentinel,
	}
	host := New(fake, "http://127.0.0.1:8765")
	_, handled, err := host.EnsureIfOwned(context.Background(), "u-legacy", "rt-legacy000000001")
	if !handled {
		t.Fatal("legacy platform device must be handled by host")
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("want legacy sentinel, got %v", err)
	}
	if fake.legacyCalls != 1 || fake.botCalls != 0 {
		t.Fatalf("legacyCalls=%d botCalls=%d want 1/0", fake.legacyCalls, fake.botCalls)
	}
}

func TestEnsureBotDeviceValidation(t *testing.T) {
	root := t.TempDir()
	desk := desktop.NewManager(root)
	host := New(desk, "http://127.0.0.1:8765")

	if _, err := host.EnsureBotDevice(context.Background(), "u-val", "", desktop.PlatformFlavorUbuntu); err == nil || !strings.Contains(err.Error(), "bot 必填") {
		t.Fatalf("empty bot err = %v", err)
	}
	if _, err := host.EnsureBotDevice(context.Background(), "u-val", "bot-1", desktop.PlatformFlavorKylin); err == nil || !strings.Contains(err.Error(), "当前仅提供 Ubuntu 云桌面") {
		t.Fatalf("kylin err = %v", err)
	}
}

func TestDestroyBotScopedClearsOnlyThisBotWorkspace(t *testing.T) {
	root := t.TempDir()
	desk := desktop.NewManager(root)
	host := New(desk, "http://127.0.0.1:8765")
	user := "u-destroy-bot"
	botID := "bot-abc123"
	scope := desktop.DeskScopeKey(botID)

	rec, err := desk.EnsureBotPlatformDevice(user, botID, desktop.PlatformFlavorUbuntu)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := desk.ClaimUserDevice(user, rec.Token, "rt-bbbbbbbbbbbbbbbb")
	if err != nil {
		t.Fatal(err)
	}
	if err := host.writeStateFileScoped(user, desktop.PlatformFlavorUbuntu, scope, hostStateFile{DeviceID: bound.DeviceID}); err != nil {
		t.Fatal(err)
	}
	if err := host.writeStateFile(user, desktop.PlatformFlavorUbuntu, hostStateFile{DeviceID: "rt-legacy000000001"}); err != nil {
		t.Fatal(err)
	}
	userDir, err := desktop.UserDir(root, user)
	if err != nil {
		t.Fatal(err)
	}
	scopedWS := workspaceDirScoped(userDir, desktop.PlatformFlavorUbuntu, scope)
	legacyWS := workspaceDir(userDir, desktop.PlatformFlavorUbuntu)
	for _, dir := range []string{scopedWS, legacyWS} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	host.Destroy(user, bound.DeviceID)

	if got := host.readStateFileScoped(user, desktop.PlatformFlavorUbuntu, scope); got.DeviceID != "" {
		t.Fatalf("scoped state should be cleared, got %+v", got)
	}
	if _, err := os.Stat(scopedWS); !os.IsNotExist(err) {
		t.Fatalf("scoped workspace %s should be removed, err=%v", scopedWS, err)
	}
	if _, err := os.Stat(legacyWS); err != nil {
		t.Fatalf("legacy workspace %s must be kept, err=%v", legacyWS, err)
	}
	if got := host.readStateFile(user, desktop.PlatformFlavorUbuntu); got.DeviceID != "rt-legacy000000001" {
		t.Fatalf("legacy state must be kept, got %+v", got)
	}
}

func TestMigrateDeskBotScopedRoutesToScopedState(t *testing.T) {
	root := t.TempDir()
	desk := desktop.NewManager(root)
	host := New(desk, "http://127.0.0.1:8765")
	user := "u-migrate-bot"
	botID := "bot-migrate1"
	scope := desktop.DeskScopeKey(botID)

	rec, err := desk.EnsureBotPlatformDevice(user, botID, desktop.PlatformFlavorUbuntu)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := desk.ClaimUserDevice(user, rec.Token, "rt-cccccccccccccccc")
	if err != nil {
		t.Fatal(err)
	}
	if err := host.writeStateFileScoped(user, desktop.PlatformFlavorUbuntu, scope, hostStateFile{DeviceID: bound.DeviceID, NodeID: LocalNodeID}); err != nil {
		t.Fatal(err)
	}
	if err := host.writeStateFile(user, desktop.PlatformFlavorUbuntu, hostStateFile{DeviceID: "rt-legacy000000001", NodeID: LocalNodeID}); err != nil {
		t.Fatal(err)
	}

	st, err := host.MigrateDesk(context.Background(), user, desktop.PlatformFlavorUbuntu, LocalNodeID)
	if err != nil {
		t.Fatal(err)
	}
	if st.DeviceID != bound.DeviceID {
		t.Fatalf("migrate should return scoped state %q, got %q", bound.DeviceID, st.DeviceID)
	}

	// 没有助手归属的旧用户仍走旧状态文件。
	if err := host.writeStateFile("u-migrate-legacy", desktop.PlatformFlavorUbuntu, hostStateFile{DeviceID: "rt-legacy111111111", NodeID: LocalNodeID}); err != nil {
		t.Fatal(err)
	}
	st, err = host.MigrateDesk(context.Background(), "u-migrate-legacy", desktop.PlatformFlavorUbuntu, LocalNodeID)
	if err != nil {
		t.Fatal(err)
	}
	if st.DeviceID != "rt-legacy111111111" {
		t.Fatalf("legacy migrate state = %q", st.DeviceID)
	}
}

type fakePublishPorts struct {
	gotUser string
	gotBot  string
	gotNode string
}

func (f *fakePublishPorts) GetDeskPublishPort(ctx context.Context, userID, botID, nodeID string) (int, bool, error) {
	return 0, false, nil
}

func (f *fakePublishPorts) EnsureDeskPublishPort(ctx context.Context, userID, botID, nodeID string, allocate func() (int, error)) (int, error) {
	f.gotUser, f.gotBot, f.gotNode = userID, botID, nodeID
	return allocate()
}

func (f *fakePublishPorts) ListDeskPublishPortsOnNode(ctx context.Context, nodeID string) (map[int]struct{}, error) {
	return nil, nil
}

func (f *fakePublishPorts) ListDeskPublishPortsForUserNode(ctx context.Context, userID, nodeID string) ([]int, error) {
	return nil, nil
}

func TestAllocateBotPublishPortUsesScopedState(t *testing.T) {
	root := t.TempDir()
	desk := desktop.NewManager(root)
	host := New(desk, "http://127.0.0.1:8765")
	user := "u-port-bot"
	botID := "bot-port1"
	scope := desktop.DeskScopeKey(botID)

	// 助手自己的状态钉在本机；旧状态指向不存在的节点，若读混了会直接报节点不存在。
	if err := host.writeStateFileScoped(user, desktop.PlatformFlavorUbuntu, scope, hostStateFile{NodeID: LocalNodeID}); err != nil {
		t.Fatal(err)
	}
	if err := host.writeStateFile(user, desktop.PlatformFlavorUbuntu, hostStateFile{NodeID: "ghost-node"}); err != nil {
		t.Fatal(err)
	}
	ports := &fakePublishPorts{}
	host.SetPublishPorts(ports)

	port, err := host.AllocateBotPublishPort(context.Background(), user, botID)
	if err != nil {
		t.Fatal(err)
	}
	if port <= 0 {
		t.Fatalf("port = %d", port)
	}
	if ports.gotUser != user || ports.gotBot != botID || ports.gotNode != LocalNodeID {
		t.Fatalf("publish port key = (%q,%q,%q)", ports.gotUser, ports.gotBot, ports.gotNode)
	}
}

func TestReadStateFileScopedPath(t *testing.T) {
	root := t.TempDir()
	desk := desktop.NewManager(root)
	host := New(desk, "http://127.0.0.1:8765")
	user := "u-path"
	scope := "botpath1"
	if err := host.writeStateFileScoped(user, desktop.PlatformFlavorUbuntu, scope, hostStateFile{DeviceID: "rt-path00000000001"}); err != nil {
		t.Fatal(err)
	}
	hostDir, err := desktop.HostDir(root, user)
	if err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(hostDir, hostStateFileNameScoped(desktop.PlatformFlavorUbuntu, scope))
	if _, err := os.Stat(wantPath); err != nil {
		t.Fatalf("scoped state file missing at %s: %v", wantPath, err)
	}
}
