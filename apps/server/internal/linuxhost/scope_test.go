package linuxhost

import (
	"path/filepath"
	"testing"

	"autoai/agent/internal/desktop"
)

// 切片 5D-i 先红用例：助手范围的容器名、家目录、状态文件各自独立，旧的无范围入口保持原样。

func TestContainerNameScoped(t *testing.T) {
	legacy := containerNameFor("u-1", desktop.PlatformFlavorUbuntu)
	if legacy != "autoai-desk-ubuntu-u-1" {
		t.Fatalf("legacy container name = %q", legacy)
	}
	if got := containerNameScoped("u-1", desktop.PlatformFlavorUbuntu, "bot-abc123"); got != "autoai-desk-ubuntu-u-1-botabc123" {
		t.Fatalf("scoped container name = %q", got)
	}
	if got := containerNameScoped("u-1", desktop.PlatformFlavorKylin, "bot-abc123"); got != "autoai-desk-kylin-u-1-botabc123" {
		t.Fatalf("scoped kylin container name = %q", got)
	}
	if got := containerNameScoped("u-1", desktop.PlatformFlavorUbuntu, ""); got != legacy {
		t.Fatalf("empty scope must equal legacy name: %q vs %q", got, legacy)
	}
}

func TestDeskDirAndWorkspaceScoped(t *testing.T) {
	userDir := filepath.Join("/tmp", "agents", "users", "u-1")
	legacy := workspaceDir(userDir, desktop.PlatformFlavorUbuntu)
	if legacy != filepath.Join(userDir, "desk-ubuntu") {
		t.Fatalf("legacy workspace = %q", legacy)
	}
	if got := deskDirBase(desktop.PlatformFlavorUbuntu, "bot-abc123"); got != "desk-ubuntu-botabc123" {
		t.Fatalf("deskDirBase = %q", got)
	}
	if got := workspaceDirScoped(userDir, desktop.PlatformFlavorUbuntu, "bot-abc123"); got != filepath.Join(userDir, "desk-ubuntu-botabc123") {
		t.Fatalf("scoped workspace = %q", got)
	}
	if got := workspaceDirScoped(userDir, desktop.PlatformFlavorUbuntu, ""); got != legacy {
		t.Fatalf("empty scope workspace = %q want %q", got, legacy)
	}
}

func TestHostStateFileNameScoped(t *testing.T) {
	if got := hostStateFileName(desktop.PlatformFlavorUbuntu); got != "linuxhost-ubuntu.json" {
		t.Fatalf("legacy state file = %q", got)
	}
	if got := hostStateFileNameScoped(desktop.PlatformFlavorUbuntu, "bot-abc123"); got != "linuxhost-ubuntu-botabc123.json" {
		t.Fatalf("scoped state file = %q", got)
	}
	if got := hostStateFileNameScoped(desktop.PlatformFlavorUbuntu, ""); got != "linuxhost-ubuntu.json" {
		t.Fatalf("empty scope state file = %q", got)
	}
}

func TestHostStateReadWriteScoped(t *testing.T) {
	root := t.TempDir()
	desk := desktop.NewManager(root)
	host := New(desk, "http://127.0.0.1:8765")
	user := "u-scoped-state"

	if err := host.writeStateFileScoped(user, desktop.PlatformFlavorUbuntu, "bot-abc123", hostStateFile{
		DeviceID:    "  rt-scoped00000001  ",
		NodeID:      "\tlocal\n",
		Site:        " default ",
		PublishHost: " 10.0.0.1:8765 ",
	}); err != nil {
		t.Fatal(err)
	}
	got := host.readStateFileScoped(user, desktop.PlatformFlavorUbuntu, "bot-abc123")
	if got.DeviceID != "rt-scoped00000001" || got.NodeID != "local" || got.Site != "default" || got.PublishHost != "10.0.0.1:8765" {
		t.Fatalf("scoped state = %+v", got)
	}
	if legacy := host.readStateFile(user, desktop.PlatformFlavorUbuntu); legacy.DeviceID != "" {
		t.Fatalf("scoped write must not leak into legacy state: %+v", legacy)
	}
	if other := host.readStateFileScoped(user, desktop.PlatformFlavorUbuntu, "botother"); other.DeviceID != "" {
		t.Fatalf("other bot scope must stay empty: %+v", other)
	}

	if err := host.writeStateFile(user, desktop.PlatformFlavorUbuntu, hostStateFile{DeviceID: "rt-legacy00000001"}); err != nil {
		t.Fatal(err)
	}
	if again := host.readStateFileScoped(user, desktop.PlatformFlavorUbuntu, "bot-abc123"); again.DeviceID != "rt-scoped00000001" {
		t.Fatalf("legacy write must not overwrite scoped state: %+v", again)
	}
}

func TestResolveWorkDirScoped(t *testing.T) {
	root := t.TempDir()
	local, err := resolveWorkDirScoped(root, "u-1", desktop.PlatformFlavorUbuntu, "bot-abc123", false)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, "users", "u-1", "desk-ubuntu-botabc123")
	if local != want {
		t.Fatalf("local scoped workdir = %q want %q", local, want)
	}
	legacy, err := resolveWorkDir(root, "u-1", desktop.PlatformFlavorUbuntu, false)
	if err != nil {
		t.Fatal(err)
	}
	if legacy != filepath.Join(root, "users", "u-1", "desk-ubuntu") {
		t.Fatalf("legacy workdir = %q", legacy)
	}

	t.Setenv("AUTOAI_DESK_HOMES_ROOT", "/tmp/homes-root")
	remote, err := resolveWorkDirScoped(root, "u-1", desktop.PlatformFlavorUbuntu, "bot-abc123", true)
	if err != nil {
		t.Fatal(err)
	}
	if remote != filepath.Join("/tmp/homes-root", "u-1", "desk-ubuntu-botabc123") {
		t.Fatalf("remote scoped workdir = %q", remote)
	}
}

func TestUserDirFromWorkDirScoped(t *testing.T) {
	if got := userDirFromWorkDir("/x/users/u/desk-ubuntu", desktop.PlatformFlavorUbuntu); got != "/x/users/u" {
		t.Fatalf("legacy userDir = %q", got)
	}
	if got := userDirFromWorkDirScoped("/x/users/u/desk-ubuntu-botabc123", desktop.PlatformFlavorUbuntu, "bot-abc123"); got != "/x/users/u" {
		t.Fatalf("scoped userDir = %q", got)
	}
	if got := userDirFromWorkDirScoped("/x/users/u/desk-ubuntu", desktop.PlatformFlavorUbuntu, ""); got != "/x/users/u" {
		t.Fatalf("empty scope userDir = %q", got)
	}
}

func TestDeskContainerTarget(t *testing.T) {
	userDir := filepath.Join("/tmp", "agents", "users", "u-1")
	workDir, name := deskContainerTarget("u-1", desktop.PlatformFlavorUbuntu, "bot-abc123", userDir)
	if name != "autoai-desk-ubuntu-u-1-botabc123" {
		t.Fatalf("scoped container name = %q", name)
	}
	if workDir != filepath.Join(userDir, "desk-ubuntu-botabc123") {
		t.Fatalf("scoped workdir = %q", workDir)
	}
	legacyWork, legacyName := deskContainerTarget("u-1", desktop.PlatformFlavorUbuntu, "", userDir)
	if legacyName != "autoai-desk-ubuntu-u-1" || legacyWork != filepath.Join(userDir, "desk-ubuntu") {
		t.Fatalf("legacy target = (%q, %q)", legacyWork, legacyName)
	}
}
