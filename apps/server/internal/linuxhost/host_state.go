package linuxhost

import (
	"encoding/json"
	"strings"

	"autoai/agent/internal/desktop"
)

// normalizeHostStateFile 去掉状态文件里各字段的首尾空白；设备/节点 id 带空白会让后续匹配失败。
func normalizeHostStateFile(file hostStateFile) hostStateFile {
	file.DeviceID = strings.TrimSpace(file.DeviceID)
	file.NodeID = strings.TrimSpace(file.NodeID)
	file.Site = strings.TrimSpace(file.Site)
	file.PublishHost = strings.TrimSpace(file.PublishHost)
	return file
}

func (h *Host) readState(userID, flavor string) string {
	return h.readStateFile(userID, flavor).DeviceID
}

func (h *Host) readStateFile(userID, flavor string) hostStateFile {
	return h.readStateFileScoped(userID, flavor, "")
}

// readStateFileScoped 读这个助手这一品类的云桌面状态文件。
func (h *Host) readStateFileScoped(userID, flavor, scope string) hostStateFile {
	raw, err := desktop.ReadStateFile(h.devices.AgentsRoot(), userID, hostStateFileNameScoped(flavor, scope))
	if err != nil {
		return hostStateFile{}
	}
	var file hostStateFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return hostStateFile{}
	}
	return normalizeHostStateFile(file)
}

func (h *Host) writeState(userID, flavor, deviceID string) error {
	st := h.readStateFile(userID, flavor)
	st.DeviceID = strings.TrimSpace(deviceID)
	return h.writeStateFile(userID, flavor, st)
}

func (h *Host) writeStateFile(userID, flavor string, st hostStateFile) error {
	return h.writeStateFileScoped(userID, flavor, "", st)
}

// writeStateFileScoped 写这个助手这一品类的云桌面状态文件。
func (h *Host) writeStateFileScoped(userID, flavor, scope string, st hostStateFile) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return desktop.WriteStateFile(h.devices.AgentsRoot(), userID, hostStateFileNameScoped(flavor, scope), raw, 0o600)
}

// StateOf 导出某用户品类云桌状态（迁移/管理用）。
func (h *Host) StateOf(userID, flavor string) hostStateFile {
	if h == nil {
		return hostStateFile{}
	}
	return h.readStateFile(userID, normalizeFlavor(flavor))
}
