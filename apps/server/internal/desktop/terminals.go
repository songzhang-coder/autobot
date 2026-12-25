package desktop

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// 终端 kind / 供给方常量。
const (
	TerminalKindClient = "client"

	TerminalProvisionedByPlatform = "platform"
	TerminalProvisionedByUser     = "user"
)

// TerminalRecord 用户已知的一台终端（持久化字段；在线态在列表时合并）。
type TerminalRecord struct {
	ID             string    `json:"id"`
	Kind           string    `json:"kind"`
	DisplayName    string    `json:"displayName"`
	Hostname       string    `json:"hostname,omitempty"`
	OS             string    `json:"os,omitempty"`
	WorkspaceRoot  string    `json:"workspaceRoot,omitempty"`
	ProvisionedBy  string    `json:"provisionedBy"`
	PlatformFlavor string    `json:"platformFlavor,omitempty"`
	LastSeen       time.Time `json:"lastSeen"`
	// BotID 这台机器属于哪个助手。
	BotID string `json:"botId,omitempty"`
}

// TerminalView 对外列表项：持久化记录 + 在线/工作空间能力。
type TerminalView struct {
	ID              string   `json:"id"`
	Kind            string   `json:"kind"`
	DisplayName     string   `json:"displayName"`
	Label           string   `json:"label"`
	Hostname        string   `json:"hostname,omitempty"`
	OS              string   `json:"os,omitempty"`
	ProvisionedBy   string   `json:"provisionedBy"`
	PlatformFlavor  string   `json:"platformFlavor,omitempty"`
	BotID           string   `json:"botId,omitempty"`
	LastSeen        string   `json:"lastSeen,omitempty"`
	Online          bool     `json:"online"`
	WorkspaceOk     bool     `json:"workspaceOk"`
	Capabilities    []string `json:"capabilities,omitempty"`
	Version         string   `json:"version,omitempty"`
	LatestVersion   string   `json:"latestVersion,omitempty"`
	UpdateAvailable bool     `json:"updateAvailable,omitempty"`
}

// RememberClientTerminal 执行端上线时 upsert 已知终端（保留用户改过的 displayName）。
// 展示名用机器名（hostname）；签发时的 Label 不占列表名。
func (m *Manager) RememberClientTerminal(info DeviceInfo) error {
	if m == nil || m.terminals == nil {
		return errors.New("terminal store unavailable")
	}
	userID := strings.TrimSpace(info.UserID)
	id := strings.TrimSpace(info.DeviceID)
	if err := ValidateUser(userID); err != nil {
		return err
	}
	if id == "" {
		return fmt.Errorf("invalid client terminal id")
	}
	// 本机/SSH 设备必须仍有签发令牌；吊销后心跳不得写回列表。
	if m.userDevices == nil {
		return errors.New("user device store unavailable")
	}
	rec, err := m.GetUserDevice(userID, id)
	if err != nil {
		return nil
	}
	// 待卸载：不上终端列表，由上线路径推自卸载。
	if rec.PendingUninstall {
		return nil
	}
	m.terminals.mu.Lock()
	defer m.terminals.mu.Unlock()
	rows, err := m.terminals.load(userID)
	if err != nil {
		return err
	}
	rows = stripLegacyCloudLocked(rows)
	host := strings.TrimSpace(info.Hostname)
	label := clientDisplayLabel(host, id)
	flavor := ""
	if rec.ManagedByPlatform {
		flavor = NormalizePlatformFlavor(rec.PlatformFlavor)
		label = PlatformFlavorLabel(flavor)
	}
	found := false
	now := time.Now().UTC()
	for i := range rows {
		if rows[i].ID != id {
			continue
		}
		found = true
		rows[i].Kind = TerminalKindClient
		if rec.ManagedByPlatform {
			rows[i].ProvisionedBy = TerminalProvisionedByPlatform
			rows[i].PlatformFlavor = flavor
		} else {
			rows[i].ProvisionedBy = TerminalProvisionedByUser
		}
		prevHost := rows[i].Hostname
		rows[i].Hostname = host
		rows[i].OS = strings.TrimSpace(info.OS)
		rows[i].WorkspaceRoot = strings.TrimSpace(info.WorkspaceRoot)
		rows[i].LastSeen = now
		if bot := strings.TrimSpace(rec.BotID); bot != "" && strings.TrimSpace(rows[i].BotID) == "" {
			rows[i].BotID = bot
		}
		// 首次登记或仍是自动/占位名时刷新；用户改过的名字保留。
		prev := strings.TrimSpace(rows[i].DisplayName)
		if isAutoTerminalName(prev, prevHost, id) || isAutoTerminalName(prev, host, id) ||
			prev == PlatformFlavorLabel(PlatformFlavorUbuntu) || prev == PlatformFlavorLabel(PlatformFlavorKylin) ||
			prev == "Linux" || prev == "云桌面" {
			rows[i].DisplayName = label
		}
		break
	}
	if !found {
		prov := TerminalProvisionedByUser
		if rec.ManagedByPlatform {
			prov = TerminalProvisionedByPlatform
		}
		rows = append(rows, TerminalRecord{
			ID:             id,
			Kind:           TerminalKindClient,
			DisplayName:    label,
			Hostname:       host,
			OS:             strings.TrimSpace(info.OS),
			WorkspaceRoot:  strings.TrimSpace(info.WorkspaceRoot),
			ProvisionedBy:  prov,
			PlatformFlavor: flavor,
			LastSeen:       now,
			BotID:          strings.TrimSpace(rec.BotID),
		})
	}
	return m.terminals.save(userID, rows)
}

// migrateEnrollTerminal 将旧版待安装行 enroll-* 改写为 runtime 算出的 rt-*（保留用户改过的 displayName）。
func (m *Manager) migrateEnrollTerminal(userID, enrollID, claimedID, provisionedLabel string) error {
	if m == nil || m.terminals == nil {
		return errors.New("terminal store unavailable")
	}
	userID = strings.TrimSpace(userID)
	enrollID = strings.TrimSpace(enrollID)
	claimedID = strings.TrimSpace(claimedID)
	if enrollID == "" || claimedID == "" || enrollID == claimedID {
		return nil
	}
	m.terminals.mu.Lock()
	defer m.terminals.mu.Unlock()
	rows, err := m.terminals.load(userID)
	if err != nil {
		return err
	}
	rows = stripLegacyCloudLocked(rows)
	var enrollRow *TerminalRecord
	claimedIdx := -1
	next := make([]TerminalRecord, 0, len(rows))
	for i := range rows {
		row := rows[i]
		if row.ID == enrollID {
			cp := row
			enrollRow = &cp
			continue
		}
		if row.ID == claimedID {
			claimedIdx = len(next)
		}
		next = append(next, row)
	}
	_ = provisionedLabel
	machine := clientDisplayLabel("", claimedID)
	if claimedIdx >= 0 {
		if enrollRow != nil {
			prev := strings.TrimSpace(next[claimedIdx].DisplayName)
			enrollName := strings.TrimSpace(enrollRow.DisplayName)
			if isAutoTerminalName(prev, "", claimedID) && !isAutoTerminalName(enrollName, "", claimedID) {
				next[claimedIdx].DisplayName = enrollName
			}
		}
	} else if enrollRow != nil {
		enrollRow.ID = claimedID
		if isAutoTerminalName(enrollRow.DisplayName, enrollRow.Hostname, claimedID) {
			enrollRow.DisplayName = firstNonEmpty(clientDisplayLabel(enrollRow.Hostname, claimedID), machine)
		}
		next = append(next, *enrollRow)
	} else {
		next = append(next, TerminalRecord{
			ID:            claimedID,
			Kind:          TerminalKindClient,
			DisplayName:   machine,
			ProvisionedBy: TerminalProvisionedByUser,
			LastSeen:      time.Now().UTC(),
		})
	}
	return m.terminals.save(userID, next)
}

// TerminalPlace 终端的系统与工作空间根（终端上的绝对路径）；客户端取最近一次上线时上报的值。
type TerminalPlace struct {
	OS            string
	WorkspaceRoot string
}

// TerminalPlace 用户某台终端的系统与工作空间根；终端不必在线。
func (m *Manager) TerminalPlace(userID, terminalID string) (TerminalPlace, error) {
	terminalID = strings.TrimSpace(terminalID)
	if m == nil || m.terminals == nil {
		return TerminalPlace{}, errors.New("terminal store unavailable")
	}
	userID = strings.TrimSpace(userID)
	if err := ValidateUser(userID); err != nil {
		return TerminalPlace{}, err
	}
	m.terminals.mu.Lock()
	rows, err := m.terminals.load(userID)
	m.terminals.mu.Unlock()
	if err != nil {
		return TerminalPlace{}, err
	}
	for _, row := range rows {
		if row.ID != terminalID {
			continue
		}
		place := TerminalPlace{OS: strings.ToLower(row.OS), WorkspaceRoot: row.WorkspaceRoot}
		if m.devices != nil {
			if d, ok := m.devices.Get(terminalID); ok && d.UserID == userID {
				place = TerminalPlace{OS: strings.ToLower(strings.TrimSpace(d.OS)), WorkspaceRoot: strings.TrimSpace(d.WorkspaceRoot)}
			}
		}
		if place.OS == "" {
			return TerminalPlace{}, fmt.Errorf("终端 %s 未上报系统", terminalID)
		}
		return place, nil
	}
	return m.placeFromPlatformDevice(userID, terminalID)
}

// placeFromPlatformDevice 已绑定的平台云桌面就是一台终端。列表里没有这一行时按设备记录补上。
func (m *Manager) placeFromPlatformDevice(userID, terminalID string) (TerminalPlace, error) {
	rec, err := m.GetUserDevice(userID, terminalID)
	if err != nil || !rec.ManagedByPlatform || rec.DeviceID != terminalID {
		return TerminalPlace{}, errTerminalNotFound
	}
	osName := strings.ToLower(strings.TrimSpace(rec.OSHint))
	if osName == "" {
		osName = "linux"
	}
	root := GuestWorkspaceRoot
	_ = m.RememberClientTerminal(DeviceInfo{
		DeviceID:      terminalID,
		UserID:        userID,
		OS:            osName,
		WorkspaceRoot: root,
	})
	if m.devices != nil {
		if d, ok := m.devices.Get(terminalID); ok && d.UserID == userID {
			if liveOS := strings.ToLower(strings.TrimSpace(d.OS)); liveOS != "" {
				osName = liveOS
			}
			if liveRoot := strings.TrimSpace(d.WorkspaceRoot); liveRoot != "" {
				root = liveRoot
			}
		}
	}
	return TerminalPlace{OS: osName, WorkspaceRoot: root}, nil
}

// HasTerminalRecord 终端是否仍在用户列表里（不必在线）。
func (m *Manager) HasTerminalRecord(userID, terminalID string) bool {
	_, err := m.TerminalPlace(userID, terminalID)
	return err == nil
}

// IsTerminalNotFound 是否为终端记录缺失。
func IsTerminalNotFound(err error) bool {
	return errors.Is(err, errTerminalNotFound)
}

// ListTerminals 返回当前用户全部终端（含离线 client），在线态来自 DeviceRegistry。
func (m *Manager) ListTerminals(userID string) ([]TerminalView, error) {
	if m == nil || m.terminals == nil {
		return nil, errors.New("terminal store unavailable")
	}
	userID = strings.TrimSpace(userID)
	if err := ValidateUser(userID); err != nil {
		return nil, err
	}
	m.terminals.mu.Lock()
	defer m.terminals.mu.Unlock()
	rows, err := m.terminals.load(userID)
	if err != nil {
		return nil, err
	}
	rows = stripLegacyCloudLocked(rows)
	for i := range rows {
		if strings.TrimSpace(rows[i].BotID) != "" {
			continue
		}
		rec, err := m.GetUserDevice(userID, rows[i].ID)
		if err != nil {
			continue
		}
		if bot := strings.TrimSpace(rec.BotID); bot != "" {
			rows[i].BotID = bot
		}
	}
	if err := m.terminals.save(userID, rows); err != nil {
		return nil, err
	}
	online := map[string]DeviceInfo{}
	if m.devices != nil {
		for _, d := range m.devices.ListByUser(userID) {
			online[d.DeviceID] = d
		}
	}
	out := make([]TerminalView, 0, len(rows))
	for _, row := range rows {
		var live *DeviceInfo
		if d, ok := online[row.ID]; ok {
			cp := d
			live = &cp
		}
		out = append(out, m.viewOf(row, live))
	}
	return out, nil
}

// clearPlatformLinuxArtifacts 清掉指定平台设备及其同品类未 claim 票，便于该品类下次新建。
