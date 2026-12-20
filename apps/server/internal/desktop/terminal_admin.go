package desktop

import (
	"context"
	"errors"
	"strings"
	"time"
)

// RenameTerminal 修改终端展示名。
func (m *Manager) RenameTerminal(userID, terminalID, displayName string) (TerminalView, error) {
	if m == nil || m.terminals == nil {
		return TerminalView{}, errors.New("terminal store unavailable")
	}
	userID = strings.TrimSpace(userID)
	terminalID = strings.TrimSpace(terminalID)
	displayName = strings.TrimSpace(displayName)
	if err := ValidateUser(userID); err != nil {
		return TerminalView{}, err
	}
	if terminalID == "" {
		return TerminalView{}, errors.New("terminal id is required")
	}
	if displayName == "" {
		return TerminalView{}, errors.New("displayName is required")
	}
	m.terminals.mu.Lock()
	defer m.terminals.mu.Unlock()
	rows, err := m.terminals.load(userID)
	if err != nil {
		return TerminalView{}, err
	}
	rows = stripLegacyCloudLocked(rows)
	idx := findTerminalIndex(rows, terminalID)
	if idx < 0 {
		return TerminalView{}, errTerminalNotFound
	}
	rows[idx].DisplayName = displayName
	if err := m.terminals.save(userID, rows); err != nil {
		return TerminalView{}, err
	}
	var live *DeviceInfo
	if m.devices != nil {
		if d, ok := m.devices.Get(terminalID); ok && d.UserID == userID {
			cp := d
			live = &cp
		}
	}
	return m.viewOf(rows[idx], live), nil
}

// DeleteTerminal 从终端列表删除（用户机与平台云桌面同一套解绑入口）。
func (m *Manager) DeleteTerminal(userID, terminalID string) error {
	if m == nil || m.terminals == nil {
		return errors.New("terminal store unavailable")
	}
	userID = strings.TrimSpace(userID)
	terminalID = strings.TrimSpace(terminalID)
	if err := ValidateUser(userID); err != nil {
		return err
	}
	if terminalID == "" {
		return errors.New("terminal id is required")
	}
	m.terminals.mu.Lock()
	defer m.terminals.mu.Unlock()
	rows, err := m.terminals.load(userID)
	if err != nil {
		return err
	}
	rows = stripLegacyCloudLocked(rows)
	idx := findTerminalIndex(rows, terminalID)
	if idx < 0 {
		return errTerminalNotFound
	}
	return m.terminals.save(userID, removeTerminalAt(rows, idx))
}

// UnbindUserTerminal 解绑：立刻从终端列表删除。
// 用户机在线：推自卸载 → 吊销令牌 → 踢线；离线：PendingUninstall，再次上线再卸。
// 平台云桌面：吊销令牌、踢线，并回调拆除容器（与用户机同一「解绑」语义）。
func (m *Manager) UnbindUserTerminal(userID, terminalID string) error {
	userID = strings.TrimSpace(userID)
	terminalID = strings.TrimSpace(terminalID)
	platform := m.isPlatformManagedTerminal(userID, terminalID)
	online := m.devices != nil
	if online {
		_, online = m.devices.Get(terminalID)
	}
	if err := m.DeleteTerminal(userID, terminalID); err != nil {
		return err
	}
	if platform {
		if m.devices != nil {
			m.devices.Kick(terminalID)
		}
		_ = m.revokeUserDeviceTokenOnly(userID, terminalID)
		_ = m.clearPlatformLinuxArtifacts(userID, terminalID)
		if m.platformUnbind != nil {
			m.platformUnbind(userID, terminalID)
		}
		_ = m.writeDesktopSeed(userID, desktopSeedDone)
		return nil
	}
	if online {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		_, _ = m.devices.BeginRPC(ctx, terminalID, map[string]any{
			"type": "runtime.self_uninstall",
		}, 20*time.Second)
		cancel()
		if err := m.revokeUserDeviceTokenOnly(userID, terminalID); err != nil {
			return err
		}
		m.devices.Kick(terminalID)
		return nil
	}
	return m.markPendingUninstall(userID, terminalID)
}

// isPlatformManagedTerminal 终端是否对应平台托管设备（云桌面）。
func (m *Manager) isPlatformManagedTerminal(userID, terminalID string) bool {
	if m == nil {
		return false
	}
	userID = strings.TrimSpace(userID)
	terminalID = strings.TrimSpace(terminalID)
	if m.userDevices != nil {
		if rec, err := m.GetUserDevice(userID, terminalID); err == nil && rec.ManagedByPlatform {
			return true
		}
	}
	if m.terminals == nil {
		return false
	}
	m.terminals.mu.Lock()
	defer m.terminals.mu.Unlock()
	rows, err := m.terminals.load(userID)
	if err != nil {
		return false
	}
	for _, row := range rows {
		if row.ID == terminalID && row.ProvisionedBy == TerminalProvisionedByPlatform {
			return true
		}
	}
	return false
}

// revokeUserDeviceTokenOnly 只吊销令牌，不删终端（终端已由 Unbind 删除）。
func (m *Manager) revokeUserDeviceTokenOnly(userID, deviceID string) error {
	if m == nil || m.userDevices == nil {
		return nil
	}
	userID = strings.TrimSpace(userID)
	deviceID = strings.TrimSpace(deviceID)
	m.userDevices.mu.Lock()
	defer m.userDevices.mu.Unlock()
	devices, tickets, err := m.userDevices.loadAll(userID)
	if err != nil {
		return err
	}
	next := make([]UserDeviceRecord, 0, len(devices))
	found := false
	for _, row := range devices {
		if row.DeviceID == deviceID {
			found = true
			continue
		}
		next = append(next, row)
	}
	if !found {
		return nil
	}
	return m.userDevices.saveAll(userID, next, tickets)
}
