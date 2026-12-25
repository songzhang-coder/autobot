package desktop

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUserDeviceInstallTicketRoundTrip(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root)
	user := "u-test"
	rec, err := m.CreateUserDevice(user, "本机", "darwin")
	if err != nil {
		t.Fatal(err)
	}
	if rec.DeviceID != "" || rec.Token == "" {
		t.Fatalf("add should only issue ticket: %+v", rec)
	}
	id, ok := m.VerifyUserDeviceToken(user, rec.Token)
	if !ok || id != "" {
		t.Fatalf("verify ticket got %q %v", id, ok)
	}
	deviceID, kind, ok := ResolveRuntimeBearer(m, user, rec.Token)
	if !ok || deviceID != "" || kind != DeviceKindClient {
		t.Fatalf("bearer got %q %q %v", deviceID, kind, ok)
	}
	cmd := InstallCommand("https://gw.example", user, rec.Token, "darwin")
	if !strings.Contains(cmd, "install.sh") || !strings.Contains(cmd, "userId="+user) {
		t.Fatalf("install cmd: %s", cmd)
	}
	if strings.Contains(cmd, "deviceId=") {
		t.Fatalf("install cmd must not embed deviceId: %s", cmd)
	}
	path := filepath.Join(root, "host", user, userDevicesFileName)
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	views, err := m.ListTerminals(user)
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 0 {
		t.Fatalf("ticket must not appear in terminal list: %+v", views)
	}
	rows, err := m.ListUserDevices(user)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("ticket must not appear as device: %+v", rows)
	}
}

func TestCreateUserDeviceReplacesTicket(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root)
	user := "u-ticket"
	rec1, err := m.CreateUserDevice(user, "本机", "darwin")
	if err != nil {
		t.Fatal(err)
	}
	rec2, err := m.CreateUserDevice(user, "本机", "darwin")
	if err != nil {
		t.Fatal(err)
	}
	if rec1.Token == rec2.Token {
		t.Fatal("second add should issue new token")
	}
	if _, ok := m.VerifyUserDeviceToken(user, rec1.Token); ok {
		t.Fatal("old ticket must be replaced")
	}
	if _, ok := m.VerifyUserDeviceToken(user, rec2.Token); !ok {
		t.Fatal("new ticket missing")
	}
	m.userDevices.mu.Lock()
	_, tickets, err := m.userDevices.loadAll(user)
	m.userDevices.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if len(tickets) != 1 {
		t.Fatalf("want 1 ticket, got %d", len(tickets))
	}
}

func TestClaimUserDeviceStableID(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root)
	user := "u-claim"
	rec1, err := m.CreateUserDevice(user, "本机", "darwin")
	if err != nil {
		t.Fatal(err)
	}
	claimed := "rt-0123456789abcdef"
	got, err := m.ClaimUserDevice(user, rec1.Token, claimed)
	if err != nil {
		t.Fatal(err)
	}
	if got.DeviceID != claimed {
		t.Fatalf("claim got %q", got.DeviceID)
	}
	rec2, err := m.CreateUserDevice(user, "本机", "darwin")
	if err != nil {
		t.Fatal(err)
	}
	got2, err := m.ClaimUserDevice(user, rec2.Token, claimed)
	if err != nil {
		t.Fatal(err)
	}
	if got2.DeviceID != claimed {
		t.Fatalf("reclaim got %q", got2.DeviceID)
	}
	rows, err := m.ListUserDevices(user)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("want 1 device after reclaim, got %d: %+v", len(rows), rows)
	}
	if rows[0].Token != rec2.Token {
		t.Fatalf("token should be replaced with second install ticket")
	}
	id, ok := m.VerifyUserDeviceToken(user, rec2.Token)
	if !ok || id != claimed {
		t.Fatalf("verify after reclaim: %q %v", id, ok)
	}
	if _, ok := m.VerifyUserDeviceToken(user, rec1.Token); ok {
		t.Fatal("old ticket token should be gone")
	}
}

func TestInstallCommandWindows(t *testing.T) {
	cmd := InstallCommand("http://127.0.0.1:8765", "u1", "tok", "windows")
	if !strings.Contains(cmd, "install.ps1") || !strings.Contains(cmd, "curl.exe -kfsSL") || !strings.Contains(cmd, "-File") {
		t.Fatalf("got %s", cmd)
	}
	if !strings.Contains(cmd, `$env:TEMP\autoai-install.ps1`) {
		t.Fatalf("windows cmd: %s", cmd)
	}
}

func TestInstallCommandsAllOS(t *testing.T) {
	cmds := InstallCommands("https://gw.example", "u1", "tok")
	if !strings.Contains(cmds["windows"], "install.ps1") || !strings.Contains(cmds["windows"], "curl.exe -kfsSL") || !strings.Contains(cmds["windows"], "-File") {
		t.Fatalf("windows: %s", cmds["windows"])
	}
	if !strings.Contains(cmds["windows"], `$env:TEMP\autoai-install.ps1`) {
		t.Fatalf("windows: %s", cmds["windows"])
	}
	if !strings.Contains(cmds["mac"], "install.sh") || !strings.Contains(cmds["linux"], "install.sh") || !strings.Contains(cmds["android"], "install.sh") {
		t.Fatalf("unix: mac=%s linux=%s android=%s", cmds["mac"], cmds["linux"], cmds["android"])
	}
	if !strings.Contains(cmds["mac"], "curl -kfsSL") || !strings.Contains(cmds["linux"], "curl -kfsSL") || !strings.Contains(cmds["android"], "curl -kfsSL") {
		t.Fatalf("unix expect -k: mac=%s linux=%s android=%s", cmds["mac"], cmds["linux"], cmds["android"])
	}
	if InstallCommand("https://gw.example", "u1", "tok", "mac") != cmds["mac"] {
		t.Fatal("mac hint mismatch")
	}
	if InstallCommand("https://gw.example", "u1", "tok", "android") != cmds["android"] {
		t.Fatal("android hint mismatch")
	}
	for _, c := range cmds {
		if strings.Contains(c, "deviceId=") {
			t.Fatalf("install cmd must not embed deviceId: %s", c)
		}
	}
}

func TestUnbindOfflineMarksPending(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root)
	user := "u-off"
	rec, err := m.CreateUserDevice(user, "Mac", "darwin")
	if err != nil {
		t.Fatal(err)
	}
	claimed := "rt-fedcba9876543210"
	bound, err := m.ClaimUserDevice(user, rec.Token, claimed)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.RememberClientTerminal(DeviceInfo{
		DeviceID: bound.DeviceID, UserID: user, Hostname: "mbp", OS: "darwin",
		WorkspaceRoot: "/tmp",
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.UnbindUserTerminal(user, bound.DeviceID); err != nil {
		t.Fatal(err)
	}
	got, err := m.GetUserDevice(user, bound.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	if !got.PendingUninstall {
		t.Fatal("expected pendingUninstall")
	}
	if _, ok := m.VerifyUserDeviceToken(user, rec.Token); !ok {
		t.Fatal("offline unbind must keep token until next online uninstall")
	}
	views, err := m.ListTerminals(user)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range views {
		if v.ID == bound.DeviceID {
			t.Fatal("terminal should be removed from list")
		}
	}
}

func TestPlatformLinuxDeviceAndBearer(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root)
	user := "u-desk"
	rec, err := m.EnsurePlatformLinuxDevice(user)
	if err != nil {
		t.Fatal(err)
	}
	if !rec.ManagedByPlatform || rec.Token == "" {
		t.Fatalf("bad platform device: %+v", rec)
	}
	if rec.DeviceID != "" {
		t.Fatalf("platform ticket must not have deviceId yet: %q", rec.DeviceID)
	}
	deviceID, kind, ok := ResolveRuntimeBearer(m, user, rec.Token)
	if !ok || kind != DeviceKindClient || deviceID != "" {
		t.Fatalf("bearer got %q %q ok=%v", deviceID, kind, ok)
	}
	views, err := m.ListTerminals(user)
	if err != nil {
		t.Fatal(err)
	}
	if len(views) != 0 {
		t.Fatalf("platform ticket must not show in list: %+v", views)
	}
	deviceID, kind, ok = ResolveRuntimeBearer(m, user, "not-a-token")
	if ok {
		t.Fatalf("unexpected bearer %q %q", deviceID, kind)
	}
}

func TestRuntimeDeviceIDFromMachineKey(t *testing.T) {
	got := RuntimeDeviceIDFromMachineKey("5b0bcb44eb4d43a8a536a6220d1b03f2")
	if got != "rt-4daa29e4db7187dc" {
		t.Fatalf("got %q", got)
	}
}

func TestClaimUserDeviceKeepsFirstID(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root)
	user := "u-keep-id"
	rec, err := m.EnsureBotPlatformDevice(user, "bot-keep", PlatformFlavorUbuntu)
	if err != nil {
		t.Fatal(err)
	}
	oldID := "rt-1111111111111111"
	if _, err := m.ClaimUserDevice(user, rec.Token, oldID); err != nil {
		t.Fatal(err)
	}
	if err := m.RememberClientTerminal(DeviceInfo{
		DeviceID: oldID, UserID: user, Hostname: "old", OS: "linux", WorkspaceRoot: "/workspace",
	}); err != nil {
		t.Fatal(err)
	}
	newID := "rt-2222222222222222"
	bound, err := m.ClaimUserDevice(user, rec.Token, newID)
	if err != nil {
		t.Fatal(err)
	}
	if bound.DeviceID != oldID {
		t.Fatalf("got %q want %q", bound.DeviceID, oldID)
	}
	if _, err := m.GetUserDevice(user, oldID); err != nil {
		t.Fatal(err)
	}
	if !m.HasTerminalRecord(user, oldID) {
		t.Fatal("terminal should stay on the first device id")
	}
}

func TestReissuePlatformLinuxDeviceRevokesClaim(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root)
	user := "u-reissue"
	rec, err := m.EnsurePlatformLinuxDevice(user, PlatformFlavorUbuntu)
	if err != nil {
		t.Fatal(err)
	}
	claimed := "rt-abcdef0123456789"
	bound, err := m.ClaimUserDevice(user, rec.Token, claimed)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.RememberClientTerminal(DeviceInfo{
		DeviceID: bound.DeviceID, UserID: user, Hostname: "desk", OS: "linux",
		WorkspaceRoot: "/home/autoai",
	}); err != nil {
		t.Fatal(err)
	}
	fresh, err := m.ReissuePlatformLinuxDevice(user, PlatformFlavorUbuntu)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.Token == "" || fresh.Token == rec.Token {
		t.Fatalf("expected new ticket token, got %+v", fresh)
	}
	if fresh.DeviceID != "" {
		t.Fatalf("reissue ticket must be unclaimed: %q", fresh.DeviceID)
	}
	if _, err := m.GetUserDevice(user, bound.DeviceID); err == nil {
		t.Fatal("old claimed device should be gone")
	}
	if _, ok := m.VerifyUserDeviceToken(user, rec.Token); ok {
		t.Fatal("old token should be revoked")
	}
	again, err := m.EnsurePlatformLinuxDevice(user, PlatformFlavorUbuntu)
	if err != nil {
		t.Fatal(err)
	}
	if again.Token != fresh.Token {
		t.Fatalf("Ensure should keep reissued ticket: got %q want %q", again.Token, fresh.Token)
	}
}

func TestCreatePlatformTerminal(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root)
	user := "u-plat-create"
	start := func(_ context.Context, userID string) (string, error) {
		rec, err := m.EnsurePlatformLinuxDevice(userID, PlatformFlavorKylin)
		if err != nil {
			return "", err
		}
		claimed := "rt-aaaabbbbcccc0001"
		bound, err := m.ClaimUserDevice(userID, rec.Token, claimed)
		if err != nil {
			return "", err
		}
		if err := m.RememberClientTerminal(DeviceInfo{
			DeviceID: bound.DeviceID, UserID: userID, Hostname: "desk", OS: "linux",
			WorkspaceRoot: "/home/autoai",
		}); err != nil {
			return "", err
		}
		return bound.DeviceID, nil
	}
	view, err := m.CreatePlatformTerminal(context.Background(), user, PlatformFlavorKylin, start)
	if err != nil {
		t.Fatal(err)
	}
	if view.ProvisionedBy != TerminalProvisionedByPlatform || view.ID == "" {
		t.Fatalf("bad view: %+v", view)
	}
	_, err = m.CreatePlatformTerminal(context.Background(), user, PlatformFlavorKylin, start)
	if !errors.Is(err, ErrPlatformDesktopExists) {
		t.Fatalf("want ErrPlatformDesktopExists, got %v", err)
	}
}

func TestUnbindPlatformTerminal(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root)
	user := "u-plat-unbind"
	var destroyedUser, destroyedDevice string
	m.SetPlatformUnbind(func(userID, deviceID string) {
		destroyedUser, destroyedDevice = userID, deviceID
	})
	rec, err := m.EnsurePlatformLinuxDevice(user)
	if err != nil {
		t.Fatal(err)
	}
	token := rec.Token
	claimed := "rt-abcdef0123456789"
	bound, err := m.ClaimUserDevice(user, token, claimed)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.RememberClientTerminal(DeviceInfo{
		DeviceID: bound.DeviceID, UserID: user, Hostname: "desk", OS: "linux",
		WorkspaceRoot: "/home/autoai",
	}); err != nil {
		t.Fatal(err)
	}
	views, err := m.ListTerminals(user)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, v := range views {
		if v.ID == bound.DeviceID {
			found = true
			if v.ProvisionedBy != TerminalProvisionedByPlatform {
				t.Fatalf("want platform: %+v", v)
			}
		}
	}
	if !found {
		t.Fatal("platform terminal missing before unbind")
	}
	if err := m.UnbindUserTerminal(user, bound.DeviceID); err != nil {
		t.Fatal(err)
	}
	views, err = m.ListTerminals(user)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range views {
		if v.ID == bound.DeviceID {
			t.Fatal("platform terminal should be removed")
		}
	}
	if _, err := m.GetUserDevice(user, bound.DeviceID); err == nil {
		t.Fatal("platform device record should be cleared")
	}
	if _, ok := m.VerifyUserDeviceToken(user, token); ok {
		t.Fatal("platform token should be revoked")
	}
	if destroyedUser != user || destroyedDevice != bound.DeviceID {
		t.Fatalf("platformUnbind got user=%q device=%q", destroyedUser, destroyedDevice)
	}
	// 解绑后 Ensure 可重新签发安装票。
	again, err := m.EnsurePlatformLinuxDevice(user)
	if err != nil {
		t.Fatal(err)
	}
	if again.Token == "" || again.Token == token {
		t.Fatalf("expected fresh platform ticket, got %+v", again)
	}
}

func TestEnsureClientOfflineNoDocker(t *testing.T) {
	root := t.TempDir()
	m := NewManager(root)
	_, err := m.Ensure(context.Background(), "u-off", "rt-offline000000001")
	if err == nil {
		t.Fatal("expected offline")
	}
	if !errors.Is(err, ErrDeviceOffline) {
		t.Fatalf("want ErrDeviceOffline, got %v", err)
	}
}

func TestStripLegacyCloudTerminals(t *testing.T) {
	rows := []TerminalRecord{
		{ID: "docker", Kind: "cloud", DisplayName: "旧云"},
		{ID: "rt-abc", Kind: "client", DisplayName: "Linux"},
		{ID: "enroll-deadbeef", Kind: "client", DisplayName: "占位"},
		{ID: "x", Kind: "cloud", DisplayName: "cloud-row"},
	}
	got := stripLegacyCloudLocked(rows)
	if len(got) != 1 || got[0].ID != "rt-abc" {
		t.Fatalf("got %+v", got)
	}
}

// 下载失败时不能继续执行 TEMP 里可能残留的旧安装脚本。
func TestInstallCommandWindowsSkipsRunWhenDownloadFails(t *testing.T) {
	cmd := InstallCommand("https://gw.example", "u1", "tok", "windows")
	if strings.Contains(cmd, `.ps1"; powershell`) {
		t.Fatalf("windows cmd runs the installer even if the download failed: %s", cmd)
	}
	if !strings.Contains(cmd, `if ($LASTEXITCODE -eq 0) { powershell`) {
		t.Fatalf("windows cmd should run the installer only after a successful download: %s", cmd)
	}
}
