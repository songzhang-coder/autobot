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
	// 归属助手的云桌面只拆这个助手自己的容器、状态和家目录；旧设备仍走用户级清理。
	scope := ""
	if peek, ok := h.devices.(interface {
		PeekDeskScope(userID, deviceID string) string
	}); ok {
		scope = desktop.DeskScopeKey(peek.PeekDeskScope(userID, deviceID))
	}
	if scope != "" {
		h.destroyBotScoped(userID, flavor, scope)
		return
	}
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

func (h *Host) destroyBotScoped(userID, flavor, scope string) {
	st := h.readStateFileScoped(userID, flavor, scope)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	prov, _, err := h.resolveProvisioner(ctx, userID, flavor, st)
	if err == nil && prov != nil {
		_ = prov.Remove(ctx, containerNameScoped(userID, flavor, scope))
	}
	_ = h.clearStateScoped(userID, flavor, scope)
	_ = h.removeWorkspaceScoped(userID, flavor, scope, st)
}

func (h *Host) clearStateScoped(userID, flavor, scope string) error {
	return desktop.RemoveStateFile(h.devices.AgentsRoot(), userID, hostStateFileNameScoped(flavor, scope))
}

func (h *Host) removeWorkspaceScoped(userID, flavor, scope string, st hostStateFile) error {
	if h == nil || h.devices == nil {
		return nil
	}
	remote := strings.TrimSpace(st.NodeID) != "" && st.NodeID != LocalNodeID
	workDir, err := resolveWorkDirScoped(h.devices.AgentsRoot(), userID, flavor, scope, remote)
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
