package channel

import (
	"context"
	"errors"
	"strings"

	"autoai/agent/internal/desktop"
	"autoai/agent/internal/linuxhost"
)

// DesktopManager 返回工作环境管理器。
func (m *Manager) DesktopManager() *desktop.Manager {
	if m == nil {
		return nil
	}
	return m.desktop
}

// LinuxHost 返回内置 Linux 容器宿主（可为 nil）。
func (m *Manager) LinuxHost() *linuxhost.Host {
	if m == nil {
		return nil
	}
	return m.linuxHost
}

// EnsureWorkspace 先按需拉起内置宿主，再就绪工作区（Ensure 并完成插件供给）。
func (m *Manager) EnsureWorkspace(ctx context.Context, userID, deviceID string) (desktop.Desktop, error) {
	if m == nil {
		return nil, errors.New("runtime manager is required")
	}
	return linuxhost.EnsureWorkspace(ctx, m.linuxHost, m.desktop, userID, deviceID)
}

// AllocateBotPublishPort 新建 bot 申请看板预览口；随后 EnsureWorkspace 会把该用户已申请口绑进容器。
func (m *Manager) AllocateBotPublishPort(ctx context.Context, userID, botID string) (int, error) {
	if m == nil || m.linuxHost == nil {
		return 0, nil
	}
	return m.linuxHost.AllocateBotPublishPort(ctx, userID, botID)
}

// EnsureDevice 取得在线设备句柄（可先拉起宿主容器），不做工作区插件供给。
func (m *Manager) EnsureDevice(ctx context.Context, userID, deviceID string) (desktop.Desktop, error) {
	if m == nil {
		return nil, errors.New("runtime manager is required")
	}
	return linuxhost.EnsureDevice(ctx, m.linuxHost, m.desktop, userID, deviceID)
}

// Ensure 实现 runtimepkg desktopEnsurer：等价于 EnsureWorkspace。
func (m *Manager) Ensure(ctx context.Context, userID, deviceID string) (desktop.Desktop, error) {
	return m.EnsureWorkspace(ctx, userID, deviceID)
}

// ReleaseWorkspace 释放工作环境与宿主引用。
func (m *Manager) ReleaseWorkspace(userID, deviceID string) {
	if m == nil {
		return
	}
	linuxhost.ReleaseWorkspace(m.linuxHost, m.desktop, userID, deviceID)
}

// Release 实现 runtimepkg desktopEnsurer。
func (m *Manager) Release(userID, deviceID string) {
	m.ReleaseWorkspace(userID, deviceID)
}

// OnlineTerminals 实现 runtimepkg terminalDirectory：用户在线且具备工作空间能力的终端。
func (m *Manager) OnlineTerminals(userID string) []desktop.TerminalView {
	if m == nil || m.desktop == nil {
		return nil
	}
	return m.desktop.OnlineTerminals(userID)
}

// TerminalLabel 实现 runtimepkg terminalDirectory：终端的展示名。
func (m *Manager) TerminalLabel(userID, deviceID string) string {
	if m == nil || m.desktop == nil {
		return strings.TrimSpace(deviceID)
	}
	return m.desktop.TerminalLabel(userID, deviceID)
}

// EnsurePlatformDesktop 签发/复用指定品类平台票并拉起云桌面容器，返回 live deviceId。
// flavor 空则 Ubuntu（新用户默认种子）。
func (m *Manager) EnsurePlatformDesktop(ctx context.Context, userID, flavor string) (string, error) {
	if m == nil || m.linuxHost == nil {
		return "", errors.New("linux host unavailable")
	}
	return m.linuxHost.EnsureDevice(ctx, userID, flavor)
}

// SetProvisioner 转发到工作环境管理器。
func (m *Manager) SetProvisioner(fn func(ctx context.Context, userID string, d desktop.Desktop) error) {
	if m != nil && m.desktop != nil {
		m.desktop.SetProvisioner(fn)
	}
}
