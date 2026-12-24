package linuxhost

import (
	"context"
	"os"
	"strings"
	"time"

	"autoai/agent/internal/desktop"
)

// Owns 设备是否由本宿主管理（含旧 id docker）。
func (h *Host) Owns(userID, deviceID string) bool {
	if h == nil || h.devices == nil {
		return false
	}
	userID = strings.TrimSpace(userID)
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return false
	}
	if strings.EqualFold(deviceID, LegacyDockerTerminalID) {
		return true
	}
	for _, flavor := range []string{desktop.PlatformFlavorUbuntu, desktop.PlatformFlavorKylin} {
		if st := h.readStateFile(userID, flavor); st.DeviceID != "" && deviceID == st.DeviceID {
			return true
		}
	}
	if rec, err := h.devices.GetUserDevice(userID, deviceID); err == nil && rec.ManagedByPlatform {
		return true
	}
	return false
}

func (h *Host) flavorOfDevice(userID, deviceID string) string {
	if h == nil || h.devices == nil {
		return desktop.PlatformFlavorUbuntu
	}
	if rec, err := h.devices.GetUserDevice(userID, deviceID); err == nil && rec.ManagedByPlatform {
		return normalizeFlavor(rec.PlatformFlavor)
	}
	for _, flavor := range []string{desktop.PlatformFlavorUbuntu, desktop.PlatformFlavorKylin} {
		if h.readStateFile(userID, flavor).DeviceID == deviceID {
			return flavor
		}
	}
	return desktop.PlatformFlavorUbuntu
}

// Release 工作环境引用归还；云桌面容器保持运行。
func (h *Host) Release(userID string) {
	_ = userID
}

// Destroy 用户解绑平台云桌面：拆容器、清状态文件，并删除该品类工作区目录。
func (h *Host) Destroy(userID, deviceID string) {
	if h == nil {
		return
	}
	userID = strings.TrimSpace(userID)
	deviceID = strings.TrimSpace(deviceID)
	if userID == "" {
		return
	}
	flavor := h.flavorOfDevice(userID, deviceID)
	st := h.readStateFile(userID, flavor)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	prov, _, err := h.resolveProvisioner(ctx, userID, flavor, st)
	if err == nil && prov != nil {
		_ = prov.Remove(ctx, containerNameFor(userID, flavor))
		if flavor == desktop.PlatformFlavorUbuntu && prov.NodeID() == LocalNodeID {
			_ = prov.Remove(ctx, legacyContainerName(userID))
		}
	}
	_ = h.clearState(userID, flavor)
	if flavor == desktop.PlatformFlavorUbuntu {
		_ = desktop.RemoveStateFile(h.devices.AgentsRoot(), userID, legacyHostStateFile)
	}
	_ = h.removeWorkspace(userID, flavor, st)
}

func (h *Host) clearState(userID, flavor string) error {
	return desktop.RemoveStateFile(h.devices.AgentsRoot(), userID, hostStateFileName(flavor))
}

func (h *Host) removeWorkspace(userID, flavor string, st hostStateFile) error {
	if h == nil || h.devices == nil {
		return nil
	}
	remote := strings.TrimSpace(st.NodeID) != "" && st.NodeID != LocalNodeID
	workDir, err := resolveWorkDir(h.devices.AgentsRoot(), userID, flavor, remote)
	if err != nil {
		return err
	}
	if remote {
		prov, err := h.ProvisionerFor(st.NodeID)
		if err != nil {
			return err
		}
		// Worker 侧：PrepareHome 之上用 sync 空删除不便；调 remove 后由运维清盘。本地路径仍尝试。
		_ = prov
		return nil
	}
	return os.RemoveAll(workDir)
}

// Close 网关停机钩子：云桌面容器保持运行，下次 Ensure 直接复用。
func (h *Host) Close() {}

// MigrateDeviceID 将旧 docker 终端 id 换成平台设备 id。
func (h *Host) MigrateDeviceID(userID, deviceID string) string {
	if h == nil {
		return strings.TrimSpace(deviceID)
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" || strings.EqualFold(deviceID, LegacyDockerTerminalID) {
		if id, err := h.EnsureEnrollment(userID, desktop.PlatformFlavorUbuntu); err == nil {
			return id
		}
	}
	return deviceID
}
