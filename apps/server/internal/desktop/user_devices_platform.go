package desktop

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (m *Manager) ReissuePlatformLinuxDevice(userID string, flavor ...string) (UserDeviceRecord, error) {
	if m == nil || m.userDevices == nil {
		return UserDeviceRecord{}, errors.New("user device store unavailable")
	}
	userID = strings.TrimSpace(userID)
	if err := ValidateUser(userID); err != nil {
		return UserDeviceRecord{}, err
	}
	want := PlatformFlavorUbuntu
	if len(flavor) > 0 {
		want = NormalizePlatformFlavor(flavor[0])
	}
	tok, err := newDeviceToken()
	if err != nil {
		return UserDeviceRecord{}, err
	}
	ticket := installTicket{
		Token:             tok,
		Label:             PlatformFlavorLabel(want),
		OSHint:            "linux",
		CreatedAt:         time.Now().UTC(),
		ManagedByPlatform: true,
		PlatformFlavor:    want,
	}

	m.userDevices.mu.Lock()
	devices, tickets, err := m.userDevices.loadAll(userID)
	if err != nil {
		m.userDevices.mu.Unlock()
		return UserDeviceRecord{}, err
	}
	var removed []string
	nextDev := make([]UserDeviceRecord, 0, len(devices))
	for _, row := range devices {
		if platformDeviceMatchesFlavor(row.ManagedByPlatform, row.OSHint, row.PlatformFlavor, want) {
			if id := strings.TrimSpace(row.DeviceID); id != "" {
				removed = append(removed, id)
			}
			continue
		}
		nextDev = append(nextDev, row)
	}
	nextTickets := make([]installTicket, 0, len(tickets)+1)
	for _, t := range tickets {
		if platformDeviceMatchesFlavor(t.ManagedByPlatform, t.OSHint, t.PlatformFlavor, want) {
			continue
		}
		nextTickets = append(nextTickets, t)
	}
	nextTickets = append(nextTickets, ticket)
	if err := m.userDevices.saveAll(userID, nextDev, nextTickets); err != nil {
		m.userDevices.mu.Unlock()
		return UserDeviceRecord{}, err
	}
	m.userDevices.mu.Unlock()

	for _, id := range removed {
		if reg := m.Devices(); reg != nil {
			reg.Kick(id)
		}
		_ = m.DeleteTerminal(userID, id)
	}
	return recordFromTicket(ticket), nil
}

// EnsurePlatformLinuxDevice 保证用户有指定品类的平台 Linux 安装票或已绑定设备。
// flavor 空则按 ubuntu（兼容旧调用）。
func (m *Manager) EnsurePlatformLinuxDevice(userID string, flavor ...string) (UserDeviceRecord, error) {
	if m == nil || m.userDevices == nil {
		return UserDeviceRecord{}, errors.New("user device store unavailable")
	}
	userID = strings.TrimSpace(userID)
	if err := ValidateUser(userID); err != nil {
		return UserDeviceRecord{}, err
	}
	want := PlatformFlavorUbuntu
	if len(flavor) > 0 {
		want = NormalizePlatformFlavor(flavor[0])
	}

	m.userDevices.mu.Lock()
	devices, tickets, err := m.userDevices.loadAll(userID)
	if err != nil {
		m.userDevices.mu.Unlock()
		return UserDeviceRecord{}, err
	}
	if rec, ok := findPlatformDevice(devices, tickets, want, ""); ok {
		m.userDevices.mu.Unlock()
		return rec, nil
	}
	m.userDevices.mu.Unlock()

	// 迁移：仅 ubuntu 品类认领旧 docker-runtime-device.json。
	if want == PlatformFlavorUbuntu {
		if legacy := readLegacyDockerDeviceID(m.agentsRoot, userID); legacy != "" {
			if rec, err := m.adoptLegacyDockerDevice(userID, legacy); err == nil {
				return rec, nil
			}
		}
	}

	tok, err := newDeviceToken()
	if err != nil {
		return UserDeviceRecord{}, err
	}
	ticket := installTicket{
		Token:             tok,
		Label:             PlatformFlavorLabel(want),
		OSHint:            "linux",
		CreatedAt:         time.Now().UTC(),
		ManagedByPlatform: true,
		PlatformFlavor:    want,
	}
	m.userDevices.mu.Lock()
	devices, tickets, err = m.userDevices.loadAll(userID)
	if err != nil {
		m.userDevices.mu.Unlock()
		return UserDeviceRecord{}, err
	}
	if rec, ok := findPlatformDevice(devices, tickets, want, ""); ok {
		m.userDevices.mu.Unlock()
		return rec, nil
	}
	tickets = append(tickets, ticket)
	if err := m.userDevices.saveAll(userID, devices, tickets); err != nil {
		m.userDevices.mu.Unlock()
		return UserDeviceRecord{}, err
	}
	m.userDevices.mu.Unlock()
	return recordFromTicket(ticket), nil
}

func readLegacyDockerDeviceID(agentsRoot, userID string) string {
	dir, err := UserDir(agentsRoot, userID)
	if err != nil {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(dir, "docker-runtime-device.json"))
	if err != nil {
		return ""
	}
	var file struct {
		DeviceID string `json:"deviceId"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return ""
	}
	id := strings.TrimSpace(file.DeviceID)
	if !IsRuntimeComputedID(id) {
		return ""
	}
	return id
}

func (m *Manager) adoptLegacyDockerDevice(userID, deviceID string) (UserDeviceRecord, error) {
	tok, err := newDeviceToken()
	if err != nil {
		return UserDeviceRecord{}, err
	}
	rec := UserDeviceRecord{
		DeviceID:          deviceID,
		Token:             tok,
		Label:             PlatformFlavorLabel(PlatformFlavorUbuntu),
		OSHint:            "linux",
		CreatedAt:         time.Now().UTC(),
		ManagedByPlatform: true,
		PlatformFlavor:    PlatformFlavorUbuntu,
	}
	m.userDevices.mu.Lock()
	defer m.userDevices.mu.Unlock()
	devices, tickets, err := m.userDevices.loadAll(userID)
	if err != nil {
		return UserDeviceRecord{}, err
	}
	for i := range devices {
		if devices[i].ManagedByPlatform || devices[i].DeviceID == deviceID {
			devices[i].ManagedByPlatform = true
			if strings.TrimSpace(devices[i].OSHint) == "" {
				devices[i].OSHint = "linux"
			}
			if err := m.userDevices.saveAll(userID, devices, tickets); err != nil {
				return UserDeviceRecord{}, err
			}
			return devices[i], nil
		}
	}
	devices = append(devices, rec)
	if err := m.userDevices.saveAll(userID, devices, tickets); err != nil {
		return UserDeviceRecord{}, err
	}
	return rec, nil
}

// ResolveRuntimeBearer 解析 Bearer：用户设备令牌 → client（安装票时 deviceId 为空，待 register claim）。

// findPlatformDevice 返回指定平台品类的已绑定设备；没有设备时回退到安装票。
// 平台每个品类只允许一台，所以首个命中即为结果。
func findPlatformDevice(devices []UserDeviceRecord, tickets []installTicket, want, botID string) (UserDeviceRecord, bool) {
	for _, row := range devices {
		if platformDeviceMatchesFlavor(row.ManagedByPlatform, row.OSHint, row.PlatformFlavor, want) && sameBotOwner(row.BotID, botID) {
			return row, true
		}
	}
	for _, t := range tickets {
		if platformDeviceMatchesFlavor(t.ManagedByPlatform, t.OSHint, t.PlatformFlavor, want) && sameBotOwner(t.BotID, botID) {
			return recordFromTicket(t), true
		}
	}
	return UserDeviceRecord{}, false
}

// KeepDesktopToken 运行中的容器令牌就是这个助手这台云桌面的令牌。
// 已绑定设备改这张令牌；还是安装票时改票上的令牌。同助手同品类只留这一份。
func (m *Manager) KeepDesktopToken(userID, botID, flavor, token string) error {
	if m == nil || m.userDevices == nil {
		return errors.New("user device store unavailable")
	}
	userID = strings.TrimSpace(userID)
	botID = strings.TrimSpace(botID)
	token = strings.TrimSpace(token)
	if err := ValidateUser(userID); err != nil {
		return err
	}
	if token == "" {
		return errors.New("token is required")
	}
	want := NormalizePlatformFlavor(flavor)
	m.userDevices.mu.Lock()
	defer m.userDevices.mu.Unlock()
	devices, tickets, err := m.userDevices.loadAll(userID)
	if err != nil {
		return err
	}
	deviceIdx := -1
	for i := range devices {
		if platformDeviceMatchesFlavor(devices[i].ManagedByPlatform, devices[i].OSHint, devices[i].PlatformFlavor, want) && sameBotOwner(devices[i].BotID, botID) {
			deviceIdx = i
			break
		}
	}
	if deviceIdx >= 0 {
		devices[deviceIdx].Token = token
		nextTickets := make([]installTicket, 0, len(tickets))
		for _, t := range tickets {
			if platformDeviceMatchesFlavor(t.ManagedByPlatform, t.OSHint, t.PlatformFlavor, want) && sameBotOwner(t.BotID, botID) {
				continue
			}
			nextTickets = append(nextTickets, t)
		}
		return m.userDevices.saveAll(userID, devices, nextTickets)
	}
	ticketIdx := -1
	for i := range tickets {
		if platformDeviceMatchesFlavor(tickets[i].ManagedByPlatform, tickets[i].OSHint, tickets[i].PlatformFlavor, want) && sameBotOwner(tickets[i].BotID, botID) {
			ticketIdx = i
			break
		}
	}
	if ticketIdx < 0 {
		return errUserDeviceNotFound
	}
	tickets[ticketIdx].Token = token
	return m.userDevices.saveAll(userID, devices, tickets)
}

// EnsureBotPlatformDevice 保证这个助手有指定品类的平台云桌面安装票或已绑定设备。
func (m *Manager) EnsureBotPlatformDevice(userID, botID, flavor string) (UserDeviceRecord, error) {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return UserDeviceRecord{}, errors.New("bot 必填")
	}
	return m.ensurePlatformDevice(userID, botID, flavor)
}

func (m *Manager) ensurePlatformDevice(userID, botID string, flavor ...string) (UserDeviceRecord, error) {
	if m == nil || m.userDevices == nil {
		return UserDeviceRecord{}, errors.New("user device store unavailable")
	}
	userID = strings.TrimSpace(userID)
	if err := ValidateUser(userID); err != nil {
		return UserDeviceRecord{}, err
	}
	want := PlatformFlavorUbuntu
	if len(flavor) > 0 {
		want = NormalizePlatformFlavor(flavor[0])
	}
	m.userDevices.mu.Lock()
	devices, tickets, err := m.userDevices.loadAll(userID)
	if err != nil {
		m.userDevices.mu.Unlock()
		return UserDeviceRecord{}, err
	}
	if rec, ok := findPlatformDevice(devices, tickets, want, botID); ok {
		m.userDevices.mu.Unlock()
		return rec, nil
	}
	m.userDevices.mu.Unlock()

	tok, err := newDeviceToken()
	if err != nil {
		return UserDeviceRecord{}, err
	}
	ticket := installTicket{
		Token:             tok,
		Label:             PlatformFlavorLabel(want),
		OSHint:            "linux",
		CreatedAt:         time.Now().UTC(),
		ManagedByPlatform: true,
		PlatformFlavor:    want,
		BotID:             strings.TrimSpace(botID),
		DeskScope:         DeskScopeKey(botID),
	}
	m.userDevices.mu.Lock()
	devices, tickets, err = m.userDevices.loadAll(userID)
	if err != nil {
		m.userDevices.mu.Unlock()
		return UserDeviceRecord{}, err
	}
	if rec, ok := findPlatformDevice(devices, tickets, want, botID); ok {
		m.userDevices.mu.Unlock()
		return rec, nil
	}
	tickets = append(tickets, ticket)
	if err := m.userDevices.saveAll(userID, devices, tickets); err != nil {
		m.userDevices.mu.Unlock()
		return UserDeviceRecord{}, err
	}
	m.userDevices.mu.Unlock()
	return recordFromTicket(ticket), nil
}
