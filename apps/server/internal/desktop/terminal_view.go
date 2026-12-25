package desktop

import (
	"strings"
	"time"
)

// TerminalLabel 终端的展示名（用户改过的名字优先）；终端不存在时返回 id。
func (m *Manager) TerminalLabel(userID, terminalID string) string {
	terminalID = strings.TrimSpace(terminalID)
	views, err := m.ListTerminals(userID)
	if err == nil {
		for _, v := range views {
			if v.ID == terminalID {
				return v.Label
			}
		}
	}
	return terminalID
}

func (m *Manager) viewOf(row TerminalRecord, live *DeviceInfo) TerminalView {
	host := strings.TrimSpace(row.Hostname)
	if live != nil {
		if h := strings.TrimSpace(live.Hostname); h != "" {
			host = h
		}
	}
	name := strings.TrimSpace(row.DisplayName)
	if isAutoTerminalName(name, row.Hostname, row.ID) {
		name = clientDisplayLabel(host, row.ID)
	}
	view := TerminalView{
		ID:             row.ID,
		Kind:           row.Kind,
		DisplayName:    name,
		Label:          name,
		Hostname:       host,
		OS:             row.OS,
		ProvisionedBy:  row.ProvisionedBy,
		PlatformFlavor: row.PlatformFlavor,
		BotID:          strings.TrimSpace(row.BotID),
		Online:         false,
		WorkspaceOk:    false,
	}
	if !row.LastSeen.IsZero() {
		view.LastSeen = row.LastSeen.UTC().Format(time.RFC3339Nano)
	}
	if live != nil {
		view.Online = true
		view.OS = strings.TrimSpace(live.OS)
		view.WorkspaceOk = HasWorkspaceCaps(live.Capabilities)
		view.Capabilities = append([]string(nil), live.Capabilities...)
		view.LastSeen = live.LastSeen.UTC().Format(time.RFC3339Nano)
		view.Version = strings.TrimSpace(live.Version)
		osName := NormalizeRuntimeOS(live.OS)
		arch := NormalizeRuntimeArch(live.Arch)
		if osName != "" && arch != "" && m != nil {
			if _, man, _, err := m.RuntimeLatestFor(osName, arch); err == nil {
				view.LatestVersion = strings.TrimSpace(man.Version)
				view.UpdateAvailable = UpdateAvailable(view.Version, view.LatestVersion)
			}
		}
	}
	return view
}

func clientDisplayLabel(hostname, id string) string {
	label := strings.TrimSpace(hostname)
	if strings.HasSuffix(strings.ToLower(label), ".local") {
		label = label[:len(label)-len(".local")]
	}
	if label == "" {
		label = strings.TrimSpace(id)
	}
	return label
}

// isAutoTerminalName 是否为可被机器名覆盖的占位/自动名（用户改过的名字返回 false）。
func isAutoTerminalName(name, hostname, id string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return true
	}
	if name == clientDisplayLabel(hostname, id) {
		return true
	}
	switch strings.ToLower(name) {
	case "工作环境", "本机", "终端", "linux", "macos", "mac", "darwin", "windows", "win", "android":
		return true
	}
	return false
}
