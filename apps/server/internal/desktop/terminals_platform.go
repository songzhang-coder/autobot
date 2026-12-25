package desktop

import (
	"context"
	"errors"
	"strings"
	"time"
)

func (m *Manager) clearPlatformLinuxArtifacts(userID, deviceID string) error {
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
	flavor := ""
	ownerBot := ""
	nextDev := make([]UserDeviceRecord, 0, len(devices))
	for _, row := range devices {
		if row.DeviceID == deviceID {
			flavor = NormalizePlatformFlavor(row.PlatformFlavor)
			ownerBot = strings.TrimSpace(row.BotID)
			m.unbindScope.Store(deviceID, strings.TrimSpace(row.DeskScope))
			continue
		}
		nextDev = append(nextDev, row)
	}
	nextTickets := make([]installTicket, 0, len(tickets))
	for _, t := range tickets {
		if flavor != "" && platformDeviceMatchesFlavor(t.ManagedByPlatform, t.OSHint, t.PlatformFlavor, flavor) && sameBotOwner(t.BotID, ownerBot) {
			continue
		}
		nextTickets = append(nextTickets, t)
	}
	return m.userDevices.saveAll(userID, nextDev, nextTickets)
}

// markPendingUninstall 离线解绑：保留令牌，标记待卸载。
func (m *Manager) markPendingUninstall(userID, deviceID string) error {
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
	for i := range devices {
		if devices[i].DeviceID != deviceID {
			continue
		}
		devices[i].PendingUninstall = true
		return m.userDevices.saveAll(userID, devices, tickets)
	}
	// 无令牌记录：列表已删即可。
	return nil
}

// PushRuntimeSelfUpdate 向在线客户端推送 runtime.self_update（与静默自更新同一路径）。
func (m *Manager) PushRuntimeSelfUpdate(userID, terminalID string) error {
	userID = strings.TrimSpace(userID)
	terminalID = strings.TrimSpace(terminalID)
	if userID == "" || terminalID == "" {
		return errTerminalNotFound
	}
	views, err := m.ListTerminals(userID)
	if err != nil {
		return err
	}
	found := false
	for _, v := range views {
		if v.ID == terminalID {
			found = true
			break
		}
	}
	if !found {
		return errTerminalNotFound
	}
	push := m.devices.Push(terminalID)
	if push == nil {
		return ErrDeviceOffline
	}
	return push(map[string]any{
		"type": "runtime.self_update",
	})
}

// DeliverPendingUninstall 设备再次上线：推自卸载，成功或超时后吊销令牌。
func (m *Manager) DeliverPendingUninstall(userID, deviceID string) {
	userID = strings.TrimSpace(userID)
	deviceID = strings.TrimSpace(deviceID)
	if m == nil || deviceID == "" {
		return
	}
	rec, err := m.GetUserDevice(userID, deviceID)
	if err != nil || !rec.PendingUninstall {
		return
	}
	if m.devices != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		_, _ = m.devices.BeginRPC(ctx, deviceID, map[string]any{
			"type": "runtime.self_uninstall",
		}, 20*time.Second)
		cancel()
	}
	_ = m.revokeUserDeviceTokenOnly(userID, deviceID)
	if m.devices != nil {
		m.devices.Kick(deviceID)
	}
}

// OnlineTerminals 用户当前在线且具备工作空间能力的终端（插件订阅的按终端事件投递目标）。
func (m *Manager) OnlineTerminals(userID string) []TerminalView {
	views, err := m.ListTerminals(userID)
	if err != nil {
		return nil
	}
	out := make([]TerminalView, 0, len(views))
	for _, v := range views {
		if v.Online && v.WorkspaceOk {
			out = append(out, v)
		}
	}
	return out
}

var (
	errTerminalNotFound = errors.New("terminal not found")
	// errTerminalNotUnbindable 保留给旧调用方；解绑已统一，平台云桌面也可解绑。
	errTerminalNotUnbindable = errors.New("platform terminal cannot be unbound")
	// ErrPlatformDesktopExists 该品类已有一台；再建前先解绑。
	ErrPlatformDesktopExists = errors.New("该云桌面已存在，请先解绑后再新建")
)

// FindPlatformTerminal 返回指定品类的平台云桌面（若有）。flavor 空则返回任意一台平台桌面。
func (m *Manager) FindPlatformTerminal(userID string, flavor ...string) (TerminalView, bool, error) {
	views, err := m.ListTerminals(userID)
	if err != nil {
		return TerminalView{}, false, err
	}
	want := ""
	if len(flavor) > 0 && strings.TrimSpace(flavor[0]) != "" {
		want = NormalizePlatformFlavor(flavor[0])
	}
	for _, v := range views {
		if v.ProvisionedBy != TerminalProvisionedByPlatform {
			continue
		}
		if want == "" || NormalizePlatformFlavor(v.PlatformFlavor) == want {
			return v, true, nil
		}
	}
	return TerminalView{}, false, nil
}

// CreatePlatformTerminal 新建指定品类平台云桌面：每种各 1 台额度。
// start 收到 (ctx, userID)，由调用方闭包带上 flavor（经 EnsurePlatformDesktop）。
func (m *Manager) CreatePlatformTerminal(ctx context.Context, userID, flavor string, start func(context.Context, string) (string, error)) (TerminalView, error) {
	if m == nil {
		return TerminalView{}, errors.New("desktop manager unavailable")
	}
	userID = strings.TrimSpace(userID)
	flavor = NormalizePlatformFlavor(flavor)
	if err := ValidateUser(userID); err != nil {
		return TerminalView{}, err
	}
	if existing, ok, err := m.FindPlatformTerminal(userID, flavor); err != nil {
		return TerminalView{}, err
	} else if ok {
		return existing, ErrPlatformDesktopExists
	}
	if start == nil {
		return TerminalView{}, errors.New("platform desktop starter is required")
	}
	deviceID, err := start(ctx, userID)
	if err != nil {
		return TerminalView{}, err
	}
	deviceID = strings.TrimSpace(deviceID)
	if view, ok, err := m.FindPlatformTerminal(userID, flavor); err != nil {
		return TerminalView{}, err
	} else if ok {
		return view, nil
	}
	if deviceID != "" {
		views, err := m.ListTerminals(userID)
		if err != nil {
			return TerminalView{}, err
		}
		for _, v := range views {
			if v.ID == deviceID {
				return v, nil
			}
		}
	}
	return TerminalView{}, errors.New("云桌面已启动，但尚未出现在终端列表")
}
